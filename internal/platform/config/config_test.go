package config

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/logx"
)

type fakeLoader struct {
	rows  []Entry
	err   error
	calls int
}

func (f *fakeLoader) Load(context.Context) ([]Entry, error) {
	f.calls++
	return f.rows, f.err
}

type movable struct{ t time.Time }

func (m *movable) Now() time.Time { return m.t }

func newRepo(l Loader) (*Repository, *movable) {
	c := &movable{t: time.Date(2026, 11, 23, 8, 0, 0, 0, clock.Location)}
	return NewRepository(l, c, logx.New(&bytes.Buffer{}, slog.LevelDebug)), c
}

func TestDefaultsWhenTableEmptyOrUnreachable(t *testing.T) {
	ctx := context.Background()
	for name, l := range map[string]*fakeLoader{
		"empty":       {},
		"unreachable": {err: errors.New("AccessDenied")},
	} {
		r, _ := newRepo(l)
		if got := r.IdempotencyTTL(ctx); got != 168*time.Hour {
			t.Errorf("%s: ttl %v", name, got)
		}
		if got := r.Bool(ctx, "feature.x", false); got {
			t.Errorf("%s: bool default", name)
		}
		if v, _ := r.Public(ctx); len(v) != 0 {
			t.Errorf("%s: public must be empty", name)
		}
	}
}

func TestTypedValuesAndMalformedFallback(t *testing.T) {
	ctx := context.Background()
	r, _ := newRepo(&fakeLoader{rows: []Entry{
		{Key: "a.int", Value: "42", Type: TypeInt},
		{Key: "a.bad", Value: "forty", Type: TypeInt},
		{Key: "a.wrongType", Value: "42", Type: TypeString},
		{Key: "a.dur", Value: "15m", Type: TypeDuration},
		{Key: "a.bool", Value: "true", Type: TypeBool},
		{Key: KeyIdempotencyTTLHours, Value: "1", Type: TypeInt}, // below the safe floor
	}})
	if r.Int(ctx, "a.int", 0) != 42 || r.Int(ctx, "a.bad", 7) != 7 || r.Int(ctx, "a.wrongType", 7) != 7 {
		t.Fatal("int handling")
	}
	if r.Duration(ctx, "a.dur", 0) != 15*time.Minute || !r.Bool(ctx, "a.bool", false) {
		t.Fatal("duration/bool handling")
	}
	if r.IdempotencyTTL(ctx) != 168*time.Hour {
		t.Fatal("unsafe TTL must fall back to default")
	}
}

// S2: GET /v1/config only exposes public, non-secret rows.
func TestS2_PublicSubsetExcludesPrivateAndSecretRefs(t *testing.T) {
	r, _ := newRepo(&fakeLoader{rows: []Entry{
		{Key: "quotes.version", Value: "3", Type: TypeInt, Visibility: VisibilityPublic, Version: 4},
		{Key: "app.minVersion", Value: "1.0.0", Type: TypeString, Visibility: VisibilityPublic, Version: 2},
		{Key: "auth.argon2.memoryKiB", Value: "65536", Type: TypeInt, Visibility: "private", Version: 9},
		{Key: "auth.signingKeyParam", Value: "/family-hub/prod/signing-key", Type: TypeSecretRef, Visibility: VisibilityPublic, Version: 10},
		{Key: "no.visibility", Value: "x", Type: TypeString, Version: 11},
	}})
	values, version := r.Public(context.Background())
	if len(values) != 2 || values["quotes.version"] != int64(3) || values["app.minVersion"] != "1.0.0" {
		t.Fatalf("got %v", values)
	}
	if version != 4 {
		t.Fatalf("version must only consider public rows, got %d", version)
	}
}

func TestCacheTTL(t *testing.T) {
	ctx := context.Background()
	l := &fakeLoader{rows: []Entry{{Key: "k", Value: "1", Type: TypeInt}}}
	r, c := newRepo(l)
	r.Int(ctx, "k", 0)
	r.Int(ctx, "k", 0)
	if l.calls != 1 {
		t.Fatalf("expected cached read, calls=%d", l.calls)
	}
	c.t = c.t.Add(CacheTTL)
	l.rows = []Entry{{Key: "k", Value: "2", Type: TypeInt}}
	if r.Int(ctx, "k", 0) != 2 || l.calls != 2 {
		t.Fatal("cache must refresh after TTL")
	}
	// A failed refresh keeps the last good copy.
	c.t = c.t.Add(CacheTTL)
	l.err = errors.New("throttled")
	if r.Int(ctx, "k", 0) != 2 {
		t.Fatal("stale value must survive a failed refresh")
	}
}
