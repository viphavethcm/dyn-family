package user

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/web"
	"family-hub/internal/platform/web/webtest"
)

type fakeConfig struct{}

func (fakeConfig) Public(context.Context) (map[string]any, int64) {
	return map[string]any{"app.minVersion": "1.0.0"}, 3
}

func engine() *gin.Engine {
	r := web.New(logx.New(&bytes.Buffer{}, slog.LevelDebug))
	(&Service{Config: fakeConfig{}, Auth: &Auth{}}).Register(r)
	return r
}

var member = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleMember}

func TestGetConfigReturnsPublicValues(t *testing.T) {
	resp := webtest.Do(t, engine(), webtest.Request{Method: "GET", Path: "/v1/config", Identity: &member})
	body := resp.JSON(t)
	values, _ := body["values"].(map[string]any)
	if resp.Status != 200 || values["app.minVersion"] != "1.0.0" || body["version"] != float64(3) {
		t.Fatalf("got %d %s", resp.Status, resp.Body)
	}
}

func TestConfigRequiresIdentity(t *testing.T) {
	if resp := webtest.Do(t, engine(), webtest.Request{Method: "GET", Path: "/v1/config"}); resp.Status != 401 {
		t.Fatalf("got %d", resp.Status)
	}
}

// AUTH-1.7: there is no registration endpoint. Accounts are created only by
// the signed-in family admin (BE-17); every other route needs a session.
func TestAUTH17_NoRegistrationRoute(t *testing.T) {
	public := map[string]bool{"POST /v1/auth/login": true, "POST /v1/auth/refresh": true}
	authed := map[string]bool{
		"GET /v1/config": true, "GET /v1/family/members": true, "POST /v1/family/members": true,
		"POST /v1/family/members/:id/reset-password": true, "POST /v1/account/password": true,
	}
	e := engine()
	for _, rt := range e.Routes() {
		key := rt.Method + " " + rt.Path
		switch {
		case public[key]:
		case authed[key]:
			path := strings.ReplaceAll(rt.Path, ":id", "x")
			if r := webtest.Do(t, e, webtest.Request{Method: rt.Method, Path: path}); r.Status != 401 {
				t.Errorf("%s must require a session, got %d", key, r.Status)
			}
		default:
			t.Errorf("unexpected route %s", key)
		}
	}
}
