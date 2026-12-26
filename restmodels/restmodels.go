// Package restmodels holds the JSON models of the subscription service's user
// and admin endpoints. Dates are YYYY-MM-DD strings, in UTC.
package restmodels

import "time"

type FeatureResponse struct {
	Name string `json:"name"`
}

type BundleFeature struct {
	Feature   string `json:"feature" minLength:"1"`
	Allowance int    `json:"allowance" minimum:"1"`
}

// BundleRequest creates or replaces a Bundle.
type BundleRequest struct {
	Name         string `json:"name" minLength:"1" maxLength:"255"`
	DurationDays int    `json:"durationDays" minimum:"1"`
	GraceDays    int    `json:"graceDays" minimum:"0"`
	// MaxActiveInstancesPerGroup is unlimited when left out.
	MaxActiveInstancesPerGroup *int            `json:"maxActiveInstancesPerGroup,omitempty" minimum:"1"`
	Purchasable                bool            `json:"purchasable"`
	Features                   []BundleFeature `json:"features" minItems:"1"`
}

type BundleResponse struct {
	ID                         int64           `json:"id"`
	Name                       string          `json:"name"`
	DurationDays               int             `json:"durationDays"`
	GraceDays                  int             `json:"graceDays"`
	MaxActiveInstancesPerGroup *int            `json:"maxActiveInstancesPerGroup,omitempty"`
	Purchasable                bool            `json:"purchasable"`
	Features                   []BundleFeature `json:"features"`
	CreatedAt                  time.Time       `json:"createdAt"`
}

// AdminBundleResponse adds whether any Bundle Instance references the Bundle,
// in which case it can't be edited or deleted.
type AdminBundleResponse struct {
	BundleResponse
	InUse bool `json:"inUse"`
}

type SetPurchasableRequest struct {
	Purchasable bool `json:"purchasable"`
}

// PurchaseRequest purchases a Bundle for the caller's current Group.
type PurchaseRequest struct {
	BundleID      int64  `json:"bundleId" minimum:"1"`
	StartDate     string `json:"startDate" format:"date"`
	TermsAccepted bool   `json:"termsAccepted"`
}

// DeactivateRequest deactivates a Bundle Instance. GraceDays counts from the
// day of deactivation.
type DeactivateRequest struct {
	GraceDays int `json:"graceDays" minimum:"0"`
}

type SubscriptionResponse struct {
	ID                 int64   `json:"id"`
	Feature            string  `json:"feature"`
	Allowance          int     `json:"allowance"`
	StartDate          string  `json:"startDate"`
	EndDate            string  `json:"endDate"`
	GraceDays          int     `json:"graceDays"`
	GraceCancelledDate *string `json:"graceCancelledDate,omitempty"`
	Status             string  `json:"status" enum:"future,active,gracePeriod,expired"`
}

type BundleInstanceResponse struct {
	ID            int64                  `json:"id"`
	BundleID      int64                  `json:"bundleId"`
	BundleName    string                 `json:"bundleName"`
	GroupID       int64                  `json:"groupId"`
	StartDate     string                 `json:"startDate"`
	PurchasedBy   int64                  `json:"purchasedBy"`
	PurchasedAt   time.Time              `json:"purchasedAt"`
	TermsAccepted bool                   `json:"termsAccepted"`
	DeactivatedBy *int64                 `json:"deactivatedBy,omitempty"`
	DeactivatedAt *time.Time             `json:"deactivatedAt,omitempty"`
	Status        string                 `json:"status" enum:"future,active,gracePeriod,expired"`
	Subscriptions []SubscriptionResponse `json:"subscriptions"`
}

// AllowanceResponse is a Group's Combined Allowances of one Feature on one
// day, and its current Consumption of it. Allowance is what the Group may
// consume: ActiveAllowance + GracePeriodAllowance.
type AllowanceResponse struct {
	Feature                       string `json:"feature"`
	Date                          string `json:"date"`
	ActiveAllowance               int    `json:"activeAllowance"`
	GracePeriodAllowance          int    `json:"gracePeriodAllowance"`
	CancelledGracePeriodAllowance int    `json:"cancelledGracePeriodAllowance"`
	Allowance                     int    `json:"allowance"`
	Consumed                      int    `json:"consumed"`
}

type ConsumptionResponse struct {
	GroupID       int64     `json:"groupId"`
	Feature       string    `json:"feature"`
	Distinguisher string    `json:"distinguisher"`
	Quantity      int       `json:"quantity"`
	CreatedAt     time.Time `json:"createdAt"`
}
