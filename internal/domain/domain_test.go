package domain

import (
	"errors"
	"testing"

	"github.com/Kaese72/subscriptions/internal/dates"
)

func d(day int) dates.Date {
	return dates.New(2026, 1, day)
}

func dp(day int) *dates.Date {
	v := d(day)
	return &v
}

// sub runs from the 10th to the 20th with a 5 day grace period (21st-25th).
func sub() Subscription {
	return Subscription{ID: 1, Feature: "f", Allowance: 2, StartDate: d(10), EndDate: d(20), GraceDays: 5}
}

func TestStatusOn(t *testing.T) {
	cases := []struct {
		name string
		s    Subscription
		day  int
		want Status
	}{
		{"before start", sub(), 9, StatusFuture},
		{"start day", sub(), 10, StatusActive},
		{"end day is inclusive", sub(), 20, StatusActive},
		{"first grace day", sub(), 21, StatusGracePeriod},
		{"last grace day", sub(), 25, StatusGracePeriod},
		{"after grace", sub(), 26, StatusExpired},
		{"no grace period", func() Subscription { s := sub(); s.GraceDays = 0; return s }(), 21, StatusExpired},
		{"day before cancellation", func() Subscription { s := sub(); s.GraceCancelledDate = dp(23); return s }(), 22, StatusGracePeriod},
		{"cancellation day", func() Subscription { s := sub(); s.GraceCancelledDate = dp(23); return s }(), 23, StatusExpired},
		{"never runs", func() Subscription { s := sub(); s.EndDate = d(9); s.GraceDays = 0; return s }(), 9, StatusExpired},
		{"never runs, on start", func() Subscription { s := sub(); s.EndDate = d(9); s.GraceDays = 0; return s }(), 10, StatusExpired},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.s.StatusOn(d(c.day)); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestCombine(t *testing.T) {
	active := sub()
	grace := sub()
	grace.ID, grace.Allowance, grace.StartDate, grace.EndDate = 2, 3, d(1), d(14)
	cancelled := sub()
	cancelled.ID, cancelled.Allowance, cancelled.StartDate, cancelled.EndDate, cancelled.GraceCancelledDate = 3, 7, d(1), d(13), dp(15)
	future := sub()
	future.ID, future.Allowance, future.StartDate, future.EndDate = 4, 11, d(20), d(30)

	got := Combine([]Subscription{active, grace, cancelled, future}, d(15))
	want := CombinedAllowance{Active: 2, GracePeriod: 3, CancelledGracePeriod: 7}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got.Total() != 5 {
		t.Fatalf("total %d", got.Total())
	}
}

func TestPlanDeactivationWhileActive(t *testing.T) {
	// Deactivated on the 15th: active until the 14th, grace may last until
	// the 25th, which is 11 days after the 14th.
	plan, changed, err := PlanDeactivation(sub(), d(15), 3)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !plan.EndDate.Equal(d(14)) || plan.GraceDays != 3 {
		t.Fatalf("got %+v", plan)
	}

	var tooLong GraceTooLongError
	_, _, err = PlanDeactivation(sub(), d(15), 12)
	if !errors.As(err, &tooLong) || tooLong.Max != 11 {
		t.Fatalf("expected GraceTooLongError with max 11, got %v", err)
	}
	if _, _, err := PlanDeactivation(sub(), d(15), 11); err != nil {
		t.Fatalf("11 days should be allowed: %v", err)
	}
}

func TestPlanDeactivationResultingStatus(t *testing.T) {
	s := sub()
	plan, _, _ := PlanDeactivation(s, d(15), 0)
	s.EndDate, s.GraceDays = plan.EndDate, plan.GraceDays
	if got := s.StatusOn(d(15)); got != StatusExpired {
		t.Fatalf("with no grace it should expire today, got %s", got)
	}

	s = sub()
	plan, _, _ = PlanDeactivation(s, d(15), 2)
	s.EndDate, s.GraceDays = plan.EndDate, plan.GraceDays
	if s.StatusOn(d(16)) != StatusGracePeriod || s.StatusOn(d(17)) != StatusExpired {
		t.Fatalf("grace should cover the 15th and 16th, got %+v", plan)
	}
}

func TestPlanDeactivationInGracePeriod(t *testing.T) {
	// On the 23rd, in grace since the 21st, grace may last until the 25th:
	// 3 days after the 22nd.
	plan, changed, err := PlanDeactivation(sub(), d(23), 1)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !plan.EndDate.Equal(d(20)) || plan.GraceDays != 3 {
		t.Fatalf("got %+v", plan)
	}
	if _, _, err := PlanDeactivation(sub(), d(23), 4); err == nil {
		t.Fatal("expected an error: grace can't be extended")
	}
}

func TestPlanDeactivationBeforeStart(t *testing.T) {
	for _, day := range []int{5, 10} {
		s := sub()
		plan, changed, err := PlanDeactivation(s, d(day), 5)
		if err != nil || !changed {
			t.Fatalf("day %d: changed=%v err=%v", day, changed, err)
		}
		s.EndDate, s.GraceDays = plan.EndDate, plan.GraceDays
		for _, check := range []int{day, 10, 15, 22} {
			if got := s.StatusOn(d(check)); got != StatusExpired {
				t.Fatalf("deactivated on %d, status on %d: %s", day, check, got)
			}
		}
	}
}

func TestPlanDeactivationExpired(t *testing.T) {
	if _, changed, err := PlanDeactivation(sub(), d(26), 0); changed || err != nil {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestMaxOverlap(t *testing.T) {
	within := Interval{Start: d(10), End: d(20)}
	others := []Interval{
		{Start: d(1), End: d(9)},   // before, ignored
		{Start: d(5), End: d(12)},  // 10-12
		{Start: d(12), End: d(15)}, // 12-15, overlaps the previous on the 12th
		{Start: d(13), End: d(25)}, // 13-20
	}
	if got := MaxOverlap(within, others); got != 2 {
		t.Fatalf("got %d", got)
	}
	// Back to back intervals don't overlap.
	if got := MaxOverlap(within, []Interval{{Start: d(1), End: d(14)}, {Start: d(15), End: d(30)}}); got != 1 {
		t.Fatalf("got %d", got)
	}
	if got := MaxOverlap(within, nil); got != 0 {
		t.Fatalf("got %d", got)
	}
}

func TestActiveInterval(t *testing.T) {
	never := sub()
	never.EndDate = d(9)
	if _, ok := ActiveInterval([]Subscription{never}); ok {
		t.Fatal("never-running subscriptions have no interval")
	}
	got, ok := ActiveInterval([]Subscription{sub(), sub()})
	if !ok || !got.Start.Equal(d(10)) || !got.End.Equal(d(20)) {
		t.Fatalf("got %+v %v", got, ok)
	}
}
