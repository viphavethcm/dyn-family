// Package personality is family-hub-user-personality: data owned by one user
// (topics, notes, cards, reviews). Every repository call is scoped with
// store.ForUser(web.Identity(c)) (S7).
package personality

import (
	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/web"
)

// Service holds the dependencies of family-hub-user-personality.
type Service struct {
	// writes wraps POST/PUT handlers (Idempotency-Key required).
	writes gin.HandlerFunc
	// deletes wraps DELETE handlers (Idempotency-Key optional).
	deletes gin.HandlerFunc
}

// NewService builds the service from idempotency options.
func NewService(o idempotency.Options) *Service {
	writes, deletes := o, o
	writes.Required, deletes.Required = true, false
	return &Service{writes: idempotency.Middleware(writes), deletes: idempotency.Middleware(deletes)}
}

// Register adds the routes served by this function. Keep in sync with template.yaml.
// Handlers arrive with BE-04 (topics), BE-05 (notes), BE-06 and BE-10 (cards).
func (s *Service) Register(r *gin.Engine) {
	v1 := r.Group("/v1", web.RequireIdentity())

	v1.GET("/topics", web.NotImplemented)
	v1.POST("/topics", s.writes, web.NotImplemented)

	v1.GET("/topics/:id/notes", web.NotImplemented)
	v1.POST("/topics/:id/notes", s.writes, web.NotImplemented)
	v1.GET("/notes/:id", web.NotImplemented)
	v1.PUT("/notes/:id", s.writes, web.NotImplemented)
	v1.DELETE("/notes/:id", s.deletes, web.NotImplemented)

	v1.POST("/notes/:id/cards", s.writes, web.NotImplemented)
	v1.GET("/topics/:id/cards", web.NotImplemented)
	v1.PUT("/cards/:id", s.writes, web.NotImplemented)
	v1.DELETE("/cards/:id", s.deletes, web.NotImplemented)
}
