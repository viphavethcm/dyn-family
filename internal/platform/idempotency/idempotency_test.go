package idempotency

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/httpx"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/store"
)

var di = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin}

type harness struct {
	router  *httpx.Router
	store   *store.Memory
	now     time.Time
	created int
	fail    bool
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{store: store.NewMemory(), now: time.Date(2026, 11, 23, 9, 0, 0, 0, clock.Location)}
	log := logx.New(&bytes.Buffer{}, slog.LevelDebug)
	opts := Options{
		Store:    h.store,
		Clock:    clockFunc(func() time.Time { return h.now }),
		TTL:      func(context.Context) time.Duration { return 7 * 24 * time.Hour },
		Log:      log,
		Required: true,
	}
	h.router = httpx.NewRouter(log)
	h.router.Handle("POST /v1/topics", func(_ context.Context, r *httpx.Request) (*httpx.Response, error) {
		if h.fail {
			return nil, errors.New("dynamodb throttled")
		}
		h.created++
		return httpx.JSON(http.StatusCreated, map[string]any{"n": h.created}), nil
	}, Middleware(opts))
	opts.Required = false
	h.router.Handle("DELETE /v1/topics/{id}", func(context.Context, *httpx.Request) (*httpx.Response, error) {
		return nil, apierr.NotFound
	}, Middleware(opts))
	return h
}

type clockFunc func() time.Time

func (f clockFunc) Now() time.Time { return f() }

func (h *harness) send(route, key, body string, who authctx.Identity) events.APIGatewayV2HTTPResponse {
	ev := events.APIGatewayV2HTTPRequest{RouteKey: route, RawPath: "/v1/topics", Body: body}
	if key != "" {
		ev.Headers = map[string]string{"Idempotency-Key": key}
	}
	ev.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{Lambda: who.ToContext()}
	resp, _ := h.router.Serve(context.Background(), ev)
	return resp
}

func code(t *testing.T, resp events.APIGatewayV2HTTPResponse) string {
	t.Helper()
	var body map[string]any
	_ = json.Unmarshal([]byte(resp.Body), &body)
	c, _ := body["code"].(string)
	return c
}

const idem = "11111111-2222-4333-8444-555555555555"

func TestDoD_SameKeyDoesNotCreateDuplicate(t *testing.T) {
	h := newHarness(t)
	first := h.send("POST /v1/topics", idem, `{"name":"Java"}`, di)
	second := h.send("POST /v1/topics", idem, `{"name":"Java"}`, di)
	if first.StatusCode != 201 || second.StatusCode != 201 {
		t.Fatalf("got %d then %d", first.StatusCode, second.StatusCode)
	}
	if h.created != 1 {
		t.Fatalf("handler ran %d times", h.created)
	}
	if first.Body != second.Body || second.Headers[ReplayedHeader] != "true" {
		t.Fatalf("replay differs: %s vs %s", first.Body, second.Body)
	}
}

func TestMissingKeyRejectedForPost(t *testing.T) {
	h := newHarness(t)
	resp := h.send("POST /v1/topics", "", `{}`, di)
	if resp.StatusCode != 400 || code(t, resp) != "IDEMPOTENCY_KEY_REQUIRED" || h.created != 0 {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
	if resp := h.send("POST /v1/topics", "bad key!", `{}`, di); resp.StatusCode != 400 {
		t.Fatalf("malformed key accepted: %d", resp.StatusCode)
	}
}

func TestSameKeyDifferentBodyIs422(t *testing.T) {
	h := newHarness(t)
	h.send("POST /v1/topics", idem, `{"name":"Java"}`, di)
	resp := h.send("POST /v1/topics", idem, `{"name":"Go"}`, di)
	if resp.StatusCode != 422 || code(t, resp) != "IDEMPOTENCY_KEY_REUSED" || h.created != 1 {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
}

func TestServerErrorReleasesKeySoRetryRuns(t *testing.T) {
	h := newHarness(t)
	h.fail = true
	if resp := h.send("POST /v1/topics", idem, `{}`, di); resp.StatusCode != 500 {
		t.Fatalf("got %d", resp.StatusCode)
	}
	h.fail = false
	if resp := h.send("POST /v1/topics", idem, `{}`, di); resp.StatusCode != 201 || h.created != 1 {
		t.Fatalf("retry after 5xx: %d created=%d", resp.StatusCode, h.created)
	}
}

func TestInFlightAndStaleLock(t *testing.T) {
	h := newHarness(t)
	p := store.ForIdempotency(di)
	stuck := record{State: stateInProgress, RequestHash: requestHash(&httpx.Request{Method: "POST", Body: []byte(`{}`), Raw: events.APIGatewayV2HTTPRequest{RawPath: "/v1/topics"}}), LockUntil: h.now.Add(10 * time.Second).Unix(), Version: 1}
	_ = h.store.Put(context.Background(), p, "KEY#"+idem, stuck, store.Condition{})

	resp := h.send("POST /v1/topics", idem, `{}`, di)
	if resp.StatusCode != 409 || code(t, resp) != "IDEMPOTENCY_IN_PROGRESS" || resp.Headers["Retry-After"] == "" {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
	h.now = h.now.Add(time.Minute) // the first attempt crashed; lock expired
	if resp := h.send("POST /v1/topics", idem, `{}`, di); resp.StatusCode != 201 || h.created != 1 {
		t.Fatalf("takeover failed: %d", resp.StatusCode)
	}
}

func TestKeysAreScopedPerUser(t *testing.T) {
	h := newHarness(t)
	other := di
	other.UserID = "22222222-2222-4222-8222-222222222222"
	h.send("POST /v1/topics", idem, `{}`, di)
	h.send("POST /v1/topics", idem, `{}`, other)
	if h.created != 2 {
		t.Fatalf("another user's key must not replay my response (created=%d)", h.created)
	}
}

func TestClientErrorsAreReplayedAndDeleteKeyOptional(t *testing.T) {
	h := newHarness(t)
	if resp := h.send("DELETE /v1/topics/{id}", "", "", di); resp.StatusCode != 404 {
		t.Fatalf("delete without key: %d", resp.StatusCode)
	}
	first := h.send("DELETE /v1/topics/{id}", idem, "", di)
	second := h.send("DELETE /v1/topics/{id}", idem, "", di)
	if first.StatusCode != 404 || second.StatusCode != 404 || second.Headers[ReplayedHeader] != "true" || code(t, second) != "NOT_FOUND" {
		t.Fatalf("got %d/%d %v", first.StatusCode, second.StatusCode, second.Headers)
	}
}
