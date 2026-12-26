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
	PurchasedBy   int64
	TermsAccepted bool
}

type BundleInstance struct {
	ID            int64
	BundleID      int64
	BundleName    string
	GroupID       int64
	StartDate     dates.Date
	PurchasedBy   int64
	PurchasedAt   time.Time
	TermsAccepted bool
	DeactivatedBy *int64
	DeactivatedAt *time.Time
	Subscriptions []domain.Subscription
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

	GetBundleInstance(ctx context.Context, id int64) (BundleInstance, error)
	ListBundleInstances(ctx context.Context, filter BundleInstanceFilter) ([]BundleInstance, error)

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
	CreateBundleInstance(ctx context.Context, in NewBundleInstance, subs []domain.Subscription) (int64, error)
	MarkBundleInstanceDeactivated(ctx context.Context, id int64, userID int64) error

	UpdateSubscriptionDates(ctx context.Context, id int64, endDate dates.Date, graceDays int) error
	CancelGracePeriod(ctx context.Context, id int64, day dates.Date) error
}
