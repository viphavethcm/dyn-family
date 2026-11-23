package personality

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
	"family-hub/internal/platform/web/webtest"
)

func engine() *gin.Engine {
	log := logx.New(&bytes.Buffer{}, slog.LevelDebug)
	r := web.New(log)
	NewService(idempotency.Options{
		Store: store.NewMemory(),
		Clock: clock.System{},
		TTL:   func(context.Context) time.Duration { return time.Hour },
		Log:   log,
	}).Register(r)
	return r
}

// DoD: write routes reject requests without Idempotency-Key even before the
// handler exists, so the contract holds from day one.
func TestDoD_WritesRequireIdempotencyKey(t *testing.T) {
	r := engine()
	id := authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleMember}
	cases := [][2]string{{"POST", "/v1/topics"}, {"POST", "/v1/topics/t/notes"}, {"PUT", "/v1/notes/n"}, {"POST", "/v1/notes/n/cards"}, {"PUT", "/v1/cards/c"}}
	for _, c := range cases {
		resp := webtest.Do(t, r, webtest.Request{Method: c[0], Path: c[1], Body: "{}", Identity: &id})
		if resp.Status != 400 || resp.Code(t) != "IDEMPOTENCY_KEY_REQUIRED" {
			t.Errorf("%s %s without key: %d %s", c[0], c[1], resp.Status, resp.Body)
		}
	}
}
