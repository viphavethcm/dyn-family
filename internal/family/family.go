// Package family is family-hub-user-family: data shared by every member of the
// caller's family (events, calendar, goals, motivational quotes, home dashboard).
// Every repository call is scoped with store.ForFamily(web.Identity(c)) (S7).
package family

import (
	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/media"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Service holds the dependencies of family-hub-user-family.
type Service struct {
	Store  store.Store
	Clock  clock.Clock
	Config QuoteSource
	// Media signs goal photo uploads and reads (BE-13).
	Media media.Store

	writes  gin.HandlerFunc
	deletes gin.HandlerFunc
}

// NewService builds the service. o.Store is the family table.
func NewService(o idempotency.Options, cfg QuoteSource, photos media.Store) *Service {
	writes, deletes := o, o
	writes.Required, deletes.Required = true, false
	return &Service{
		Store: o.Store, Clock: o.Clock, Config: cfg, Media: photos,
		writes: idempotency.Middleware(writes), deletes: idempotency.Middleware(deletes),
	}
}

// Register adds the routes served by this function. Keep in sync with template.yaml.
func (s *Service) Register(r *gin.Engine) {
	v1 := r.Group("/v1", web.RequireIdentity())

	v1.GET("/quotes", s.listQuotes) // BE-12

	v1.GET("/events", s.listEvents) // BE-11
	v1.POST("/events", s.writes, s.createEvent)
	v1.PUT("/events/:id", s.writes, s.updateEvent)
	v1.DELETE("/events/:id", s.deletes, s.deleteEvent)
	v1.GET("/home/today", s.homeToday)

	v1.POST("/goals/photos", s.writes, s.newGoalPhoto) // BE-13
	v1.POST("/goals", s.writes, s.createGoal)
	v1.GET("/goals", s.listGoals)
	v1.GET("/goals/:id", s.getGoal)
	v1.POST("/goals/:id/contributions", s.writes, s.contribute) // BE-14
}
