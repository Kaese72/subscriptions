package consumption

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Client calls the subscription service's internal endpoints.
type Client struct {
	baseURL    string
	tokenPath  string
	httpClient *http.Client
}

// NewClient returns a Client for the subscription service's internal listener
// at baseURL (e.g. http://subscription-service:8081). tokenPath is the
// file holding the calling pod's own projected Kubernetes ServiceAccount
// token, issued for the audience "humi-subscription-service-internal". The
// ServiceAccount must be on the subscription service's allow-list.
func NewClient(baseURL string, tokenPath string) *Client {
	return &Client{baseURL: baseURL, tokenPath: tokenPath, httpClient: &http.Client{Timeout: 10 * time.Second}}
}

// Consume asks to consume a Feature. If it would exceed the Group's
// allowance, the error is a *RefusedError (see IsRefused); any other error
// means the question couldn't be answered.
func (c *Client) Consume(ctx context.Context, req ConsumeRequest) (ConsumeResponse, error) {
	var out ConsumeResponse
	err := c.post(ctx, ConsumePath, req, &out, true)
	return out, err
}

// Release releases what was consumed for a distinguisher.
func (c *Client) Release(ctx context.Context, req ReleaseRequest) error {
	return c.post(ctx, ReleasePath, req, nil, false)
}

func (c *Client) post(ctx context.Context, path string, in interface{}, out interface{}, refusable bool) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// Read on every call rather than cached: kubelet rotates a projected
	// ServiceAccount token's contents in place.
	token, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return fmt.Errorf("failed to read service account token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if refusable && resp.StatusCode == RefusedStatus {
		var refused RefusedError
		if err := json.Unmarshal(respBody, &refused); err == nil && refused.Status == RefusedStatus {
			return &refused
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("subscription service %s failed with status %d: %s", path, resp.StatusCode, string(respBody))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(respBody, out)
}
