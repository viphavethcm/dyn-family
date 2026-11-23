package authctx

import (
	"errors"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

const (
	userA   = "11111111-1111-4111-8111-111111111111"
	familyA = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	userB   = "22222222-2222-4222-8222-222222222222"
	familyB = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

func reqWithAuthorizer(ctx map[string]any) events.APIGatewayV2HTTPRequest {
	return events.APIGatewayV2HTTPRequest{
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			Authorizer: &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{Lambda: ctx},
		},
	}
}

func TestReadsIdentityFromAuthorizerContext(t *testing.T) {
	id, err := FromRequestContext(reqWithAuthorizer(Identity{UserID: userA, FamilyID: familyA, Role: RoleMember}.ToContext()).RequestContext)
	if err != nil || id.UserID != userA || id.FamilyID != familyA || id.Role != RoleMember {
		t.Fatalf("got %+v %v", id, err)
	}
}

// S7: a caller authenticated as family A cannot switch to family B by sending B's ids
// in headers, path parameters, query string or body.
func TestS7_IgnoresIdsFromHeadersPathQueryAndBody(t *testing.T) {
	req := reqWithAuthorizer(Identity{UserID: userA, FamilyID: familyA, Role: RoleMember}.ToContext())
	req.Headers = map[string]string{"x-family-id": familyB, "x-user-id": userB, "familyid": familyB}
	req.PathParameters = map[string]string{"familyId": familyB, "userId": userB, "id": familyB}
	req.QueryStringParameters = map[string]string{"familyId": familyB, "userId": userB}
	req.Body = `{"familyId":"` + familyB + `","userId":"` + userB + `","role":"admin"}`

	id, err := FromRequestContext(req.RequestContext)
	if err != nil {
		t.Fatal(err)
	}
	if id.FamilyID != familyA || id.UserID != userA || id.Role != RoleMember {
		t.Fatalf("identity was taken from untrusted input: %+v", id)
	}
}

func TestRejectsMissingOrMalformedContext(t *testing.T) {
	cases := map[string]events.APIGatewayV2HTTPRequest{
		"no authorizer": {},
		"empty":         reqWithAuthorizer(map[string]any{}),
		"bad user":      reqWithAuthorizer(map[string]any{KeyUserID: "x", KeyFamilyID: familyA, KeyRole: RoleAdmin}),
		"bad family":    reqWithAuthorizer(map[string]any{KeyUserID: userA, KeyFamilyID: "FAMILY#x", KeyRole: RoleAdmin}),
		"bad role":      reqWithAuthorizer(map[string]any{KeyUserID: userA, KeyFamilyID: familyA, KeyRole: "root"}),
		"wrong types":   reqWithAuthorizer(map[string]any{KeyUserID: 1, KeyFamilyID: true, KeyRole: nil}),
	}
	for name, req := range cases {
		if _, err := FromRequestContext(req.RequestContext); !errors.Is(err, ErrNoIdentity) {
			t.Errorf("%s: expected ErrNoIdentity, got %v", name, err)
		}
	}
}
