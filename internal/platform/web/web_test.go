package web_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/web"
	"family-hub/internal/platform/web/webtest"
)

var member = authctx.Identity{
	UserID:   "11111111-1111-4111-8111-111111111111",
	FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
	Role:     authctx.RoleMember,
}

func engine(logs *bytes.Buffer) *gin.Engine {
	r := web.New(logx.New(logs, slog.LevelDebug))
	v1 := r.Group("/v1")
	v1.POST("/auth/login", web.NotImplemented)
	authed := v1.Group("", web.RequireIdentity())
	authed.GET("/topics/:id", func(c *gin.Context) {
		id := web.Identity(c)
		c.JSON(http.StatusOK, gin.H{"user": id.UserID, "family": id.FamilyID, "topic": c.Param("id")})
	})
	authed.GET("/err", func(c *gin.Context) {
		web.Fail(c, errors.New("AccessDeniedException: table family-hub-user-prod phone 0912345678"))
	})
	authed.GET("/panic", func(*gin.Context) { panic("nil map at internal/foo.go:42") })
	authed.POST("/echo", func(c *gin.Context) {
		var in struct{ Name string }
		if err := web.DecodeJSON(c, &in); err != nil {
			web.Fail(c, err)
			return
		}
		c.JSON(http.StatusCreated, in)
	})
	authed.POST("/slow", func(c *gin.Context) { web.Fail(c, apierr.TooManyRequests) })
	return r
}

// The adapter strips the "/prod" stage prefix that HTTP API puts in rawPath.
func TestRoutesThroughLambdaAdapterWithStagePrefix(t *testing.T) {
	resp := webtest.Do(t, engine(&bytes.Buffer{}), webtest.Request{Method: "GET", Path: "/v1/topics/t-1", Identity: &member})
	body := resp.JSON(t)
	if resp.Status != 200 || body["user"] != member.UserID || body["topic"] != "t-1" {
		t.Fatalf("got %d %s", resp.Status, resp.Body)
	}
	if resp.Headers["Cache-Control"] != "no-store" || resp.Headers["X-Content-Type-Options"] != "nosniff" {
		t.Fatalf("missing security headers: %v", resp.Headers)
	}
}

func TestProtectedRouteWithoutAuthorizerContextIs401(t *testing.T) {
	resp := webtest.Do(t, engine(&bytes.Buffer{}), webtest.Request{Method: "GET", Path: "/v1/topics/t-1"})
	if resp.Status != 401 || resp.Code(t) != "UNAUTHORIZED" {
		t.Fatalf("got %d %s", resp.Status, resp.Body)
	}
}

// S7: ids in headers, query or body cannot replace the authorizer identity.
func TestS7_IdentityOnlyFromAuthorizer(t *testing.T) {
	other := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	resp := webtest.Do(t, engine(&bytes.Buffer{}), webtest.Request{
		Method:   "GET",
		Path:     "/v1/topics/t-1?familyId=" + other + "&userId=" + other,
		Headers:  map[string]string{"x-family-id": other, "x-user-id": other},
		Identity: &member,
	})
	if body := resp.JSON(t); body["family"] != member.FamilyID || body["user"] != member.UserID {
		t.Fatalf("identity taken from untrusted input: %s", resp.Body)
	}
}

func TestPublicRouteAndUnknownRoute(t *testing.T) {
	r := engine(&bytes.Buffer{})
	if resp := webtest.Do(t, r, webtest.Request{Method: "POST", Path: "/v1/auth/login", Body: "{}"}); resp.Status != 501 || resp.Code(t) != "NOT_IMPLEMENTED" {
		t.Fatalf("public route: %d %s", resp.Status, resp.Body)
	}
	for _, path := range []string{"/v1/nope", "/v1/topics/t-1/", "/V1/TOPICS/t-1"} {
		resp := webtest.Do(t, r, webtest.Request{Method: "GET", Path: path, Identity: &member})
		if resp.Status != 404 || resp.Code(t) != "ROUTE_NOT_FOUND" {
			t.Errorf("%s: got %d %s", path, resp.Status, resp.Body)
		}
	}
	if resp := webtest.Do(t, r, webtest.Request{Method: "DELETE", Path: "/v1/topics/t-1", Identity: &member}); resp.Status != 404 {
		t.Errorf("unregistered method: %d", resp.Status)
	}
}

// S8: internal errors and panics return a generic Vietnamese message; logs carry no PII.
func TestInternalErrorsAndPanicsDoNotLeak(t *testing.T) {
	var logs bytes.Buffer
	r := engine(&logs)
	for _, path := range []string{"/v1/err", "/v1/panic"} {
		resp := webtest.Do(t, r, webtest.Request{Method: "GET", Path: path, Identity: &member})
		body := resp.JSON(t)
		if resp.Status != 500 || len(body) != 2 || body["code"] != "INTERNAL_ERROR" || body["message"] != apierr.Internal.Message {
			t.Fatalf("%s leaked: %d %s", path, resp.Status, resp.Body)
		}
	}
	for _, leak := range []string{"0912345678", "foo.go:42"} {
		if strings.Contains(logs.String(), leak) {
			t.Fatalf("logs leaked %q: %s", leak, logs.String())
		}
	}
}

func TestRequestLogHasNoHeadersBodyOrConcreteIDs(t *testing.T) {
	var logs bytes.Buffer
	webtest.Do(t, engine(&logs), webtest.Request{
		Method:   "POST",
		Path:     "/v1/echo",
		Headers:  map[string]string{"authorization": "Bearer secret-token-value"},
		Body:     `{"Name":"0912345678"}`,
		Identity: &member,
	})
	webtest.Do(t, engine(&logs), webtest.Request{Method: "GET", Path: "/v1/topics/private-topic-id", Identity: &member})
	for _, leak := range []string{"secret-token-value", "0912345678", "private-topic-id"} {
		if strings.Contains(logs.String(), leak) {
			t.Fatalf("leak %q: %s", leak, logs.String())
		}
	}
	if !strings.Contains(logs.String(), `"route":"/v1/topics/:id"`) {
		t.Fatalf("route pattern missing: %s", logs.String())
	}
}

func TestRetryAfterBodyLimitAndStrictJSON(t *testing.T) {
	r := engine(&bytes.Buffer{})
	if resp := webtest.Do(t, r, webtest.Request{Method: "POST", Path: "/v1/slow", Identity: &member}); resp.Status != 429 || resp.Headers["Retry-After"] != "2" {
		t.Fatalf("retry-after: %d %v", resp.Status, resp.Headers)
	}
	big := `{"Name":"` + strings.Repeat("a", web.MaxBodyBytes) + `"}`
	if resp := webtest.Do(t, r, webtest.Request{Method: "POST", Path: "/v1/echo", Body: big, Identity: &member}); resp.Status != 413 {
		t.Fatalf("expected 413, got %d", resp.Status)
	}
	if resp := webtest.Do(t, r, webtest.Request{Method: "POST", Path: "/v1/echo", Body: `{"Name":"x","familyId":"evil"}`, Identity: &member}); resp.Status != 400 {
		t.Fatalf("unknown fields must be rejected, got %d", resp.Status)
	}
	if resp := webtest.Do(t, r, webtest.Request{Method: "POST", Path: "/v1/echo", Body: `{"Name":"x"}`, Identity: &member}); resp.Status != 201 {
		t.Fatalf("expected 201, got %d %s", resp.Status, resp.Body)
	}
}
