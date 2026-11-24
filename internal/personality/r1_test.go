package personality

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"family-hub/internal/platform/clock"
)

func (h *harness) topicWith(t *testing.T, name string, extra map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{"id": uuid.NewString(), "name": name}
	for k, v := range extra {
		body[k] = v
	}
	return h.must(t, h.do(t, di, "POST", "/v1/topics", body), 201)
}

func (h *harness) topicCard(t *testing.T, topicID string, noteID any, front string) map[string]any {
	t.Helper()
	body := map[string]any{"id": uuid.NewString(), "front": front, "whatToDo": "a", "noteId": noteID}
	return h.must(t, h.do(t, di, "POST", "/v1/topics/"+topicID+"/cards", body), 201)
}

func (h *harness) topicByID(t *testing.T, id string) map[string]any {
	t.Helper()
	for _, x := range h.must(t, h.do(t, di, "GET", "/v1/topics", nil), 200)["items"].([]any) {
		if m := x.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("topic %s not listed", id)
	return nil
}

// R1-20.1/20.2/20.3: colours and icons, defaults in turn, counts.
func TestR120_TopicColorIconAndCounts(t *testing.T) {
	h := newHarness(t)
	a := h.topicWith(t, "Java", nil)
	b := h.topicWith(t, "DB", nil)
	c := h.topicWith(t, "Go", map[string]any{"color": "hong", "icon": "code"})
	if a["color"] != "xoai" || b["color"] != "dao" || a["icon"] != "book" || c["color"] != "hong" || c["icon"] != "code" {
		t.Fatalf("defaults: %v %v %v", a, b, c)
	}
	h.must(t, h.do(t, di, "POST", "/v1/topics", map[string]any{"id": uuid.NewString(), "name": "X", "color": "red"}), 400)
	h.must(t, h.do(t, di, "POST", "/v1/topics", map[string]any{"id": uuid.NewString(), "name": "Y", "icon": "cat"}), 400)

	java := a["id"].(string)
	h.note(t, di, java, "N1")
	h.topicCard(t, java, nil, "Q1")
	got := h.topicByID(t, java)
	if got["noteCount"] != float64(1) || got["cardCount"] != float64(1) || got["reviewCount"] != float64(1) {
		t.Fatalf("counts: %v", got)
	}
}

// R1-21.1..21.5: overview = queue; per-topic queue = its count; new cap.
func TestR121_OverviewMatchesQueueAndCap(t *testing.T) {
	h := newHarness(t)
	java := h.topicWith(t, "Java", nil)["id"].(string)
	db := h.topicWith(t, "DB", nil)["id"].(string)
	for i := 0; i < 8; i++ {
		h.topicCard(t, java, nil, fmt.Sprintf("J%d", i))
		h.clock.t = h.clock.t.Add(time.Second)
		h.topicCard(t, db, nil, fmt.Sprintf("D%d", i))
		h.clock.t = h.clock.t.Add(time.Second)
	}
	ov := h.must(t, h.do(t, di, "GET", "/v1/review/overview", nil), 200)
	q := h.must(t, h.do(t, di, "GET", "/v1/review/queue", nil), 200)
	if ov["totalToReview"] != float64(10) || q["total"] != float64(10) {
		t.Fatalf("16 new cards, cap 10: overview %v, queue %v", ov["totalToReview"], q["total"])
	}
	for _, x := range ov["topics"].([]any) {
		tr := x.(map[string]any)
		tq := h.must(t, h.do(t, di, "GET", "/v1/review/queue?topicId="+tr["topicId"].(string), nil), 200)
		// Each topic's badge counts its own new cards within the shared cap.
		if tr["reviewCount"] != float64(8) || tq["total"] != tr["reviewCount"] {
			t.Fatalf("topic count %v vs queue %v", tr["reviewCount"], tq["total"])
		}
	}
	// Grade 4 new cards: the cap left is 6.
	items := q["items"].([]any)
	at := h.clock.Now()
	for i := 0; i < 4; i++ {
		id := items[i].(map[string]any)["id"].(string)
		h.review(t, di, uuid.NewString(), id, "good", at, 201)
	}
	ov = h.must(t, h.do(t, di, "GET", "/v1/review/overview", nil), 200)
	q = h.must(t, h.do(t, di, "GET", "/v1/review/queue", nil), 200)
	if ov["totalToReview"] != float64(6) || q["total"] != float64(6) || ov["newRoom"] != float64(6) {
		t.Fatalf("after 4 new graded: overview %v queue %v room %v", ov["totalToReview"], q["total"], ov["newRoom"])
	}
	// R1-21.5: after midnight (Vietnam) the cap resets; the 4 cards are due
	// in 3 days, so not yet.
	h.clock.t = time.Date(2026, 11, 23, 0, 5, 0, 0, clock.Location)
	ov = h.must(t, h.do(t, di, "GET", "/v1/review/overview", nil), 200)
	if ov["totalToReview"] != float64(10) {
		t.Fatalf("next day: %v", ov["totalToReview"])
	}
	// Three days later the 4 graded cards are due and come first.
	h.clock.t = time.Date(2026, 11, 25, 9, 0, 0, 0, clock.Location)
	q = h.must(t, h.do(t, di, "GET", "/v1/review/queue", nil), 200)
	first := q["items"].([]any)[0].(map[string]any)
	if q["total"] != float64(14) || first["state"] != "due" {
		t.Fatalf("due first: %v %v", q["total"], first["state"])
	}
}

// R1-22: notes without cards; cards without notes; same-topic rule; unlink.
func TestR122_NotesAndCardsIndependent(t *testing.T) {
	h := newHarness(t)
	java := h.topicWith(t, "Java", nil)["id"].(string)
	db := h.topicWith(t, "DB", nil)["id"].(string)
	// A note with content and no title is fine; nothing at all is not.
	body := map[string]any{"id": uuid.NewString(), "title": "", "blocks": []any{block("paragraph", "Chỉ nội dung")}}
	n := h.must(t, h.do(t, di, "POST", "/v1/topics/"+java+"/notes", body), 201)
	if n["cardCount"] != float64(0) {
		t.Fatalf("note: %v", n)
	}
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+java+"/notes", map[string]any{"id": uuid.NewString(), "title": " ", "blocks": []any{}}), 400)

	free := h.topicCard(t, java, nil, "Không gắn")
	if free["noteId"] != nil || free["noteDeleted"] != false {
		t.Fatalf("free card: %v", free)
	}
	noteID := n["id"].(string)
	h.must(t, h.do(t, di, "POST", "/v1/topics/"+db+"/cards", map[string]any{"id": uuid.NewString(), "front": "q", "whatToDo": "a", "noteId": noteID}), 400)

	linked := h.topicCard(t, java, noteID, "Gắn")
	if linked["noteId"] != noteID || linked["noteTitle"] != "" {
		t.Fatalf("linked: %v", linked)
	}
	got := h.must(t, h.do(t, di, "GET", "/v1/notes/"+noteID, nil), 200)
	if got["cardCount"] != float64(1) {
		t.Fatalf("note card count: %v", got["cardCount"])
	}
	// R1-22.5: unlink, then link another card.
	upd := h.must(t, h.do(t, di, "PUT", "/v1/cards/"+linked["id"].(string), map[string]any{"version": 1, "front": "Gắn", "whatToDo": "a", "noteId": nil}), 200)
	if upd["noteId"] != nil {
		t.Fatalf("unlink: %v", upd)
	}
	h.must(t, h.do(t, di, "PUT", "/v1/cards/"+free["id"].(string), map[string]any{"version": 1, "front": "x", "whatToDo": "a", "noteId": noteID}), 200)
	got = h.must(t, h.do(t, di, "GET", "/v1/notes/"+noteID, nil), 200)
	if got["cardCount"] != float64(1) {
		t.Fatalf("after relink: %v", got["cardCount"])
	}
}

