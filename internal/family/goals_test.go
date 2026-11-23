package family

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
)

func (h *harness) photo(t *testing.T, who authctx.Identity) string {
	t.Helper()
	r := h.do(t, who, "POST", "/v1/goals/photos", nil)
	if r.Status != 201 {
		t.Fatalf("photo slot: %d %s", r.Status, r.Body)
	}
	body := r.JSON(t)
	key := body["photoKey"].(string)
	up := body["upload"].(map[string]any)
	fields := up["fields"].(map[string]any)
	if !strings.HasPrefix(key, "dreams/") || fields["key"] != key || fields["Content-Type"] != "image/jpeg" {
		t.Fatalf("upload slot: %v", body)
	}
	h.media.MarkUploaded(key)
	return key
}

func (h *harness) goal(t *testing.T, who authctx.Identity, amount int64, month string) map[string]any {
	t.Helper()
	r := h.do(t, who, "POST", "/v1/goals", map[string]any{
		"id": uuid.NewString(), "name": "Đi Thái Lan", "amount": amount, "targetMonth": month, "photoKey": h.photo(t, who),
	})
	if r.Status != 201 {
		t.Fatalf("create goal: %d %s", r.Status, r.Body)
	}
	return r.JSON(t)
}

func (h *harness) give(t *testing.T, who authctx.Identity, goalID string, amount int64) map[string]any {
	t.Helper()
	r := h.do(t, who, "POST", "/v1/goals/"+goalID+"/contributions", map[string]any{"id": uuid.NewString(), "amount": amount})
	if r.Status != 201 {
		t.Fatalf("contribute: %d %s", r.Status, r.Body)
	}
	return r.JSON(t)
}

// GOAL-1.1/1.2: name, amount > 0, month not before this month, photo.
func TestGOAL11_Validation(t *testing.T) {
	h := newHarness(t)
	key := h.photo(t, di)
	base := func() map[string]any {
		return map[string]any{"id": uuid.NewString(), "name": "Đi Thái Lan", "amount": 50_000_000, "targetMonth": "2027-03", "photoKey": key}
	}
	cases := map[string]func(m map[string]any){
		"empty name":   func(m map[string]any) { m["name"] = "  " },
		"zero amount":  func(m map[string]any) { m["amount"] = 0 },
		"past month":   func(m map[string]any) { m["targetMonth"] = "2026-10" },
		"bad month":    func(m map[string]any) { m["targetMonth"] = "2027-13" },
		"no photo":     func(m map[string]any) { m["photoKey"] = "" },
		"foreign key":  func(m map[string]any) { m["photoKey"] = "other/x.jpg" },
		"not uploaded": func(m map[string]any) { m["photoKey"] = "dreams/never.jpg" },
		"bad id":       func(m map[string]any) { m["id"] = "x" },
	}
	for name, mutate := range cases {
		m := base()
		mutate(m)
		if r := h.do(t, di, "POST", "/v1/goals", m); r.Status != 400 {
			t.Errorf("%s: want 400, got %d %s", name, r.Status, r.Body)
		}
	}
	// This month is allowed.
	m := base()
	m["targetMonth"] = "2026-11"
	if r := h.do(t, di, "POST", "/v1/goals", m); r.Status != 201 {
		t.Fatalf("this month: %d %s", r.Status, r.Body)
	}
}

