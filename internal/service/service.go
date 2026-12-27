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
// start, and its Subscriptions. With autoRenew, the daily job renews it
// shortly before it ends.
func (s Service) Purchase(ctx context.Context, groupID int64, userID int64, bundleID int64, start dates.Date, termsAccepted bool, autoRenew bool) (persistence.BundleInstance, error) {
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
		if autoRenew && !bundle.Renewable {
			return ConflictError{Msg: "the bundle can not be renewed, so it can't renew automatically"}
		}
		end := start.AddDays(bundle.DurationDays - 1)
		if refusal, err := checkMaxActive(ctx, tx, bundle, 0, domain.Interval{Start: start, End: end}); err != nil || refusal != "" {
			if err != nil {
				return err
			}
			return ConflictError{Msg: refusal}
		}
		subs := make([]domain.Subscription, 0, len(bundle.Features))
		for _, f := range bundle.Features {
			subs = append(subs, domain.Subscription{
				GroupID:   groupID,
				Feature:   f.Feature,
				Allowance: f.Allowance,
			})
		}
		id, err = tx.CreateBundleInstance(ctx, persistence.NewBundleInstance{
			BundleID:      bundleID,
			GroupID:       groupID,
			StartDate:     start,
			EndDate:       end,
			GraceDays:     bundle.GraceDays,
			PurchasedBy:   userID,
			TermsAccepted: termsAccepted,
			AutoRenew:     autoRenew,
		}, subs)
		if err != nil {
			return err
		}
		return tx.AddEvent(ctx, persistence.NewEvent{BundleInstanceID: id, Type: persistence.EventPurchased, UserID: &userID, EndDate: &end, AutoRenew: &autoRenew})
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
	existing, err := s.getOwned(ctx, instanceID, onlyGroupID)
	if err != nil {
		return persistence.BundleInstance{}, err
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
		// Every Subscription has the instance's dates, so the plan of any one
		// that hasn't expired applies to the whole instance. If all have
		// expired, nothing changes.
		var plan *domain.Deactivation
		for _, sub := range bi.Subscriptions {
			p, changed, err := domain.PlanDeactivation(sub, today, graceDays)
			if err != nil {
				var tooLong domain.GraceTooLongError
				if errors.As(err, &tooLong) {
					return InvalidError{Msg: tooLong.Error()}
				}
				return err
			}
			if changed {
				plan = &p
				break
			}
		}
		if plan != nil {
			if err := tx.UpdateBundleInstanceDates(ctx, instanceID, plan.EndDate, plan.GraceDays); err != nil {
				return err
			}
		}
		if err := tx.MarkBundleInstanceDeactivated(ctx, instanceID, userID); err != nil {
			return err
		}
		event := persistence.NewEvent{BundleInstanceID: instanceID, Type: persistence.EventDeactivated, UserID: &userID}
		if plan != nil {
			event.EndDate, event.GraceDays = &plan.EndDate, &plan.GraceDays
		}
		return tx.AddEvent(ctx, event)
	})
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	return s.store.GetBundleInstance(ctx, instanceID)
}

// getOwned reads a Bundle Instance. With onlyGroupID set, it must belong to
// that Group (a Group admin or member); without, it may belong to any (a
// platform admin). One of another Group is reported as ErrNotFound.
func (s Service) getOwned(ctx context.Context, instanceID int64, onlyGroupID *int64) (persistence.BundleInstance, error) {
	bi, err := s.store.GetBundleInstance(ctx, instanceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return persistence.BundleInstance{}, ErrNotFound
		}
		return persistence.BundleInstance{}, err
	}
	if onlyGroupID != nil && bi.GroupID != *onlyGroupID {
		return persistence.BundleInstance{}, ErrNotFound
	}
	return bi, nil
}

// checkMaxActive returns why a Bundle Instance (excludeID, or 0 for a new
// one) being Active during within would exceed the Bundle's maximum number of
// Active Bundle Instances per Group, or "" if it wouldn't.
func checkMaxActive(ctx context.Context, tx persistence.GroupTx, bundle persistence.Bundle, excludeID int64, within domain.Interval) (string, error) {
	if bundle.MaxActiveInstancesPerGroup == nil {
		return "", nil
	}
	instances, err := tx.BundleInstances(ctx, bundle.ID)
	if err != nil {
		return "", err
	}
	var intervals []domain.Interval
	for _, bi := range instances {
		if bi.ID == excludeID {
			continue
		}
		if interval, ok := domain.ActiveInterval(bi.Subscriptions); ok {
			intervals = append(intervals, interval)
		}
	}
	if domain.MaxOverlap(within, intervals)+1 > *bundle.MaxActiveInstancesPerGroup {
		return fmt.Sprintf("a group can have at most %d active instances of this bundle at a time", *bundle.MaxActiveInstancesPerGroup), nil
	}
	return "", nil
}

