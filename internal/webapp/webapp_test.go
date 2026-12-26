package webapp

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Kaese72/cloud-user-registry/cloudtoken"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humamux"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/gorilla/mux"

	"github.com/Kaese72/subscriptions/consumption"
	"github.com/Kaese72/subscriptions/internal/domain"
	"github.com/Kaese72/subscriptions/internal/persistence"
	"github.com/Kaese72/subscriptions/internal/service"
)

// nilStore satisfies persistence.Store; any call panics. The tests here are
// about requests refused before the store is used.
type nilStore struct {
	persistence.Store
}

type fakeUsers struct {
	platformAdmin bool
	member        bool
	groupAdmin    bool
}

func (f fakeUsers) IsPlatformAdmin(ctx context.Context, userID int64) (bool, error) {
	return f.platformAdmin, nil
}

func (f fakeUsers) IsGroupMember(ctx context.Context, groupID int64, userID int64) (bool, error) {
	return f.member, nil
}

func (f fakeUsers) IsCurrentGroupAdmin(ctx context.Context, authHeader string) (bool, error) {
	return f.groupAdmin, nil
}

func setup(t *testing.T, users fakeUsers) (humatest.TestAPI, humatest.TestAPI, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	token, err := cloudtoken.Sign(key, 7, 3, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	store := nilStore{}
	app := New(service.New(store, time.Now), store, &key.PublicKey, users, []string{"service-token"})
	// The real router adapter, since paths use gorilla/mux regex syntax.
	api := humatest.Wrap(t, humamux.New(mux.NewRouter(), huma.DefaultConfig("test", "1.0.0")))
	app.Register(api)
	internalAPI := humatest.Wrap(t, humamux.New(mux.NewRouter(), huma.DefaultConfig("test-internal", "1.0.0")))
	app.RegisterInternal(internalAPI)
	return api, internalAPI, "Authorization: Bearer " + token
}

func TestPurchaseRequiresGroupAdmin(t *testing.T) {
	body := map[string]interface{}{"bundleId": 1, "startDate": "2026-01-01", "termsAccepted": true}

	api, _, auth := setup(t, fakeUsers{member: true, groupAdmin: false})
	if resp := api.Post(prefix+"/bundle-instances", auth, body); resp.Code != http.StatusForbidden {
		t.Fatalf("non-admin member: got %d: %s", resp.Code, resp.Body.String())
	}

	api, _, auth = setup(t, fakeUsers{member: false, groupAdmin: true})
	if resp := api.Post(prefix+"/bundle-instances", auth, body); resp.Code != http.StatusForbidden {
		t.Fatalf("non-member: got %d: %s", resp.Code, resp.Body.String())
	}

	api, _, _ = setup(t, fakeUsers{member: true, groupAdmin: true})
	if resp := api.Post(prefix+"/bundle-instances", "Authorization: Bearer garbage", body); resp.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: got %d: %s", resp.Code, resp.Body.String())
	}
}

func TestPurchaseTermsMustBeAccepted(t *testing.T) {
	api, _, auth := setup(t, fakeUsers{member: true, groupAdmin: true})
	resp := api.Post(prefix+"/bundle-instances", auth, map[string]interface{}{"bundleId": 1, "startDate": "2026-01-01", "termsAccepted": false})
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "terms") {
		t.Fatalf("got %d: %s", resp.Code, resp.Body.String())
	}
}

func TestAdminEndpointsRequirePlatformAdmin(t *testing.T) {
	api, _, auth := setup(t, fakeUsers{platformAdmin: false, member: true, groupAdmin: true})
	for _, path := range []string{"/admin/bundles", "/admin/bundle-instances", "/admin/consumption", "/admin/groups/3/allowances"} {
		if resp := api.Get(prefix+path, auth); resp.Code != http.StatusForbidden {
			t.Fatalf("%s: got %d: %s", path, resp.Code, resp.Body.String())
		}
	}
}

func TestInternalEndpointsRequireServiceToken(t *testing.T) {
	_, internalAPI, userAuth := setup(t, fakeUsers{})
	body := map[string]interface{}{"groupId": 3, "feature": "cloud-connect-expose-on-cloud", "distinguisher": "1"}
	for _, auth := range []string{userAuth, "Authorization: Bearer wrong"} {
		if resp := internalAPI.Post(prefix+"/internal/consumption/consume", auth, body); resp.Code != http.StatusUnauthorized {
			t.Fatalf("consume: got %d: %s", resp.Code, resp.Body.String())
		}
		if resp := internalAPI.Post(prefix+"/internal/consumption/release", auth, body); resp.Code != http.StatusUnauthorized {
			t.Fatalf("release: got %d: %s", resp.Code, resp.Body.String())
		}
	}
}

func TestConsumeUnknownFeature(t *testing.T) {
	_, internalAPI, _ := setup(t, fakeUsers{})
	resp := internalAPI.Post(prefix+"/internal/consumption/consume", "Authorization: Bearer service-token",
		map[string]interface{}{"groupId": 3, "feature": "nope", "distinguisher": "1"})
	if resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("got %d: %s", resp.Code, resp.Body.String())
	}
}

// emptyGroupStore is a Group without Subscriptions or Consumption, so every
// Consume is refused.
type emptyGroupStore struct {
	persistence.Store
}

type emptyGroupTx struct {
	persistence.GroupTx
}

func (emptyGroupStore) InGroupTx(ctx context.Context, groupID int64, fn func(tx persistence.GroupTx) error) error {
	return fn(emptyGroupTx{})
}

func (emptyGroupTx) Subscriptions(ctx context.Context, feature string) ([]domain.Subscription, error) {
	return nil, nil
}

func (emptyGroupTx) ConsumptionTotal(ctx context.Context, feature string) (int, error) {
	return 0, nil
}

func (emptyGroupTx) ConsumptionExists(ctx context.Context, feature string, distinguisher string) (bool, error) {
	return false, nil
}

func TestConsumeRefusedIs409(t *testing.T) {
	store := emptyGroupStore{}
	app := New(service.New(store, time.Now), store, nil, fakeUsers{}, []string{"service-token"})
	internalAPI := humatest.Wrap(t, humamux.New(mux.NewRouter(), huma.DefaultConfig("test-internal", "1.0.0")))
	app.RegisterInternal(internalAPI)

	resp := internalAPI.Post(prefix+"/internal/consumption/consume", "Authorization: Bearer service-token",
		map[string]interface{}{"groupId": 3, "feature": consumption.FeatureCloudConnectExposeOnCloud, "distinguisher": "1"})
	if resp.Code != http.StatusConflict {
		t.Fatalf("got %d: %s", resp.Code, resp.Body.String())
	}
	var refused consumption.RefusedError
	if err := json.Unmarshal(resp.Body.Bytes(), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.Status != http.StatusConflict || refused.Allowance != 0 || refused.Consumed != 0 || refused.Detail == "" {
		t.Fatalf("unexpected body %s", resp.Body.String())
	}
}

func TestParseTokenList(t *testing.T) {
	got := ParseTokenList(" a, ,b ")
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("got %v", got)
	}
}
