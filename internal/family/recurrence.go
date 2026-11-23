package family

import (
	"sort"
	"time"

	"family-hub/internal/platform/clock"
)

// Occurrence is one appearance of an event on the calendar.
type Occurrence struct {
	EventID   string `json:"eventId"`
	Name      string `json:"name"`
	Date      string `json:"date"`
	Time      string `json:"time,omitempty"`
	Yearly    bool   `json:"yearly"`
	Remind    bool   `json:"remind"`
	DaysUntil int    `json:"daysUntil"`
	// FirstDate and Version let the app edit or delete the whole series
	// (DASH-5.3) with PUT /v1/events/{id}.
	FirstDate string `json:"firstDate"`
	Version   int64  `json:"version"`
}

// parseDate reads YYYY-MM-DD as a Vietnamese calendar day.
func parseDate(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(clock.DateLayout, s, clock.Location)
	return t, err == nil
}

func isLeap(y int) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

// onYear returns the event's day in year y. 29/2 falls on 28/2 in years that
// are not leap years (DASH-5.2).
func onYear(start time.Time, y int) time.Time {
	m, d := start.Month(), start.Day()
	if m == time.February && d == 29 && !isLeap(y) {
		d = 28
	}
	return time.Date(y, m, d, 0, 0, 0, 0, clock.Location)
}

// daysBetween counts calendar days from a to b (both at local midnight).
func daysBetween(a, b time.Time) int {
	// Vietnam has no DST, but rounding keeps this exact anyway.
	return int(b.Sub(a).Round(24*time.Hour) / (24 * time.Hour))
}

// Expand lists every occurrence of events between from and to (inclusive),
// sorted by date, then time, then name. A yearly event repeats every year
// from its first date on; edits and deletes apply to the whole series
// because there is only one stored item (DASH-5.3).
func Expand(events []Event, from, to, today time.Time) []Occurrence {
	var out []Occurrence
	add := func(e Event, day time.Time) {
		out = append(out, Occurrence{
			EventID: e.ID, Name: e.Name, Date: day.Format(clock.DateLayout), Time: e.Time,
			Yearly: e.Yearly, Remind: e.Remind, DaysUntil: daysBetween(today, day),
			FirstDate: e.Date, Version: e.Version,
		})
	}
	for _, e := range events {
		start, ok := parseDate(e.Date)
		if !ok {
			continue
		}
		if !e.Yearly {
			if !start.Before(from) && !start.After(to) {
				add(e, start)
			}
			continue
		}
		for y := from.Year(); y <= to.Year(); y++ {
			day := onYear(start, y)
			if day.Before(start) || day.Before(from) || day.After(to) {
				continue
			}
			add(e, day)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		if out[i].Time != out[j].Time {
			return out[i].Time < out[j].Time
		}
		return out[i].Name < out[j].Name
	})
	return out
}
