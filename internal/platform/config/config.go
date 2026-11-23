// Package config reads runtime configuration from the family-hub-product-config
// table (S2). Di owns the values; the code only knows key names and safe defaults.
//
// Schema (one partition, read in a single Query):
//
//	pk          S  always "CONFIG"
//	sk          S  key, dotted lower camel case, e.g. "idempotency.ttlHours"
//	value       S  value encoded as text
//	valueType   S  string | int | bool | duration | json | secretRef
//	visibility  S  public | private (missing = private)
//	version     N  incremented by Di on every change
//	updatedAt   S  RFC 3339
//	description S  free text for Di
//
// Secrets never live here. A "secretRef" row holds only the name/ARN of an SSM
// SecureString or Secrets Manager secret and is never public.
package config

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"family-hub/internal/platform/clock"
)

// Partition is the fixed partition key of every config row.
const Partition = "CONFIG"

// Value types.
const (
	TypeString    = "string"
	TypeInt       = "int"
	TypeBool      = "bool"
	TypeDuration  = "duration"
	TypeJSON      = "json"
	TypeSecretRef = "secretRef"
)

// VisibilityPublic marks rows returned by GET /v1/config.
const VisibilityPublic = "public"

// Keys used by the code. Every key is listed in docs/CONFIG_REQUESTS.md.
const (
	KeyIdempotencyTTLHours = "idempotency.ttlHours"

	// BE-03 (docs/CONFIG_REQUESTS.md).
	KeyAuthPublicKeys       = "auth.publicKeys"       // json {kid: base64 Ed25519 public key}
	KeyAuthSigningKeyParam  = "auth.signingKeyParam"  // secretRef: SSM SecureString name
	KeyAuthAccessTokenTTL   = "auth.accessTokenTtl"   // duration
	KeyAuthArgon2MemoryKiB  = "auth.argon2.memoryKiB" // int
	KeyAuthArgon2Iterations = "auth.argon2.iterations"
	KeyAuthArgon2Threads    = "auth.argon2.parallelism"
)

// DefaultIdempotencyTTLHours covers a week offline before the outbox syncs.
const DefaultIdempotencyTTLHours = 168

// CacheTTL bounds how stale a value can be after Di edits the table.
const CacheTTL = 60 * time.Second

const retryAfterFailure = 5 * time.Second

// Entry is one row.
type Entry struct {
	Key         string `dynamodbav:"sk" json:"key"`
	Value       string `dynamodbav:"value" json:"value"`
	Type        string `dynamodbav:"valueType" json:"valueType"`
	Visibility  string `dynamodbav:"visibility" json:"visibility"`
	Version     int64  `dynamodbav:"version" json:"version"`
	UpdatedAt   string `dynamodbav:"updatedAt" json:"updatedAt"`
	Description string `dynamodbav:"description" json:"description,omitempty"`
}

// Loader fetches all rows.
type Loader interface {
	Load(ctx context.Context) ([]Entry, error)
}

// Repository caches rows for CacheTTL and falls back to defaults.
type Repository struct {
	loader Loader
	clock  clock.Clock
	log    *slog.Logger

	mu       sync.Mutex
	entries  map[string]Entry
	loadedAt time.Time
}

// NewRepository creates a repository.
func NewRepository(l Loader, c clock.Clock, log *slog.Logger) *Repository {
	return &Repository{loader: l, clock: c, log: log}
}

func (r *Repository) snapshot(ctx context.Context) map[string]Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock.Now()
	if r.entries != nil && now.Sub(r.loadedAt) < CacheTTL {
		return r.entries
	}
	rows, err := r.loader.Load(ctx)
	if err != nil {
		// Keep serving the last good copy (or defaults) rather than failing requests.
		// Retry after a short pause instead of hitting DynamoDB on every request.
		r.log.WarnContext(ctx, "config load failed, using cached/default values", "err", err)
		if r.entries == nil {
			r.entries = map[string]Entry{}
		}
		r.loadedAt = now.Add(retryAfterFailure - CacheTTL)
		return r.entries
	}
	m := make(map[string]Entry, len(rows))
	for _, e := range rows {
		m[e.Key] = e
	}
	r.entries, r.loadedAt = m, now
	return m
}

func (r *Repository) lookup(ctx context.Context, key, wantType string) (Entry, bool) {
	e, ok := r.snapshot(ctx)[key]
	if !ok || e.Type != wantType {
		return Entry{}, false
	}
	return e, true
}

