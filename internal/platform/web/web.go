// Package web builds the Gin engine every HTTP Lambda uses and adapts it to
// API Gateway HTTP API (payload 2.0) events through aws-lambda-go-api-proxy.
//
// The engine always: recovers panics with a generic Vietnamese error, logs one
// line per request without headers or body (S8), sets security headers, caps
// the body size, and answers unknown routes with {code, message}.
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/awslabs/aws-lambda-go-api-proxy/core"
	ginadapter "github.com/awslabs/aws-lambda-go-api-proxy/gin"
	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
)

// MaxBodyBytes fits a 200-block note (1000 chars/block, Vietnamese UTF-8). Notes
// larger than one DynamoDB item are split server-side (BE-05).
const MaxBodyBytes = 1024 * 1024

const identityKey = "familyhub.identity"

func init() { gin.SetMode(gin.ReleaseMode) }

// New returns a Gin engine with the shared middleware installed.
func New(log *slog.Logger) *gin.Engine {
	r := gin.New()
	r.RedirectTrailingSlash = false
	r.RedirectFixedPath = false
	r.HandleMethodNotAllowed = false
	r.Use(recoverer(log), requestLog(log), securityHeaders, limitBody)
	r.NoRoute(func(c *gin.Context) { Fail(c, apierr.RouteNotFound) })
	return r
}

// Lambda adapts the engine to API Gateway HTTP API events. stage is the API
// Gateway stage name: HTTP API puts it in front of the path ("/prod/v1/...").
func Lambda(r *gin.Engine, stage string) func(context.Context, events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	adapter := ginadapter.NewV2(r)
	if stage != "" && stage != "$default" {
		adapter.StripBasePath("/" + stage)
	}
	return adapter.ProxyWithContext
}

// Fail writes an API error and stops the chain. Unknown errors become
// INTERNAL_ERROR; their text goes to the (scrubbed) log, never to the client.
func Fail(c *gin.Context, err error) {
	apiErr := apierr.From(err)
	var known *apierr.Error
	if !errors.As(err, &known) {
		logger(c).ErrorContext(c.Request.Context(), "unhandled error", "err", err)
	}
	if apiErr.RetryAfterSeconds > 0 {
		c.Header("Retry-After", strconv.Itoa(apiErr.RetryAfterSeconds))
	}
	c.AbortWithStatusJSON(apiErr.Status, apiErr.Body())
}

// NotImplemented is the placeholder for routes whose ticket is not done yet.
func NotImplemented(c *gin.Context) { Fail(c, apierr.NotImplemented) }

// RequireIdentity reads the identity written by family-hub-user-authorizer.
// It never looks at headers, path, query or body (S7).
func RequireIdentity() gin.HandlerFunc {
	return func(c *gin.Context) {
		rc, ok := core.GetAPIGatewayV2ContextFromContext(c.Request.Context())
		if !ok {
			Fail(c, apierr.Unauthorized)
			return
		}
		id, err := authctx.FromRequestContext(rc)
		if err != nil {
			Fail(c, apierr.Unauthorized)
			return
		}
		c.Set(identityKey, id)
		c.Next()
	}
}

// Identity returns the verified caller. Only valid behind RequireIdentity.
func Identity(c *gin.Context) authctx.Identity {
	id, _ := c.Get(identityKey)
	v, _ := id.(authctx.Identity)
	return v
}

// DecodeJSON strictly decodes the body into v.
func DecodeJSON(c *gin.Context, v any) error {
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return apierr.PayloadTooLarge
		}
		return apierr.Validation("Dữ liệu gửi lên không đúng định dạng.")
	}
	return nil
}

// ReadBody reads the whole (size-limited) body and puts it back for handlers.
func ReadBody(c *gin.Context) ([]byte, error) {
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, apierr.PayloadTooLarge
		}
		return nil, apierr.Validation("Dữ liệu gửi lên không đúng định dạng.")
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, nil
}

const loggerKey = "familyhub.logger"

// Logger is the request's logger (logx: masks PII). Handlers log through it.
func Logger(c *gin.Context) *slog.Logger { return logger(c) }

func logger(c *gin.Context) *slog.Logger {
	if l, ok := c.Get(loggerKey); ok {
		return l.(*slog.Logger)
	}
	return slog.Default()
}

func recoverer(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(loggerKey, log)
		defer func() {
			if recover() != nil {
				// The panic value may contain user data: log only that it happened.
				log.ErrorContext(c.Request.Context(), "panic recovered", "route", c.FullPath())
				Fail(c, apierr.Internal)
			}
		}()
		c.Next()
	}
}

func requestLog(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		requestID := ""
		if rc, ok := core.GetAPIGatewayV2ContextFromContext(c.Request.Context()); ok {
			requestID = rc.RequestID
		}
		log.InfoContext(c.Request.Context(), "request",
			"method", c.Request.Method,
			"route", c.FullPath(), // the pattern, e.g. /v1/notes/:id, never the concrete ids
			"status", c.Writer.Status(),
			"latencyMs", time.Since(start).Milliseconds(),
			"requestId", requestID,
		)
	}
}

func securityHeaders(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	c.Next()
}

func limitBody(c *gin.Context) {
	if c.Request.ContentLength > MaxBodyBytes {
		Fail(c, apierr.PayloadTooLarge)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxBodyBytes)
	c.Next()
}
