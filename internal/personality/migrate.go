package personality

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"family-hub/internal/platform/store"
)

// MigrateAPI is the DynamoDB surface the R1 migration needs.
type MigrateAPI interface {
	Scan(context.Context, *dynamodb.ScanInput, ...func(*dynamodb.Options)) (*dynamodb.ScanOutput, error)
	PutItem(context.Context, *dynamodb.PutItemInput, ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error)
	DeleteItem(context.Context, *dynamodb.DeleteItemInput, ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error)
}

// MigrateR1 moves MVP 1 cards (TCARD#<topic>#<note>#<card>) to the R1 model
// (CARD#<topic>#<sortKey>#<card>, CARDREF with the full key, NCARD markers,
// review index gsi1). Vocabulary cards lose their pseudo note "vocab".
// Safe to run again: each old item is deleted after its new items exist.
// Run once by an operator (cmd/admin migrate-r1), never by a Lambda.
func MigrateR1(ctx context.Context, db MigrateAPI, table string) (int, error) {
	put := func(pk, sk string, v any) error {
		item, err := attributevalue.MarshalMap(v)
		if err != nil {
			return err
		}
		item[store.AttrPK] = &types.AttributeValueMemberS{Value: pk}
		item[store.AttrSK] = &types.AttributeValueMemberS{Value: sk}
		_, err = db.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String(table), Item: item})
		return err
	}
	moved := 0
	var start map[string]types.AttributeValue
	for {
		page, err := db.Scan(ctx, &dynamodb.ScanInput{
			TableName:                 aws.String(table),
			FilterExpression:          aws.String("begins_with(sk, :old)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":old": &types.AttributeValueMemberS{Value: "TCARD#"}},
			ExclusiveStartKey:         start,
		})
		if err != nil {
			return moved, err
		}
		for _, raw := range page.Items {
			pk := raw[store.AttrPK].(*types.AttributeValueMemberS).Value
			oldSK := raw[store.AttrSK].(*types.AttributeValueMemberS).Value
			var c cardItem
			if err := attributevalue.UnmarshalMap(raw, &c); err != nil {
				return moved, err
			}
			if c.NoteID == "vocab" {
				c.NoteID = ""
			}
			created, err := time.Parse(time.RFC3339, c.CreatedAt)
			if err != nil {
				created = time.Now()
			}
			c.SortKey = newSortKey(created)
			c.IndexPK = pk + "#" + reviewBucket(c.TopicID)
			if c.Step == 0 || c.NextReviewDate == nil {
				c.IndexSK = "N#" + c.SortKey + "#" + c.ID
			} else {
				c.IndexSK = "D#" + *c.NextReviewDate + "#" + c.ID
			}
			newSK := cardKey(c)
			if err := put(pk, newSK, c); err != nil {
				return moved, err
			}
			if err := put(pk, cardRefPrefix+c.ID, cardRef{TopicID: c.TopicID, Key: newSK}); err != nil {
				return moved, err
			}
			if c.NoteID != "" {
				if err := put(pk, noteCardKey(c.NoteID, c.ID), noteCardMarker{CardID: c.ID}); err != nil {
					return moved, err
				}
			}
			if !strings.EqualFold(oldSK, newSK) {
				if _, err := db.DeleteItem(ctx, &dynamodb.DeleteItemInput{
					TableName: aws.String(table),
					Key: map[string]types.AttributeValue{
						store.AttrPK: &types.AttributeValueMemberS{Value: pk},
						store.AttrSK: &types.AttributeValueMemberS{Value: oldSK},
					},
				}); err != nil {
					return moved, fmt.Errorf("delete old card: %w", err)
				}
			}
			moved++
		}
		if len(page.LastEvaluatedKey) == 0 {
			return moved, nil
		}
		start = page.LastEvaluatedKey
	}
}
