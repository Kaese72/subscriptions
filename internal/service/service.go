// Package service implements the operations of the subscription system on top
// of persistence, using the rules in domain. Every operation that depends on
// a Group's allowances runs under that Group's lock (persistence InGroupTx).
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Kaese72/subscriptions/consumption"
	"github.com/Kaese72/subscriptions/internal/dates"
	"github.com/Kaese72/subscriptions/internal/domain"
	"github.com/Kaese72/subscriptions/internal/logging"
	"github.com/Kaese72/subscriptions/internal/persistence"
)

// ErrNotFound is returned when the Bundle or Bundle Instance doesn't exist
// (or isn't visible to the caller).
var ErrNotFound = errors.New("not found")

// ConflictError is returned when the request is valid but the current state
// doesn't allow it.
type ConflictError struct{ Msg string }

func (e ConflictError) Error() string { return e.Msg }

// InvalidError is returned when the request itself is invalid.
type InvalidError struct{ Msg string }

func (e InvalidError) Error() string { return e.Msg }

type Service struct {
	store persistence.Store
	now   func() time.Time
}

// New returns a Service. now is the clock; pass time.Now.
func New(store persistence.Store, now func() time.Time) Service {
	return Service{store: store, now: now}
}

// Today is the current UTC day.
func (s Service) Today() dates.Date {
	return dates.Of(s.now())
}

// ---- Consumption ----

func validateConsumption(groupID int64, feature string, distinguisher string) error {
	if groupID < 1 {
		return InvalidError{Msg: "groupId must be positive"}
	}
	if !consumption.IsKnownFeature(feature) {
		return InvalidError{Msg: fmt.Sprintf("unknown feature %q", feature)}
	}
	if distinguisher == "" {
		return InvalidError{Msg: "distinguisher must not be empty"}
	}
	return nil
}

// Consume records req if the Group's allowance allows it, and otherwise
// returns a *consumption.RefusedError. A distinguisher that is already
// recorded is allowed without consuming anything more.
func (s Service) Consume(ctx context.Context, req consumption.ConsumeRequest) (consumption.ConsumeResponse, error) {
	if err := validateConsumption(req.GroupID, req.Feature, req.Distinguisher); err != nil {
		return consumption.ConsumeResponse{}, err
	}
	quantity := req.Quantity
	if quantity == 0 {
		quantity = 1
	}
	if quantity < 0 {
		return consumption.ConsumeResponse{}, InvalidError{Msg: "quantity must be positive"}
	}
	today := s.Today()
	var resp consumption.ConsumeResponse
	var refused *consumption.RefusedError
	err := s.store.InGroupTx(ctx, req.GroupID, func(tx persistence.GroupTx) error {
		refused = nil
		subs, err := tx.Subscriptions(ctx, req.Feature)
		if err != nil {
			return err
		}
		allowance := domain.Combine(subs, today).Total()
		consumed, err := tx.ConsumptionTotal(ctx, req.Feature)
		if err != nil {
			return err
		}
		exists, err := tx.ConsumptionExists(ctx, req.Feature, req.Distinguisher)
		if err != nil {
			return err
		}
		if exists {
			resp = consumption.ConsumeResponse{AlreadyConsumed: true, Allowance: allowance, Consumed: consumed}
			return nil
		}
		if consumed+quantity > allowance {
			// Not an error for the transaction: nothing was written.
			refused = consumption.NewRefusedError(allowance, consumed)
			return nil
		}
		if err := tx.InsertConsumption(ctx, req.Feature, req.Distinguisher, quantity); err != nil {
			return err
		}
		resp = consumption.ConsumeResponse{Allowance: allowance, Consumed: consumed + quantity}
		return nil
	})
	if err != nil {
		return consumption.ConsumeResponse{}, err
	}
	if refused != nil {
		return consumption.ConsumeResponse{}, refused
	}
	return resp, nil
}

// Release removes what was consumed for a distinguisher. Releasing something
// that isn't recorded succeeds.
func (s Service) Release(ctx context.Context, req consumption.ReleaseRequest) error {
	if err := validateConsumption(req.GroupID, req.Feature, req.Distinguisher); err != nil {
		return err
	}
	return s.store.InGroupTx(ctx, req.GroupID, func(tx persistence.GroupTx) error {
		return tx.DeleteConsumption(ctx, req.Feature, req.Distinguisher)
	})
}

