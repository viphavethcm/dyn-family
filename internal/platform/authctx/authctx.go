// Package authctx extracts the caller's identity. The ONLY source is the context
// written by family-hub-user-authorizer after verifying the token (S7): headers,
// path, query string and body are never consulted.
package authctx

import (
	"errors"
	"fmt"

	"github.com/aws/aws-lambda-go/events"
	"github.com/google/uuid"
)

// Context keys set by the authorizer (simple response "context").
const (
	KeyUserID   = "userId"
	KeyFamilyID = "familyId"
	KeyRole     = "role"
)

// Roles inside a family.
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// ErrNoIdentity means the request did not pass through the authorizer.
var ErrNoIdentity = errors.New("authctx: no verified identity")

// Identity is the verified caller. Repositories derive every key from it.
type Identity struct {
	UserID   string
	FamilyID string
	Role     string
}

// ToContext is what the authorizer returns to API Gateway.
func (i Identity) ToContext() map[string]any {
	return map[string]any{KeyUserID: i.UserID, KeyFamilyID: i.FamilyID, KeyRole: i.Role}
}

// Validate checks that ids are UUIDs and the role is known.
func (i Identity) Validate() error {
	if _, err := uuid.Parse(i.UserID); err != nil {
		return fmt.Errorf("%w: bad userId", ErrNoIdentity)
	}
	if _, err := uuid.Parse(i.FamilyID); err != nil {
		return fmt.Errorf("%w: bad familyId", ErrNoIdentity)
	}
	if i.Role != RoleAdmin && i.Role != RoleMember {
		return fmt.Errorf("%w: bad role", ErrNoIdentity)
	}
	return nil
}

// FromRequest reads the identity from the Lambda authorizer context.
func FromRequest(req events.APIGatewayV2HTTPRequest) (Identity, error) {
	if req.RequestContext.Authorizer == nil || req.RequestContext.Authorizer.Lambda == nil {
		return Identity{}, ErrNoIdentity
	}
	ctx := req.RequestContext.Authorizer.Lambda
	id := Identity{
		UserID:   str(ctx[KeyUserID]),
		FamilyID: str(ctx[KeyFamilyID]),
		Role:     str(ctx[KeyRole]),
	}
	if err := id.Validate(); err != nil {
		return Identity{}, err
	}
	return id, nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
