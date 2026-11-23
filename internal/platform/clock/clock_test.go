package clock

import (
	"testing"
	"time"
)

func TestTodayUsesVietnamDate(t *testing.T) {
	// 18:30 UTC on 1 Jan is already 01:30 on 2 Jan in Vietnam.
	c := Fixed(time.Date(2026, 1, 1, 18, 30, 0, 0, time.UTC))
	if got := Today(c); got != "2026-01-02" {
		t.Fatalf("got %s", got)
	}
}

func TestStartOfDay(t *testing.T) {
	got := StartOfDay(time.Date(2026, 3, 10, 20, 0, 0, 0, time.UTC))
	want := time.Date(2026, 3, 11, 0, 0, 0, 0, Location)
	if !got.Equal(want) {
		t.Fatalf("got %s want %s", got, want)
	}
	if _, off := got.Zone(); off != 7*3600 {
		t.Fatalf("offset %d", off)
	}
}
