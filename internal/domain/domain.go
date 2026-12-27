// Package domain holds the rules of the subscription system that don't need a
// database: a Subscription's status on a given day, the Combined Allowances
// of a set of Subscriptions, what deactivating does to a Subscription, and how
// many Bundle Instances overlap. See the README for the rules themselves.
package domain

import (
	"fmt"
	"sort"

	"github.com/Kaese72/subscriptions/internal/dates"
)

type Status string

const (
	StatusFuture      Status = "future"
	StatusActive      Status = "active"
	StatusGracePeriod Status = "gracePeriod"
	StatusExpired     Status = "expired"
)

// Subscription is one Feature allowance of a Group over a period of days.
// StartDate and EndDate are both inclusive. An EndDate before the StartDate
// means the Subscription never runs; that is how a Bundle Instance
// deactivated before it started is recorded.
type Subscription struct {
	ID               int64
	BundleInstanceID int64
	GroupID          int64
	Feature          string
	Allowance        int
	StartDate        dates.Date
	EndDate          dates.Date
	GraceDays        int
	// GraceCancelledDate is the first day the Subscription is no longer in
	// its Grace Period because the Grace Period was cancelled early.
	GraceCancelledDate *dates.Date
}

// GraceEnd is the last day of the Grace Period, if it isn't cancelled.
func (s Subscription) GraceEnd() dates.Date {
	return s.EndDate.AddDays(s.GraceDays)
}

func (s Subscription) neverRuns() bool {
	return s.EndDate.Before(s.StartDate)
}

func (s Subscription) inGraceWindow(d dates.Date) bool {
	return d.After(s.EndDate) && !d.After(s.GraceEnd())
}

func (s Subscription) graceCancelledBy(d dates.Date) bool {
	return s.GraceCancelledDate != nil && !d.Before(*s.GraceCancelledDate)
}

// StatusOn returns the status of the Subscription on day d.
func (s Subscription) StatusOn(d dates.Date) Status {
	switch {
	case s.neverRuns():
		return StatusExpired
	case d.Before(s.StartDate):
		return StatusFuture
	case !d.After(s.EndDate):
		return StatusActive
	case s.inGraceWindow(d) && !s.graceCancelledBy(d):
		return StatusGracePeriod
	default:
		return StatusExpired
	}
}

// CombinedAllowance is the allowance of a Group for one Feature on one day.
type CombinedAllowance struct {
	Active               int
	GracePeriod          int
	CancelledGracePeriod int
}

// Total is what the Group may consume: Grace Period allowance counts exactly
// like Active allowance.
func (c CombinedAllowance) Total() int {
	return c.Active + c.GracePeriod
}

// Combine sums the allowances of subs, which must all be of the same Feature,
// on day d.
func Combine(subs []Subscription, d dates.Date) CombinedAllowance {
	var out CombinedAllowance
	for _, s := range subs {
		switch s.StatusOn(d) {
		case StatusActive:
			out.Active += s.Allowance
		case StatusGracePeriod:
			out.GracePeriod += s.Allowance
		case StatusExpired:
			if !s.neverRuns() && s.inGraceWindow(d) && s.graceCancelledBy(d) {
				out.CancelledGracePeriod += s.Allowance
			}
		}
	}
	return out
}

// GraceTooLongError is returned when deactivating with a longer grace period
// than the current end date plus grace period allows.
type GraceTooLongError struct {
	Max int
}

func (e GraceTooLongError) Error() string {
	return fmt.Sprintf("the grace period can be at most %d days", e.Max)
}

// Deactivation is the new end date and grace period of a deactivated
// Subscription.
type Deactivation struct {
	EndDate   dates.Date
	GraceDays int
}

// PlanDeactivation works out what deactivating s on today, with a grace
// period of graceDays counted from today, does to it. changed is false when
// nothing needs to change because s has already expired.
//
//   - Not started yet (or starting today): it never runs, without a Grace
//     Period.
//   - Active or in its Grace Period: it stops being Active today (the end date
//     becomes yesterday, unless it ended earlier) and its Grace Period ends
//     graceDays days after yesterday. That may not be later than the current
//     end date (including renewals) plus grace period.
func PlanDeactivation(s Subscription, today dates.Date, graceDays int) (plan Deactivation, changed bool, err error) {
	if graceDays < 0 {
		return Deactivation{}, false, GraceTooLongError{Max: 0}
	}
	switch s.StatusOn(today) {
	case StatusExpired:
		return Deactivation{}, false, nil
	case StatusFuture:
		return Deactivation{EndDate: s.StartDate.AddDays(-1), GraceDays: 0}, true, nil
	}
	if !today.After(s.StartDate) {
		return Deactivation{EndDate: s.StartDate.AddDays(-1), GraceDays: 0}, true, nil
	}
	yesterday := today.AddDays(-1)
	max := yesterday.DaysUntil(s.GraceEnd())
	if graceDays > max {
		return Deactivation{}, false, GraceTooLongError{Max: max}
	}
	end := s.EndDate
	if yesterday.Before(end) {
		end = yesterday
	}
	return Deactivation{EndDate: end, GraceDays: end.DaysUntil(yesterday) + graceDays}, true, nil
}

// Interval is a range of days, both ends inclusive.
type Interval struct {
	Start dates.Date
	End   dates.Date
}

// MaxOverlap returns the largest number of intervals in others that cover
// the same day within within.
func MaxOverlap(within Interval, others []Interval) int {
	type event struct {
		day   dates.Date
		delta int
	}
	var events []event
	for _, o := range others {
		start, end := o.Start, o.End
		if start.Before(within.Start) {
			start = within.Start
		}
		if end.After(within.End) {
			end = within.End
		}
		if end.Before(start) {
			continue
		}
		events = append(events, event{day: start, delta: 1}, event{day: end.AddDays(1), delta: -1})
	}
	// Ends are exclusive here (the day after the last day), so on the same
	// day an end is counted before a start.
	sort.Slice(events, func(i, j int) bool {
		if events[i].day.Equal(events[j].day) {
			return events[i].delta < events[j].delta
		}
		return events[i].day.Before(events[j].day)
	})
	current, max := 0, 0
	for _, e := range events {
		current += e.delta
		if current > max {
			max = current
		}
	}
	return max
}

// ActiveInterval returns the days the Subscriptions of a Bundle Instance are
// Active. They share their dates, since they are created and deactivated
// together. ok is false if they never run.
func ActiveInterval(subs []Subscription) (interval Interval, ok bool) {
	for _, s := range subs {
		if s.neverRuns() {
			continue
		}
		if !ok || s.StartDate.Before(interval.Start) {
			interval.Start = s.StartDate
		}
		if !ok || s.EndDate.After(interval.End) {
			interval.End = s.EndDate
		}
		ok = true
	}
	return interval, ok
}

// InstanceStatus summarises the statuses of the Subscriptions of a Bundle
// Instance on day d: the most "alive" one wins.
func InstanceStatus(subs []Subscription, d dates.Date) Status {
	rank := map[Status]int{StatusExpired: 0, StatusFuture: 1, StatusGracePeriod: 2, StatusActive: 3}
	best := StatusExpired
	for _, s := range subs {
		if st := s.StatusOn(d); rank[st] > rank[best] {
			best = st
		}
	}
	return best
}