// String returns a string value or def.
func (r *Repository) String(ctx context.Context, key, def string) string {
	if e, ok := r.lookup(ctx, key, TypeString); ok {
		return e.Value
	}
	return def
}

// Int returns an int value or def when missing or malformed.
func (r *Repository) Int(ctx context.Context, key string, def int64) int64 {
	if e, ok := r.lookup(ctx, key, TypeInt); ok {
		if n, err := strconv.ParseInt(e.Value, 10, 64); err == nil {
			return n
		}
		r.log.WarnContext(ctx, "config value malformed", "key", key)
	}
	return def
}

// Bool returns a bool value or def.
func (r *Repository) Bool(ctx context.Context, key string, def bool) bool {
	if e, ok := r.lookup(ctx, key, TypeBool); ok {
		if b, err := strconv.ParseBool(e.Value); err == nil {
			return b
		}
		r.log.WarnContext(ctx, "config value malformed", "key", key)
	}
	return def
}

// Duration returns a Go duration ("15m") or def.
func (r *Repository) Duration(ctx context.Context, key string, def time.Duration) time.Duration {
	if e, ok := r.lookup(ctx, key, TypeDuration); ok {
		if d, err := time.ParseDuration(e.Value); err == nil && d > 0 {
			return d
		}
		r.log.WarnContext(ctx, "config value malformed", "key", key)
	}
	return def
}

// JSON decodes a json value into out. It reports false (out untouched) when the
// key is missing or malformed.
func (r *Repository) JSON(ctx context.Context, key string, out any) bool {
	e, ok := r.lookup(ctx, key, TypeJSON)
	if !ok {
		return false
	}
	if err := json.Unmarshal([]byte(e.Value), out); err != nil {
		r.log.WarnContext(ctx, "config value malformed", "key", key)
		return false
	}
	return true
}

// SecretRef returns the name/ARN stored in a secretRef row, or def.
func (r *Repository) SecretRef(ctx context.Context, key, def string) string {
	if e, ok := r.lookup(ctx, key, TypeSecretRef); ok && e.Value != "" {
		return e.Value
	}
	return def
}

// IdempotencyTTL is how long idempotency records are kept.
func (r *Repository) IdempotencyTTL(ctx context.Context) time.Duration {
	h := r.Int(ctx, KeyIdempotencyTTLHours, DefaultIdempotencyTTLHours)
	if h < 24 || h > 24*30 {
		h = DefaultIdempotencyTTLHours
	}
	return time.Duration(h) * time.Hour
}

// Public returns the non-secret subset for GET /v1/config, typed, with the
// highest row version so clients can detect changes.
func (r *Repository) Public(ctx context.Context) (map[string]any, int64) {
	values := map[string]any{}
	var version int64
	for k, e := range r.snapshot(ctx) {
		if e.Visibility != VisibilityPublic || e.Type == TypeSecretRef {
			continue
		}
		v, ok := typed(e)
		if !ok {
			continue
		}
		values[k] = v
		if e.Version > version {
			version = e.Version
		}
	}
	return values, version
}

func typed(e Entry) (any, bool) {
	switch e.Type {
	case TypeString, TypeDuration:
		return e.Value, true
	case TypeInt:
		n, err := strconv.ParseInt(e.Value, 10, 64)
		return n, err == nil
	case TypeBool:
		b, err := strconv.ParseBool(e.Value)
		return b, err == nil
	case TypeJSON:
		var v any
		return v, json.Unmarshal([]byte(e.Value), &v) == nil
	}
	return nil, false
}

// QueryAPI is the DynamoDB subset the loader needs.
type QueryAPI interface {
	Query(context.Context, *dynamodb.QueryInput, ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error)
}

// DynamoLoader reads the config partition.
type DynamoLoader struct {
	Client QueryAPI
	Table  string
}

// Load reads every row of the CONFIG partition.
func (d DynamoLoader) Load(ctx context.Context) ([]Entry, error) {
	in := &dynamodb.QueryInput{
		TableName:                 aws.String(d.Table),
		KeyConditionExpression:    aws.String("#pk = :pk"),
		ExpressionAttributeNames:  map[string]string{"#pk": "pk"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": &types.AttributeValueMemberS{Value: Partition}},
	}
	var out []Entry
	for {
		res, err := d.Client.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		var page []Entry
		if err := attributevalue.UnmarshalListOfMaps(res.Items, &page); err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(res.LastEvaluatedKey) == 0 {
			return out, nil
		}
		in.ExclusiveStartKey = res.LastEvaluatedKey
	}
}
