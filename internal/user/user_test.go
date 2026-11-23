package user

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/aws/aws-lambda-go/events"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/httpx"
	"family-hub/internal/platform/logx"
)

type fakeConfig struct{}

func (fakeConfig) Public(context.Context) (map[string]any, int64) {
	return map[string]any{"app.minVersion": "1.0.0"}, 3
}

func router() *httpx.Router {
	rt := httpx.NewRouter(logx.New(&bytes.Buffer{}, slog.LevelDebug))
	(&Service{Config: fakeConfig{}}).Register(rt)
	return rt
}

func TestGetConfigReturnsPublicValues(t *testing.T) {
	ev := events.APIGatewayV2HTTPRequest{RouteKey: "GET /v1/config"}
	ev.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		Lambda: authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleMember}.ToContext(),
	}
	resp, _ := router().Serve(context.Background(), ev)
	var body struct {
		Values  map[string]any `json:"values"`
		Version int64          `json:"version"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil || resp.StatusCode != 200 {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Body)
	}
	if body.Values["app.minVersion"] != "1.0.0" || body.Version != 3 {
		t.Fatalf("got %+v", body)
	}
}

func TestConfigRequiresIdentity(t *testing.T) {
	resp, _ := router().Serve(context.Background(), events.APIGatewayV2HTTPRequest{RouteKey: "GET /v1/config"})
	if resp.StatusCode != 401 {
		t.Fatalf("got %d", resp.StatusCode)
	}
}

// AUTH-1.7: there is no registration endpoint.
func TestAUTH17_NoRegistrationRoute(t *testing.T) {
	for _, k := range router().RouteKeys() {
		switch k {
		case "POST /v1/auth/login", "POST /v1/auth/refresh", "GET /v1/config":
		default:
			t.Errorf("unexpected route %s", k)
		}
	}
}
