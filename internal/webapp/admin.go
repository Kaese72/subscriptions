package webapp

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Kaese72/subscriptions/internal/persistence"
	"github.com/Kaese72/subscriptions/internal/service"
	"github.com/Kaese72/subscriptions/restmodels"
)

// Platform admin endpoints. Every one checks live that the caller is a
// platform admin.

func (app WebApp) AdminListBundles(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
}) (*struct {
	Body []restmodels.AdminBundleResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	bundles, err := app.store.ListBundles(ctx, false)
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to list bundles")
	}
	out := make([]restmodels.AdminBundleResponse, 0, len(bundles))
	for _, b := range bundles {
		out = append(out, toAdminBundleResponse(b))
	}
	return &struct {
		Body []restmodels.AdminBundleResponse
	}{Body: out}, nil
}

func (app WebApp) AdminCreateBundle(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	Body          restmodels.BundleRequest
}) (*struct {
	Body restmodels.AdminBundleResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	in := fromBundleRequest(input.Body)
	if err := service.ValidateBundle(in); err != nil {
		return nil, toHumaError(ctx, err, "", "")
	}
	bundle, err := app.store.CreateBundle(ctx, in)
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to create bundle")
	}
	return &struct {
		Body restmodels.AdminBundleResponse
	}{Body: toAdminBundleResponse(bundle)}, nil
}

func (app WebApp) AdminGetBundle(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	BundleID      int64  `path:"bundleId"`
}) (*struct {
	Body restmodels.AdminBundleResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	bundle, err := app.store.GetBundle(ctx, input.BundleID)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to get bundle")
	}
	return &struct {
		Body restmodels.AdminBundleResponse
	}{Body: toAdminBundleResponse(bundle)}, nil
}

// AdminUpdateBundle replaces a Bundle. Refused (409) once a Bundle Instance
// references it.
func (app WebApp) AdminUpdateBundle(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	BundleID      int64  `path:"bundleId"`
	Body          restmodels.BundleRequest
}) (*struct {
	Body restmodels.AdminBundleResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	in := fromBundleRequest(input.Body)
	if err := service.ValidateBundle(in); err != nil {
		return nil, toHumaError(ctx, err, "", "")
	}
	bundle, err := app.store.UpdateBundle(ctx, input.BundleID, in)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to update bundle")
	}
	return &struct {
		Body restmodels.AdminBundleResponse
	}{Body: toAdminBundleResponse(bundle)}, nil
}

// AdminDeleteBundle deletes a Bundle. Refused (409) once a Bundle Instance
// references it.
func (app WebApp) AdminDeleteBundle(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	BundleID      int64  `path:"bundleId"`
}) (*struct{}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	if err := app.store.DeleteBundle(ctx, input.BundleID); err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to delete bundle")
	}
	return &struct{}{}, nil
}

// AdminSetPurchasable sets whether a Bundle can be purchased. Allowed whether
// or not Bundle Instances reference it.
func (app WebApp) AdminSetPurchasable(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	BundleID      int64  `path:"bundleId"`
	Body          restmodels.SetPurchasableRequest
}) (*struct {
	Body restmodels.AdminBundleResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	if err := app.store.SetBundlePurchasable(ctx, input.BundleID, input.Body.Purchasable); err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to update bundle")
	}
	bundle, err := app.store.GetBundle(ctx, input.BundleID)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to get bundle")
	}
	return &struct {
		Body restmodels.AdminBundleResponse
	}{Body: toAdminBundleResponse(bundle)}, nil
}

// AdminSetRenewable sets whether a Bundle's instances can be renewed.
// Allowed whether or not Bundle Instances reference it.
func (app WebApp) AdminSetRenewable(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	BundleID      int64  `path:"bundleId"`
	Body          restmodels.SetRenewableRequest
}) (*struct {
	Body restmodels.AdminBundleResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	if err := app.store.SetBundleRenewable(ctx, input.BundleID, input.Body.Renewable); err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to update bundle")
	}
	bundle, err := app.store.GetBundle(ctx, input.BundleID)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to get bundle")
	}
	return &struct {
		Body restmodels.AdminBundleResponse
	}{Body: toAdminBundleResponse(bundle)}, nil
}

