// Package user is family-hub-user: accounts, login (BE-03) and GET /v1/config.
package user

import (
	"context"
	"net/http"

	"family-hub/internal/platform/httpx"
)

// PublicConfig is what GET /v1/config reads.
type PublicConfig interface {
	Public(ctx context.Context) (map[string]any, int64)
}

// Service holds the dependencies of family-hub-user.
type Service struct {
	Config PublicConfig
}

// Register adds the routes served by family-hub-user. Keep in sync with template.yaml.
func (s *Service) Register(rt *httpx.Router) {
	// BE-03. Login/refresh are public and do not use Idempotency-Key (tokens must not be stored).
	rt.HandlePublic("POST /v1/auth/login", httpx.NotImplemented)
	rt.HandlePublic("POST /v1/auth/refresh", httpx.NotImplemented)

	rt.Handle("GET /v1/config", s.getConfig)
}

func (s *Service) getConfig(ctx context.Context, _ *httpx.Request) (*httpx.Response, error) {
	values, version := s.Config.Public(ctx)
	return httpx.JSON(http.StatusOK, map[string]any{"values": values, "version": version}), nil
}