// ---- Bundles ----

// ValidateBundle checks what the request models can't: that every Feature is
// known and listed once.
func ValidateBundle(in persistence.BundleInput) error {
	if len(in.Features) == 0 {
		return InvalidError{Msg: "a bundle needs at least one feature"}
	}
	seen := map[string]bool{}
	for _, f := range in.Features {
		if !consumption.IsKnownFeature(f.Feature) {
			return InvalidError{Msg: fmt.Sprintf("unknown feature %q", f.Feature)}
		}
		if seen[f.Feature] {
			return InvalidError{Msg: fmt.Sprintf("feature %q is listed more than once", f.Feature)}
		}
		if f.Allowance < 1 {
			return InvalidError{Msg: "every allowance must be at least 1"}
		}
		seen[f.Feature] = true
	}
	if in.DurationDays < 1 {
		return InvalidError{Msg: "durationDays must be at least 1"}
	}
	if in.GraceDays < 0 {
		return InvalidError{Msg: "graceDays must not be negative"}
	}
	if in.MaxActiveInstancesPerGroup != nil && *in.MaxActiveInstancesPerGroup < 1 {
		return InvalidError{Msg: "maxActiveInstancesPerGroup must be at least 1"}
	}
	return nil
}

// ---- Bundle Instances ----

// Purchase creates a Bundle Instance of bundleID for groupID, starting on
// start, and its Subscriptions.
func (s Service) Purchase(ctx context.Context, groupID int64, userID int64, bundleID int64, start dates.Date, termsAccepted bool) (persistence.BundleInstance, error) {
	if !termsAccepted {
		return persistence.BundleInstance{}, InvalidError{Msg: "the terms must be accepted"}
	}
	var id int64
	err := s.store.InGroupTx(ctx, groupID, func(tx persistence.GroupTx) error {
		bundle, err := tx.GetBundle(ctx, bundleID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if !bundle.Purchasable {
			return ConflictError{Msg: "the bundle can not be purchased"}
		}
		end := start.AddDays(bundle.DurationDays - 1)
		if bundle.MaxActiveInstancesPerGroup != nil {
			instances, err := tx.BundleInstances(ctx, bundleID)
			if err != nil {
				return err
			}
			var intervals []domain.Interval
			for _, bi := range instances {
				if interval, ok := domain.ActiveInterval(bi.Subscriptions); ok {
					intervals = append(intervals, interval)
				}
			}
			if domain.MaxOverlap(domain.Interval{Start: start, End: end}, intervals)+1 > *bundle.MaxActiveInstancesPerGroup {
				return ConflictError{Msg: fmt.Sprintf("a group can have at most %d active instances of this bundle at a time", *bundle.MaxActiveInstancesPerGroup)}
			}
		}
		subs := make([]domain.Subscription, 0, len(bundle.Features))
		for _, f := range bundle.Features {
			subs = append(subs, domain.Subscription{
				GroupID:   groupID,
				Feature:   f.Feature,
				Allowance: f.Allowance,
				StartDate: start,
				EndDate:   end,
				GraceDays: bundle.GraceDays,
			})
		}
		id, err = tx.CreateBundleInstance(ctx, persistence.NewBundleInstance{
			BundleID:      bundleID,
			GroupID:       groupID,
			StartDate:     start,
			PurchasedBy:   userID,
			TermsAccepted: termsAccepted,
		}, subs)
		return err
	})
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	return s.store.GetBundleInstance(ctx, id)
}

// Deactivate deactivates a Bundle Instance, with a grace period of graceDays
// counted from today. With onlyGroupID set, the Bundle Instance must belong
// to that Group (a Group admin); without, it may belong to any (a platform
// admin).
func (s Service) Deactivate(ctx context.Context, instanceID int64, onlyGroupID *int64, userID int64, graceDays int) (persistence.BundleInstance, error) {
	existing, err := s.store.GetBundleInstance(ctx, instanceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return persistence.BundleInstance{}, ErrNotFound
		}
		return persistence.BundleInstance{}, err
	}
	if onlyGroupID != nil && existing.GroupID != *onlyGroupID {
		return persistence.BundleInstance{}, ErrNotFound
	}
	today := s.Today()
	err = s.store.InGroupTx(ctx, existing.GroupID, func(tx persistence.GroupTx) error {
		bi, err := tx.GetBundleInstance(ctx, instanceID)
		if err != nil {
			return err
		}
		if bi.DeactivatedAt != nil {
			return ConflictError{Msg: "the bundle instance is already deactivated"}
		}
		type change struct {
			id   int64
			plan domain.Deactivation
		}
		var changes []change
		for _, sub := range bi.Subscriptions {
			plan, changed, err := domain.PlanDeactivation(sub, today, graceDays)
			if err != nil {
				var tooLong domain.GraceTooLongError
				if errors.As(err, &tooLong) {
					return InvalidError{Msg: tooLong.Error()}
				}
				return err
			}
			if changed {
				changes = append(changes, change{id: sub.ID, plan: plan})
			}
		}
		for _, c := range changes {
			if err := tx.UpdateSubscriptionDates(ctx, c.id, c.plan.EndDate, c.plan.GraceDays); err != nil {
				return err
			}
		}
		return tx.MarkBundleInstanceDeactivated(ctx, instanceID, userID)
	})
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	return s.store.GetBundleInstance(ctx, instanceID)
}

