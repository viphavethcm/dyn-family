// Package user is family-hub-user: accounts, login (BE-03) and GET /v1/config.
package user

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/web"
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
func (s *Service) Register(r *gin.Engine) {
	v1 := r.Group("/v1")
	// BE-03. Login/refresh are public and do not use Idempotency-Key (tokens must not be stored).
	v1.POST("/auth/login", web.NotImplemented)
	v1.POST("/auth/refresh", web.NotImplemented)

	authed := v1.Group("", web.RequireIdentity())
	authed.GET("/config", s.getConfig)
}

func (s *Service) getConfig(c *gin.Context) {
	values, version := s.Config.Public(c.Request.Context())
	c.JSON(http.StatusOK, gin.H{"values": values, "version": version})
}
