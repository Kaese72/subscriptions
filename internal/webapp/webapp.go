// Package webapp serves the subscription service's HTTP endpoints: user and
// admin endpoints on the public listener, Consume and Release on the internal
// listener. See the README's "Endpoints".
package webapp

import (
	"context"
	"crypto/rsa"
	"database/sql"
	"errors"

	"github.com/Kaese72/cloud-user-registry/cloudtoken"
	"github.com/danielgtaylor/huma/v2"

	"github.com/Kaese72/subscriptions/consumption"
	"github.com/Kaese72/subscriptions/internal/dates"
	"github.com/Kaese72/subscriptions/internal/domain"
	"github.com/Kaese72/subscriptions/internal/logging"
	"github.com/Kaese72/subscriptions/internal/persistence"
	"github.com/Kaese72/subscriptions/internal/service"
	"github.com/Kaese72/subscriptions/internal/userregistry"
	"github.com/Kaese72/subscriptions/restmodels"
)

const (
	prefix = "/service/subscriptions/v0"
	// internalPrefix is subscriptions-internal: the Consume/Release API
	// other services call, served by the internal web app on its own port.
	internalPrefix = "/service/subscriptions-internal/v0"
	OpenAPIPath    = "/service/subscriptions/openapi"
	DocsPath       = "/service/subscriptions/docs"
)

type WebApp struct {
	service   service.Service
	store     persistence.Store
	publicKey *rsa.PublicKey
	users     userregistry.Client
}

func New(svc service.Service, store persistence.Store, publicKey *rsa.PublicKey, users userregistry.Client) WebApp {
	return WebApp{service: svc, store: store, publicKey: publicKey, users: users}
}

// Register registers the user and admin endpoints.
func (app WebApp) Register(api huma.API) {
	huma.Get(api, prefix+"/features", app.ListFeatures)
	huma.Get(api, prefix+"/bundles", app.ListBundles)
	huma.Get(api, prefix+"/bundle-instances", app.ListBundleInstances)
	huma.Post(api, prefix+"/bundle-instances", app.Purchase)
	huma.Get(api, prefix+"/bundle-instances/{instanceId:[0-9]+}", app.GetBundleInstance)
	huma.Post(api, prefix+"/bundle-instances/{instanceId:[0-9]+}/renew", app.Renew)
	huma.Put(api, prefix+"/bundle-instances/{instanceId:[0-9]+}/auto-renew", app.SetAutoRenew)
	huma.Get(api, prefix+"/bundle-instances/{instanceId:[0-9]+}/history", app.GetHistory)
	huma.Post(api, prefix+"/bundle-instances/{instanceId:[0-9]+}/deactivate", app.Deactivate)
	huma.Get(api, prefix+"/allowances", app.GetAllowances)

	huma.Get(api, prefix+"/admin/bundles", app.AdminListBundles)
	huma.Post(api, prefix+"/admin/bundles", app.AdminCreateBundle)
	huma.Get(api, prefix+"/admin/bundles/{bundleId:[0-9]+}", app.AdminGetBundle)
	huma.Put(api, prefix+"/admin/bundles/{bundleId:[0-9]+}", app.AdminUpdateBundle)
	huma.Delete(api, prefix+"/admin/bundles/{bundleId:[0-9]+}", app.AdminDeleteBundle)
	huma.Put(api, prefix+"/admin/bundles/{bundleId:[0-9]+}/purchasable", app.AdminSetPurchasable)
	huma.Put(api, prefix+"/admin/bundles/{bundleId:[0-9]+}/renewable", app.AdminSetRenewable)
	huma.Get(api, prefix+"/admin/bundle-instances", app.AdminListBundleInstances)
	huma.Get(api, prefix+"/admin/bundle-instances/{instanceId:[0-9]+}/history", app.AdminGetHistory)
	huma.Post(api, prefix+"/admin/bundle-instances/{instanceId:[0-9]+}/deactivate", app.AdminDeactivate)
	huma.Get(api, prefix+"/admin/groups/{groupId:[0-9]+}/allowances", app.AdminGetAllowances)
	huma.Get(api, prefix+"/admin/consumption", app.AdminListConsumption)
	huma.Delete(api, prefix+"/admin/consumption", app.AdminDeleteConsumption)
}