// AdminListBundleInstances lists the Bundle Instances of every Group,
// optionally only of one Group and/or one Bundle.
func (app WebApp) AdminListBundleInstances(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	GroupID       int64  `query:"groupId"`
	BundleID      int64  `query:"bundleId"`
}) (*struct {
	Body []restmodels.BundleInstanceResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	instances, err := app.store.ListBundleInstances(ctx, persistence.BundleInstanceFilter{GroupID: input.GroupID, BundleID: input.BundleID})
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to list bundle instances")
	}
	return &struct {
		Body []restmodels.BundleInstanceResponse
	}{Body: toInstanceResponses(instances, app.service.Today())}, nil
}

// AdminDeactivate deactivates a Bundle Instance of any Group, the same way a
// Group admin does.
func (app WebApp) AdminDeactivate(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	InstanceID    int64  `path:"instanceId"`
	Body          restmodels.DeactivateRequest
}) (*struct {
	Body restmodels.BundleInstanceResponse
}, error) {
	userID, err := app.requirePlatformAdmin(ctx, input.Authorization)
	if err != nil {
		return nil, err
	}
	bi, err := app.service.Deactivate(ctx, input.InstanceID, nil, userID, input.Body.GraceDays)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle instance not found", "failed to deactivate bundle instance")
	}
	return &struct {
		Body restmodels.BundleInstanceResponse
	}{Body: toInstanceResponse(bi, app.service.Today())}, nil
}

// AdminGetHistory returns the history of any Group's Bundle Instance.
func (app WebApp) AdminGetHistory(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	InstanceID    int64  `path:"instanceId"`
}) (*struct {
	Body []restmodels.HistoryEntryResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	events, err := app.service.History(ctx, input.InstanceID, nil)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle instance not found", "failed to get bundle instance history")
	}
	return &struct {
		Body []restmodels.HistoryEntryResponse
	}{Body: toHistoryResponses(events)}, nil
}

func (app WebApp) AdminGetAllowances(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	GroupID       int64  `path:"groupId"`
	Date          string `query:"date" doc:"YYYY-MM-DD, defaults to today (UTC)"`
}) (*struct {
	Body []restmodels.AllowanceResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	day, err := app.dayOrToday(input.Date)
	if err != nil {
		return nil, err
	}
	allowances, err := app.service.Allowances(ctx, input.GroupID, day)
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to get allowances")
	}
	return &struct {
		Body []restmodels.AllowanceResponse
	}{Body: toAllowanceResponses(allowances)}, nil
}

// AdminListConsumption lists Consumption records, optionally only of one
// Group and/or one Feature.
func (app WebApp) AdminListConsumption(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	GroupID       int64  `query:"groupId"`
	Feature       string `query:"feature"`
}) (*struct {
	Body []restmodels.ConsumptionResponse
}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	records, err := app.store.ListConsumption(ctx, persistence.ConsumptionFilter{GroupID: input.GroupID, Feature: input.Feature})
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to list consumption")
	}
	out := make([]restmodels.ConsumptionResponse, 0, len(records))
	for _, c := range records {
		out = append(out, restmodels.ConsumptionResponse{GroupID: c.GroupID, Feature: c.Feature, Distinguisher: c.Distinguisher, Quantity: c.Quantity, CreatedAt: c.CreatedAt})
	}
	return &struct {
		Body []restmodels.ConsumptionResponse
	}{Body: out}, nil
}

// AdminDeleteConsumption deletes one Consumption record, e.g. one orphaned by
// a crash in the consuming service. The distinguisher is a query parameter
// because it is free-form text.
func (app WebApp) AdminDeleteConsumption(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	GroupID       int64  `query:"groupId" required:"true" minimum:"1"`
	Feature       string `query:"feature" required:"true" minLength:"1"`
	Distinguisher string `query:"distinguisher" required:"true" minLength:"1"`
}) (*struct{}, error) {
	if _, err := app.requirePlatformAdmin(ctx, input.Authorization); err != nil {
		return nil, err
	}
	deleted, err := app.store.DeleteConsumption(ctx, input.GroupID, input.Feature, input.Distinguisher)
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to delete consumption")
	}
	if !deleted {
		return nil, huma.Error404NotFound("consumption not found")
	}
	return &struct{}{}, nil
}