// R1-23: flat list, OR filters, stable numbers, total and shown counts.
func TestR123_FlatListFilters(t *testing.T) {
	h := newHarness(t)
	java := h.topicWith(t, "Java", nil)["id"].(string)
	var ids []string
	for i := 0; i < 4; i++ {
		ids = append(ids, h.topicCard(t, java, nil, fmt.Sprintf("Q%d", i))["id"].(string))
		h.clock.t = h.clock.t.Add(time.Second)
	}
	at := h.clock.Now()
	h.review(t, di, uuid.NewString(), ids[0], "again", at, 201) // learning, due tomorrow
	h.clock.t = time.Date(2026, 11, 23, 9, 0, 0, 0, clock.Location)
	// ids[0] is due today now.
	list := func(q string) map[string]any {
		return h.must(t, h.do(t, di, "GET", "/v1/topics/"+java+"/cards"+q, nil), 200)
	}
	all := list("")
	if all["totalCount"] != float64(4) || all["shownCount"] != float64(4) {
		t.Fatalf("all: %v", all)
	}
	for i, x := range all["items"].([]any) {
		if x.(map[string]any)["number"] != float64(i+1) {
			t.Fatal("numbers must follow creation order")
		}
	}
	due := list("?status=due")
	if due["shownCount"] != float64(1) || due["totalCount"] != float64(4) {
		t.Fatalf("due: %v", due)
	}
	if n := list("?status=due,new")["shownCount"]; n != float64(4) {
		t.Fatalf("due,new: %v", n)
	}
	if n := list("?status=done")["shownCount"]; n != float64(0) {
		t.Fatalf("done: %v", n)
	}
	h.must(t, h.do(t, di, "GET", "/v1/topics/"+java+"/cards?status=wat", nil), 400)
	page := list("?limit=3")
	if len(page["items"].([]any)) != 3 || page["nextCursor"] == nil {
		t.Fatalf("paging: %v", page)
	}
	rest := list("?limit=3&cursor=" + page["nextCursor"].(string))
	if len(rest["items"].([]any)) != 1 || rest["items"].([]any)[0].(map[string]any)["number"] != float64(4) {
		t.Fatalf("second page: %v", rest)
	}
}