// RegisterInternal registers the endpoints for other cloud services. Their
// handlers don't authenticate the caller: api's router must require an
// allow-listed Kubernetes ServiceAccount (huemie-lib/k8sauth, see main.go).
func (app WebApp) RegisterInternal(api huma.API) {
	huma.Post(api, internalPrefix+"/consumption/consume", app.Consume, func(o *huma.Operation) {
		o.Description = "Consumes a Feature for a Group. Refused with 409 Conflict (with allowance and consumed in the body) if it would exceed the Group's allowance."
		o.Errors = append(o.Errors, consumption.RefusedStatus)
	})
	huma.Post(api, internalPrefix+"/consumption/release", app.Release)
}

// ---- Authentication and authorization ----

func (app WebApp) authenticate(authHeader string) (userID int64, groupID int64, err error) {
	userID, groupID, err = cloudtoken.FromAuthHeader(app.publicKey, authHeader)
	if err != nil {
		return 0, 0, huma.Error401Unauthorized("invalid or expired token")
	}
	return userID, groupID, nil
}

// requireGroupAdmin authenticates the caller and requires them to still be a
// member, and an admin, of the Group in their token. Both are checked live.
func (app WebApp) requireGroupAdmin(ctx context.Context, authHeader string) (userID int64, groupID int64, err error) {
	userID, groupID, err = app.authenticate(authHeader)
	if err != nil {
		return 0, 0, err
	}
	member, err := app.users.IsGroupMember(ctx, groupID, userID)
	if err != nil {
		logging.ErrorErr(err, ctx)
		return 0, 0, huma.Error502BadGateway("failed to check group membership")
	}
	if !member {
		return 0, 0, huma.Error403Forbidden("not a member of this group")
	}
	admin, err := app.users.IsCurrentGroupAdmin(ctx, authHeader)
	if err != nil {
		logging.ErrorErr(err, ctx)
		return 0, 0, huma.Error502BadGateway("failed to check group admin")
	}
	if !admin {
		return 0, 0, huma.Error403Forbidden("must be an admin of this group")
	}
	return userID, groupID, nil
}

// requirePlatformAdmin authenticates the caller and asks cloud-user-registry
// whether they are a platform admin, on every call, so taking the flag away
// takes effect immediately.
func (app WebApp) requirePlatformAdmin(ctx context.Context, authHeader string) (userID int64, err error) {
	userID, _, err = app.authenticate(authHeader)
	if err != nil {
		return 0, err
	}
	platformAdmin, err := app.users.IsPlatformAdmin(ctx, userID)
	if err != nil {
		logging.ErrorErr(err, ctx)
		return 0, huma.Error502BadGateway("failed to check platform admin")
	}
	if !platformAdmin {
		return 0, huma.Error403Forbidden("platform admin required")
	}
	return userID, nil
}

// ---- Errors ----

