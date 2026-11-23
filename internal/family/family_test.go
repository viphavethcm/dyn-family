package family

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/media"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
	"family-hub/internal/platform/web/webtest"
)

var (
	di  = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin}
	mom = authctx.Identity{UserID: "33333333-3333-4333-8333-333333333333", FamilyID: di.FamilyID, Role: authctx.RoleMember}
	bob = authctx.Identity{UserID: "22222222-2222-4222-8222-222222222222", FamilyID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", Role: authctx.RoleAdmin}
)

type movable struct{ t time.Time }

func (m *movable) Now() time.Time { return m.t }

type noQuotes struct{}

func (noQuotes) JSON(context.Context, string, any) bool { return false }

type harness struct {
	engine *gin.Engine
	clock  *movable
	media  *media.Memory
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	clk := &movable{t: time.Date(2026, 11, 22, 9, 0, 0, 0, clock.Location)}
	log := logx.New(&bytes.Buffer{}, slog.LevelDebug)
	r := web.New(log)
	photos := media.NewMemory()
	NewService(idempotency.Options{
		Store: store.NewMemory(), Clock: clk, Log: log,
		TTL: func(context.Context) time.Duration { return time.Hour },
	}, noQuotes{}, photos).Register(r)
	return &harness{engine: r, clock: clk, media: photos}
}

func (h *harness) do(t *testing.T, who authctx.Identity, method, path string, body any) webtest.Response {
	t.Helper()
	headers := map[string]string{}
	if method == "POST" || method == "PUT" || method == "DELETE" {
		headers["idempotency-key"] = uuid.NewString()
	}
	raw := ""
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	return webtest.Do(t, h.engine, webtest.Request{Method: method, Path: path, Headers: headers, Body: raw, Identity: &who})
}

func (h *harness) create(t *testing.T, who authctx.Identity, id, name, date string, yearly, remind bool) {
	t.Helper()
	r := h.do(t, who, "POST", "/v1/events", map[string]any{"id": id, "name": name, "date": date, "yearly": yearly, "remind": remind})
	if r.Status != 201 {
		t.Fatalf("create %s: %d %s", name, r.Status, r.Body)
	}
}

type occList struct {
	From, To string
	Items    []Occurrence
}

func (h *harness) list(t *testing.T, who authctx.Identity, query string) occList {
	t.Helper()
	r := h.do(t, who, "GET", "/v1/events"+query, nil)
	var out occList
	if r.Status != 200 || json.Unmarshal([]byte(r.Body), &out) != nil {
		t.Fatalf("list: %d %s", r.Status, r.Body)
	}
	return out
}

const (
	momBirthday = "9c8b7a6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	checkup     = "6b1f0c3e-2a4d-4e5f-8a9b-0c1d2e3f4a5b"
	leapDay     = "4d3c2b1a-0f9e-4d8c-8b7a-6f5e4d3c2b1a"
)

func TestDASH52_YearlyExpansionAndLeapDay(t *testing.T) {
	d := func(s string) time.Time { v, _ := parseDate(s); return v }
	events := []Event{
		{ID: "a", Name: "Sinh nhật mẹ", Date: "1965-11-22", Yearly: true},
		{ID: "b", Name: "Sinh nhật 29/2", Date: "2024-02-29", Yearly: true},
		{ID: "c", Name: "Khám", Date: "2026-11-03"},
		{ID: "d", Name: "Tương lai", Date: "2027-05-01", Yearly: true},
	}
	got := Expand(events, d("2026-01-01"), d("2028-12-31"), d("2026-11-22"))
	dates := map[string][]string{}
	for _, o := range got {
		dates[o.EventID] = append(dates[o.EventID], o.Date)
	}
	if want := []string{"2026-11-22", "2027-11-22", "2028-11-22"}; !equal(dates["a"], want) {
		t.Errorf("yearly: %v", dates["a"])
	}
	if want := []string{"2026-02-28", "2027-02-28", "2028-02-29"}; !equal(dates["b"], want) {
		t.Errorf("29/2 must fall on 28/2 in non-leap years: %v", dates["b"])
	}
	if want := []string{"2026-11-03"}; !equal(dates["c"], want) {
		t.Errorf("one-off: %v", dates["c"])
	}
	if want := []string{"2027-05-01", "2028-05-01"}; !equal(dates["d"], want) {
		t.Errorf("no occurrence before the first date: %v", dates["d"])
	}
	for _, o := range got {
		if o.EventID == "a" && o.Date == "2026-11-22" && o.DaysUntil != 0 {
			t.Errorf("daysUntil today = %d", o.DaysUntil)
		}
	}
}

