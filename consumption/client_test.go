package consumption

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func tokenFile(t *testing.T, token string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClientConsume(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ConsumePath || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token" {
			t.Errorf("unexpected Authorization %q", got)
		}
		var req ConsumeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		if req.GroupID != 3 || req.Feature != FeatureCloudConnectExposeOnCloud || req.Distinguisher != "12" {
			t.Errorf("unexpected request %+v", req)
		}
		_ = json.NewEncoder(w).Encode(ConsumeResponse{Allowance: 2, Consumed: 1})
	}))
	defer server.Close()

	resp, err := NewClient(server.URL, tokenFile(t, "token")).Consume(context.Background(), ConsumeRequest{GroupID: 3, Feature: FeatureCloudConnectExposeOnCloud, Distinguisher: "12"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Allowance != 2 || resp.Consumed != 1 {
		t.Fatalf("unexpected response %+v", resp)
	}
}

func TestClientConsumeRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(RefusedStatus)
		_ = json.NewEncoder(w).Encode(NewRefusedError(1, 1))
	}))
	defer server.Close()

	_, err := NewClient(server.URL, tokenFile(t, "token")).Consume(context.Background(), ConsumeRequest{GroupID: 3, Feature: FeatureCloudConnectExposeOnCloud, Distinguisher: "12"})
	var refused *RefusedError
	if !errors.As(err, &refused) || !IsRefused(err) || refused.Allowance != 1 || refused.Consumed != 1 {
		t.Fatalf("expected a RefusedError, got %v", err)
	}
}

func TestClientConsumeOtherConflictIsNotRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(RefusedStatus)
		_, _ = w.Write([]byte("not json"))
	}))
	defer server.Close()

	_, err := NewClient(server.URL, tokenFile(t, "token")).Consume(context.Background(), ConsumeRequest{GroupID: 3, Feature: FeatureCloudConnectExposeOnCloud, Distinguisher: "12"})
	if err == nil || IsRefused(err) {
		t.Fatalf("expected a plain error, got %v", err)
	}
}

func TestClientReleaseError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ReleasePath {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	if err := NewClient(server.URL, tokenFile(t, "wrong")).Release(context.Background(), ReleaseRequest{GroupID: 3, Feature: FeatureCloudConnectExposeOnCloud, Distinguisher: "12"}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestClientRereadsTokenFile(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
	}))
	defer server.Close()

	path := tokenFile(t, "first\n")
	client := NewClient(server.URL, path)
	if err := client.Release(context.Background(), ReleaseRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("rotated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := client.Release(context.Background(), ReleaseRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "Bearer first" || got[1] != "Bearer rotated" {
		t.Fatalf("unexpected Authorization headers %q", got)
	}
}

func TestIsKnownFeature(t *testing.T) {
	if !IsKnownFeature(FeatureCloudConnectExposeOnCloud) || IsKnownFeature("nope") {
		t.Fatal("unexpected IsKnownFeature result")
	}
}
