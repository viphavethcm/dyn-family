// Package idempotency makes write requests safe to retry (DoD): the first request
// with a given Idempotency-Key runs, every retry with the same key and the same
// request gets the stored response, and a different request with that key is rejected.
//
// Records live in the service's own table under partition IDEMP#<userId> and
// expire through DynamoDB TTL. Auth endpoints do not use this middleware so that
// tokens are never stored.
package idempotency

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/httpx"
	"family-hub/internal/platform/store"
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

// Middleware returns the idempotency middleware.
func Middleware(o Options) httpx.Middleware {
	return func(next httpx.Handler) httpx.Handler {
		return func(ctx context.Context, req *httpx.Request) (*httpx.Response, error) {
			key := req.Header(Header)
			if key == "" {
				if o.Required {
					return nil, apierr.IdempotencyKeyRequired
				}
				return next(ctx, req)
			}
			if !keyPattern.MatchString(key) {
				return nil, apierr.Validation("Mã chống gửi trùng không hợp lệ.")
			}
			return run(ctx, o, req, key, next)
		}
	}
}

func run(ctx context.Context, o Options, req *httpx.Request, key string, next httpx.Handler) (*httpx.Response, error) {
	p := store.ForIdempotency(req.Identity)
	sk := "KEY#" + key
	now := o.Clock.Now()
	hash := requestHash(req)
	mine := record{
		State:       stateInProgress,
		RequestHash: hash,
		LockUntil:   now.Add(lockFor).Unix(),
		ExpiresAt:   now.Add(o.TTL(ctx)).Unix(),
		Version:     1,
	}

	err := o.Store.Put(ctx, p, sk, mine, store.Condition{MustNotExist: true})
	if errors.Is(err, store.ErrConditionFailed) {
		var existing record
		if err := o.Store.Get(ctx, p, sk, &existing); err != nil {
			return nil, err
		}
		switch {
		case existing.RequestHash != hash:
			return nil, apierr.IdempotencyKeyReused
		case existing.State == stateCompleted:
			return replay(existing), nil
		case existing.LockUntil > now.Unix():
			return nil, apierr.IdempotencyInProgress
		}
		// A previous attempt died mid-flight: take over its lock.
		mine.Version = existing.Version + 1
		if err := o.Store.Put(ctx, p, sk, mine, store.Condition{ExpectedVersion: store.Version(existing.Version)}); err != nil {
			if errors.Is(err, store.ErrConditionFailed) {
				return nil, apierr.IdempotencyInProgress
			}
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	resp, handlerErr := next(ctx, req)
	status, body := outcome(resp, handlerErr)
	if status >= 500 {
		// Let the client retry: drop the lock (best effort, TTL cleans up otherwise).
		if err := o.Store.Delete(ctx, p, sk, store.Condition{ExpectedVersion: store.Version(mine.Version)}); err != nil {
			o.Log.WarnContext(ctx, "idempotency release failed", "err", err)
		}
		return resp, handlerErr
	}
	done := mine
	done.State, done.Status, done.Body, done.Version = stateCompleted, status, body, mine.Version+1
	if err := o.Store.Put(ctx, p, sk, done, store.Condition{ExpectedVersion: store.Version(mine.Version)}); err != nil {
		// The write itself succeeded; a retry will either replay or see IN_PROGRESS until the lock expires.
		o.Log.WarnContext(ctx, "idempotency complete failed", "err", err)
	}
	return resp, handlerErr
}

// requestHash binds the key to the method, the concrete path and the body.
func requestHash(req *httpx.Request) string {
	h := sha256.New()
	h.Write([]byte(req.Method + " " + req.Raw.RawPath + "\n"))
	h.Write(req.Body)
	return hex.EncodeToString(h.Sum(nil))
}

func outcome(resp *httpx.Response, err error) (int, string) {
	if err != nil {
		e := apierr.From(err)
		raw, _ := json.Marshal(e.Body())
		return e.Status, string(raw)
	}
	if resp == nil {
		return http.StatusNoContent, ""
	}
	if resp.Body == nil {
		return resp.Status, ""
	}
	raw, err := json.Marshal(resp.Body)
	if err != nil {
		return http.StatusInternalServerError, ""
	}
	return resp.Status, string(raw)
}

func replay(r record) *httpx.Response {
	resp := &httpx.Response{Status: r.Status, Headers: map[string]string{ReplayedHeader: "true"}}
	if r.Body != "" {
		resp.Body = json.RawMessage(r.Body)
	}
	return resp
}
