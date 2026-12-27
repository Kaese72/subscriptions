package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Kaese72/subscriptions/consumption"
	"github.com/Kaese72/subscriptions/internal/dates"
	"github.com/Kaese72/subscriptions/internal/domain"
	"github.com/Kaese72/subscriptions/internal/persistence"
	"github.com/Kaese72/subscriptions/internal/persistence/mariadb"
	"github.com/Kaese72/subscriptions/internal/persistence/mariadb/mariadbtest"
)

// These tests run against a real MariaDB (Docker) and share one container.

const feature = consumption.FeatureCloudConnectExposeOnCloud

type env struct {
	t     *testing.T
	store mariadb.Persistence
	today dates.Date
}

func (e *env) svc() Service {
	return New(e.store, func() time.Time { return e.today.Time().Add(12 * time.Hour) })
}

func (e *env) bundle(allowance int, durationDays int, graceDays int, max *int) persistence.Bundle {
	e.t.Helper()
	b, err := e.store.CreateBundle(context.Background(), persistence.BundleInput{
		Name: "test", DurationDays: durationDays, GraceDays: graceDays, MaxActiveInstancesPerGroup: max, Purchasable: true, Renewable: true,
		Features: []persistence.BundleFeature{{Feature: feature, Allowance: allowance}},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func (e *env) purchase(groupID int64, bundleID int64, start dates.Date) persistence.BundleInstance {
	e.t.Helper()
	return e.purchaseRenewing(groupID, bundleID, start, false)
}

func (e *env) purchaseRenewing(groupID int64, bundleID int64, start dates.Date, autoRenew bool) persistence.BundleInstance {
	e.t.Helper()
	bi, err := e.svc().Purchase(context.Background(), groupID, 100, bundleID, start, true, autoRenew)
	if err != nil {
		e.t.Fatal(err)
	}
	return bi
}

// consume returns the response of an allowed Consume, or the RefusedError of
// a refused one. Any other error fails the test.
func (e *env) consume(groupID int64, distinguisher string) (consumption.ConsumeResponse, *consumption.RefusedError) {
	e.t.Helper()
	resp, err := e.svc().Consume(context.Background(), consumption.ConsumeRequest{GroupID: groupID, Feature: feature, Distinguisher: distinguisher})
	if err != nil {
		var refused *consumption.RefusedError
		if errors.As(err, &refused) {
			return consumption.ConsumeResponse{}, refused
		}
		e.t.Fatal(err)
	}
	return resp, nil
}

func (e *env) allowance(groupID int64) FeatureAllowance {
	e.t.Helper()
	allowances, err := e.svc().Allowances(context.Background(), groupID, e.today)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, a := range allowances {
		if a.Feature == feature {
			return a
		}
	}
	e.t.Fatal("feature missing from allowances")
	return FeatureAllowance{}
}

// get rereads a Bundle Instance.
func (e *env) get(id int64) persistence.BundleInstance {
	e.t.Helper()
	bi, err := e.store.GetBundleInstance(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return bi
}

// end is the end date of a Bundle Instance, which all its Subscriptions share.
func end(bi persistence.BundleInstance) dates.Date {
	return bi.Subscriptions[0].EndDate
}

// eventTypes lists the types in a Bundle Instance's history, oldest first.
func (e *env) eventTypes(id int64) []persistence.EventType {
	e.t.Helper()
	events, err := e.svc().History(context.Background(), id, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	out := make([]persistence.EventType, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return out
}

func sameTypes(got []persistence.EventType, want ...persistence.EventType) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

var groupCounter int64

// group returns a Group ID no other test uses.
func group() int64 {
	groupCounter++
	return 1000 + groupCounter
}

func intPtr(v int) *int { return &v }

func TestIntegration(t *testing.T) {
	store := mariadbtest.Setup(t)
	newEnv := func(t *testing.T) *env { return &env{t: t, store: store, today: dates.New(2026, 6, 15)} }

	t.Run("consume within allowance, idempotent, release", func(t *testing.T) {
		e := newEnv(t)
		g := group()
		b := e.bundle(2, 30, 0, nil)

		if _, refused := e.consume(g, "a"); refused == nil {
			t.Fatal("no subscription yet, should be refused")
		}
		e.purchase(g, b.ID, e.today)

		if resp, refused := e.consume(g, "a"); refused != nil || resp.Consumed != 1 || resp.Allowance != 2 {
			t.Fatalf("got %+v %v", resp, refused)
		}
		if resp, refused := e.consume(g, "b"); refused != nil || resp.Consumed != 2 {
			t.Fatalf("got %+v %v", resp, refused)
		}
		if _, refused := e.consume(g, "c"); refused == nil || refused.Allowance != 2 || refused.Consumed != 2 {
			t.Fatalf("over allowance, should be refused: %+v", refused)
		}
		if resp, refused := e.consume(g, "a"); refused != nil || !resp.AlreadyConsumed || resp.Consumed != 2 {
			t.Fatalf("already consumed should be OK without consuming more: %+v %v", resp, refused)
		}
		if err := e.svc().Release(context.Background(), consumption.ReleaseRequest{GroupID: g, Feature: feature, Distinguisher: "a"}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc().Release(context.Background(), consumption.ReleaseRequest{GroupID: g, Feature: feature, Distinguisher: "never"}); err != nil {
			t.Fatalf("releasing something unrecorded should succeed: %v", err)
		}
		if _, refused := e.consume(g, "c"); refused != nil {
			t.Fatalf("released allowance should be usable: %v", refused)
		}
	})

	t.Run("already consumed is OK even when over the allowance", func(t *testing.T) {
		e := newEnv(t)
		g := group()
		b := e.bundle(1, 10, 0, nil)
		bi := e.purchase(g, b.ID, e.today)
		e.consume(g, "a")
		if _, err := e.svc().Deactivate(context.Background(), bi.ID, &g, 100, 0); err != nil {
			t.Fatal(err)
		}
		if resp, refused := e.consume(g, "a"); refused != nil || !resp.AlreadyConsumed || resp.Allowance != 0 {
			t.Fatalf("got %+v %v", resp, refused)
		}
		if _, refused := e.consume(g, "b"); refused == nil {
			t.Fatal("new distinguisher should be refused")
		}
	})

	t.Run("concurrent consumes never exceed the allowance", func(t *testing.T) {
		e := newEnv(t)
		g := group()
		b := e.bundle(3, 30, 0, nil)
		e.purchase(g, b.ID, e.today)

		var wg sync.WaitGroup
		var mu sync.Mutex
		allowed := 0
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := e.svc().Consume(context.Background(), consumption.ConsumeRequest{GroupID: g, Feature: feature, Distinguisher: fmt.Sprint(i)})
				if err != nil {
					if !consumption.IsRefused(err) {
						t.Error(err)
					}
					return
				}
				mu.Lock()
				allowed++
				mu.Unlock()
			}(i)
		}
		wg.Wait()
		if allowed != 3 {
			t.Fatalf("%d consumes allowed, want 3", allowed)
		}
	})

	t.Run("start date in the past and future", func(t *testing.T) {
		e := newEnv(t)
		g := group()
		b := e.bundle(1, 10, 0, nil)
		past := e.purchase(g, b.ID, e.today.AddDays(-5))
		if past.Subscriptions[0].StatusOn(e.today) != domain.StatusActive || !past.Subscriptions[0].EndDate.Equal(e.today.AddDays(4)) {
			t.Fatalf("got %+v", past.Subscriptions[0])
		}
		future := e.purchase(g, b.ID, e.today.AddDays(5))
		if future.Subscriptions[0].StatusOn(e.today) != domain.StatusFuture {
			t.Fatalf("got %+v", future.Subscriptions[0])
		}
		if a := e.allowance(g); a.Active != 1 {
			t.Fatalf("future subscriptions don't count yet: %+v", a)
		}
	})

	t.Run("max active instances", func(t *testing.T) {
		e := newEnv(t)
		g := group()
		b := e.bundle(1, 10, 5, intPtr(1))
		e.purchase(g, b.ID, e.today) // the 15th to the 24th

		var conflict ConflictError
		if _, err := e.svc().Purchase(context.Background(), g, 100, b.ID, e.today.AddDays(9), true, false); !errors.As(err, &conflict) {
			t.Fatalf("overlapping purchase should be refused, got %v", err)
		}
		// Back to back is fine, even though the first is then in its Grace
		// Period: only Active instances count.
		e.purchase(g, b.ID, e.today.AddDays(10))
		// Another Group isn't affected.
		e.purchase(group(), b.ID, e.today)
	})

	t.Run("bundles in use can only be marked not purchasable", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		unused := e.bundle(1, 10, 0, nil)
		if _, err := e.store.UpdateBundle(ctx, unused.ID, persistence.BundleInput{Name: "renamed", DurationDays: 5, Purchasable: true,
			Features: []persistence.BundleFeature{{Feature: feature, Allowance: 4}}}); err != nil {
			t.Fatalf("unused bundle should be editable: %v", err)
		}
		if err := e.store.DeleteBundle(ctx, unused.ID); err != nil {
			t.Fatalf("unused bundle should be deletable: %v", err)
		}

		used := e.bundle(1, 10, 0, nil)
		g := group()
		e.purchase(g, used.ID, e.today)
		if _, err := e.store.UpdateBundle(ctx, used.ID, persistence.BundleInput{Name: "x", DurationDays: 5, Features: used.Features}); !errors.Is(err, persistence.ErrBundleInUse) {
			t.Fatalf("got %v", err)
		}
		if err := e.store.DeleteBundle(ctx, used.ID); !errors.Is(err, persistence.ErrBundleInUse) {
			t.Fatalf("got %v", err)
		}
		if err := e.store.SetBundlePurchasable(ctx, used.ID, false); err != nil {
			t.Fatal(err)
		}
		var conflict ConflictError
		if _, err := e.svc().Purchase(ctx, g, 100, used.ID, e.today, true, false); !errors.As(err, &conflict) {
			t.Fatalf("not purchasable, got %v", err)
		}
	})

	t.Run("deactivate", func(t *testing.T) {
		e := newEnv(t)
		g := group()
		b := e.bundle(2, 30, 10, nil)
		ctx := context.Background()

		active := e.purchase(g, b.ID, e.today.AddDays(-3))
		var invalid InvalidError
		// It ends 26 days from today and its grace 36 days from today: at
		// most 37 days counted from yesterday.
		if _, err := e.svc().Deactivate(ctx, active.ID, &g, 100, 38); !errors.As(err, &invalid) {
			t.Fatalf("too long grace should be refused, got %v", err)
		}
		other := group()
		if _, err := e.svc().Deactivate(ctx, active.ID, &other, 100, 1); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another group's instance should not be found, got %v", err)
		}
		bi, err := e.svc().Deactivate(ctx, active.ID, &g, 100, 2)
		if err != nil {
			t.Fatal(err)
		}
		if bi.DeactivatedAt == nil || *bi.DeactivatedBy != 100 {
			t.Fatalf("deactivation not recorded: %+v", bi)
		}
		if s := bi.Subscriptions[0]; s.StatusOn(e.today) != domain.StatusGracePeriod || s.StatusOn(e.today.AddDays(2)) != domain.StatusExpired {
			t.Fatalf("got %+v", s)
		}
		if a := e.allowance(g); a.Active != 0 || a.GracePeriod != 2 || a.Total() != 2 {
			t.Fatalf("grace allowance should count: %+v", a)
		}
		var conflict ConflictError
		if _, err := e.svc().Deactivate(ctx, active.ID, nil, 1, 0); !errors.As(err, &conflict) {
			t.Fatalf("second deactivation should conflict, got %v", err)
		}

		future := e.purchase(g, b.ID, e.today.AddDays(3))
		bi, err = e.svc().Deactivate(ctx, future.ID, nil, 1, 5)
		if err != nil {
			t.Fatal(err)
		}
		if s := bi.Subscriptions[0]; s.StatusOn(e.today) != domain.StatusExpired || s.StatusOn(e.today.AddDays(5)) != domain.StatusExpired {
			t.Fatalf("future instance should expire immediately: %+v", s)
		}
	})

	t.Run("renew by hand", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		g := group()
		b := e.bundle(2, 10, 5, nil)

		bi := e.purchase(g, b.ID, e.today) // the 15th to the 24th
		renewed, err := e.svc().Renew(ctx, bi.ID, &g, 100)
		if err != nil {
			t.Fatal(err)
		}
		if !end(renewed).Equal(e.today.AddDays(19)) {
			t.Fatalf("should be extended by one period from the end date: %+v", renewed.Subscriptions[0])
		}
		// Renewing again long before the end adds another period.
		if renewed, err = e.svc().Renew(ctx, bi.ID, &g, 100); err != nil || !end(renewed).Equal(e.today.AddDays(29)) {
			t.Fatalf("got %+v %v", renewed.Subscriptions, err)
		}
		if got := e.eventTypes(bi.ID); !sameTypes(got, persistence.EventPurchased, persistence.EventRenewed, persistence.EventRenewed) {
			t.Fatalf("history %v", got)
		}
		other := group()
		if _, err := e.svc().Renew(ctx, bi.ID, &other, 100); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another group's instance should not be found, got %v", err)
		}
		if _, err := e.svc().History(ctx, bi.ID, &other); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another group's history should not be found, got %v", err)
		}
	})

	t.Run("renew during the grace period keeps the periods back to back", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		g := group()
		b := e.bundle(1, 10, 5, nil)
		bi := e.purchase(g, b.ID, e.today.AddDays(-12)) // ended 3 days ago
		if domain.InstanceStatus(bi.Subscriptions, e.today) != domain.StatusGracePeriod {
			t.Fatalf("setup: %+v", bi.Subscriptions[0])
		}
		renewed, err := e.svc().Renew(ctx, bi.ID, &g, 100)
		if err != nil {
			t.Fatal(err)
		}
		if !end(renewed).Equal(e.today.AddDays(7)) || renewed.Subscriptions[0].StatusOn(e.today) != domain.StatusActive {
			t.Fatalf("got %+v", renewed.Subscriptions[0])
		}
	})

	t.Run("what can't be renewed", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		g := group()
		b := e.bundle(1, 10, 2, nil)
		var conflict ConflictError

		future := e.purchase(g, b.ID, e.today.AddDays(3))
		if _, err := e.svc().Renew(ctx, future.ID, &g, 100); !errors.As(err, &conflict) {
			t.Fatalf("future: got %v", err)
		}
		expired := e.purchase(g, b.ID, e.today.AddDays(-20))
		if _, err := e.svc().Renew(ctx, expired.ID, &g, 100); !errors.As(err, &conflict) {
			t.Fatalf("expired: got %v", err)
		}
		deactivated := e.purchase(g, b.ID, e.today.AddDays(-2))
		if _, err := e.svc().Deactivate(ctx, deactivated.ID, &g, 100, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc().Renew(ctx, deactivated.ID, &g, 100); !errors.As(err, &conflict) {
			t.Fatalf("deactivated: got %v", err)
		}

		active := e.purchase(g, b.ID, e.today)
		if err := e.store.SetBundleRenewable(ctx, b.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc().Renew(ctx, active.ID, &g, 100); !errors.As(err, &conflict) {
			t.Fatalf("not renewable: got %v", err)
		}
		if _, err := e.svc().SetAutoRenew(ctx, active.ID, &g, 100, true); !errors.As(err, &conflict) {
			t.Fatalf("auto-renew of a bundle that can't be renewed: got %v", err)
		}
		if _, err := e.svc().Purchase(ctx, g, 100, b.ID, e.today, true, true); !errors.As(err, &conflict) {
			t.Fatalf("purchase with auto-renew of a bundle that can't be renewed: got %v", err)
		}
		// Not purchasable any more doesn't stop renewal.
		if err := e.store.SetBundleRenewable(ctx, b.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := e.store.SetBundlePurchasable(ctx, b.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc().Renew(ctx, active.ID, &g, 100); err != nil {
			t.Fatalf("renewing doesn't need purchasable: %v", err)
		}
	})

	t.Run("renewal respects max active instances", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		g := group()
		b := e.bundle(1, 10, 0, intPtr(1))
		first := e.purchase(g, b.ID, e.today)              // the 15th to the 24th
		second := e.purchase(g, b.ID, e.today.AddDays(10)) // the 25th to July 4th
		var conflict ConflictError
		if _, err := e.svc().Renew(ctx, first.ID, &g, 100); !errors.As(err, &conflict) {
			t.Fatalf("would overlap the next instance, got %v", err)
		}
		// Once it has started, the last instance can be renewed.
		e.today = e.today.AddDays(12)
		if _, err := e.svc().Renew(ctx, second.ID, &g, 100); err != nil {
			t.Fatalf("the last instance can be renewed: %v", err)
		}
	})

	t.Run("auto-renew", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		g := group()
		b := e.bundle(1, 10, 5, nil)
		bi := e.purchaseRenewing(g, b.ID, e.today, true) // ends the 24th
		if !bi.AutoRenew {
			t.Fatal("auto-renew not stored")
		}

		// Other subtests' instances share the database, so check this one
		// rather than the counts.
		e.today = dates.New(2026, 6, 20) // 4 days before the end: not yet
		if _, _, err := e.svc().RenewDue(ctx, 3); err != nil {
			t.Fatal(err)
		}
		if !end(e.get(bi.ID)).Equal(dates.New(2026, 6, 24)) {
			t.Fatal("renewed too early")
		}
		e.today = dates.New(2026, 6, 21) // 3 days before
		if _, _, err := e.svc().RenewDue(ctx, 3); err != nil {
			t.Fatal(err)
		}
		if !end(e.get(bi.ID)).Equal(dates.New(2026, 7, 4)) {
			t.Fatalf("should be renewed: %+v", e.get(bi.ID).Subscriptions[0])
		}
		if _, _, err := e.svc().RenewDue(ctx, 3); err != nil || !end(e.get(bi.ID)).Equal(dates.New(2026, 7, 4)) {
			t.Fatalf("second run should change nothing: %v", err)
		}

		// A missed run is caught up during the grace period.
		e.today = dates.New(2026, 7, 6)
		if _, _, err := e.svc().RenewDue(ctx, 3); err != nil || !end(e.get(bi.ID)).Equal(dates.New(2026, 7, 14)) {
			t.Fatalf("should be renewed during grace: %+v %v", e.get(bi.ID).Subscriptions[0], err)
		}

		// Once the bundle can't be renewed, the renewal is skipped and
		// recorded once.
		if err := e.store.SetBundleRenewable(ctx, b.ID, false); err != nil {
			t.Fatal(err)
		}
		e.today = dates.New(2026, 7, 12)
		for i := 0; i < 2; i++ {
			if _, _, err := e.svc().RenewDue(ctx, 3); err != nil {
				t.Fatal(err)
			}
		}
		if !end(e.get(bi.ID)).Equal(dates.New(2026, 7, 14)) {
			t.Fatal("should not be renewed")
		}
		want := []persistence.EventType{persistence.EventPurchased, persistence.EventRenewed, persistence.EventRenewed, persistence.EventRenewalSkipped}
		if got := e.eventTypes(bi.ID); !sameTypes(got, want...) {
			t.Fatalf("history %v, want %v", got, want)
		}

		// Switching off is recorded; deactivating switches it off too.
		if err := e.store.SetBundleRenewable(ctx, b.ID, true); err != nil {
			t.Fatal(err)
		}
		if bi, err := e.svc().SetAutoRenew(ctx, bi.ID, &g, 100, false); err != nil || bi.AutoRenew {
			t.Fatalf("got %v %v", bi.AutoRenew, err)
		}
		if _, _, err := e.svc().RenewDue(ctx, 3); err != nil || !end(e.get(bi.ID)).Equal(dates.New(2026, 7, 14)) {
			t.Fatalf("switched off, should not be renewed: %v", err)
		}
		if _, err := e.svc().SetAutoRenew(ctx, bi.ID, &g, 100, true); err != nil {
			t.Fatal(err)
		}
		deactivated, err := e.svc().Deactivate(ctx, bi.ID, &g, 100, 0)
		if err != nil || deactivated.AutoRenew {
			t.Fatalf("deactivating should switch off auto-renew: %v %v", deactivated.AutoRenew, err)
		}
		want = append(want, persistence.EventAutoRenewDisabled, persistence.EventAutoRenewEnabled, persistence.EventDeactivated)
		if got := e.eventTypes(bi.ID); !sameTypes(got, want...) {
			t.Fatalf("history %v, want %v", got, want)
		}
	})

	t.Run("daily job cancels unneeded grace periods", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		b := e.bundle(2, 10, 30, nil)

		// needed: consumption 2, only this subscription provides it.
		needed := group()
		e.purchase(needed, b.ID, e.today.AddDays(-12))
		// covered: consumption 2, covered by a newer active subscription.
		covered := group()
		e.purchase(covered, b.ID, e.today.AddDays(-12))
		e.purchase(covered, b.ID, e.today.AddDays(-2))

		e.today = e.today.AddDays(-5) // consume while the first purchases are active
		for _, g := range []int64{needed, covered} {
			e.consume(g, "a")
			e.consume(g, "b")
		}
		e.today = e.today.AddDays(5)

		// The database is shared with the other subtests, whose unneeded grace
		// periods are cancelled too, so check the Groups rather than the count.
		if _, err := e.svc().CancelUnneededGracePeriods(ctx); err != nil {
			t.Fatal(err)
		}
		if a := e.allowance(needed); a.GracePeriod != 2 {
			t.Fatalf("needed grace period should stay: %+v", a)
		}
		if a := e.allowance(covered); a.GracePeriod != 0 || a.CancelledGracePeriod != 2 || a.Active != 2 {
			t.Fatalf("covered grace period should be cancelled: %+v", a)
		}
		if cancelled, err := e.svc().CancelUnneededGracePeriods(ctx); err != nil || cancelled != 0 {
			t.Fatalf("second run should change nothing: %d %v", cancelled, err)
		}

		// Once the needed group releases its consumption, its grace period is
		// cancelled too.
		for _, d := range []string{"a", "b"} {
			if err := e.svc().Release(ctx, consumption.ReleaseRequest{GroupID: needed, Feature: feature, Distinguisher: d}); err != nil {
				t.Fatal(err)
			}
		}
		if cancelled, err := e.svc().CancelUnneededGracePeriods(ctx); err != nil || cancelled != 1 {
			t.Fatalf("got %d %v", cancelled, err)
		}
	})
}
