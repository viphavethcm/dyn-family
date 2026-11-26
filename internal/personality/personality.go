// Package personality is family-hub-user-personality: data owned by one user
// (topics, notes, cards, reviews). Every repository call is scoped with
// store.ForUser(web.Identity(c)) (S7).
package personality

import (
	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/media"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Service holds the dependencies of family-hub-user-personality.
type Service struct {
	Store store.Store
	Clock clock.Clock
	// Media signs vocabulary picture uploads and reads (BE-18).
	Media media.Store

	// writes wraps POST/PUT handlers (Idempotency-Key required).
	writes gin.HandlerFunc
	// deletes wraps DELETE handlers (Idempotency-Key optional).
	deletes gin.HandlerFunc
}

// NewService builds the service from idempotency options.
func NewService(o idempotency.Options, photos media.Store) *Service {
	writes, deletes := o, o
	writes.Required, deletes.Required = true, false
	return &Service{
		Store: o.Store, Clock: o.Clock, Media: photos,
		writes: idempotency.Middleware(writes), deletes: idempotency.Middleware(deletes),
	}
}

// Register adds the routes served by this function. Keep in sync with template.yaml.
// BE-04 topics, BE-05 notes, BE-06 cards, BE-10 card grid, BE-08/09 reviews.
func (s *Service) Register(r *gin.Engine) {
	v1 := r.Group("/v1", web.RequireIdentity())

	v1.GET("/topics", s.listTopics) // BE-04, R1 BE-20
	v1.POST("/topics", s.writes, s.createTopic)
	v1.PUT("/topics/:id", s.writes, s.updateTopic)     // UI 25/11: rename, colour, icon
	v1.DELETE("/topics/:id", s.deletes, s.deleteTopic) // UI 25/11: with notes and cards

	v1.GET("/topics/:id/notes", s.listNotes) // BE-05, R1 BE-22/24
	v1.POST("/topics/:id/notes", s.writes, s.createNote)
	v1.GET("/notes/:id", s.getNote)
	v1.PUT("/notes/:id", s.writes, s.updateNote)
	v1.DELETE("/notes/:id", s.deletes, s.deleteNote)
	v1.PUT("/notes/:id/favorite", s.writes, s.setFavorite)

	v1.GET("/topics/:id/cards", s.listCards)                  // R1 BE-23
	v1.POST("/topics/:id/cards", s.writes, s.createTopicCard) // R1 BE-22
	v1.POST("/notes/:id/cards", s.writes, s.createCard)
	v1.PUT("/cards/:id", s.writes, s.updateCard)
	v1.DELETE("/cards/:id", s.deletes, s.deleteCard)

	v1.POST("/vocab/photos", s.writes, s.newVocabPhoto) // BE-18
	v1.POST("/vocab/sounds", s.writes, s.newVocabSound) // pronunciation MP3 (Di, 27/11)
	v1.POST("/topics/:id/vocab", s.writes, s.createVocab)

	v1.POST("/reviews", s.writes, s.createReview) // BE-08
	v1.DELETE("/reviews/:id", s.deletes, s.undoReview)
	v1.GET("/review/history", s.reviewHistory)
	v1.GET("/review/overview", s.reviewOverview) // R1 BE-21
	v1.GET("/review/queue", s.reviewQueue)
}
