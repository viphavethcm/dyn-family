package user

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// Login happens before there is an identity, so these keys cannot come from
// store.ForUser/ForFamily. They are derived only from the normalized phone
// number or a server-generated session id, never from client-supplied ids.
//
//	PHONE#<+84...> / ACCOUNT   credentials of one user
//	PHONE#<+84...> / LOCK      consecutive failures and lock (also for unknown phones), TTL
//	SESSION#<id>   / SESSION   refresh-token session, TTL at session end
const (
	skAccount = "ACCOUNT"
	skLock    = "LOCK"
	skSession = "SESSION"
)

// PhoneKey is the partition key for a normalized phone number.
func PhoneKey(phone string) string { return "PHONE#" + phone }

// SessionKey is the partition key of a session.
func SessionKey(id string) string { return "SESSION#" + id }

// Account is what login needs about a user.
type Account struct {
	UserID             string `dynamodbav:"userId"`
	FamilyID           string `dynamodbav:"familyId"`
	Role               string `dynamodbav:"role"`
	DisplayName        string `dynamodbav:"displayName"`
	PasswordHash       string `dynamodbav:"passwordHash"`
	MustChangePassword bool   `dynamodbav:"mustChangePassword"`
}

// Lock tracks consecutive failed logins for one phone number.
type Lock struct {
	FailedCount int   `dynamodbav:"failedCount"`
	LockedUntil int64 `dynamodbav:"lockedUntil"`
}

// Session is one login (up to 30 days). Only a hash of the refresh secret is stored.
type Session struct {
	ID                 string `dynamodbav:"sessionId"`
	UserID             string `dynamodbav:"userId"`
	FamilyID           string `dynamodbav:"familyId"`
	Role               string `dynamodbav:"role"`
	DisplayName        string `dynamodbav:"displayName"`
	MustChangePassword bool   `dynamodbav:"mustChangePassword"`
	SecretHash         string `dynamodbav:"secretHash"`
	CreatedAt          int64  `dynamodbav:"createdAt"`
	SessionExpiresAt   int64  `dynamodbav:"sessionExpiresAt"`
	ExpiresAt          int64  `dynamodbav:"expiresAt"` // DynamoDB TTL
}

// ErrStale means a conditional write lost a race (e.g. refresh token reused).
var ErrStale = errors.New("user: stale")

// AuthStore persists accounts, locks and sessions.
type AuthStore interface {
	GetAccount(ctx context.Context, phone string) (Account, bool, error)
	GetLock(ctx context.Context, phone string) (Lock, error)
	// RecordFailure adds one failure; at max failures it locks until now+lockFor and resets the count.
	RecordFailure(ctx context.Context, phone string, now time.Time, max int, lockFor time.Duration) (Lock, error)
	ClearLock(ctx context.Context, phone string) error
	CreateSession(ctx context.Context, s Session) error
	GetSession(ctx context.Context, id string) (Session, bool, error)
	// RotateSession replaces the secret hash only if it still equals oldHash.
	RotateSession(ctx context.Context, id, oldHash, newHash string) error
	DeleteSession(ctx context.Context, id string) error
}

// DynamoAPI is the subset of the DynamoDB client the auth store uses.
type DynamoAPI interface {
	GetItem(context.Context, *dynamodb.GetItemInput, ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error)
	PutItem(context.Context, *dynamodb.PutItemInput, ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error)
	UpdateItem(context.Context, *dynamodb.UpdateItemInput, ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error)
	DeleteItem(context.Context, *dynamodb.DeleteItemInput, ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error)
}

// DynamoAuthStore implements AuthStore on family-hub-user-<stage>.
type DynamoAuthStore struct {
	Client DynamoAPI
	Table  string
}

func keyOf(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"pk": &types.AttributeValueMemberS{Value: pk},
		"sk": &types.AttributeValueMemberS{Value: sk},
	}
}

func num(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}

func (d DynamoAuthStore) get(ctx context.Context, pk, sk string, out any) (bool, error) {
	res, err := d.Client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(d.Table), Key: keyOf(pk, sk), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return false, fmt.Errorf("auth store get: %w", err)
	}
	if len(res.Item) == 0 {
		return false, nil
	}
	return true, attributevalue.UnmarshalMap(res.Item, out)
}

func (d DynamoAuthStore) GetAccount(ctx context.Context, phone string) (Account, bool, error) {
	var a Account
	found, err := d.get(ctx, PhoneKey(phone), skAccount, &a)
	return a, found, err
}

func (d DynamoAuthStore) GetLock(ctx context.Context, phone string) (Lock, error) {
	var l Lock
	_, err := d.get(ctx, PhoneKey(phone), skLock, &l)
	return l, err
}

func (d DynamoAuthStore) RecordFailure(ctx context.Context, phone string, now time.Time, max int, lockFor time.Duration) (Lock, error) {
	res, err := d.Client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(d.Table),
		Key:              keyOf(PhoneKey(phone), skLock),
		UpdateExpression: aws.String("ADD failedCount :one SET expiresAt = :ttl"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":one": num(1), ":ttl": num(now.Add(24 * time.Hour).Unix()),
		},
		ReturnValues: types.ReturnValueAllNew,
	})
	if err != nil {
		return Lock{}, fmt.Errorf("auth store failure: %w", err)
	}
	var l Lock
	if err := attributevalue.UnmarshalMap(res.Attributes, &l); err != nil {
		return Lock{}, err
	}
	if l.FailedCount < max {
		return l, nil
	}
	until := now.Add(lockFor).Unix()
	_, err = d.Client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(d.Table),
		Key:              keyOf(PhoneKey(phone), skLock),
		UpdateExpression: aws.String("SET failedCount = :zero, lockedUntil = :until, expiresAt = :ttl"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":zero": num(0), ":until": num(until), ":ttl": num(until + int64((24 * time.Hour).Seconds())),
		},
	})
	if err != nil {
		return Lock{}, fmt.Errorf("auth store lock: %w", err)
	}
	return Lock{FailedCount: 0, LockedUntil: until}, nil
}

func (d DynamoAuthStore) ClearLock(ctx context.Context, phone string) error {
	_, err := d.Client.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(d.Table), Key: keyOf(PhoneKey(phone), skLock)})
	return err
}

func (d DynamoAuthStore) CreateSession(ctx context.Context, s Session) error {
	item, err := attributevalue.MarshalMap(s)
	if err != nil {
		return err
	}
	for k, v := range keyOf(SessionKey(s.ID), skSession) {
		item[k] = v
	}
	_, err = d.Client.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(d.Table), Item: item,
		ConditionExpression: aws.String("attribute_not_exists(pk)"),
	})
	return err
}

func (d DynamoAuthStore) GetSession(ctx context.Context, id string) (Session, bool, error) {
	var s Session
	found, err := d.get(ctx, SessionKey(id), skSession, &s)
	return s, found, err
}

func (d DynamoAuthStore) RotateSession(ctx context.Context, id, oldHash, newHash string) error {
	_, err := d.Client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(d.Table),
		Key:                 keyOf(SessionKey(id), skSession),
		UpdateExpression:    aws.String("SET secretHash = :new"),
		ConditionExpression: aws.String("secretHash = :old"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":new": &types.AttributeValueMemberS{Value: newHash},
			":old": &types.AttributeValueMemberS{Value: oldHash},
		},
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return ErrStale
	}
	return err
}

func (d DynamoAuthStore) DeleteSession(ctx context.Context, id string) error {
	_, err := d.Client.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(d.Table), Key: keyOf(SessionKey(id), skSession)})
	return err
}
