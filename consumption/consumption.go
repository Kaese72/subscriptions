// Package consumption is the public API of the subscription service's
// internal endpoints: the Feature names, the request and response types of
// Consume and Release, and a client for them. Services that consume a Feature
// import it instead of defining their own types. See the README's
// "Consumption" for how and when to call them.
//
// It deliberately depends on nothing but the standard library, and it is kept
// small: every change to it means tagging this service and bumping every
// caller.
package consumption

import (
	"errors"
	"fmt"
)

const (
	// FeatureCloudConnectExposeOnCloud counts the appliances a Group exposes
	// on the cloud through a cloud-connect server instance. The distinguisher
	// is the appliance ID.
	FeatureCloudConnectExposeOnCloud = "cloud-connect-expose-on-cloud"
)

// Features lists every known Feature.
var Features = []string{
	FeatureCloudConnectExposeOnCloud,
}

// IsKnownFeature reports whether feature is one of Features.
func IsKnownFeature(feature string) bool {
	for _, f := range Features {
		if f == feature {
			return true
		}
	}
	return false
}

const (
	ConsumePath = "/service/subscriptions-internal/v0/consumption/consume"
	ReleasePath = "/service/subscriptions-internal/v0/consumption/release"
)

// ConsumeRequest asks to consume Quantity of Feature for Group, for the thing
// identified by Distinguisher.
type ConsumeRequest struct {
	GroupID       int64  `json:"groupId" minimum:"1"`
	Feature       string `json:"feature" minLength:"1"`
	Distinguisher string `json:"distinguisher" minLength:"1" maxLength:"255"`
	// Quantity defaults to 1.
	Quantity int `json:"quantity,omitempty" minimum:"1" doc:"how much to consume, defaults to 1"`
}

// ConsumeResponse is the answer to an allowed ConsumeRequest. A refused one
// is answered with 409 Conflict and a RefusedError body instead.
type ConsumeResponse struct {
	// AlreadyConsumed is true if the distinguisher was already recorded. Then
	// nothing more was consumed, and the request is allowed even if the Group
	// is over its allowance.
	AlreadyConsumed bool `json:"alreadyConsumed"`
	// Allowance is the Group's allowance of the Feature today.
	Allowance int `json:"allowance"`
	// Consumed is how much of the Feature the Group consumes after this
	// request.
	Consumed int `json:"consumed"`
}

// RefusedStatus is the HTTP status of a refused ConsumeRequest.
const RefusedStatus = 409

// RefusedError is the answer to a ConsumeRequest that would exceed the
// Group's allowance. It is served as the 409 response body (problem JSON,
// with Allowance and Consumed added), and Client.Consume returns it as its
// error.
type RefusedError struct {
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
	// Allowance is the Group's allowance of the Feature today.
	Allowance int `json:"allowance"`
	// Consumed is how much of the Feature the Group consumes, without this
	// request.
	Consumed int `json:"consumed"`
}

// NewRefusedError returns the error for a ConsumeRequest refused at
// allowance and consumed.
func NewRefusedError(allowance int, consumed int) *RefusedError {
	return &RefusedError{
		Title:     "Conflict",
		Status:    RefusedStatus,
		Detail:    fmt.Sprintf("the group's allowance of %d is used up (%d consumed)", allowance, consumed),
		Allowance: allowance,
		Consumed:  consumed,
	}
}

func (e *RefusedError) Error() string {
	return e.Detail
}

// GetStatus makes the HTTP server answer with RefusedStatus.
func (e *RefusedError) GetStatus() int {
	return RefusedStatus
}

// IsRefused reports whether err is (or wraps) a RefusedError.
func IsRefused(err error) bool {
	var refused *RefusedError
	return errors.As(err, &refused)
}

// ReleaseRequest releases what was consumed for Distinguisher. Releasing
// something that isn't recorded succeeds.
type ReleaseRequest struct {
	GroupID       int64  `json:"groupId" minimum:"1"`
	Feature       string `json:"feature" minLength:"1"`
	Distinguisher string `json:"distinguisher" minLength:"1" maxLength:"255"`
}
