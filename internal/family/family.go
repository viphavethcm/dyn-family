// Package family is family-hub-user-family: data shared by every member of the
// caller's family (events, calendar, goals, motivational quotes, home dashboard).
// Every repository call is scoped with store.ForFamily(web.Identity(c)) (S7).
package family

import (
	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/idempotency"
)

// Service holds the dependencies of family-hub-user-family.
type Service struct {
	writes  gin.HandlerFunc
	deletes gin.HandlerFunc
}

// NewService builds the service from idempotency options.
func NewService(o idempotency.Options) *Service {
	writes, deletes := o, o
	writes.Required, deletes.Required = true, false
	return &Service{writes: idempotency.Middleware(writes), deletes: idempotency.Middleware(deletes)}
}

// Register adds the routes served by this function. Keep in sync with template.yaml.
// No route yet: events, home/today and quotes arrive in BE-11/BE-12 (sprint 4),
// goals in BE-13/BE-14 (sprint 5, needs S3 approval).
func (s *Service) Register(*gin.Engine) {}
