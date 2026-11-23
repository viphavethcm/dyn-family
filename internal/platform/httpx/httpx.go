// Package httpx is a tiny router for API Gateway HTTP API (payload 2.0) events.
// Routes are matched on the exact RouteKey configured in template.yaml, so the
// gateway, the OpenAPI file and the code share one list of routes.
package httpx

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
)

// MaxBodyBytes fits a 200-block note (1000 chars/block, Vietnamese UTF-8). Notes
// larger than one DynamoDB item are split server-side (BE-05).
const MaxBodyBytes = 1024 * 1024

// Request is what handlers receive.
type Request struct {
	Method   string
	RouteKey string
	Path     map[string]string
	Query    map[string]string
	Headers  map[string]string // lower-cased names
	Body     []byte
	// Identity is set for routes behind the authorizer; zero for public routes.
	Identity authctx.Identity
	Raw      events.APIGatewayV2HTTPRequest
}

// Header returns a header value (case-insensitive).
func (r *Request) Header(name string) string { return r.Headers[strings.ToLower(name)] }

// DecodeJSON strictly decodes the body into v.
func (r *Request) DecodeJSON(v any) error {
	dec := json.NewDecoder(strings.NewReader(string(r.Body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return apierr.Validation("Dữ liệu gửi lên không đúng định dạng.")
	}
	return nil
}

// Response is what handlers return.
type Response struct {
	Status  int
	Body    any
	Headers map[string]string
}

// JSON builds a JSON response.
func JSON(status int, body any) *Response { return &Response{Status: status, Body: body} }

// Handler serves one route.
type Handler func(ctx context.Context, req *Request) (*Response, error)

// Middleware wraps a handler.
type Middleware func(Handler) Handler

type route struct {
	handler Handler
	public  bool
}

// Router dispatches by RouteKey, e.g. "GET /v1/topics/{id}/notes".
type Router struct {
	routes map[string]route
	log    *slog.Logger
}

// NewRouter creates an empty router.
func NewRouter(log *slog.Logger) *Router {
	return &Router{routes: map[string]route{}, log: log}
}

// Handle registers an authenticated route.
func (rt *Router) Handle(routeKey string, h Handler, mw ...Middleware) {
	rt.add(routeKey, h, false, mw)
}

// HandlePublic registers a route that is not behind the authorizer (login, refresh).
func (rt *Router) HandlePublic(routeKey string, h Handler, mw ...Middleware) {
	rt.add(routeKey, h, true, mw)
}

func (rt *Router) add(routeKey string, h Handler, public bool, mw []Middleware) {
	if _, dup := rt.routes[routeKey]; dup {
		panic("httpx: duplicate route " + routeKey)
	}
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	rt.routes[routeKey] = route{handler: h, public: public}
}

// RouteKeys lists registered routes (used by tests that compare with the template).
func (rt *Router) RouteKeys() []string {
	keys := make([]string, 0, len(rt.routes))
	for k := range rt.routes {
		keys = append(keys, k)
	}
	return keys
}

// Serve is the Lambda entry point.
func (rt *Router) Serve(ctx context.Context, ev events.APIGatewayV2HTTPRequest) (out events.APIGatewayV2HTTPResponse, _ error) {
	start := time.Now()
	status := 0
	defer func() {
		if p := recover(); p != nil {
			rt.log.ErrorContext(ctx, "panic", "route", ev.RouteKey, "requestId", ev.RequestContext.RequestID, "panic", "recovered")
			out = encode(rt.log, ctx, nil, apierr.Internal)
		}
		status = out.StatusCode
		rt.log.InfoContext(ctx, "request",
			"route", ev.RouteKey,
			"status", status,
			"latencyMs", time.Since(start).Milliseconds(),
			"requestId", ev.RequestContext.RequestID,
		)
	}()

	r, ok := rt.routes[ev.RouteKey]
	if !ok {
		return encode(rt.log, ctx, nil, apierr.RouteNotFound), nil
	}
	req, err := newRequest(ev)
	if err != nil {
		return encode(rt.log, ctx, nil, err), nil
	}
	if !r.public {
		id, err := authctx.FromRequest(ev)
		if err != nil {
			return encode(rt.log, ctx, nil, apierr.Unauthorized), nil
		}
		req.Identity = id
	}
	resp, err := r.handler(ctx, req)
	return encode(rt.log, ctx, resp, err), nil
}

func newRequest(ev events.APIGatewayV2HTTPRequest) (*Request, error) {
	body := []byte(ev.Body)
	if ev.IsBase64Encoded {
		decoded, err := base64.StdEncoding.DecodeString(ev.Body)
		if err != nil {
			return nil, apierr.Validation("Dữ liệu gửi lên không đúng định dạng.")
		}
		body = decoded
	}
	if len(body) > MaxBodyBytes {
		return nil, apierr.PayloadTooLarge
	}
	headers := make(map[string]string, len(ev.Headers))
	for k, v := range ev.Headers {
		headers[strings.ToLower(k)] = v
	}
	method := ev.RequestContext.HTTP.Method
	if method == "" {
		method, _, _ = strings.Cut(ev.RouteKey, " ")
	}
	return &Request{
		Method:   method,
		RouteKey: ev.RouteKey,
		Path:     nonNil(ev.PathParameters),
		Query:    nonNil(ev.QueryStringParameters),
		Headers:  headers,
		Body:     body,
		Raw:      ev,
	}, nil
}

func encode(log *slog.Logger, ctx context.Context, resp *Response, err error) events.APIGatewayV2HTTPResponse {
	headers := map[string]string{
		"Content-Type":           "application/json; charset=utf-8",
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	}
	if err != nil {
		apiErr := apierr.From(err)
		if apiErr.Status >= 500 {
			// The error text may contain AWS details; it goes to logs (scrubbed), never to the client.
			var known *apierr.Error
			if !errors.As(err, &known) {
				log.ErrorContext(ctx, "unhandled error", "err", err)
			}
		}
		if apiErr.RetryAfterSeconds > 0 {
			headers["Retry-After"] = strconv.Itoa(apiErr.RetryAfterSeconds)
		}
		return marshal(apiErr.Status, apiErr.Body(), headers)
	}
	if resp == nil {
		return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusNoContent, Headers: headers}
	}
	for k, v := range resp.Headers {
		headers[k] = v
	}
	if resp.Body == nil {
		return events.APIGatewayV2HTTPResponse{StatusCode: resp.Status, Headers: headers}
	}
	return marshal(resp.Status, resp.Body, headers)
}

func marshal(status int, body any, headers map[string]string) events.APIGatewayV2HTTPResponse {
	raw, err := json.Marshal(body)
	if err != nil {
		raw, _ = json.Marshal(apierr.Internal.Body())
		status = apierr.Internal.Status
	}
	return events.APIGatewayV2HTTPResponse{StatusCode: status, Headers: headers, Body: string(raw)}
}

// NotImplemented is the placeholder for routes whose ticket is not done yet.
func NotImplemented(context.Context, *Request) (*Response, error) {
	return nil, apierr.NotImplemented
}

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
