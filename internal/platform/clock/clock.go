// Package clock centralises time so every date boundary uses Asia/Ho_Chi_Minh (DoD).
package clock

import (
	"time"
	_ "time/tzdata" // the Lambda runtime image is not guaranteed to ship zoneinfo
)

// Location is the only time zone used for calendar dates.
var Location = mustLoad("Asia/Ho_Chi_Minh")

// DateLayout is the wire format for calendar dates.
const DateLayout = "2006-01-02"

// Clock is injected so tests control "now".
type Clock interface{ Now() time.Time }

// System is the real clock, always expressed in Location.
type System struct{}

func (System) Now() time.Time { return time.Now().In(Location) }

// Fixed returns a clock frozen at t.
type Fixed time.Time

func (f Fixed) Now() time.Time { return time.Time(f).In(Location) }

// Today returns the calendar date of t in Asia/Ho_Chi_Minh.
func Today(c Clock) string { return c.Now().In(Location).Format(DateLayout) }

// StartOfDay returns 00:00 of t's Vietnamese calendar day.
func StartOfDay(t time.Time) time.Time {
	v := t.In(Location)
	return time.Date(v.Year(), v.Month(), v.Day(), 0, 0, 0, 0, Location)
}

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}