// R1-24: favourite without touching the version, idempotent.
func TestR124_FavoriteDoesNotBumpVersion(t *testing.T) {
	h := newHarness(t)
	java := h.topicWith(t, "Java", nil)["id"].(string)
	n := h.note(t, di, java, "N")
	for i := 0; i < 2; i++ {
		got := h.must(t, h.do(t, di, "PUT", "/v1/notes/"+n+"/favorite", map[string]any{"favorite": true}), 200)
		if got["favorite"] != true {
			t.Fatal("favorite on")
		}
	}
	note := h.must(t, h.do(t, di, "GET", "/v1/notes/"+n, nil), 200)
	if note["favorite"] != true || note["version"] != float64(1) {
		t.Fatalf("note: %v", note)
	}
	// Someone editing with version 1 is not blocked.
	h.must(t, h.do(t, di, "PUT", "/v1/notes/"+n, map[string]any{"version": 1, "title": "N2", "blocks": []any{}}), 200)
	list := h.must(t, h.do(t, di, "GET", "/v1/topics/"+java+"/notes", nil), 200)
	if list["items"].([]any)[0].(map[string]any)["favorite"] != true {
		t.Fatal("list must carry favorite")
	}
	h.must(t, h.do(t, di, "PUT", "/v1/notes/"+n+"/favorite", map[string]any{"favorite": false}), 200)
	h.must(t, h.do(t, di, "PUT", "/v1/notes/"+n+"/favorite", map[string]any{"favorite": false}), 200)
	h.must(t, h.do(t, bob, "PUT", "/v1/notes/"+n+"/favorite", map[string]any{"favorite": true}), 404)
}