// GOAL-1.3, GOAL-2.1, GOAL-2.2, GOAL-2.4 with the UAC's numbers.
func TestGOAL_ProgressSuggestionMilestones(t *testing.T) {
	h := newHarness(t)
	g := h.goal(t, di, 50_000_000, "2027-03")
	id := g["id"].(string)
	if g["percent"].(float64) != 0 || g["monthsLeft"].(float64) != 4 || g["photoUrl"] == nil {
		t.Fatalf("new goal: %v", g)
	}
	h.give(t, di, id, 10_000_000)
	h.give(t, mom, id, 3_500_000) // any member can give
	got := h.give(t, di, id, 5_000_000)
	if got["saved"].(float64) != 18_500_000 || got["percent"].(float64) != 37 {
		t.Fatalf("saved/percent: %v", got)
	}
	// (50.000.000 − 18.500.000) / 4 = 7.875.000
	if got["monthlySuggestion"].(float64) != 7_875_000 {
		t.Fatalf("suggestion: %v", got["monthlySuggestion"])
	}
	ms := got["milestones"].([]any)
	if !ms[0].(map[string]any)["reached"].(bool) || ms[1].(map[string]any)["reached"].(bool) {
		t.Fatalf("milestones: %v", ms)
	}
	// Over 100 %: shown as 100 %, every milestone reached.
	got = h.give(t, di, id, 40_000_000)
	if got["percent"].(float64) != 100 || got["monthlySuggestion"].(float64) != 0 {
		t.Fatalf("capped: %v", got)
	}
	for _, m := range got["milestones"].([]any) {
		if !m.(map[string]any)["reached"].(bool) {
			t.Fatal("all milestones must be reached")
		}
	}
	// GOAL-2.4: past the month → overdue, no month count.
	h.clock.t = time.Date(2027, 4, 2, 9, 0, 0, 0, clock.Location)
	r := h.do(t, di, "GET", "/v1/goals/"+id, nil).JSON(t)
	if r["overdue"] != true || r["monthsLeft"].(float64) != 0 {
		t.Fatalf("overdue: %v", r)
	}
}

// GOAL-2.3: history newest first, amount and day only, no person.
func TestGOAL23_HistoryHasNoNames(t *testing.T) {
	h := newHarness(t)
	id := h.goal(t, di, 50_000_000, "2027-03")["id"].(string)
	h.give(t, di, id, 10_000_000)
	h.clock.t = h.clock.t.Add(48 * time.Hour)
	h.give(t, mom, id, 5_000_000)
	r := h.do(t, mom, "GET", "/v1/goals/"+id, nil)
	if r.Status != 200 {
		t.Fatalf("get: %d", r.Status)
	}
	for _, leak := range []string{di.UserID, mom.UserID, "createdBy", "userId"} {
		if strings.Contains(r.Body, leak) {
			t.Fatalf("history leaks who gave: %s", leak)
		}
	}
	list := r.JSON(t)["contributions"].([]any)
	first := list[0].(map[string]any)
	if len(list) != 2 || first["amount"].(float64) != 5_000_000 || first["date"] != "2026-11-24" {
		t.Fatalf("history order: %v", list)
	}
}

func TestGOAL21_ResendCountsOnce(t *testing.T) {
	h := newHarness(t)
	id := h.goal(t, di, 1_000_000, "2027-01")["id"].(string)
	body := map[string]any{"id": uuid.NewString(), "amount": 100_000}
	h.do(t, di, "POST", "/v1/goals/"+id+"/contributions", body)
	again := h.do(t, di, "POST", "/v1/goals/"+id+"/contributions", body)
	if again.Status != 200 || again.JSON(t)["saved"].(float64) != 100_000 {
		t.Fatalf("resend: %d %s", again.Status, again.Body)
	}
	if r := h.do(t, di, "POST", "/v1/goals/"+id+"/contributions", map[string]any{"id": uuid.NewString(), "amount": 0}); r.Status != 400 {
		t.Fatalf("zero amount: %d", r.Status)
	}
}

// S7 and PO gap #6: lists are per family, the nearest running goal first.
func TestGoalsIsolationAndOrder(t *testing.T) {
	h := newHarness(t)
	later := h.goal(t, di, 1_000_000, "2027-06")["id"].(string)
	sooner := h.goal(t, di, 1_000_000, "2027-02")["id"].(string)
	items := h.do(t, mom, "GET", "/v1/goals", nil).JSON(t)["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["id"] != sooner || items[1].(map[string]any)["id"] != later {
		t.Fatalf("order: %v", items)
	}
	if got := h.do(t, bob, "GET", "/v1/goals", nil).JSON(t)["items"].([]any); len(got) != 0 {
		t.Fatal("goals leaked to another family")
	}
	if r := h.do(t, bob, "GET", "/v1/goals/"+sooner, nil); r.Status != 404 {
		t.Fatalf("other family read: %d", r.Status)
	}
	if r := h.do(t, bob, "POST", "/v1/goals/"+sooner+"/contributions", map[string]any{"id": uuid.NewString(), "amount": 1}); r.Status != 404 {
		t.Fatalf("other family contribute: %d", r.Status)
	}
}
