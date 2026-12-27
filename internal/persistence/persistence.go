// Package persistence defines what the subscription service stores. The
// mariadb package implements it.
package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/Kaese72/subscriptions/internal/dates"
	"github.com/Kaese72/subscriptions/internal/domain"
)

// ErrBundleInUse is returned when editing or deleting a Bundle that a Bundle
// Instance references.
var ErrBundleInUse = errors.New("bundle is referenced by a bundle instance")

type BundleFeature struct {
	Feature   string
	Allowance int
}

type BundleInput struct {
	Name                       string
	DurationDays               int
	GraceDays                  int
	MaxActiveInstancesPerGroup *int
	Purchasable                bool
	Renewable                  bool
	Features                   []BundleFeature
}

type Bundle struct {
	ID int64
	BundleInput
	CreatedAt time.Time
	InUse     bool
}

type NewBundleInstance struct {
	BundleID      int64
	GroupID       int64
	StartDate     dates.Date
	EndDate       dates.Date
	GraceDays     int
	PurchasedBy   int64
	TermsAccepted bool
	AutoRenew     bool
}

type BundleInstance struct {
	ID         int64
	BundleID   int64
	BundleName string
	GroupID    int64
	// StartDate, EndDate and GraceDays apply to every Subscription of the
	// Bundle Instance; only Grace Period cancellation is per Subscription.
	StartDate     dates.Date
	EndDate       dates.Date
	GraceDays     int
	PurchasedBy   int64
	PurchasedAt   time.Time
	TermsAccepted bool
	DeactivatedBy *int64
	DeactivatedAt *time.Time
	AutoRenew     bool
	// BundleRenewable is whether the Bundle can currently be renewed, and
	// BundleDurationDays how long one renewal adds.
	BundleRenewable    bool
	BundleDurationDays int
	Subscriptions      []domain.Subscription
}

// InstanceRef identifies a Bundle Instance and the Group it belongs to.
type InstanceRef struct {
	ID      int64
	GroupID int64
}

// EventType is the kind of an entry in a Bundle Instance's history.
type EventType string

const (
	EventPurchased            EventType = "purchased"
	EventAutoRenewEnabled     EventType = "autoRenewEnabled"
	EventAutoRenewDisabled    EventType = "autoRenewDisabled"
	EventRenewed              EventType = "renewed"
	EventRenewalSkipped       EventType = "renewalSkipped"
	EventDeactivated          EventType = "deactivated"
	EventGracePeriodCancelled EventType = "gracePeriodCancelled"
)

// NewEvent is an entry to add to a Bundle Instance's history. UserID is nil
// for the daily job. Which other fields are set depends on Type; see
// migrations/V002.sql.
type NewEvent struct {
	BundleInstanceID int64
	Type             EventType
	UserID           *int64
	PreviousEndDate  *dates.Date
	EndDate          *dates.Date
	GraceDays        *int
	AutoRenew        *bool
	Feature          *string
	Reason           *string
}

type Event struct {
	ID int64
	NewEvent
	OccurredAt time.Time
}

// BundleInstanceFilter filters on the fields that are set (non-zero).
type BundleInstanceFilter struct {
	GroupID  int64
	BundleID int64
}

type Consumption struct {
	GroupID       int64
	Feature       string
	Distinguisher string
	Quantity      int
	CreatedAt     time.Time
}

// ConsumptionFilter filters on the fields that are set (non-zero).
type ConsumptionFilter struct {
	GroupID int64
	Feature string
}

type GroupFeature struct {
	GroupID int64
	Feature string
}