func TestDASH31_MonthAndThirtyDays(t *testing.T) {
	h := newHarness(t)
	h.create(t, di, momBirthday, "Sinh nhật mẹ", "1965-11-22", true, true)
	h.create(t, di, checkup, "Ba khám định kỳ", "2026-11-03", false, true)
	h.create(t, di, leapDay, "Giáng sinh", "2026-12-25", false, false)

	month := h.list(t, di, "?month=2026-11")
	if month.From != "2026-11-01" || month.To != "2026-11-30" || len(month.Items) != 2 {
		t.Fatalf("month: %+v", month)
	}
	if month.Items[0].Name != "Ba khám định kỳ" || month.Items[0].DaysUntil != -19 {
		t.Fatalf("sorted by date with countdown: %+v", month.Items)
	}
	next30 := h.list(t, di, "") // today 22/11 → 22/12: birthday only (Christmas is day 33)
	if len(next30.Items) != 1 || next30.Items[0].Name != "Sinh nhật mẹ" {
		t.Fatalf("30 days: %+v", next30.Items)
	}
	for _, q := range []string{"?month=2026-13", "?from=x", "?from=2026-11-01&days=0", "?from=2026-11-01&days=63"} {
		if r := h.do(t, di, "GET", "/v1/events"+q, nil); r.Status != 400 {
			t.Errorf("%s: %d", q, r.Status)
		}
	}
}

func TestDASH41_RemindersFromEightOClockForEveryMember(t *testing.T) {
	h := newHarness(t)
	h.create(t, di, momBirthday, "Sinh nhật mẹ", "1965-11-22", true, true)
	h.create(t, di, checkup, "Không nhắc", "2026-11-22", false, false) // DASH-4.2

	type home struct {
		Date      string
		Reminders []Occurrence
		Next      *Occurrence
	}
	get := func(who authctx.Identity) home {
		r := h.do(t, who, "GET", "/v1/home/today", nil)
		var out home
		if r.Status != 200 || json.Unmarshal([]byte(r.Body), &out) != nil {
			t.Fatalf("home: %d %s", r.Status, r.Body)
		}
		return out
	}
	h.clock.t = time.Date(2026, 11, 22, 7, 59, 0, 0, clock.Location)
	if got := get(di); len(got.Reminders) != 0 || got.Next == nil || got.Next.DaysUntil != 0 {
		t.Fatalf("before 08:00: %+v", got)
	}
	h.clock.t = time.Date(2026, 11, 22, 8, 0, 0, 0, clock.Location)
	got := get(mom) // created by Di, visible to Mom
	if len(got.Reminders) != 1 || got.Reminders[0].Name != "Sinh nhật mẹ" || got.Date != "2026-11-22" {
		t.Fatalf("from 08:00 for every member: %+v", got)
	}
	h.clock.t = time.Date(2026, 11, 23, 9, 0, 0, 0, clock.Location)
	if got := get(di); len(got.Reminders) != 0 || got.Next.DaysUntil != 364 {
		t.Fatalf("next day: %+v", got)
	}
}

func TestDASH33_ReplaySameKeyDoesNotDuplicate(t *testing.T) {
	h := newHarness(t)
	body := map[string]any{"id": momBirthday, "name": "Sinh nhật mẹ", "date": "1965-11-22", "yearly": true}
	send := func() webtest.Response {
		raw, _ := json.Marshal(body)
		return webtest.Do(t, h.engine, webtest.Request{Method: "POST", Path: "/v1/events", Headers: map[string]string{"idempotency-key": "offline-key-0001"}, Body: string(raw), Identity: &di})
	}
	if a, b := send(), send(); a.Status != 201 || b.Status != 201 || b.Headers[idempotency.ReplayedHeader] != "true" {
		t.Fatalf("replay: %d %d", a.Status, b.Status)
	}
	if n := len(h.list(t, di, "?month=2026-11").Items); n != 1 {
		t.Fatalf("duplicated: %d", n)
	}
	// Same id under a new key is a conflict, not a second event.
	if r := h.do(t, di, "POST", "/v1/events", body); r.Status != 409 || r.Code(t) != "ID_CONFLICT" {
		t.Fatalf("id conflict: %d %s", r.Status, r.Body)
	}
}

