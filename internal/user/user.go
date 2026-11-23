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
	Config  PublicConfig
	Auth    *Auth
	Members MemberStore
}

// Register adds the routes served by family-hub-user. Keep in sync with template.yaml.
func (s *Service) Register(r *gin.Engine) {
	v1 := r.Group("/v1")
	// Login/refresh are public and do not use Idempotency-Key (tokens must never be stored).
	v1.POST("/auth/login", s.Auth.login)
	v1.POST("/auth/refresh", s.Auth.refresh)

	authed := v1.Group("", web.RequireIdentity())
	authed.GET("/config", s.getConfig)

	// BE-17: family accounts. No idempotency store: temporary passwords
	// must never be stored in plain text.
	authed.GET("/family/members", s.listMembers)
	authed.POST("/family/members", s.createMember)
	authed.POST("/family/members/:id/reset-password", s.resetPassword)
	authed.POST("/account/password", s.changePassword)
}

func (s *Service) getConfig(c *gin.Context) {
	values, version := s.Config.Public(c.Request.Context())
	c.JSON(http.StatusOK, gin.H{"values": values, "version": version})
}