// Store is everything stored. Lookups that find nothing return sql.ErrNoRows.
type Store interface {
	Ping(ctx context.Context) error

	CreateBundle(ctx context.Context, in BundleInput) (Bundle, error)
	GetBundle(ctx context.Context, id int64) (Bundle, error)
	ListBundles(ctx context.Context, onlyPurchasable bool) ([]Bundle, error)
	// UpdateBundle and DeleteBundle return ErrBundleInUse if a Bundle
	// Instance references the Bundle.
	UpdateBundle(ctx context.Context, id int64, in BundleInput) (Bundle, error)
	DeleteBundle(ctx context.Context, id int64) error
	SetBundlePurchasable(ctx context.Context, id int64, purchasable bool) error
	SetBundleRenewable(ctx context.Context, id int64, renewable bool) error

	GetBundleInstance(ctx context.Context, id int64) (BundleInstance, error)
	ListBundleInstances(ctx context.Context, filter BundleInstanceFilter) ([]BundleInstance, error)
	// InstancesDueForRenewal lists the Bundle Instances that renew
	// automatically, aren't deactivated, have started by today and end on or
	// before lastEndDate, and are still Active or in their Grace Period
	// today. The caller rechecks each under the Group's lock.
	InstancesDueForRenewal(ctx context.Context, today dates.Date, lastEndDate dates.Date) ([]InstanceRef, error)
	// ListEvents lists a Bundle Instance's history, oldest first.
	ListEvents(ctx context.Context, instanceID int64) ([]Event, error)

	ListSubscriptionsForGroup(ctx context.Context, groupID int64) ([]domain.Subscription, error)
	// GroupFeaturesInGracePeriod lists the Group and Feature pairs with a
	// Subscription in its Grace Period on day.
	GroupFeaturesInGracePeriod(ctx context.Context, day dates.Date) ([]GroupFeature, error)

	ListConsumption(ctx context.Context, filter ConsumptionFilter) ([]Consumption, error)
	ConsumptionTotals(ctx context.Context, groupID int64) (map[string]int, error)
	// DeleteConsumption reports whether a record was deleted.
	DeleteConsumption(ctx context.Context, groupID int64, feature string, distinguisher string) (bool, error)

	// InGroupTx runs fn in a transaction holding the Group's lock, so changes
	// that depend on the Group's allowances never interleave. fn's error
	// rolls the transaction back.
	InGroupTx(ctx context.Context, groupID int64, fn func(tx GroupTx) error) error
}

// GroupTx is a transaction holding one Group's lock. Every method is scoped
// to that Group.
type GroupTx interface {
	// Subscriptions lists the Group's Subscriptions of feature.
	Subscriptions(ctx context.Context, feature string) ([]domain.Subscription, error)
	ConsumptionTotal(ctx context.Context, feature string) (int, error)
	ConsumptionExists(ctx context.Context, feature string, distinguisher string) (bool, error)
	InsertConsumption(ctx context.Context, feature string, distinguisher string, quantity int) error
	DeleteConsumption(ctx context.Context, feature string, distinguisher string) error

	// GetBundle reads a Bundle with a shared lock, so it can't be edited or
	// deleted until the transaction ends.
	GetBundle(ctx context.Context, id int64) (Bundle, error)
	// BundleInstances lists the Group's Bundle Instances of a Bundle.
	BundleInstances(ctx context.Context, bundleID int64) ([]BundleInstance, error)
	GetBundleInstance(ctx context.Context, id int64) (BundleInstance, error)
	// CreateBundleInstance creates the instance with one Subscription per
	// entry of subs; only their Feature and Allowance are used.
	CreateBundleInstance(ctx context.Context, in NewBundleInstance, subs []domain.Subscription) (int64, error)
	// MarkBundleInstanceDeactivated also switches off automatic renewal.
	MarkBundleInstanceDeactivated(ctx context.Context, id int64, userID int64) error
	SetAutoRenew(ctx context.Context, id int64, autoRenew bool) error
	// ExtendBundleInstance moves the end date of a Bundle Instance from
	// oldEnd to newEnd and clears any Grace Period cancellation of its
	// Subscriptions. It reports false, changing nothing, if the end date isn't
	// oldEnd any more.
	ExtendBundleInstance(ctx context.Context, id int64, oldEnd dates.Date, newEnd dates.Date) (bool, error)
	AddEvent(ctx context.Context, e NewEvent) error
	// RenewalSkipRecorded reports whether a skipped automatic renewal is
	// already recorded for the Bundle Instance and end date.
	RenewalSkipRecorded(ctx context.Context, id int64, endDate dates.Date) (bool, error)

	UpdateBundleInstanceDates(ctx context.Context, id int64, endDate dates.Date, graceDays int) error
	CancelGracePeriod(ctx context.Context, id int64, day dates.Date) error
}
