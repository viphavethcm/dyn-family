package personality

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"family-hub/internal/platform/authctx"
)

func TestNextStepFollowsTheRuleTable(t *testing.T) {
	cases := []struct {
		step   int
		result string
		want   int
	}{
		{0, resultGood, 2},  // new + Đã thuộc → 3 days
		{0, resultAgain, 1}, // new + Chưa thuộc → 1 day
		{1, resultGood, 2},
		{5, resultGood, 6},
		{7, resultGood, 7}, // capped at step 7
		{6, resultAgain, 1},
	}
	for _, c := range cases {
		if got := nextStep(c.step, c.result); got != c.want {
			t.Errorf("nextStep(%d, %s) = %d, want %d", c.step, c.result, got, c.want)
		}
	}
	want := []int{0, 1, 3, 7, 14, 30, 60, 120}
	for i, d := range want {
		if intervals[i] != d {
			t.Fatalf("interval %d = %d, want %d", i, intervals[i], d)
		}
	}
}

func (h *harness) review(t *testing.T, who authctx.Identity, id, cardID, result string, at time.Time, status int) map[string]any {
	t.Helper()
	return h.must(t, h.do(t, who, "POST", "/v1/reviews", map[string]any{
		"id": id, "cardId": cardID, "result": result, "reviewedAt": at.Format(time.RFC3339),
	}), status)
}

// REV-1.4, REV-1.6, REV-2.1..2.3, BE-09.
func TestReviewScheduleUndoAndHistory(t *testing.T) {
	h := newHarness(t)
	topic := h.topic(t, di, "Java")
	note := h.note(t, di, topic, "17. @Transactional")
	card := h.card(t, di, note, "Proxy là gì?")["id"].(string)
	at := h.clock.Now() // 22/11/2026 09:00 VN
	h.clock.t = at.Add(3 * time.Hour)

	r1 := uuid.NewString()
	got := h.review(t, di, r1, card, "good", at, 201)
	if got["step"].(float64) != 2 || got["nextReviewDate"] != "2026-11-25" || got["status"] != "learning" {
		t.Fatalf("new + good must be step 2, +3 days: %v", got)
	}
	if got["version"].(float64) != 1 {
		t.Fatal("a review must not change the text version")
	}
	if got["firstReviewedAt"] == nil || got["lastReviewId"] != r1 {
		t.Fatalf("first review / last review id missing: %v", got)
	}

	// Same review again (retry after a lost response): not graded twice.
	again := h.review(t, di, r1, card, "good", at, 200)
	if again["step"].(float64) != 2 {
		t.Fatalf("replay graded twice: %v", again)
	}

	r2 := uuid.NewString()
	got = h.review(t, di, r2, card, "good", at.Add(time.Hour), 201)
	if got["step"].(float64) != 3 || got["nextReviewDate"] != "2026-11-29" {
		t.Fatalf("old + good must go up one step: %v", got)
	}

	// Only the latest grade can be undone.
	h.must(t, h.do(t, di, "DELETE", "/v1/reviews/"+r1, nil), 409)
	undone := h.must(t, h.do(t, di, "DELETE", "/v1/reviews/"+r2, nil), 200)
	if undone["step"].(float64) != 2 || undone["nextReviewDate"] != "2026-11-25" || undone["lastReviewId"] != r1 {
		t.Fatalf("undo must restore the previous schedule: %v", undone)
	}

	hist := h.must(t, h.do(t, di, "GET", "/v1/review/history", nil), 200)
	days := hist["days"].([]any)
	if hist["today"] != "2026-11-22" || len(days) != 1 {
		t.Fatalf("history: %v", hist)
	}
	d := days[0].(map[string]any)
	if d["date"] != "2026-11-22" || d["count"].(float64) != 1 || d["good"].(float64) != 1 {
		t.Fatalf("day count after undo: %v", d)
	}

	// Chưa thuộc sends any card back to step 1.
	got = h.review(t, di, uuid.NewString(), card, "again", at.Add(2*time.Hour), 201)
	if got["step"].(float64) != 1 || got["nextReviewDate"] != "2026-11-23" {
		t.Fatalf("again → step 1: %v", got)
	}
}

func TestReviewDayIsVietnamTime(t *testing.T) {
	h := newHarness(t)
	topic := h.topic(t, di, "Java")
	card := h.card(t, di, h.note(t, di, topic, "N"), "Q")["id"].(string)
	// 23:30 UTC on 21/11 is 06:30 on 22/11 in Vietnam.
	at := time.Date(2026, 11, 21, 23, 30, 0, 0, time.UTC)
	got := h.review(t, di, uuid.NewString(), card, "again", at, 201)
	if got["nextReviewDate"] != "2026-11-23" {
		t.Fatalf("day must be the Vietnam day: %v", got)
	}
}

func TestReviewValidationAndIsolation(t *testing.T) {
	h := newHarness(t)
	topic := h.topic(t, di, "Java")
	card := h.card(t, di, h.note(t, di, topic, "N"), "Q")["id"].(string)
	now := h.clock.Now()
	h.review(t, di, "not-a-uuid", card, "good", now, 400)
	h.review(t, di, uuid.NewString(), card, "maybe", now, 400)
	h.review(t, di, uuid.NewString(), card, "good", now.Add(time.Hour), 400) // future
	h.review(t, di, uuid.NewString(), card, "good", now.AddDate(0, 0, -31), 400)
	// S7: nobody else can grade or undo Di's card, even in the same family.
	h.review(t, wife, uuid.NewString(), card, "good", now, 404)
	h.review(t, bob, uuid.NewString(), card, "good", now, 404)
	r := uuid.NewString()
	h.review(t, di, r, card, "good", now, 201)
	h.must(t, h.do(t, wife, "DELETE", "/v1/reviews/"+r, nil), 404)
	hist := h.must(t, h.do(t, wife, "GET", "/v1/review/history", nil), 200)
	if len(hist["days"].([]any)) != 0 {
		t.Fatal("history leaked across users")
	}
}
