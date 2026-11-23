package user

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// Family items (BE-17), next to the login items:
//
//	USER#<id>      / PROFILE        who the user is (phone kept here for the admin)
//	FAMILY#<id>    / MEMBER#<user>  one member of the family
//
// A new member is written in one transaction with PHONE#/ACCOUNT, so a phone
// number can never belong to two accounts.
const (
	skProfile    = "PROFILE"
	memberPrefix = "MEMBER#"
)

// ErrPhoneTaken: an account with this phone number already exists.
var ErrPhoneTaken = errors.New("user: phone taken")

// Profile is USER#<id> / PROFILE.
type Profile struct {
	UserID      string `dynamodbav:"userId"`
	FamilyID    string `dynamodbav:"familyId"`
	Role        string `dynamodbav:"role"`
	DisplayName string `dynamodbav:"displayName"`
	Phone       string `dynamodbav:"phone"`
	CreatedAt   string `dynamodbav:"createdAt"`
}

// Member is FAMILY#<id> / MEMBER#<user>.
type Member struct {
	UserID      string `dynamodbav:"userId"`
	Role        string `dynamodbav:"role"`
	DisplayName string `dynamodbav:"displayName"`
	JoinedAt    string `dynamodbav:"joinedAt"`
}

// MemberStore manages family members and passwords (BE-17).
type MemberStore interface {
	ListMembers(ctx context.Context, familyID string) ([]Member, error)
	GetMember(ctx context.Context, familyID, userID string) (Member, bool, error)
	GetProfile(ctx context.Context, userID string) (Profile, bool, error)
	// CreateMember writes account, profile and member at once; ErrPhoneTaken
	// when the phone already has an account.
	CreateMember(ctx context.Context, p Profile, acc Account, m Member) error
	// SetPassword replaces the hash of an existing account.
	SetPassword(ctx context.Context, phone, hash string, mustChange bool) error
}

// MemberAPI is the extra DynamoDB surface the member store needs.
type MemberAPI interface {
	DynamoAPI
	Query(context.Context, *dynamodb.QueryInput, ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error)
	TransactWriteItems(context.Context, *dynamodb.TransactWriteItemsInput, ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error)
}

// DynamoMemberStore implements MemberStore on family-hub-user.
type DynamoMemberStore struct {
	Client MemberAPI
	Table  string
}

func (d DynamoMemberStore) auth() DynamoAuthStore {
	return DynamoAuthStore{Client: d.Client, Table: d.Table}
}

func (d DynamoMemberStore) ListMembers(ctx context.Context, familyID string) ([]Member, error) {
	var out []Member
	var start map[string]types.AttributeValue
	for {
		res, err := d.Client.Query(ctx, &dynamodb.QueryInput{
			TableName:              aws.String(d.Table),
			KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :sk)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk": &types.AttributeValueMemberS{Value: "FAMILY#" + familyID},
				":sk": &types.AttributeValueMemberS{Value: memberPrefix},
			},
			ExclusiveStartKey: start,
		})
		if err != nil {
			return nil, fmt.Errorf("members query: %w", err)
		}
		var page []Member
		if err := attributevalue.UnmarshalListOfMaps(res.Items, &page); err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(res.LastEvaluatedKey) == 0 {
			return out, nil
		}
		start = res.LastEvaluatedKey
	}
}

func (d DynamoMemberStore) GetMember(ctx context.Context, familyID, userID string) (Member, bool, error) {
	var m Member
	found, err := d.auth().get(ctx, "FAMILY#"+familyID, memberPrefix+userID, &m)
	return m, found, err
}

func (d DynamoMemberStore) GetProfile(ctx context.Context, userID string) (Profile, bool, error) {
	var p Profile
	found, err := d.auth().get(ctx, "USER#"+userID, skProfile, &p)
	return p, found, err
}

func (d DynamoMemberStore) CreateMember(ctx context.Context, p Profile, acc Account, m Member) error {
	put := func(pk, sk string, v any) (types.TransactWriteItem, error) {
		item, err := attributevalue.MarshalMap(v)
		if err != nil {
			return types.TransactWriteItem{}, err
		}
		for k, kv := range keyOf(pk, sk) {
			item[k] = kv
		}
		return types.TransactWriteItem{Put: &types.Put{
			TableName: aws.String(d.Table), Item: item,
			ConditionExpression: aws.String("attribute_not_exists(pk)"),
		}}, nil
	}
	var items []types.TransactWriteItem
	for _, w := range []struct {
		pk, sk string
		v      any
	}{
		{PhoneKey(p.Phone), skAccount, acc},
		{"USER#" + p.UserID, skProfile, p},
		{"FAMILY#" + p.FamilyID, memberPrefix + p.UserID, m},
	} {
		it, err := put(w.pk, w.sk, w.v)
		if err != nil {
			return err
		}
		items = append(items, it)
	}
	_, err := d.Client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	var tce *types.TransactionCanceledException
	if errors.As(err, &tce) {
		return ErrPhoneTaken
	}
	return err
}

func (d DynamoMemberStore) SetPassword(ctx context.Context, phone, hash string, mustChange bool) error {
	_, err := d.Client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(d.Table),
		Key:                 keyOf(PhoneKey(phone), skAccount),
		UpdateExpression:    aws.String("SET passwordHash = :h, mustChangePassword = :m"),
		ConditionExpression: aws.String("attribute_exists(pk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":h": &types.AttributeValueMemberS{Value: hash},
			":m": &types.AttributeValueMemberBOOL{Value: mustChange},
		},
	})
	return err
}
