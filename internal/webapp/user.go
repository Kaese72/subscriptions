package webapp

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Kaese72/subscriptions/consumption"
	"github.com/Kaese72/subscriptions/internal/dates"
	"github.com/Kaese72/subscriptions/internal/persistence"
	"github.com/Kaese72/subscriptions/restmodels"
)

// ListFeatures lists every known Feature.
func (app WebApp) ListFeatures(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
}) (*struct {
	Body []restmodels.FeatureResponse
}, error) {
	if _, _, err := app.authenticate(input.Authorization); err != nil {
		return nil, err
	}
	out := make([]restmodels.FeatureResponse, 0, len(consumption.Features))
	for _, f := range consumption.Features {
		out = append(out, restmodels.FeatureResponse{Name: f})
	}
	return &struct {
		Body []restmodels.FeatureResponse
	}{Body: out}, nil
}

// ListBundles lists the Bundles that can be purchased.
func (app WebApp) ListBundles(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
}) (*struct {
	Body []restmodels.BundleResponse
}, error) {
	if _, _, err := app.authenticate(input.Authorization); err != nil {
		return nil, err
	}
	bundles, err := app.store.ListBundles(ctx, true)
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to list bundles")
	}
	out := make([]restmodels.BundleResponse, 0, len(bundles))
	for _, b := range bundles {
		out = append(out, toBundleResponse(b))
	}
	return &struct {
		Body []restmodels.BundleResponse
	}{Body: out}, nil
}

// ListBundleInstances lists the Bundle Instances of the caller's current
// Group.
func (app WebApp) ListBundleInstances(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
}) (*struct {
	Body []restmodels.BundleInstanceResponse
}, error) {
	_, groupID, err := app.authenticate(input.Authorization)
	if err != nil {
		return nil, err
	}
	instances, err := app.store.ListBundleInstances(ctx, persistence.BundleInstanceFilter{GroupID: groupID})
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to list bundle instances")
	}
	return &struct {
		Body []restmodels.BundleInstanceResponse
	}{Body: toInstanceResponses(instances, app.service.Today())}, nil
}

// GetBundleInstance returns a Bundle Instance of the caller's current Group.
func (app WebApp) GetBundleInstance(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	InstanceID    int64  `path:"instanceId"`
}) (*struct {
	Body restmodels.BundleInstanceResponse
}, error) {
	_, groupID, err := app.authenticate(input.Authorization)
	if err != nil {
		return nil, err
	}
	bi, err := app.store.GetBundleInstance(ctx, input.InstanceID)
	if err == nil && bi.GroupID != groupID {
		return nil, huma.Error404NotFound("bundle instance not found")
	}
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle instance not found", "failed to get bundle instance")
	}
	return &struct {
		Body restmodels.BundleInstanceResponse
	}{Body: toInstanceResponse(bi, app.service.Today())}, nil
}

// Purchase purchases a Bundle for the caller's current Group. Only Group
// admins may.
func (app WebApp) Purchase(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	Body          restmodels.PurchaseRequest
}) (*struct {
	Body restmodels.BundleInstanceResponse
}, error) {
	userID, groupID, err := app.requireGroupAdmin(ctx, input.Authorization)
	if err != nil {
		return nil, err
	}
	start, err := dates.Parse(input.Body.StartDate)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	bi, err := app.service.Purchase(ctx, groupID, userID, input.Body.BundleID, start, input.Body.TermsAccepted, input.Body.AutoRenew)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle not found", "failed to purchase bundle")
	}
	return &struct {
		Body restmodels.BundleInstanceResponse
	}{Body: toInstanceResponse(bi, app.service.Today())}, nil
}

// Deactivate deactivates a Bundle Instance of the caller's current Group.
// Only Group admins may.
func (app WebApp) Deactivate(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	InstanceID    int64  `path:"instanceId"`
	Body          restmodels.DeactivateRequest
}) (*struct {
	Body restmodels.BundleInstanceResponse
}, error) {
	userID, groupID, err := app.requireGroupAdmin(ctx, input.Authorization)
	if err != nil {
		return nil, err
	}
	bi, err := app.service.Deactivate(ctx, input.InstanceID, &groupID, userID, input.Body.GraceDays)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle instance not found", "failed to deactivate bundle instance")
	}
	return &struct {
		Body restmodels.BundleInstanceResponse
	}{Body: toInstanceResponse(bi, app.service.Today())}, nil
}

// Renew renews a Bundle Instance of the caller's current Group by hand,
// adding one period. Only Group admins may.
func (app WebApp) Renew(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	InstanceID    int64  `path:"instanceId"`
}) (*struct {
	Body restmodels.BundleInstanceResponse
}, error) {
	userID, groupID, err := app.requireGroupAdmin(ctx, input.Authorization)
	if err != nil {
		return nil, err
	}
	bi, err := app.service.Renew(ctx, input.InstanceID, &groupID, userID)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle instance not found", "failed to renew bundle instance")
	}
	return &struct {
		Body restmodels.BundleInstanceResponse
	}{Body: toInstanceResponse(bi, app.service.Today())}, nil
}

// SetAutoRenew switches automatic renewal of a Bundle Instance of the
// caller's current Group on or off. Only Group admins may.
func (app WebApp) SetAutoRenew(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	InstanceID    int64  `path:"instanceId"`
	Body          restmodels.SetAutoRenewRequest
}) (*struct {
	Body restmodels.BundleInstanceResponse
}, error) {
	userID, groupID, err := app.requireGroupAdmin(ctx, input.Authorization)
	if err != nil {
		return nil, err
	}
	bi, err := app.service.SetAutoRenew(ctx, input.InstanceID, &groupID, userID, input.Body.AutoRenew)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle instance not found", "failed to update bundle instance")
	}
	return &struct {
		Body restmodels.BundleInstanceResponse
	}{Body: toInstanceResponse(bi, app.service.Today())}, nil
}

// GetHistory returns the history of a Bundle Instance of the caller's
// current Group, oldest first.
func (app WebApp) GetHistory(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	InstanceID    int64  `path:"instanceId"`
}) (*struct {
	Body []restmodels.HistoryEntryResponse
}, error) {
	_, groupID, err := app.authenticate(input.Authorization)
	if err != nil {
		return nil, err
	}
	events, err := app.service.History(ctx, input.InstanceID, &groupID)
	if err != nil {
		return nil, toHumaError(ctx, err, "bundle instance not found", "failed to get bundle instance history")
	}
	return &struct {
		Body []restmodels.HistoryEntryResponse
	}{Body: toHistoryResponses(events)}, nil
}

// GetAllowances returns the Combined Allowances and Consumption of the
// caller's current Group, for every Feature, on date (default today).
func (app WebApp) GetAllowances(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	Date          string `query:"date" doc:"YYYY-MM-DD, defaults to today (UTC)"`
}) (*struct {
	Body []restmodels.AllowanceResponse
}, error) {
	_, groupID, err := app.authenticate(input.Authorization)
	if err != nil {
		return nil, err
	}
	day, err := app.dayOrToday(input.Date)
	if err != nil {
		return nil, err
	}
	allowances, err := app.service.Allowances(ctx, groupID, day)
	if err != nil {
		return nil, toHumaError(ctx, err, "", "failed to get allowances")
	}
	return &struct {
		Body []restmodels.AllowanceResponse
	}{Body: toAllowanceResponses(allowances)}, nil
}
