package personality

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/httpx"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/store"
)

func router() *httpx.Router {
	log := logx.New(&bytes.Buffer{}, slog.LevelDebug)
	rt := httpx.NewRouter(log)
	NewService(idempotency.Options{
		Store: store.NewMemory(),
		Clock: clock.System{},
		TTL:   func(context.Context) time.Duration { return time.Hour },
		Log:   log,
	}).Register(rt)
	return rt
}

// DoD: write routes reject requests without Idempotency-Key even before the
// handler exists, so the contract holds from day one.
func TestDoD_WritesRequireIdempotencyKey(t *testing.T) {
	rt := router()
	id := authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleMember}
	for _, route := range []string{"POST /v1/topics", "POST /v1/topics/{id}/notes", "PUT /v1/notes/{id}", "POST /v1/notes/{id}/cards", "PUT /v1/cards/{id}"} {
		ev := events.APIGatewayV2HTTPRequest{RouteKey: route, Body: "{}"}
		ev.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{Lambda: id.ToContext()}
		resp, _ := rt.Serve(context.Background(), ev)
		if resp.StatusCode != 400 {
			t.Errorf("%s without key: %d", route, resp.StatusCode)
		}
	}
}
