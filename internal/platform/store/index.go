package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// The sparse secondary index gsi1 (attributes gsi1pk, gsi1sk). Its partition
// key is always "<partition pk>#<bucket>", built here from a verified
// Partition, so an index query can never reach another user's items (S7).
// An item is in the index only while it carries both attributes.
const (
	Index     = "gsi1"
	AttrGSIPK = "gsi1pk"
	AttrGSISK = "gsi1sk"
)

// IndexKey is the gsi1pk value for a bucket of a partition.
func IndexKey(p Partition, bucket string) string { return p.pk + "#" + bucket }

// IndexQuery is a sort-key range [From, To] (inclusive) in one bucket.
type IndexQuery struct {
	Bucket   string
	From, To string
	// Limit caps the items returned; 0 means all.
	Limit int32
}

// IndexStore reads gsi1. Implemented by Dynamo and Memory.
type IndexStore interface {
	QueryIndex(ctx context.Context, p Partition, q IndexQuery) ([]map[string]types.AttributeValue, error)
	CountIndex(ctx context.Context, p Partition, q IndexQuery) (int, error)
}

// keepOwnIndex drops index attributes that do not belong to the partition
// (an item can never be filed under someone else's index key).
func keepOwnIndex(p Partition, av map[string]types.AttributeValue) {
	if v, ok := av[AttrGSIPK].(*types.AttributeValueMemberS); ok && !strings.HasPrefix(v.Value, p.pk+"#") {
		delete(av, AttrGSIPK)
		delete(av, AttrGSISK)
	}
}

func (d *Dynamo) indexInput(p Partition, q IndexQuery) *dynamodb.QueryInput {
	return &dynamodb.QueryInput{
		TableName:              aws.String(d.table),
		IndexName:              aws.String(Index),
		KeyConditionExpression: aws.String("#pk = :pk AND #sk BETWEEN :from AND :to"),
		ExpressionAttributeNames: map[string]string{
			"#pk": AttrGSIPK, "#sk": AttrGSISK,
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":   &types.AttributeValueMemberS{Value: IndexKey(p, q.Bucket)},
			":from": &types.AttributeValueMemberS{Value: q.From},
			":to":   &types.AttributeValueMemberS{Value: q.To},
		},
	}
}

func (d *Dynamo) QueryIndex(ctx context.Context, p Partition, q IndexQuery) ([]map[string]types.AttributeValue, error) {
	if !p.valid() {
		return nil, errors.New("store: empty partition")
	}
	in := d.indexInput(p, q)
	var out []map[string]types.AttributeValue
	for {
		if q.Limit > 0 {
			in.Limit = aws.Int32(q.Limit - int32(len(out)))
		}
		res, err := d.client.Query(ctx, in)
		if err != nil {
			return nil, fmt.Errorf("store index query: %w", err)
		}
		out = append(out, res.Items...)
		if len(res.LastEvaluatedKey) == 0 || (q.Limit > 0 && int32(len(out)) >= q.Limit) {
			return out, nil
		}
		in.ExclusiveStartKey = res.LastEvaluatedKey
	}
}

func (d *Dynamo) CountIndex(ctx context.Context, p Partition, q IndexQuery) (int, error) {
	if !p.valid() {
		return 0, errors.New("store: empty partition")
	}
	in := d.indexInput(p, q)
	in.Select = types.SelectCount
	total := 0
	for {
		res, err := d.client.Query(ctx, in)
		if err != nil {
			return 0, fmt.Errorf("store index count: %w", err)
		}
		total += int(res.Count)
		if len(res.LastEvaluatedKey) == 0 {
			return total, nil
		}
		in.ExclusiveStartKey = res.LastEvaluatedKey
	}
}

func (m *Memory) indexed(p Partition, q IndexQuery) []map[string]types.AttributeValue {
	key := IndexKey(p, q.Bucket)
	var out []map[string]types.AttributeValue
	for _, item := range m.items[p.pk] {
		pk, ok1 := item[AttrGSIPK].(*types.AttributeValueMemberS)
		sk, ok2 := item[AttrGSISK].(*types.AttributeValueMemberS)
		if ok1 && ok2 && pk.Value == key && sk.Value >= q.From && sk.Value <= q.To {
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i][AttrGSISK].(*types.AttributeValueMemberS).Value < out[j][AttrGSISK].(*types.AttributeValueMemberS).Value
	})
	return out
}

func (m *Memory) QueryIndex(_ context.Context, p Partition, q IndexQuery) ([]map[string]types.AttributeValue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.indexed(p, q)
	if q.Limit > 0 && int32(len(out)) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (m *Memory) CountIndex(_ context.Context, p Partition, q IndexQuery) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.indexed(p, q)), nil
}
