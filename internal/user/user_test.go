package user

import (
	"bytes"
	"context"
	"log/slog"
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

// AUTH-1.7: there is no registration endpoint.
func TestAUTH17_NoRegistrationRoute(t *testing.T) {
	for _, rt := range engine().Routes() {
		switch rt.Method + " " + rt.Path {
		case "POST /v1/auth/login", "POST /v1/auth/refresh", "GET /v1/config":
		default:
			t.Errorf("unexpected route %s %s", rt.Method, rt.Path)
		}
	}
}