// ---- Allowances ----

type FeatureAllowance struct {
	Feature string
	Date    dates.Date
	domain.CombinedAllowance
	Consumed int
}

// Allowances returns a Group's Combined Allowances of every known Feature on
// day, with its current Consumption.
func (s Service) Allowances(ctx context.Context, groupID int64, day dates.Date) ([]FeatureAllowance, error) {
	subs, err := s.store.ListSubscriptionsForGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	totals, err := s.store.ConsumptionTotals(ctx, groupID)
	if err != nil {
		return nil, err
	}
	out := make([]FeatureAllowance, 0, len(consumption.Features))
	for _, feature := range consumption.Features {
		var ofFeature []domain.Subscription
		for _, sub := range subs {
			if sub.Feature == feature {
				ofFeature = append(ofFeature, sub)
			}
		}
		out = append(out, FeatureAllowance{
			Feature:           feature,
			Date:              day,
			CombinedAllowance: domain.Combine(ofFeature, day),
			Consumed:          totals[feature],
		})
	}
	return out, nil
}

// ---- Daily job ----

// CancelUnneededGracePeriods cancels, as of today, the Grace Period of every
// Subscription the Group doesn't need: its Consumption of the Feature fits
// in the allowance it has without it. Subscriptions whose Grace Period ends
// soonest are cancelled first. Running it twice in a day changes nothing the
// second time. It continues past a failing Group and returns the first error.
func (s Service) CancelUnneededGracePeriods(ctx context.Context) (cancelled int, err error) {
	today := s.Today()
	pairs, err := s.store.GroupFeaturesInGracePeriod(ctx, today)
	if err != nil {
		return 0, err
	}
	var firstErr error
	for _, pair := range pairs {
		n, err := s.cancelUnneededGracePeriods(ctx, pair, today)
		cancelled += n
		if err != nil {
			logging.ErrorErr(err, ctx, map[string]interface{}{"groupId": pair.GroupID, "feature": pair.Feature})
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return cancelled, firstErr
}

func (s Service) cancelUnneededGracePeriods(ctx context.Context, pair persistence.GroupFeature, today dates.Date) (int, error) {
	cancelled := 0
	err := s.store.InGroupTx(ctx, pair.GroupID, func(tx persistence.GroupTx) error {
		cancelled = 0
		subs, err := tx.Subscriptions(ctx, pair.Feature)
		if err != nil {
			return err
		}
		consumed, err := tx.ConsumptionTotal(ctx, pair.Feature)
		if err != nil {
			return err
		}
		var candidates []int
		for i, sub := range subs {
			if sub.StatusOn(today) == domain.StatusGracePeriod {
				candidates = append(candidates, i)
			}
		}
		sort.SliceStable(candidates, func(a, b int) bool {
			return subs[candidates[a]].GraceEnd().Before(subs[candidates[b]].GraceEnd())
		})
		for _, i := range candidates {
			day := today
			subs[i].GraceCancelledDate = &day
			if consumed > domain.Combine(subs, today).Total() {
				subs[i].GraceCancelledDate = nil
				continue
			}
			if err := tx.CancelGracePeriod(ctx, subs[i].ID, today); err != nil {
				return err
			}
			cancelled++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return cancelled, nil
}
