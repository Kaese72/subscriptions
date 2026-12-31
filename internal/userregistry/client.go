// Package userregistry is a minimal client for what this service needs from
// cloud-user-registry: whether a user is a platform admin, whether they are a
// member of a Group, and whether they are an admin of their current Group.
// This service has no access to that service's database.
package userregistry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type Client interface {
	IsPlatformAdmin(ctx context.Context, userID int64) (bool, error)
	IsGroupMember(ctx context.Context, groupID int64, userID int64) (bool, error)
	// IsCurrentGroupAdmin reports whether the user whose use token is in
	// authHeader is an admin of the Group in that token.
	IsCurrentGroupAdmin(ctx context.Context, authHeader string) (bool, error)
}

type httpClient struct {
	baseURL       string
	publicBaseURL string
	tokenPath     string
	httpClient    *http.Client
}

// NewClient returns a Client. baseURL is cloud-user-registry's internal
// listener, used with this pod's own projected Kubernetes ServiceAccount
// token, read from tokenPath; publicBaseURL is its public listener, used with
// the user's own token.
func NewClient(baseURL string, publicBaseURL string, tokenPath string) Client {
	return httpClient{baseURL: baseURL, publicBaseURL: publicBaseURL, tokenPath: tokenPath, httpClient: &http.Client{Timeout: 10 * time.Second}}
}

func (c httpClient) IsPlatformAdmin(ctx context.Context, userID int64) (bool, error) {
	var out struct {
		PlatformAdmin bool `json:"platformAdmin"`
	}
	authorization, err := c.serviceAccountAuthorization()
	if err != nil {
		return false, err
	}
	err = c.get(ctx, c.baseURL+"/service/cloud-user-registry-internal/v0/users/"+strconv.FormatInt(userID, 10)+"/platform-admin", authorization, &out)
	return out.PlatformAdmin, err
}

func (c httpClient) IsGroupMember(ctx context.Context, groupID int64, userID int64) (bool, error) {
	var out struct {
		IsMember bool `json:"isMember"`
	}
	authorization, err := c.serviceAccountAuthorization()
	if err != nil {
		return false, err
	}
	err = c.get(ctx, fmt.Sprintf("%s/service/cloud-user-registry-internal/v0/groups/%d/members/%d", c.baseURL, groupID, userID), authorization, &out)
	return out.IsMember, err
}

// IsCurrentGroupAdmin asks cloud-user-registry's public "current group"
// endpoint, as the user. Its internal endpoints don't say whether a member is
// an admin; see the README's "Group admins".
func (c httpClient) IsCurrentGroupAdmin(ctx context.Context, authHeader string) (bool, error) {
	var out struct {
		Admin bool `json:"admin"`
	}
	err := c.get(ctx, c.publicBaseURL+"/service/cloud-user-registry/v0/groups/current", authHeader, &out)
	return out.Admin, err
}

// serviceAccountAuthorization returns the Authorization header value for the
// internal listener. The token is read on every call rather than cached:
// kubelet rotates a projected ServiceAccount token's contents in place.
func (c httpClient) serviceAccountAuthorization() (string, error) {
	token, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return "", fmt.Errorf("failed to read service account token: %w", err)
	}
	return "Bearer " + strings.TrimSpace(string(token)), nil
}

func (c httpClient) get(ctx context.Context, url string, authorization string, out interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authorization)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("cloud-user-registry %s failed with status %d: %s", req.URL.Path, resp.StatusCode, string(body))
	}
	return json.Unmarshal(body, out)
}
