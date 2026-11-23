package idempotency

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
	"family-hub/internal/platform/web/webtest"
)

var di = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin}

const idem = "11111111-2222-4333-8444-555555555555"

type harness struct {
	engine  *gin.Engine
	store   *store.Memory
	now     time.Time
	created int
	fail    bool
}

type clockFunc func() time.Time

func (f clockFunc) Now() time.Time { return f() }

func newHarness() *harness {
	h := &harness{store: store.NewMemory(), now: time.Date(2026, 11, 23, 9, 0, 0, 0, clock.Location)}
	log := logx.New(&bytes.Buffer{}, slog.LevelDebug)
	opts := Options{
		Store:    h.store,
		Clock:    clockFunc(func() time.Time { return h.now }),
		TTL:      func(context.Context) time.Duration { return 7 * 24 * time.Hour },
		Log:      log,
		Required: true,
	}
	h.engine = web.New(log)
	authed := h.engine.Group("/v1", web.RequireIdentity())
	authed.POST("/topics", Middleware(opts), func(c *gin.Context) {
		if h.fail {
			web.Fail(c, errors.New("dynamodb throttled"))
			return
		}
		h.created++
		c.JSON(http.StatusCreated, gin.H{"n": h.created})
	})
	opts.Required = false
	authed.DELETE("/topics/:id", Middleware(opts), func(c *gin.Context) { web.Fail(c, apierr.NotFound) })
	return h
}

func (h *harness) send(t *testing.T, method, path, key, body string, who authctx.Identity) webtest.Response {
	t.Helper()
	headers := map[string]string{}
	if key != "" {
		headers["idempotency-key"] = key
	}
	return webtest.Do(t, h.engine, webtest.Request{Method: method, Path: path, Headers: headers, Body: body, Identity: &who})
}

func TestDoD_SameKeyDoesNotCreateDuplicate(t *testing.T) {
	h := newHarness()
	first := h.send(t, "POST", "/v1/topics", idem, `{"name":"Java"}`, di)
	second := h.send(t, "POST", "/v1/topics", idem, `{"name":"Java"}`, di)
	if first.Status != 201 || second.Status != 201 {
		t.Fatalf("got %d then %d", first.Status, second.Status)
	}
	if h.created != 1 {
		t.Fatalf("handler ran %d times", h.created)
	}
	if first.Body != second.Body || second.Headers[ReplayedHeader] != "true" {
		t.Fatalf("replay differs: %s vs %s (%v)", first.Body, second.Body, second.Headers)
	}
}

func TestMissingOrMalformedKeyRejectedForPost(t *testing.T) {
	h := newHarness()
	resp := h.send(t, "POST", "/v1/topics", "", `{}`, di)
	if resp.Status != 400 || resp.Code(t) != "IDEMPOTENCY_KEY_REQUIRED" || h.created != 0 {
		t.Fatalf("got %d %s", resp.Status, resp.Body)
	}
	if resp := h.send(t, "POST", "/v1/topics", "bad key!", `{}`, di); resp.Status != 400 {
		t.Fatalf("malformed key accepted: %d", resp.Status)
	}
}

func TestSameKeyDifferentBodyIs422(t *testing.T) {
	h := newHarness()
	h.send(t, "POST", "/v1/topics", idem, `{"name":"Java"}`, di)
	resp := h.send(t, "POST", "/v1/topics", idem, `{"name":"Go"}`, di)
	if resp.Status != 422 || resp.Code(t) != "IDEMPOTENCY_KEY_REUSED" || h.created != 1 {
		t.Fatalf("got %d %s", resp.Status, resp.Body)
	}
}

func TestServerErrorReleasesKeySoRetryRuns(t *testing.T) {
	h := newHarness()
	h.fail = true
	if resp := h.send(t, "POST", "/v1/topics", idem, `{}`, di); resp.Status != 500 {
		t.Fatalf("got %d", resp.Status)
	}
	h.fail = false
	if resp := h.send(t, "POST", "/v1/topics", idem, `{}`, di); resp.Status != 201 || h.created != 1 {
		t.Fatalf("retry after 5xx: %d created=%d", resp.Status, h.created)
	}
}

func TestInFlightAndStaleLock(t *testing.T) {
	h := newHarness()
	stuck := record{State: stateInProgress, RequestHash: requestHash("POST", "/v1/topics", []byte(`{}`)), LockUntil: h.now.Add(10 * time.Second).Unix(), Version: 1}
	_ = h.store.Put(context.Background(), store.ForIdempotency(di), "KEY#"+idem, stuck, store.Condition{})

	resp := h.send(t, "POST", "/v1/topics", idem, `{}`, di)
	if resp.Status != 409 || resp.Code(t) != "IDEMPOTENCY_IN_PROGRESS" || resp.Headers["Retry-After"] == "" {
		t.Fatalf("got %d %s", resp.Status, resp.Body)
	}
	h.now = h.now.Add(time.Minute) // the first attempt crashed; lock expired
	if resp := h.send(t, "POST", "/v1/topics", idem, `{}`, di); resp.Status != 201 || h.created != 1 {
		t.Fatalf("takeover failed: %d", resp.Status)
	}
}

func TestKeysAreScopedPerUser(t *testing.T) {
	h := newHarness()
	other := di
	other.UserID = "22222222-2222-4222-8222-222222222222"
	h.send(t, "POST", "/v1/topics", idem, `{}`, di)
	h.send(t, "POST", "/v1/topics", idem, `{}`, other)
	if h.created != 2 {
		t.Fatalf("another user's key must not replay my response (created=%d)", h.created)
	}
}

func TestClientErrorsAreReplayedAndDeleteKeyOptional(t *testing.T) {
	h := newHarness()
	if resp := h.send(t, "DELETE", "/v1/topics/x", "", "", di); resp.Status != 404 {
		t.Fatalf("delete without key: %d", resp.Status)
	}
	first := h.send(t, "DELETE", "/v1/topics/x", idem, "", di)
	second := h.send(t, "DELETE", "/v1/topics/x", idem, "", di)
	if first.Status != 404 || second.Status != 404 || second.Headers[ReplayedHeader] != "true" || second.Code(t) != "NOT_FOUND" {
		t.Fatalf("got %d/%d %v %s", first.Status, second.Status, second.Headers, second.Body)
	}
}
