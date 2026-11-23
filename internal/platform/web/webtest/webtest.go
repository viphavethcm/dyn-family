// Package webtest sends API Gateway HTTP API events through the real Lambda
// adapter, so tests cover the same path conversion and authorizer context as
// production.
package webtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/web"
)

// Stage matches the API Gateway stage in template.yaml.
const Stage = "prod"

// Request describes one call.
type Request struct {
	Method   string
	Path     string // without the stage, e.g. /v1/topics
	Headers  map[string]string
	Body     string
	Identity *authctx.Identity // nil = request did not pass the authorizer
}

// Response is the decoded Lambda response.
type Response struct {
	Status  int
	Headers map[string]string
	Body    string
}

// JSON decodes the body into a map.
func (r Response) JSON(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(r.Body), &m); err != nil {
		t.Fatalf("body is not a JSON object: %q", r.Body)
	}
	return m
}

// Code returns the "code" field of an error body.
func (r Response) Code(t *testing.T) string {
	c, _ := r.JSON(t)["code"].(string)
	return c
}

// Do sends the request through web.Lambda like API Gateway would.
func Do(t *testing.T, r *gin.Engine, req Request) Response {
	t.Helper()
	ev := events.APIGatewayV2HTTPRequest{
		Version:  "2.0",
		RawPath:  "/" + Stage + req.Path,
		Headers:  req.Headers,
		Body:     req.Body,
		RouteKey: req.Method + " " + req.Path,
	}
	if path, query, ok := strings.Cut(req.Path, "?"); ok {
		ev.RawPath, ev.RawQueryString = "/"+Stage+path, query
	}
	ev.RequestContext.Stage = Stage
	ev.RequestContext.DomainName = "example.execute-api.local"
	ev.RequestContext.RequestID = "req-1"
	ev.RequestContext.HTTP.Method = req.Method
	ev.RequestContext.HTTP.Path = ev.RawPath
	if req.Identity != nil {
		ev.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{Lambda: req.Identity.ToContext()}
	}
	resp, err := web.Lambda(r, Stage)(context.Background(), ev)
	if err != nil {
		t.Fatalf("adapter error: %v", err)
	}
	return Response{Status: resp.StatusCode, Headers: resp.Headers, Body: resp.Body}
}
