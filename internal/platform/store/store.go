// Package store is the only way services touch their DynamoDB table.
//
// Family isolation (S7) is enforced by the type system: every call needs a
// Partition, and a Partition can only be built from a verified authctx.Identity.
// There is no constructor that accepts a raw user or family id, so a handler
// cannot address another family's data even if a path/body/query carries its id.
package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
)

// Attribute names shared by every table (see docs/BACKEND_BRIEF.md).
const (
	AttrPK        = "pk"
	AttrSK        = "sk"
	AttrVersion   = "version"
	AttrExpiresAt = "expiresAt" // DynamoDB TTL, epoch seconds
)

var (
	ErrNotFound        = errors.New("store: not found")
	ErrConditionFailed = errors.New("store: condition failed")
)

// Partition is an opaque partition key derived from a verified identity.
type Partition struct{ pk string }

// ForUser scopes data owned by one user (topics, notes, cards).
func ForUser(id authctx.Identity) Partition { return Partition{"USER#" + id.UserID} }

// ForFamily scopes data shared by the caller's family (events, goals).
func ForFamily(id authctx.Identity) Partition { return Partition{"FAMILY#" + id.FamilyID} }

// ForIdempotency scopes idempotency records of one user.
func ForIdempotency(id authctx.Identity) Partition { return Partition{"IDEMP#" + id.UserID} }

// PK returns the raw key, for logging and tests.
func (p Partition) PK() string { return p.pk }

func (p Partition) valid() bool { return len(p.pk) > len("USER#") }

// Condition guards writes.
type Condition struct {
	MustNotExist bool
	MustExist    bool
	// ExpectedVersion requires the stored "version" attribute to equal this value.
	ExpectedVersion *int64
}

// Version is a helper to build Condition.ExpectedVersion.
func Version(v int64) *int64 { return &v }

// QueryOptions control a partition query.
type QueryOptions struct {
	Limit      int32
	Cursor     string
	Descending bool
}

// Page is one page of raw items plus the opaque cursor of the next page.
type Page struct {
	Items      []map[string]types.AttributeValue
	NextCursor string
}

// Decode unmarshals the page into a slice pointer.
func (p Page) Decode(out any) error { return attributevalue.UnmarshalListOfMaps(p.Items, out) }

// TxOp is one write inside Transact. Exactly one of Put, Delete or Check.
type TxOp struct {
	SK     string
	Put    any  // item to write
	Delete bool // remove the item
	Check  bool // only evaluate Cond
	Cond   Condition
}

// Store is implemented by Dynamo (production) and Memory (tests).
type Store interface {
	// Transact applies every op atomically, all within ONE partition (so a
	// transaction can never touch another user's or family's data, S7).
	// Any failed condition → ErrConditionFailed and nothing is written.
	Transact(ctx context.Context, p Partition, ops []TxOp) error
	Get(ctx context.Context, p Partition, sk string, out any) error
	Put(ctx context.Context, p Partition, sk string, item any, cond Condition) error
	Delete(ctx context.Context, p Partition, sk string, cond Condition) error
	Query(ctx context.Context, p Partition, skPrefix string, opts QueryOptions) (Page, error)
	Count(ctx context.Context, p Partition, skPrefix string) (int, error)
	IndexStore
}

func encodeItem(p Partition, sk string, item any) (map[string]types.AttributeValue, error) {
	av, err := attributevalue.MarshalMap(item)
	if err != nil {
		return nil, err
	}
	// Keys always come from the partition, overriding anything the item carried.
	av[AttrPK] = &types.AttributeValueMemberS{Value: p.pk}
	av[AttrSK] = &types.AttributeValueMemberS{Value: sk}
	keepOwnIndex(p, av)
	return av, nil
}

type cursor struct {
	PK string `json:"p"`
	SK string `json:"s"`
}

func encodeCursor(p Partition, lastKey map[string]types.AttributeValue) string {
	sk, ok := lastKey[AttrSK].(*types.AttributeValueMemberS)
	if !ok {
		return ""
	}
	raw, _ := json.Marshal(cursor{PK: p.pk, SK: sk.Value})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor rejects cursors minted for another partition.
func decodeCursor(p Partition, s string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return "", apierr.InvalidCursor
	}
	var c cursor
	if err := json.Unmarshal(raw, &c); err != nil || c.PK != p.pk || c.SK == "" {
		return "", apierr.InvalidCursor
	}
	return c.SK, nil
}

func clampLimit(n int32) int32 {
	switch {
	case n <= 0:
		return 50
	case n > 100:
		return 100
	default:
		return n
	}
}
