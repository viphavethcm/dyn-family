package personality

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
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
	di   = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin}
	wife = authctx.Identity{UserID: "33333333-3333-4333-8333-333333333333", FamilyID: di.FamilyID, Role: authctx.RoleMember}
	bob  = authctx.Identity{UserID: "22222222-2222-4222-8222-222222222222", FamilyID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", Role: authctx.RoleAdmin}
)

type movable struct{ t time.Time }

func (m *movable) Now() time.Time { return m.t }

type harness struct {
	engine *gin.Engine
	store  *store.Memory
	clock  *movable
	media  *media.Memory
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st := store.NewMemory()
	clk := &movable{t: time.Date(2026, 11, 22, 9, 0, 0, 0, clock.Location)}
	log := logx.New(&bytes.Buffer{}, slog.LevelDebug)
	r := web.New(log)
	photos := media.NewMemory()
	NewService(idempotency.Options{
		Store: st, Clock: clk, Log: log,
		TTL: func(context.Context) time.Duration { return time.Hour },
	}, photos).Register(r)
	return &harness{engine: r, store: st, clock: clk, media: photos}
}

func (h *harness) do(t *testing.T, who authctx.Identity, method, path string, body any) webtest.Response {
	t.Helper()
	headers := map[string]string{}
	if method != "GET" {
		headers["idempotency-key"] = uuid.NewString()
	}
	raw := ""
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	return webtest.Do(t, h.engine, webtest.Request{Method: method, Path: path, Headers: headers, Body: raw, Identity: &who})
}

func (h *harness) must(t *testing.T, r webtest.Response, status int) map[string]any {
	t.Helper()
	if r.Status != status {
		t.Fatalf("want %d, got %d %s", status, r.Status, r.Body)
	}
	if r.Body == "" {
		return nil
	}
	return r.JSON(t)
}

func (h *harness) topic(t *testing.T, who authctx.Identity, name string) string {
	t.Helper()
	id := uuid.NewString()
	h.must(t, h.do(t, who, "POST", "/v1/topics", map[string]any{"id": id, "name": name}), 201)
	return id
}

func block(typ, text string) map[string]any {
	return map[string]any{"id": uuid.NewString(), "type": typ, "text": text}
}

func (h *harness) note(t *testing.T, who authctx.Identity, topicID, title string, blocks ...map[string]any) string {
	t.Helper()
	if blocks == nil {
		blocks = []map[string]any{block("paragraph", "Nội dung "+title)}
	}
	id := uuid.NewString()
	h.must(t, h.do(t, who, "POST", "/v1/topics/"+topicID+"/notes", map[string]any{"id": id, "title": title, "blocks": blocks}), 201)
	return id
}

func (h *harness) card(t *testing.T, who authctx.Identity, noteID, front string) map[string]any {
	t.Helper()
	return h.must(t, h.do(t, who, "POST", "/v1/notes/"+noteID+"/cards", map[string]any{
		"id": uuid.NewString(), "front": front, "whatToDo": "Trả lời " + front,
	}), 201)
}

func (h *harness) topics(t *testing.T, who authctx.Identity) []map[string]any {
	t.Helper()
	items, _ := h.must(t, h.do(t, who, "GET", "/v1/topics", nil), 200)["items"].([]any)
	out := []map[string]any{}
	for _, i := range items {
		out = append(out, i.(map[string]any))
	}
	return out
}

func TestKNOW11_TopicNameRules(t *testing.T) {
	h := newHarness(t)
	h.topic(t, di, "Java")
	for name, want := range map[string]string{
		"   ":                   "VALIDATION_FAILED",
		strings.Repeat("a", 41): "VALIDATION_FAILED",
		"  jAVA ":               "TOPIC_NAME_TAKEN",
		"Tiếng Anh":             "",
		strings.Repeat("ữ", 40): "",
	} {
		r := h.do(t, di, "POST", "/v1/topics", map[string]any{"id": uuid.NewString(), "name": name})
		if want == "" {
			h.must(t, r, 201)
			continue
		}
		if r.Code(t) != want {
			t.Errorf("%q: %d %s", name, r.Status, r.Body)
		}
	}
	// Same name in another account is fine (unique per account only).
	h.topic(t, wife, "Java")
}