// toHumaError maps service and persistence errors to HTTP errors, with
// notFound and failed as the messages for 404 and 500.
func toHumaError(ctx context.Context, err error, notFound string, failed string) error {
	var conflict service.ConflictError
	var invalid service.InvalidError
	switch {
	case errors.Is(err, service.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		return huma.Error404NotFound(notFound)
	case errors.Is(err, persistence.ErrBundleInUse):
		return huma.Error409Conflict("the bundle is referenced by a bundle instance; only whether it is purchasable and renewable can be changed")
	case errors.As(err, &conflict):
		return huma.Error409Conflict(conflict.Msg)
	case errors.As(err, &invalid):
		return huma.Error422UnprocessableEntity(invalid.Msg)
	default:
		logging.ErrorErr(err, ctx)
		return huma.Error500InternalServerError(failed)
	}
}

// dayOrToday parses an optional YYYY-MM-DD query parameter.
func (app WebApp) dayOrToday(raw string) (dates.Date, error) {
	if raw == "" {
		return app.service.Today(), nil
	}
	day, err := dates.Parse(raw)
	if err != nil {
		return dates.Date{}, huma.Error422UnprocessableEntity(err.Error())
	}
	return day, nil
}

// ---- Conversions ----

func toBundleFeatures(in []persistence.BundleFeature) []restmodels.BundleFeature {
	out := make([]restmodels.BundleFeature, 0, len(in))
	for _, f := range in {
		out = append(out, restmodels.BundleFeature{Feature: f.Feature, Allowance: f.Allowance})
	}
	return out
}

func fromBundleRequest(in restmodels.BundleRequest) persistence.BundleInput {
	features := make([]persistence.BundleFeature, 0, len(in.Features))
	for _, f := range in.Features {
		features = append(features, persistence.BundleFeature{Feature: f.Feature, Allowance: f.Allowance})
	}
	renewable := in.Renewable == nil || *in.Renewable
	return persistence.BundleInput{
		Renewable:                  renewable,
		Name:                       in.Name,
		DurationDays:               in.DurationDays,
		GraceDays:                  in.GraceDays,
		MaxActiveInstancesPerGroup: in.MaxActiveInstancesPerGroup,
		Purchasable:                in.Purchasable,
		Features:                   features,
	}
}

func toBundleResponse(b persistence.Bundle) restmodels.BundleResponse {
	return restmodels.BundleResponse{
		ID:                         b.ID,
		Name:                       b.Name,
		DurationDays:               b.DurationDays,
		GraceDays:                  b.GraceDays,
		MaxActiveInstancesPerGroup: b.MaxActiveInstancesPerGroup,
		Purchasable:                b.Purchasable,
		Renewable:                  b.Renewable,
		Features:                   toBundleFeatures(b.Features),
		CreatedAt:                  b.CreatedAt,
	}
}

func toAdminBundleResponse(b persistence.Bundle) restmodels.AdminBundleResponse {
	return restmodels.AdminBundleResponse{BundleResponse: toBundleResponse(b), InUse: b.InUse}
}

func toSubscriptionResponse(s domain.Subscription, today dates.Date) restmodels.SubscriptionResponse {
	out := restmodels.SubscriptionResponse{
		ID:        s.ID,
		Feature:   s.Feature,
		Allowance: s.Allowance,
		StartDate: s.StartDate.String(),
		EndDate:   s.EndDate.String(),
		GraceDays: s.GraceDays,
		Status:    string(s.StatusOn(today)),
	}
	if s.GraceCancelledDate != nil {
		v := s.GraceCancelledDate.String()
		out.GraceCancelledDate = &v
	}
	return out
}

func toInstanceResponse(bi persistence.BundleInstance, today dates.Date) restmodels.BundleInstanceResponse {
	subs := make([]restmodels.SubscriptionResponse, 0, len(bi.Subscriptions))
	for _, s := range bi.Subscriptions {
		subs = append(subs, toSubscriptionResponse(s, today))
	}
	return restmodels.BundleInstanceResponse{
		ID:                 bi.ID,
		BundleID:           bi.BundleID,
		BundleName:         bi.BundleName,
		GroupID:            bi.GroupID,
		StartDate:          bi.StartDate.String(),
		PurchasedBy:        bi.PurchasedBy,
		PurchasedAt:        bi.PurchasedAt,
		TermsAccepted:      bi.TermsAccepted,
		DeactivatedBy:      bi.DeactivatedBy,
		DeactivatedAt:      bi.DeactivatedAt,
		AutoRenew:          bi.AutoRenew,
		BundleRenewable:    bi.BundleRenewable,
		BundleDurationDays: bi.BundleDurationDays,
		Status:             string(domain.InstanceStatus(bi.Subscriptions, today)),
		Subscriptions:      subs,
	}
}

func dateString(d *dates.Date) *string {
	if d == nil {
		return nil
	}
	v := d.String()
	return &v
}

func toHistoryResponses(events []persistence.Event) []restmodels.HistoryEntryResponse {
	out := make([]restmodels.HistoryEntryResponse, 0, len(events))
	for _, e := range events {
		out = append(out, restmodels.HistoryEntryResponse{
			ID:              e.ID,
			Type:            string(e.Type),
			OccurredAt:      e.OccurredAt,
			ByUserID:        e.UserID,
			PreviousEndDate: dateString(e.PreviousEndDate),
			EndDate:         dateString(e.EndDate),
			GraceDays:       e.GraceDays,
			AutoRenew:       e.AutoRenew,
			Feature:         e.Feature,
			Reason:          e.Reason,
		})
	}
	return out
}

func toInstanceResponses(instances []persistence.BundleInstance, today dates.Date) []restmodels.BundleInstanceResponse {
	out := make([]restmodels.BundleInstanceResponse, 0, len(instances))
	for _, bi := range instances {
		out = append(out, toInstanceResponse(bi, today))
	}
	return out
}

func toAllowanceResponses(in []service.FeatureAllowance) []restmodels.AllowanceResponse {
	out := make([]restmodels.AllowanceResponse, 0, len(in))
	for _, a := range in {
		out = append(out, restmodels.AllowanceResponse{
			Feature:                       a.Feature,
			Date:                          a.Date.String(),
			ActiveAllowance:               a.Active,
			GracePeriodAllowance:          a.GracePeriod,
			CancelledGracePeriodAllowance: a.CancelledGracePeriod,
			Allowance:                     a.Total(),
			Consumed:                      a.Consumed,
		})
	}
	return out
}
