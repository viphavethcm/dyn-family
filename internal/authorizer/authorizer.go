// Package authorizer is family-hub-user-authorizer, the API Gateway Lambda
// authorizer (HTTP API, payload 2.0, simple responses). It only verifies the
// bearer token and hands the verified identity to the services (S7). It never
// returns an error to API Gateway, so a failure always means "deny".
package authorizer

import (
	"context"
	"log/slog"
	"strings"

	"github.com/aws/aws-lambda-go/events"

	"family-hub/internal/platform/authctx"
)

// maxTokenLength rejects absurd headers before any verification work.
const maxTokenLength = 4096

// Verifier checks a token and returns the identity it was issued to.
type Verifier interface {
	Verify(ctx context.Context, token string) (authctx.Identity, error)
}

// DenyAll is the verifier until BE-03 chooses the token format: every request is denied.
type DenyAll struct{}

func (DenyAll) Verify(context.Context, string) (authctx.Identity, error) {
	return authctx.Identity{}, authctx.ErrNoIdentity
}

// Handler returns the Lambda handler.
func Handler(v Verifier, log *slog.Logger) func(context.Context, events.APIGatewayV2CustomAuthorizerV2Request) (events.APIGatewayV2CustomAuthorizerSimpleResponse, error) {
	return func(ctx context.Context, req events.APIGatewayV2CustomAuthorizerV2Request) (events.APIGatewayV2CustomAuthorizerSimpleResponse, error) {
		deny := events.APIGatewayV2CustomAuthorizerSimpleResponse{IsAuthorized: false}
		token, ok := bearer(req)
		if !ok {
			log.InfoContext(ctx, "authorizer deny", "reason", "malformed header", "route", req.RouteKey)
			return deny, nil
		}
		id, err := v.Verify(ctx, token)
		if err == nil {
			err = id.Validate()
		}
		if err != nil {
			log.InfoContext(ctx, "authorizer deny", "reason", "invalid token", "route", req.RouteKey)
			return deny, nil
		}
		return events.APIGatewayV2CustomAuthorizerSimpleResponse{IsAuthorized: true, Context: id.ToContext()}, nil
	}
}

func bearer(req events.APIGatewayV2CustomAuthorizerV2Request) (string, bool) {
	h := ""
	for k, v := range req.Headers {
		if strings.EqualFold(k, "authorization") {
			h = v
			break
		}
	}
	scheme, token, found := strings.Cut(strings.TrimSpace(h), " ")
	token = strings.TrimSpace(token)
	if !found || !strings.EqualFold(scheme, "bearer") || token == "" || len(token) > maxTokenLength || strings.ContainsAny(token, " \t") {
		return "", false
	}
	return token, true
}
