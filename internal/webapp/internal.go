package webapp

import (
	"context"
	"errors"

	"github.com/Kaese72/subscriptions/consumption"
)

// Consume asks to consume a Feature for a Group. A refusal (it would exceed
// the Group's allowance) is a 409 with a consumption.RefusedError body.
func (app WebApp) Consume(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	Body          consumption.ConsumeRequest
}) (*struct {
	Body consumption.ConsumeResponse
}, error) {
	if err := app.checkServiceToken(input.Authorization); err != nil {
		return nil, err
	}
	resp, err := app.service.Consume(ctx, input.Body)
	if err != nil {
		var refused *consumption.RefusedError
		if errors.As(err, &refused) {
			// Served as is: huma writes a StatusError as the response body.
			return nil, refused
		}
		return nil, toHumaError(ctx, err, "", "failed to consume")
	}
	return &struct {
		Body consumption.ConsumeResponse
	}{Body: resp}, nil
}

// Release releases what was consumed for a distinguisher. Releasing something
// that isn't recorded succeeds.
func (app WebApp) Release(ctx context.Context, input *struct {
	Authorization string `header:"Authorization"`
	Body          consumption.ReleaseRequest
}) (*struct{}, error) {
	if err := app.checkServiceToken(input.Authorization); err != nil {
		return nil, err
	}
	if err := app.service.Release(ctx, input.Body); err != nil {
		return nil, toHumaError(ctx, err, "", "failed to release")
	}
	return &struct{}{}, nil
}
