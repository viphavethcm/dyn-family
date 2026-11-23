package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/logx"
)

var member = authctx.Identity{
	UserID:   "11111111-1111-4111-8111-111111111111",
	FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
	Role:     authctx.RoleMember,
}

func event(routeKey string, id *authctx.Identity) events.APIGatewayV2HTTPRequest {
	ev := events.APIGatewayV2HTTPRequest{RouteKey: routeKey}
	if id != nil {
		ev.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{Lambda: id.ToContext()}
	}
	return ev
}

func decode(t *testing.T, resp events.APIGatewayV2HTTPResponse) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatalf("body is not JSON: %q", resp.Body)
	}
	return body
}

func newTestRouter(buf *bytes.Buffer) *Router {
	return NewRouter(logx.New(buf, slog.LevelDebug))
}

func TestDispatchesByRouteKeyWithIdentity(t *testing.T) {
	rt := newTestRouter(&bytes.Buffer{})
	rt.Handle("GET /v1/topics", func(_ context.Context, r *Request) (*Response, error) {
		return JSON(http.StatusOK, map[string]string{"user": r.Identity.UserID}), nil
	})
	resp, _ := rt.Serve(context.Background(), event("GET /v1/topics", &member))
	if resp.StatusCode != 200 || decode(t, resp)["user"] != member.UserID {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
	if resp.Headers["Cache-Control"] != "no-store" {
		t.Fatal("missing security headers")
	}
}

func TestProtectedRouteWithoutIdentityIs401(t *testing.T) {
	rt := newTestRouter(&bytes.Buffer{})
	called := false
	rt.Handle("GET /v1/topics", func(context.Context, *Request) (*Response, error) {
		called = true
		return nil, nil
	})
	resp, _ := rt.Serve(context.Background(), event("GET /v1/topics", nil))
	if resp.StatusCode != 401 || called || decode(t, resp)["code"] != "UNAUTHORIZED" {
		t.Fatalf("got %d %s called=%v", resp.StatusCode, resp.Body, called)
	}
}

func TestPublicRouteSkipsIdentity(t *testing.T) {
	rt := newTestRouter(&bytes.Buffer{})
	rt.HandlePublic("POST /v1/auth/login", NotImplemented)
	resp, _ := rt.Serve(context.Background(), event("POST /v1/auth/login", nil))
	if resp.StatusCode != 501 {
		t.Fatalf("got %d", resp.StatusCode)
	}
}

func TestUnknownRouteIs404(t *testing.T) {
	resp, _ := newTestRouter(&bytes.Buffer{}).Serve(context.Background(), event("GET /nope", &member))
	if resp.StatusCode != 404 || decode(t, resp)["code"] != "ROUTE_NOT_FOUND" {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
}

// S8: internal errors and panics return a generic Vietnamese message, never details.
func TestInternalErrorsAndPanicsDoNotLeak(t *testing.T) {
	var logs bytes.Buffer
	rt := newTestRouter(&logs)
	rt.Handle("GET /v1/err", func(context.Context, *Request) (*Response, error) {
		return nil, errors.New("AccessDeniedException: arn:aws:dynamodb:table/family-hub-user-prod phone 0912345678")
	})
	rt.Handle("GET /v1/panic", func(context.Context, *Request) (*Response, error) {
		panic("nil map at internal/foo.go:42")
	})
	for _, route := range []string{"GET /v1/err", "GET /v1/panic"} {
		resp, err := rt.Serve(context.Background(), event(route, &member))
		if err != nil || resp.StatusCode != 500 {
			t.Fatalf("%s: %d %v", route, resp.StatusCode, err)
		}
		body := decode(t, resp)
		if len(body) != 2 || body["code"] != "INTERNAL_ERROR" || body["message"] != apierr.Internal.Message {
			t.Fatalf("%s leaked: %s", route, resp.Body)
		}
	}
	if strings.Contains(logs.String(), "0912345678") || strings.Contains(logs.String(), "foo.go:42") {
		t.Fatalf("logs leaked: %s", logs.String())
	}
}

func TestRetryAfterHeader(t *testing.T) {
	rt := newTestRouter(&bytes.Buffer{})
	rt.Handle("POST /v1/x", func(context.Context, *Request) (*Response, error) { return nil, apierr.TooManyRequests })
	resp, _ := rt.Serve(context.Background(), event("POST /v1/x", &member))
	if resp.StatusCode != 429 || resp.Headers["Retry-After"] != "2" {
		t.Fatalf("got %d %v", resp.StatusCode, resp.Headers)
	}
}

func TestBodyLimitAndStrictJSON(t *testing.T) {
	rt := newTestRouter(&bytes.Buffer{})
	rt.Handle("POST /v1/x", func(_ context.Context, r *Request) (*Response, error) {
		var in struct{ Name string }
		if err := r.DecodeJSON(&in); err != nil {
			return nil, err
		}
		return JSON(201, in), nil
	})
	ev := event("POST /v1/x", &member)
	ev.Body = strings.Repeat("a", MaxBodyBytes+1)
	if resp, _ := rt.Serve(context.Background(), ev); resp.StatusCode != 413 {
		t.Fatalf("expected 413, got %d", resp.StatusCode)
	}
	ev.Body = `{"Name":"x","familyId":"evil"}`
	if resp, _ := rt.Serve(context.Background(), ev); resp.StatusCode != 400 {
		t.Fatalf("unknown fields must be rejected, got %d", resp.StatusCode)
	}
	ev.Body = `{"Name":"x"}`
	if resp, _ := rt.Serve(context.Background(), ev); resp.StatusCode != 201 {
		t.Fatalf("expected 201, got %d %s", resp.StatusCode, resp.Body)
	}
}

func TestRequestLogHasNoHeadersOrBody(t *testing.T) {
	var logs bytes.Buffer
	rt := newTestRouter(&logs)
	rt.Handle("POST /v1/x", func(context.Context, *Request) (*Response, error) { return JSON(200, map[string]string{}), nil })
	ev := event("POST /v1/x", &member)
	ev.Headers = map[string]string{"Authorization": "Bearer secret-token-value"}
	ev.Body = `{"phone":"0912345678"}`
	rt.Serve(context.Background(), ev)
	if strings.Contains(logs.String(), "secret-token-value") || strings.Contains(logs.String(), "0912345678") {
		t.Fatalf("leak: %s", logs.String())
	}
}
