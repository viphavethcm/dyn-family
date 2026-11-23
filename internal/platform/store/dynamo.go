package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// DynamoAPI is the subset of the DynamoDB client the store uses.
type DynamoAPI interface {
	GetItem(context.Context, *dynamodb.GetItemInput, ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error)
	PutItem(context.Context, *dynamodb.PutItemInput, ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error)
	DeleteItem(context.Context, *dynamodb.DeleteItemInput, ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error)
	Query(context.Context, *dynamodb.QueryInput, ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error)
	TransactWriteItems(context.Context, *dynamodb.TransactWriteItemsInput, ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error)
}

// Dynamo implements Store on one table.
type Dynamo struct {
	client DynamoAPI
	table  string
}

// NewDynamo returns a store bound to a table name.
func NewDynamo(client DynamoAPI, table string) *Dynamo { return &Dynamo{client: client, table: table} }

func key(p Partition, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		AttrPK: &types.AttributeValueMemberS{Value: p.pk},
		AttrSK: &types.AttributeValueMemberS{Value: sk},
	}
}

func (d *Dynamo) Get(ctx context.Context, p Partition, sk string, out any) error {
	if !p.valid() {
		return errors.New("store: empty partition")
	}
	res, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.table),
		Key:            key(p, sk),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return fmt.Errorf("store get: %w", err)
	}
	if len(res.Item) == 0 {
		return ErrNotFound
	}
	return attributevalue.UnmarshalMap(res.Item, out)
}

func (d *Dynamo) Put(ctx context.Context, p Partition, sk string, item any, cond Condition) error {
	if !p.valid() {
		return errors.New("store: empty partition")
	}
	av, err := encodeItem(p, sk, item)
	if err != nil {
		return err
	}
	in := &dynamodb.PutItemInput{TableName: aws.String(d.table), Item: av}
	in.ConditionExpression, in.ExpressionAttributeNames, in.ExpressionAttributeValues = conditionExpr(cond)
	_, err = d.client.PutItem(ctx, in)
	return mapWriteErr(err)
}

func (d *Dynamo) Delete(ctx context.Context, p Partition, sk string, cond Condition) error {
	if !p.valid() {
		return errors.New("store: empty partition")
	}
	in := &dynamodb.DeleteItemInput{TableName: aws.String(d.table), Key: key(p, sk)}
	in.ConditionExpression, in.ExpressionAttributeNames, in.ExpressionAttributeValues = conditionExpr(cond)
	err := mapWriteErr(func() error { _, err := d.client.DeleteItem(ctx, in); return err }())
	if errors.Is(err, ErrConditionFailed) && cond.MustExist && cond.ExpectedVersion == nil {
		return ErrNotFound
	}
	return err
}

func (d *Dynamo) Query(ctx context.Context, p Partition, skPrefix string, opts QueryOptions) (Page, error) {
	if !p.valid() {
		return Page{}, errors.New("store: empty partition")
	}
	in := d.queryInput(p, skPrefix)
	in.Limit = aws.Int32(clampLimit(opts.Limit))
	in.ScanIndexForward = aws.Bool(!opts.Descending)
	if opts.Cursor != "" {
		sk, err := decodeCursor(p, opts.Cursor)
		if err != nil {
			return Page{}, err
		}
		in.ExclusiveStartKey = key(p, sk)
	}
	res, err := d.client.Query(ctx, in)
	if err != nil {
		return Page{}, fmt.Errorf("store query: %w", err)
	}
	page := Page{Items: res.Items}
	if len(res.LastEvaluatedKey) > 0 {
		page.NextCursor = encodeCursor(p, res.LastEvaluatedKey)
	}
	return page, nil
}

func (d *Dynamo) Count(ctx context.Context, p Partition, skPrefix string) (int, error) {
	if !p.valid() {
		return 0, errors.New("store: empty partition")
	}
	in := d.queryInput(p, skPrefix)
	in.Select = types.SelectCount
	total := 0
	for {
		res, err := d.client.Query(ctx, in)
		if err != nil {
			return 0, fmt.Errorf("store count: %w", err)
		}
		total += int(res.Count)
		if len(res.LastEvaluatedKey) == 0 {
			return total, nil
		}
		in.ExclusiveStartKey = res.LastEvaluatedKey
	}
}

func (d *Dynamo) queryInput(p Partition, skPrefix string) *dynamodb.QueryInput {
	return &dynamodb.QueryInput{
		TableName:              aws.String(d.table),
		KeyConditionExpression: aws.String("#pk = :pk AND begins_with(#sk, :prefix)"),
		ExpressionAttributeNames: map[string]string{
			"#pk": AttrPK, "#sk": AttrSK,
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":     &types.AttributeValueMemberS{Value: p.pk},
			":prefix": &types.AttributeValueMemberS{Value: skPrefix},
		},
	}
}

func conditionExpr(c Condition) (*string, map[string]string, map[string]types.AttributeValue) {
	switch {
	case c.MustNotExist:
		return aws.String("attribute_not_exists(#pk)"), map[string]string{"#pk": AttrPK}, nil
	case c.ExpectedVersion != nil:
		return aws.String("#v = :v"), map[string]string{"#v": AttrVersion},
			map[string]types.AttributeValue{":v": &types.AttributeValueMemberN{Value: fmt.Sprint(*c.ExpectedVersion)}}
	case c.MustExist:
		return aws.String("attribute_exists(#pk)"), map[string]string{"#pk": AttrPK}, nil
	}
	return nil, nil, nil
}

func mapWriteErr(err error) error {
	if err == nil {
		return nil
	}
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return ErrConditionFailed
	}
	return fmt.Errorf("store write: %w", err)
}

func (d *Dynamo) Transact(ctx context.Context, p Partition, ops []TxOp) error {
	if !p.valid() {
		return errors.New("store: empty partition")
	}
	if len(ops) == 0 || len(ops) > 100 {
		return errors.New("store: 1..100 ops per transaction")
	}
	items := make([]types.TransactWriteItem, 0, len(ops))
	for _, op := range ops {
		expr, names, values := conditionExpr(op.Cond)
		switch {
		case op.Check:
			items = append(items, types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
				TableName: aws.String(d.table), Key: key(p, op.SK),
				ConditionExpression: expr, ExpressionAttributeNames: names, ExpressionAttributeValues: values,
			}})
		case op.Delete:
			items = append(items, types.TransactWriteItem{Delete: &types.Delete{
				TableName: aws.String(d.table), Key: key(p, op.SK),
				ConditionExpression: expr, ExpressionAttributeNames: names, ExpressionAttributeValues: values,
			}})
		default:
			av, err := encodeItem(p, op.SK, op.Put)
			if err != nil {
				return err
			}
			items = append(items, types.TransactWriteItem{Put: &types.Put{
				TableName: aws.String(d.table), Item: av,
				ConditionExpression: expr, ExpressionAttributeNames: names, ExpressionAttributeValues: values,
			}})
		}
	}
	_, err := d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	var cancelled *types.TransactionCanceledException
	if errors.As(err, &cancelled) {
		for _, r := range cancelled.CancellationReasons {
			if aws.ToString(r.Code) == "ConditionalCheckFailed" {
				return ErrConditionFailed
			}
		}
	}
	if err != nil {
		return fmt.Errorf("store transact: %w", err)
	}
	return nil
}