func TestKNOW12_13_CountsFollowTheData(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	n1 := h.note(t, di, java, "Collections")
	n2 := h.note(t, di, java, "JVM")
	h.card(t, di, n1, "HashMap khác TreeMap?")
	h.card(t, di, n1, "ArrayList vs LinkedList?") // CARD-1.3: several cards in a row
	c3 := h.card(t, di, n2, "GC là gì?")

	got := h.topics(t, di)[0]
	if got["noteCount"] != float64(2) || got["cardCount"] != float64(3) {
		t.Fatalf("counts: %v", got)
	}
	h.must(t, h.do(t, di, "DELETE", "/v1/cards/"+c3["id"].(string), nil), 204)
	h.must(t, h.do(t, di, "DELETE", "/v1/notes/"+n2, nil), 204)
	got = h.topics(t, di)[0]
	if got["noteCount"] != float64(1) || got["cardCount"] != float64(2) {
		t.Fatalf("counts after delete: %v", got)
	}
}

func TestKNOW14_NotesNewestFirstWithPreviewDateAndCards(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	old := h.note(t, di, java, "Cũ")
	h.clock.t = h.clock.t.Add(time.Hour)
	h.note(t, di, java, "Mới", block("heading", "List, Set, Map"), block("paragraph", "**HashMap** không giữ thứ tự."))
	h.card(t, di, old, "Q?")

	body := h.must(t, h.do(t, di, "GET", "/v1/topics/"+java+"/notes", nil), 200)
	items := body["items"].([]any)
	first, second := items[0].(map[string]any), items[1].(map[string]any)
	if first["title"] != "Mới" || second["title"] != "Cũ" {
		t.Fatalf("order: %v", items)
	}
	if first["preview"] != "List, Set, Map HashMap không giữ thứ tự." || first["date"] != "2026-11-22" {
		t.Fatalf("preview/date: %v", first)
	}
	if second["cardCount"] != float64(1) || body["nextCursor"] != nil {
		t.Fatalf("cards/cursor: %v", body)
	}
}

func TestKNOW15_NothingOutsideATopic(t *testing.T) {
	h := newHarness(t)
	r := h.do(t, di, "POST", "/v1/topics/"+uuid.NewString()+"/notes", map[string]any{"id": uuid.NewString(), "title": "x", "blocks": []any{}})
	if r.Status != 404 || r.Code(t) != "TOPIC_NOT_FOUND" {
		t.Fatalf("note without topic: %d %s", r.Status, r.Body)
	}
	r = h.do(t, di, "POST", "/v1/notes/"+uuid.NewString()+"/cards", map[string]any{"id": uuid.NewString(), "front": "q", "whatToDo": "a"})
	if r.Status != 404 {
		t.Fatalf("card without note: %d", r.Status)
	}
}

func TestNOTE14_TwoHundredLongBlocksRoundTrip(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	var blocks []map[string]any
	for i := 0; i < 200; i++ {
		blocks = append(blocks, block("paragraph", strings.Repeat(fmt.Sprintf("Khối %03d tiếng Việt có dấu ữ ặ ơ. ", i), 30)[:1000]))
	}
	id := h.note(t, di, java, "Dài", blocks...)
	got := h.must(t, h.do(t, di, "GET", "/v1/notes/"+id, nil), 200)
	back := got["blocks"].([]any)
	if len(back) != 200 || back[199].(map[string]any)["text"] != blocks[199]["text"] {
		t.Fatal("content changed")
	}
	tooMany := append(blocks, block("paragraph", "x"))
	r := h.do(t, di, "POST", "/v1/topics/"+java+"/notes", map[string]any{"id": uuid.NewString(), "title": "x", "blocks": tooMany})
	if r.Status != 400 {
		t.Fatalf("201 blocks: %d", r.Status)
	}
}

