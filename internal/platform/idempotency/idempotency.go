// Package idempotency makes write requests safe to retry (DoD): the first request
// with a given Idempotency-Key runs, every retry with the same key and the same
// request gets the stored response, and a different request with that key is rejected.
//
// Records live in the service's own table under partition IDEMP#<userId> and
// expire through DynamoDB TTL. Auth endpoints do not use this middleware so that
// tokens are never stored.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

// Header is the request header name.
const Header = "Idempotency-Key"

// ReplayedHeader marks a response served from the store.
const ReplayedHeader = "Idempotent-Replayed"

// lockFor bounds how long an in-flight request blocks retries (Lambda timeout is 10s).
const lockFor = 30 * time.Second

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

const (
	stateInProgress = "IN_PROGRESS"
	stateCompleted  = "COMPLETED"
)

type record struct {
	State       string `dynamodbav:"state"`
	RequestHash string `dynamodbav:"requestHash"`
	Status      int    `dynamodbav:"status,omitempty"`
	Body        string `dynamodbav:"body,omitempty"`
	LockUntil   int64  `dynamodbav:"lockUntil"`
	ExpiresAt   int64  `dynamodbav:"expiresAt"`
	Version     int64  `dynamodbav:"version"`
}

// Options configure the middleware.
type Options struct {
	Store store.Store
	Clock clock.Clock
	// TTL returns how long records are kept (read from product_config).
	TTL func(ctx context.Context) time.Duration
	Log *slog.Logger
	// Required rejects requests without the header (POST, PUT). DELETE uses false.
	Required bool
}

// Middleware returns the Gin middleware. It must run after web.RequireIdentity.
func Middleware(o Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.GetHeader(Header)
		if key == "" {
			if o.Required {
				web.Fail(c, apierr.IdempotencyKeyRequired)
				return
			}
			c.Next()
			return
		}
		if !keyPattern.MatchString(key) {
			web.Fail(c, apierr.Validation("Mã chống gửi trùng không hợp lệ."))
			return
		}
		if err := run(c, o, key); err != nil {
			web.Fail(c, err)
		}
	}
}

func run(c *gin.Context, o Options, key string) error {
	ctx := c.Request.Context()
	body, err := web.ReadBody(c)
	if err != nil {
		return err
	}
	p := store.ForIdempotency(web.Identity(c))
	sk := "KEY#" + key
	now := o.Clock.Now()
	hash := requestHash(c.Request.Method, c.Request.URL.Path, body)
	mine := record{
		State:       stateInProgress,
		RequestHash: hash,
		LockUntil:   now.Add(lockFor).Unix(),
		ExpiresAt:   now.Add(o.TTL(ctx)).Unix(),
		Version:     1,
	}

	err = o.Store.Put(ctx, p, sk, mine, store.Condition{MustNotExist: true})
	if errors.Is(err, store.ErrConditionFailed) {
		var existing record
		if err := o.Store.Get(ctx, p, sk, &existing); err != nil {
			return err
		}
		switch {
		case existing.RequestHash != hash:
			return apierr.IdempotencyKeyReused
		case existing.State == stateCompleted:
			replay(c, existing)
			return nil
		case existing.LockUntil > now.Unix():
			return apierr.IdempotencyInProgress
		}
		// A previous attempt died mid-flight: take over its lock.
		mine.Version = existing.Version + 1
		if err := o.Store.Put(ctx, p, sk, mine, store.Condition{ExpectedVersion: store.Version(existing.Version)}); err != nil {
			if errors.Is(err, store.ErrConditionFailed) {
				return apierr.IdempotencyInProgress
			}
			return err
		}
	} else if err != nil {
		return err
	}

	rec := &recorder{ResponseWriter: c.Writer}
	c.Writer = rec
	c.Next()

	status := rec.Status()
	if status >= 500 {
		// Let the client retry: drop the lock (best effort, TTL cleans up otherwise).
		if err := o.Store.Delete(ctx, p, sk, store.Condition{ExpectedVersion: store.Version(mine.Version)}); err != nil {
			o.Log.WarnContext(ctx, "idempotency release failed", "err", err)
		}
		return nil
	}
	done := mine
	done.State, done.Status, done.Body, done.Version = stateCompleted, status, rec.body.String(), mine.Version+1
	if err := o.Store.Put(ctx, p, sk, done, store.Condition{ExpectedVersion: store.Version(mine.Version)}); err != nil {
		// The write itself succeeded; a retry will either replay or see IN_PROGRESS until the lock expires.
		o.Log.WarnContext(ctx, "idempotency complete failed", "err", err)
	}
	return nil
}

// requestHash binds the key to the method, the concrete path and the body.
func requestHash(method, path string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(method + " " + path + "\n"))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func replay(c *gin.Context, r record) {
	c.Header(ReplayedHeader, "true")
	if r.Body == "" {
		c.AbortWithStatus(r.Status)
		return
	}
	c.Data(r.Status, "application/json; charset=utf-8", []byte(r.Body))
	c.Abort()
}

// recorder copies the response body so it can be stored for replays.
type recorder struct {
	gin.ResponseWriter
	body bytes.Buffer
}

func (r *recorder) Write(b []byte) (int, error) {
	r.body.Write(b)
	return r.ResponseWriter.Write(b)
}

func (r *recorder) WriteString(s string) (int, error) {
	r.body.WriteString(s)
	return r.ResponseWriter.WriteString(s)
}

var _ http.ResponseWriter = (*recorder)(nil)
