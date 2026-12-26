package dates

import (
	"testing"
	"time"
)

func TestParseAndString(t *testing.T) {
	d, err := Parse("2026-02-28")
	if err != nil {
		t.Fatal(err)
	}
	if d.String() != "2026-02-28" {
		t.Fatalf("got %s", d)
	}
	if d.AddDays(1).String() != "2026-03-01" {
		t.Fatalf("got %s", d.AddDays(1))
	}
	if _, err := Parse("2026-02-30"); err == nil {
		t.Fatal("expected an error for an invalid date")
	}
}

func TestOfUsesUTC(t *testing.T) {
	// 23:30 on the 1st in UTC-5 is the 2nd in UTC.
	tz := time.FixedZone("UTC-5", -5*60*60)
	if got := Of(time.Date(2026, 1, 1, 23, 30, 0, 0, tz)); !got.Equal(New(2026, 1, 2)) {
		t.Fatalf("got %s", got)
	}
}

func TestDaysUntil(t *testing.T) {
	a := New(2026, 1, 30)
	b := New(2026, 3, 1)
	if got := a.DaysUntil(b); got != 30 {
		t.Fatalf("got %d", got)
	}
	if got := b.DaysUntil(a); got != -30 {
		t.Fatalf("got %d", got)
	}
}