func TestNOTE15_VersionConflictKeepsServerCopy(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	id := h.note(t, di, java, "Bản 1")
	edit := func(version int, title string) webtest.Response {
		return h.do(t, di, "PUT", "/v1/notes/"+id, map[string]any{"version": version, "title": title, "blocks": []any{block("trap", "Gọi nội bộ không qua proxy")}})
	}
	h.must(t, edit(1, "Máy A"), 200)
	r := edit(1, "Máy B")
	if r.Status != 409 || r.Code(t) != "VERSION_CONFLICT" {
		t.Fatalf("stale: %d %s", r.Status, r.Body)
	}
	current := r.JSON(t)["current"].(map[string]any)
	if current["title"] != "Máy A" || current["version"] != float64(2) {
		t.Fatalf("current: %v", current)
	}
	if got := h.must(t, h.do(t, di, "GET", "/v1/notes/"+id, nil), 200); got["title"] != "Máy A" {
		t.Fatal("silently overwritten")
	}
}

func TestNOTE12_ReplayDoesNotDuplicate(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	body := map[string]any{"id": uuid.NewString(), "title": "Offline", "blocks": []any{}}
	raw, _ := json.Marshal(body)
	send := func() webtest.Response {
		return webtest.Do(t, h.engine, webtest.Request{Method: "POST", Path: "/v1/topics/" + java + "/notes", Headers: map[string]string{"idempotency-key": "same-offline-key"}, Body: string(raw), Identity: &di})
	}
	h.must(t, send(), 201)
	h.must(t, send(), 201)
	if h.topics(t, di)[0]["noteCount"] != float64(1) {
		t.Fatal("duplicated")
	}
}

func TestCARD11_15_CardsFromNotes(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	n := h.note(t, di, java, "17. @Transactional")
	c := h.card(t, di, n, "Propagation REQUIRED là gì?")
	if c["topicId"] != java || c["noteTitle"] != "17. @Transactional" || c["status"] != "new" || c["due"] != false || c["step"] != float64(0) {
		t.Fatalf("card: %v", c)
	}
	for _, body := range []map[string]any{
		{"id": uuid.NewString(), "front": " ", "whatToDo": "a"},
		{"id": uuid.NewString(), "front": "q", "whatToDo": ""},
	} {
		if r := h.do(t, di, "POST", "/v1/notes/"+n+"/cards", body); r.Status != 400 {
			t.Errorf("%v: %d", body, r.Status)
		}
	}
	ok := h.do(t, di, "POST", "/v1/notes/"+n+"/cards", map[string]any{"id": uuid.NewString(), "front": "q", "whatToDo": "a", "keywords": "proxy", "pitfalls": "gọi nội bộ"})
	h.must(t, ok, 201)

	// CARD-1.4: deleting the note keeps the card, which says the source is gone.
	h.must(t, h.do(t, di, "DELETE", "/v1/notes/"+n, nil), 204)
	grid := h.must(t, h.do(t, di, "GET", "/v1/topics/"+java+"/cards", nil), 200)
	g := grid["groups"].([]any)[0].(map[string]any)
	if g["noteDeleted"] != true || g["noteTitle"] != nil || g["cardCount"] != float64(2) {
		t.Fatalf("deleted note group: %v", g)
	}
	upd := h.do(t, di, "PUT", "/v1/cards/"+c["id"].(string), map[string]any{"version": 1, "front": "Sửa", "whatToDo": "a"})
	if got := h.must(t, upd, 200); got["front"] != "Sửa" || got["noteDeleted"] != true {
		t.Fatalf("update: %v", got)
	}
}