// ---- Renewal ----

// renewal is the outcome of trying to renew a Bundle Instance: either it was
// extended from oldEnd to newEnd, or refusal says why it can't be.
type renewal struct {
	oldEnd  dates.Date
	newEnd  dates.Date
	refusal string
}

// renewInTx renews bi by one period of its Bundle, if it can be renewed. A
// refusal is not an error: nothing has been written.
func renewInTx(ctx context.Context, tx persistence.GroupTx, bi persistence.BundleInstance, today dates.Date) (renewal, error) {
	interval, ok := domain.ActiveInterval(bi.Subscriptions)
	if !ok {
		return renewal{refusal: "it never became active, so it can't be renewed"}, nil
	}
	r := renewal{oldEnd: interval.End}
	if bi.DeactivatedAt != nil {
		r.refusal = "it has been deactivated, so it can't be renewed"
		return r, nil
	}
	if st := domain.InstanceStatus(bi.Subscriptions, today); st != domain.StatusActive && st != domain.StatusGracePeriod {
		r.refusal = "only an active bundle instance, or one in its grace period, can be renewed"
		return r, nil
	}
	bundle, err := tx.GetBundle(ctx, bi.BundleID)
	if err != nil {
		return renewal{}, err
	}
	if !bundle.Renewable {
		r.refusal = "the bundle can not be renewed"
		return r, nil
	}
	r.newEnd = r.oldEnd.AddDays(bundle.DurationDays)
	refusal, err := checkMaxActive(ctx, tx, bundle, bi.ID, domain.Interval{Start: r.oldEnd.AddDays(1), End: r.newEnd})
	if err != nil || refusal != "" {
		r.refusal = refusal
		return r, err
	}
	extended, err := tx.ExtendBundleInstance(ctx, bi.ID, r.oldEnd, r.newEnd)
	if err != nil {
		return renewal{}, err
	}
	if !extended {
		// Can't happen under the Group's lock, but never extend twice.
		return renewal{}, fmt.Errorf("bundle instance %d no longer ends on %s", bi.ID, r.oldEnd)
	}
	return r, nil
}

// Renew renews a Bundle Instance by hand, adding one period of its Bundle to
// its end date. See getOwned for onlyGroupID.
func (s Service) Renew(ctx context.Context, instanceID int64, onlyGroupID *int64, userID int64) (persistence.BundleInstance, error) {
	existing, err := s.getOwned(ctx, instanceID, onlyGroupID)
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	today := s.Today()
	err = s.store.InGroupTx(ctx, existing.GroupID, func(tx persistence.GroupTx) error {
		bi, err := tx.GetBundleInstance(ctx, instanceID)
		if err != nil {
			return err
		}
		r, err := renewInTx(ctx, tx, bi, today)
		if err != nil {
			return err
		}
		if r.refusal != "" {
			return ConflictError{Msg: r.refusal}
		}
		return tx.AddEvent(ctx, persistence.NewEvent{BundleInstanceID: instanceID, Type: persistence.EventRenewed, UserID: &userID, PreviousEndDate: &r.oldEnd, EndDate: &r.newEnd})
	})
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	return s.store.GetBundleInstance(ctx, instanceID)
}

