package store

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
)

var (
	alice = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin}
	bob   = authctx.Identity{UserID: "22222222-2222-4222-8222-222222222222", FamilyID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", Role: authctx.RoleAdmin}
)

type event struct {
	ID      string `dynamodbav:"id"`
	Title   string `dynamodbav:"title"`
	Version int64  `dynamodbav:"version"`
	// A malicious or buggy caller may try to smuggle keys in the item.
	PK string `dynamodbav:"pk,omitempty"`
}

// S7: family A cannot read, update, delete or count family B's data, even when
// it knows B's item id. Partitions come only from the verified identity.
func TestS7_FamilyIsolation(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	const sk = "EVENT#e-1"
	if err := s.Put(ctx, ForFamily(bob), sk, event{ID: "e-1", Title: "Sinh nhật mẹ", Version: 1}, Condition{MustNotExist: true}); err != nil {
		t.Fatal(err)
	}

	var got event
	if err := s.Get(ctx, ForFamily(alice), sk, &got); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read across families: %v %+v", err, got)
	}
	if err := s.Put(ctx, ForFamily(alice), sk, event{ID: "e-1", Title: "hacked", Version: 2}, Condition{ExpectedVersion: Version(1)}); !errors.Is(err, ErrConditionFailed) {
		t.Fatalf("update across families: %v", err)
	}
	if err := s.Delete(ctx, ForFamily(alice), sk, Condition{MustExist: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete across families: %v", err)
	}
	if n, _ := s.Count(ctx, ForFamily(alice), "EVENT#"); n != 0 {
		t.Fatalf("count across families: %d", n)
	}
	page, _ := s.Query(ctx, ForFamily(alice), "EVENT#", QueryOptions{})
	if len(page.Items) != 0 {
		t.Fatal("list across families")
	}

	// Smuggling a pk inside the item does not move it into B's partition.
	if err := s.Put(ctx, ForFamily(alice), "EVENT#e-2", event{ID: "e-2", PK: ForFamily(bob).PK()}, Condition{}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.Count(ctx, ForFamily(bob), "EVENT#"); n != 1 {
		t.Fatalf("B must still have exactly its own event, got %d", n)
	}

	// B's data is intact.
	if err := s.Get(ctx, ForFamily(bob), sk, &got); err != nil || got.Title != "Sinh nhật mẹ" {
		t.Fatalf("B data changed: %v %+v", err, got)
	}
}

func TestS7_UserPartitionsAreSeparateWithinOneFamily(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	sameFamilyOtherUser := alice
	sameFamilyOtherUser.UserID = "33333333-3333-4333-8333-333333333333"
	_ = s.Put(ctx, ForUser(alice), "TOPIC#t1", event{ID: "t1"}, Condition{})
	if n, _ := s.Count(ctx, ForUser(sameFamilyOtherUser), "TOPIC#"); n != 0 {
		t.Fatal("personal data must not be visible to other family members")
	}
}

// S7: a pagination cursor issued to family B is rejected for family A.
func TestS7_CursorBoundToPartition(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	for _, id := range []string{"a", "b", "c"} {
		_ = s.Put(ctx, ForFamily(bob), "EVENT#"+id, event{ID: id}, Condition{})
	}
	page, _ := s.Query(ctx, ForFamily(bob), "EVENT#", QueryOptions{Limit: 2})
	if page.NextCursor == "" || len(page.Items) != 2 {
		t.Fatalf("expected a second page, got %+v", page)
	}
	if _, err := s.Query(ctx, ForFamily(alice), "EVENT#", QueryOptions{Cursor: page.NextCursor}); !errors.Is(err, apierr.InvalidCursor) {
		t.Fatalf("foreign cursor accepted: %v", err)
	}
	next, err := s.Query(ctx, ForFamily(bob), "EVENT#", QueryOptions{Limit: 2, Cursor: page.NextCursor})
	if err != nil || len(next.Items) != 1 || next.NextCursor != "" {
		t.Fatalf("second page wrong: %+v %v", next, err)
	}
	if _, err := s.Query(ctx, ForFamily(bob), "EVENT#", QueryOptions{Cursor: "not-base64!"}); !errors.Is(err, apierr.InvalidCursor) {
		t.Fatal("garbage cursor accepted")
	}
}

func TestOptimisticVersion(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	p := ForUser(alice)
	_ = s.Put(ctx, p, "NOTE#n", event{ID: "n", Version: 1}, Condition{MustNotExist: true})
	if err := s.Put(ctx, p, "NOTE#n", event{ID: "n", Version: 2}, Condition{ExpectedVersion: Version(1)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, p, "NOTE#n", event{ID: "n", Version: 2}, Condition{ExpectedVersion: Version(1)}); !errors.Is(err, ErrConditionFailed) {
		t.Fatal("stale version accepted")
	}
	if err := s.Put(ctx, p, "NOTE#n", event{ID: "n"}, Condition{MustNotExist: true}); !errors.Is(err, ErrConditionFailed) {
		t.Fatal("duplicate id accepted")
	}
}

// fakeDynamo records every request so we can assert the partition key used.
type fakeDynamo struct{ keys []string }

func pkOf(m map[string]types.AttributeValue) string {
	return m[AttrPK].(*types.AttributeValueMemberS).Value
}

func (f *fakeDynamo) GetItem(_ context.Context, in *dynamodb.GetItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error) {
	f.keys = append(f.keys, pkOf(in.Key))
	return &dynamodb.GetItemOutput{}, nil
}
func (f *fakeDynamo) PutItem(_ context.Context, in *dynamodb.PutItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error) {
	f.keys = append(f.keys, pkOf(in.Item))
	return &dynamodb.PutItemOutput{}, nil
}
func (f *fakeDynamo) DeleteItem(_ context.Context, in *dynamodb.DeleteItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error) {
	f.keys = append(f.keys, pkOf(in.Key))
	return nil, &types.ConditionalCheckFailedException{}
}
func (f *fakeDynamo) TransactWriteItems(_ context.Context, in *dynamodb.TransactWriteItemsInput, _ ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error) {
	for _, it := range in.TransactItems {
		switch {
		case it.Put != nil:
			f.keys = append(f.keys, pkOf(it.Put.Item))
		case it.Delete != nil:
			f.keys = append(f.keys, pkOf(it.Delete.Key))
		case it.ConditionCheck != nil:
			f.keys = append(f.keys, pkOf(it.ConditionCheck.Key))
		}
	}
	return &dynamodb.TransactWriteItemsOutput{}, nil
}

func (f *fakeDynamo) Query(_ context.Context, in *dynamodb.QueryInput, _ ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error) {
	f.keys = append(f.keys, in.ExpressionAttributeValues[":pk"].(*types.AttributeValueMemberS).Value)
	return &dynamodb.QueryOutput{Count: 2}, nil
}

func TestS7_DynamoAlwaysUsesIdentityPartition(t *testing.T) {
	ctx := context.Background()
	f := &fakeDynamo{}
	d := NewDynamo(f, "family-hub-user-family-prod")
	p := ForFamily(alice)
	var out event
	if err := d.Get(ctx, p, "EVENT#x", &out); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	_ = d.Put(ctx, p, "EVENT#x", event{PK: ForFamily(bob).PK()}, Condition{})
	if err := d.Delete(ctx, p, "EVENT#x", Condition{MustExist: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing item delete should be NotFound, got %v", err)
	}
	if n, _ := d.Count(ctx, p, "EVENT#"); n != 2 {
		t.Fatal("count")
	}
	_, _ = d.Query(ctx, p, "EVENT#", QueryOptions{})
	for _, k := range f.keys {
		if k != p.PK() {
			t.Fatalf("request used partition %q, want %q", k, p.PK())
		}
	}
	if len(f.keys) != 5 {
		t.Fatalf("expected 5 calls, got %d", len(f.keys))
	}
	if err := d.Put(ctx, Partition{}, "x", event{}, Condition{}); err == nil {
		t.Fatal("zero partition must be rejected")
	}
}

// S7: a transaction is bound to one partition; a failed condition writes nothing.
func TestTransactIsAtomicAndPartitionBound(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	p := ForUser(alice)
	_ = s.Put(ctx, p, "TOPIC#t", event{ID: "t"}, Condition{})
	err := s.Transact(ctx, p, []TxOp{
		{SK: "NOTE#n", Put: event{ID: "n"}, Cond: Condition{MustNotExist: true}},
		{SK: "TOPIC#missing", Check: true, Cond: Condition{MustExist: true}},
	})
	if !errors.Is(err, ErrConditionFailed) {
		t.Fatalf("expected condition failure, got %v", err)
	}
	var got event
	if s.Get(ctx, p, "NOTE#n", &got) == nil {
		t.Fatal("partial write")
	}
	if err := s.Transact(ctx, p, []TxOp{
		{SK: "NOTE#n", Put: event{ID: "n"}, Cond: Condition{MustNotExist: true}},
		{SK: "TOPIC#t", Check: true, Cond: Condition{MustExist: true}},
		{SK: "OLD#x", Delete: true},
	}); err != nil {
		t.Fatal(err)
	}
	if s.Get(ctx, p, "NOTE#n", &got) != nil {
		t.Fatal("not written")
	}
	f := &fakeDynamo{}
	_ = NewDynamo(f, "t").Transact(ctx, p, []TxOp{{SK: "A", Put: event{PK: ForUser(bob).PK()}}, {SK: "B", Delete: true}, {SK: "C", Check: true}})
	for _, k := range f.keys {
		if k != p.PK() {
			t.Fatalf("transaction touched %q", k)
		}
	}
}