func TestCARD21_24_GridGroupsFiltersPages(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	n1 := h.note(t, di, java, "A")
	n2 := h.note(t, di, java, "B")
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, h.card(t, di, n1, fmt.Sprintf("A%d", i))["id"].(string))
	}
	for i := 0; i < 2; i++ {
		ids = append(ids, h.card(t, di, n2, fmt.Sprintf("B%d", i))["id"].(string))
	}
	// Make one card due (reviewed, next review yesterday) and one learned.
	p := store.ForUser(di)
	set := func(id string, step, interval int, next string) {
		var ref cardRef
		_ = h.store.Get(context.Background(), p, cardRefPrefix+id, &ref)
		var ci cardItem
		k := cardPrefixForNote(ref.TopicID, ref.NoteID) + id
		_ = h.store.Get(context.Background(), p, k, &ci)
		ci.Step, ci.IntervalDays, ci.NextReviewDate = step, &interval, &next
		_ = h.store.Put(context.Background(), p, k, ci, store.Condition{})
	}
	set(ids[0], 2, 3, "2026-11-21")
	set(ids[3], 4, 14, "2026-12-06")

	count := func(filter string) int {
		body := h.must(t, h.do(t, di, "GET", "/v1/topics/"+java+"/cards?status="+filter, nil), 200)
		n := 0
		for _, g := range body["groups"].([]any) {
			n += len(g.(map[string]any)["cards"].([]any))
		}
		return n
	}
	if count("all") != 5 || count("due") != 1 || count("new") != 3 || count("learned") != 1 {
		t.Fatalf("filters: all=%d due=%d new=%d learned=%d", count("all"), count("due"), count("new"), count("learned"))
	}

	// Paging: 2 per page walks all 5 cards; a group may continue on the next page.
	seen := 0
	cursor := ""
	for page := 0; page < 5; page++ {
		path := "/v1/topics/" + java + "/cards?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		body := h.must(t, h.do(t, di, "GET", path, nil), 200)
		for _, g := range body["groups"].([]any) {
			gm := g.(map[string]any)
			seen += len(gm["cards"].([]any))
			if total := gm["cardCount"].(float64); total != 3 && total != 2 {
				t.Fatalf("group total must be the note's total, got %v", total)
			}
		}
		if body["nextCursor"] == nil {
			break
		}
		cursor = body["nextCursor"].(string)
	}
	if seen != 5 {
		t.Fatalf("paged %d cards", seen)
	}
	if r := h.do(t, di, "GET", "/v1/topics/"+java+"/cards?status=bogus", nil); r.Status != 400 {
		t.Fatalf("bad filter: %d", r.Status)
	}
}

// S7: personal data is per user, even inside one family, and never across families.
func TestS7_PersonalDataIsolated(t *testing.T) {
	h := newHarness(t)
	java := h.topic(t, di, "Java")
	n := h.note(t, di, java, "Riêng tư")
	c := h.card(t, di, n, "Q?")
	for _, other := range []authctx.Identity{wife, bob} {
		if got := h.topics(t, other); len(got) != 0 {
			t.Fatalf("%s sees topics", other.UserID)
		}
		for _, r := range []webtest.Response{
			h.do(t, other, "GET", "/v1/notes/"+n, nil),
			h.do(t, other, "GET", "/v1/topics/"+java+"/notes", nil),
			h.do(t, other, "GET", "/v1/topics/"+java+"/cards", nil),
			h.do(t, other, "PUT", "/v1/notes/"+n, map[string]any{"version": 1, "title": "hack", "blocks": []any{}}),
			h.do(t, other, "DELETE", "/v1/notes/"+n, nil),
			h.do(t, other, "POST", "/v1/notes/"+n+"/cards", map[string]any{"id": uuid.NewString(), "front": "q", "whatToDo": "a"}),
			h.do(t, other, "DELETE", "/v1/cards/"+c["id"].(string), nil),
		} {
			if r.Status != 404 {
				t.Fatalf("%s reached Di's data: %d %s", other.UserID, r.Status, r.Body)
			}
		}
	}
	if h.topics(t, di)[0]["cardCount"] != float64(1) {
		t.Fatal("Di's data changed")
	}
}