// SetAutoRenew switches automatic renewal of a Bundle Instance on or off,
// until it has expired or been deactivated. It can only be switched on if the
// Bundle can be renewed. See getOwned for onlyGroupID.
func (s Service) SetAutoRenew(ctx context.Context, instanceID int64, onlyGroupID *int64, userID int64, autoRenew bool) (persistence.BundleInstance, error) {
	existing, err := s.getOwned(ctx, instanceID, onlyGroupID)
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	today := s.Today()
	err = s.store.InGroupTx(ctx, existing.GroupID, func(tx persistence.GroupTx) error {
		bi, err := tx.GetBundleInstance(ctx, instanceID)
		if err != nil {
			return err
		}
		if bi.AutoRenew == autoRenew {
			return nil
		}
		if bi.DeactivatedAt != nil {
			return ConflictError{Msg: "the bundle instance has been deactivated"}
		}
		if domain.InstanceStatus(bi.Subscriptions, today) == domain.StatusExpired {
			return ConflictError{Msg: "the bundle instance has expired"}
		}
		if autoRenew {
			bundle, err := tx.GetBundle(ctx, bi.BundleID)
			if err != nil {
				return err
			}
			if !bundle.Renewable {
				return ConflictError{Msg: "the bundle can not be renewed"}
			}
		}
		if err := tx.SetAutoRenew(ctx, instanceID, autoRenew); err != nil {
			return err
		}
		eventType := persistence.EventAutoRenewDisabled
		if autoRenew {
			eventType = persistence.EventAutoRenewEnabled
		}
		return tx.AddEvent(ctx, persistence.NewEvent{BundleInstanceID: instanceID, Type: eventType, UserID: &userID})
	})
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	return s.store.GetBundleInstance(ctx, instanceID)
}

// History returns a Bundle Instance's history, oldest first. See getOwned
// for onlyGroupID.
func (s Service) History(ctx context.Context, instanceID int64, onlyGroupID *int64) ([]persistence.Event, error) {
	if _, err := s.getOwned(ctx, instanceID, onlyGroupID); err != nil {
		return nil, err
	}
	return s.store.ListEvents(ctx, instanceID)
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

// RenewDue renews every Bundle Instance that renews automatically and ends
// within daysBefore days, or has ended but is still in its Grace Period. One
// that can't be renewed is skipped, recorded once per end date in its
// history. Running it twice in a day changes nothing the second time. It
// continues past a failing Bundle Instance and returns the first error.
func (s Service) RenewDue(ctx context.Context, daysBefore int) (renewed int, skipped int, err error) {
	today := s.Today()
	lastEnd := today.AddDays(daysBefore)
	refs, err := s.store.InstancesDueForRenewal(ctx, today, lastEnd)
	if err != nil {
		return 0, 0, err
	}
	var firstErr error
	for _, ref := range refs {
		wasRenewed, wasSkipped, err := s.renewDue(ctx, ref, today, lastEnd)
		if wasRenewed {
			renewed++
		}
		if wasSkipped {
			skipped++
		}
		if err != nil {
			logging.ErrorErr(err, ctx, map[string]interface{}{"bundleInstanceId": ref.ID, "groupId": ref.GroupID})
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return renewed, skipped, firstErr
}

func (s Service) renewDue(ctx context.Context, ref persistence.InstanceRef, today dates.Date, lastEnd dates.Date) (renewed bool, skipped bool, err error) {
	err = s.store.InGroupTx(ctx, ref.GroupID, func(tx persistence.GroupTx) error {
		renewed, skipped = false, false
		bi, err := tx.GetBundleInstance(ctx, ref.ID)
		if err != nil {
			return err
		}
		// Recheck under the lock: it may have been switched off, deactivated
		// or renewed meanwhile.
		if !bi.AutoRenew {
			return nil
		}
		if interval, ok := domain.ActiveInterval(bi.Subscriptions); !ok || interval.End.After(lastEnd) {
			return nil
		}
		r, err := renewInTx(ctx, tx, bi, today)
		if err != nil {
			return err
		}
		if r.refusal == "" {
			renewed = true
			return tx.AddEvent(ctx, persistence.NewEvent{BundleInstanceID: bi.ID, Type: persistence.EventRenewed, PreviousEndDate: &r.oldEnd, EndDate: &r.newEnd})
		}
		recorded, err := tx.RenewalSkipRecorded(ctx, bi.ID, r.oldEnd)
		if err != nil || recorded {
			return err
		}
		skipped = true
		return tx.AddEvent(ctx, persistence.NewEvent{BundleInstanceID: bi.ID, Type: persistence.EventRenewalSkipped, EndDate: &r.oldEnd, Reason: &r.refusal})
	})
	if err != nil {
		return false, false, err
	}
	return renewed, skipped, nil
}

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
			feature := pair.Feature
			if err := tx.AddEvent(ctx, persistence.NewEvent{BundleInstanceID: subs[i].BundleInstanceID, Type: persistence.EventGracePeriodCancelled, Feature: &feature}); err != nil {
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