func TestDASH53_EditAndDeleteWholeSeries(t *testing.T) {
	h := newHarness(t)
	h.create(t, di, momBirthday, "Sinh nhật mẹ", "1965-11-22", true, true)
	r := h.do(t, mom, "PUT", "/v1/events/"+momBirthday, map[string]any{"version": 1, "name": "SN mẹ", "date": "1965-11-23", "yearly": true, "remind": false})
	if r.Status != 200 {
		t.Fatalf("update: %d %s", r.Status, r.Body)
	}
	all := h.list(t, di, "?month=2027-11")
	if len(all.Items) != 1 || all.Items[0].Date != "2027-11-23" || all.Items[0].Name != "SN mẹ" {
		t.Fatalf("whole series moved: %+v", all.Items)
	}
	// The occurrence carries what the app needs to edit the series.
	if all.Items[0].FirstDate != "1965-11-23" || all.Items[0].Version != 2 {
		t.Fatalf("firstDate/version: %+v", all.Items[0])
	}
	stale := h.do(t, di, "PUT", "/v1/events/"+momBirthday, map[string]any{"version": 1, "name": "x", "date": "1965-11-22"})
	if stale.Status != 409 || stale.Code(t) != "VERSION_CONFLICT" || stale.JSON(t)["current"] == nil {
		t.Fatalf("stale: %d %s", stale.Status, stale.Body)
	}
	if r := h.do(t, di, "DELETE", "/v1/events/"+momBirthday, nil); r.Status != 204 {
		t.Fatalf("delete: %d", r.Status)
	}
	if n := len(h.list(t, di, "?month=2027-11").Items); n != 0 {
		t.Fatal("series must be gone")
	}
	if r := h.do(t, di, "DELETE", "/v1/events/"+momBirthday, nil); r.Status != 404 {
		t.Fatalf("second delete: %d", r.Status)
	}
}

// S7: family B cannot see, edit, delete or count family A's events.
func TestS7_EventsIsolatedByFamily(t *testing.T) {
	h := newHarness(t)
	h.create(t, di, momBirthday, "Sinh nhật mẹ", "1965-11-22", true, true)
	if n := len(h.list(t, bob, "?month=2026-11").Items); n != 0 {
		t.Fatalf("B sees A's events: %d", n)
	}
	if r := h.do(t, bob, "PUT", "/v1/events/"+momBirthday, map[string]any{"version": 1, "name": "hack", "date": "2026-01-01"}); r.Status != 404 {
		t.Fatalf("B edits A: %d", r.Status)
	}
	if r := h.do(t, bob, "DELETE", "/v1/events/"+momBirthday, nil); r.Status != 404 {
		t.Fatalf("B deletes A: %d", r.Status)
	}
	if n := len(h.list(t, di, "?month=2026-11").Items); n != 1 {
		t.Fatal("A's event must survive")
	}
}

func TestEventValidation(t *testing.T) {
	h := newHarness(t)
	long := ""
	for i := 0; i < 61; i++ {
		long += "a"
	}
	for _, body := range []map[string]any{
		{"id": "not-uuid", "name": "x", "date": "2026-11-22"},
		{"id": momBirthday, "name": "  ", "date": "2026-11-22"},
		{"id": momBirthday, "name": long, "date": "2026-11-22"},
		{"id": momBirthday, "name": "x", "date": "2026-02-30"},
		{"id": momBirthday, "name": "x", "date": "2026-11-22", "time": "25:00"},
		{"id": momBirthday, "name": "x", "date": "2026-11-22", "familyId": bob.FamilyID},
	} {
		if r := h.do(t, di, "POST", "/v1/events", body); r.Status != 400 {
			t.Errorf("%v: %d %s", body, r.Status, r.Body)
		}
	}
}

func TestBE12_QuotesSeedAndOverride(t *testing.T) {
	items, v1 := Quotes(context.Background(), noQuotes{})
	if len(items) < 30 {
		t.Fatalf("BE-12 needs at least 30 quotes, got %d", len(items))
	}
	seen := map[string]bool{}
	for _, q := range items {
		if seen[q.Text] {
			t.Fatalf("duplicate quote %q", q.Text)
		}
		seen[q.Text] = true
	}
	over, v2 := Quotes(context.Background(), overrideQuotes{"Một", "Hai"})
	if len(over) != 2 || v1 == v2 {
		t.Fatalf("override: %v %s %s", over, v1, v2)
	}
	h := newHarness(t)
	r := h.do(t, di, "GET", "/v1/quotes", nil)
	if r.Status != 200 || r.JSON(t)["version"] != v1 {
		t.Fatalf("endpoint: %d %s", r.Status, r.Body)
	}
}

type overrideQuotes []string

func (o overrideQuotes) JSON(_ context.Context, key string, out any) bool {
	if key != KeyQuotes {
		return false
	}
	*(out.(*[]string)) = o
	return true
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
