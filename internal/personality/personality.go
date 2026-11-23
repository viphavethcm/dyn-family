// Package personality is family-hub-user-personality: data owned by one user
// (topics, notes, cards, reviews). Every repository call is scoped with
// store.ForUser(req.Identity) (S7).
package personality

import (
	"family-hub/internal/platform/httpx"
	"family-hub/internal/platform/idempotency"
)

// Service holds the dependencies of family-hub-user-personality.
type Service struct {
	// Writes wraps POST/PUT handlers (Idempotency-Key required).
	Writes httpx.Middleware
	// Deletes wraps DELETE handlers (Idempotency-Key optional).
	Deletes httpx.Middleware
}

// NewService builds the service from idempotency options.
func NewService(o idempotency.Options) *Service {
	writes, deletes := o, o
	writes.Required, deletes.Required = true, false
	return &Service{Writes: idempotency.Middleware(writes), Deletes: idempotency.Middleware(deletes)}
}

// Register adds the routes served by this function. Keep in sync with template.yaml.
// Handlers arrive with BE-04 (topics), BE-05 (notes), BE-06 and BE-10 (cards).
func (s *Service) Register(rt *httpx.Router) {
	rt.Handle("GET /v1/topics", httpx.NotImplemented)
	rt.Handle("POST /v1/topics", httpx.NotImplemented, s.Writes)

	rt.Handle("GET /v1/topics/{id}/notes", httpx.NotImplemented)
	rt.Handle("POST /v1/topics/{id}/notes", httpx.NotImplemented, s.Writes)
	rt.Handle("GET /v1/notes/{id}", httpx.NotImplemented)
	rt.Handle("PUT /v1/notes/{id}", httpx.NotImplemented, s.Writes)
	rt.Handle("DELETE /v1/notes/{id}", httpx.NotImplemented, s.Deletes)

	rt.Handle("POST /v1/notes/{id}/cards", httpx.NotImplemented, s.Writes)
	rt.Handle("GET /v1/topics/{id}/cards", httpx.NotImplemented)
	rt.Handle("PUT /v1/cards/{id}", httpx.NotImplemented, s.Writes)
	rt.Handle("DELETE /v1/cards/{id}", httpx.NotImplemented, s.Deletes)
}
