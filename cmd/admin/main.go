// Command admin holds one-off operator tasks Di runs from a laptop with an SSO
// profile (never deployed as a Lambda, no public registration API: AUTH-1.7).
//
//	AWS_PROFILE=familyhub go run ./cmd/admin keygen -stage stg
//	AWS_PROFILE=familyhub go run ./cmd/admin create-family -stage stg   (asks phone, names, password)
//	AWS_PROFILE=familyhub go run ./cmd/admin clear-data
//
// Secrets are never printed: the signing key goes straight to SSM SecureString,
// and passwords are typed on a hidden terminal prompt.
package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/google/uuid"
	"golang.org/x/term"

	"family-hub/internal/personality"
	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/config"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/token"
	"family-hub/internal/user"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(ctx, os.Args[2:])
	case "create-family":
		err = createFamily(ctx, os.Args[2:])
	case "clear-data":
		err = clearData(ctx)
	case "migrate-r1":
		err = migrateR1(ctx)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: admin keygen -stage <stg|prod> [-rotate]\n       admin create-family -stage <stg|prod> [-phone <phone>] [-name <display name>] [-family <family name>]\n       admin clear-data\n       admin migrate-r1   (move MVP 1 cards to the R1 model, safe to repeat)")
	os.Exit(2)
}

func validStage(s string) error {
	if s != "stg" && s != "prod" {
		return errors.New("-stage must be stg or prod")
	}
	return nil
}

func configTable(stage string) string { return "family-hub-product-config-" + stage }

// Data tables are shared by stg and prod until launch (data.yaml).
var sharedTables = []string{"family-hub-user", "family-hub-user-personality", "family-hub-user-family"}

func userTable() string { return sharedTables[0] }

// keygen creates the Ed25519 signing key in SSM and publishes its public key.
func keygen(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	stage := fs.String("stage", "", "stg or prod")
	rotate := fs.Bool("rotate", false, "replace an existing key (old public key stays published)")
	_ = fs.Parse(args)
	if err := validStage(*stage); err != nil {
		return err
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	name := user.DefaultSigningKeyParam(*stage)
	_, err = ssm.NewFromConfig(cfg).PutParameter(ctx, &ssm.PutParameterInput{
		Name:        aws.String(name),
		Type:        ssmtypes.ParameterTypeSecureString, // encrypted with the AWS managed key aws/ssm
		Tier:        ssmtypes.ParameterTierStandard,
		Value:       aws.String(base64.StdEncoding.EncodeToString(priv.Seed())),
		Overwrite:   aws.Bool(*rotate),
		Description: aws.String("family-hub access-token signing key (Ed25519 seed). Created by cmd/admin keygen."),
	})
	if err != nil {
		var exists *ssmtypes.ParameterAlreadyExists
		if errors.As(err, &exists) {
			return fmt.Errorf("%s already exists; use -rotate to replace it", name)
		}
		return err
	}

	ddb := dynamodb.NewFromConfig(cfg)
	repo := config.NewRepository(config.DynamoLoader{Client: ddb, Table: configTable(*stage)}, clock.System{}, logx.New(io.Discard, nil))
	keys := map[string]string{}
	repo.JSON(ctx, config.KeyAuthPublicKeys, &keys)
	kid := token.KeyID(pub)
	keys[kid] = token.EncodePublicKey(pub)
	raw, _ := json.Marshal(keys)
	if err := putConfig(ctx, ddb, *stage, config.KeyAuthPublicKeys, string(raw), config.TypeJSON, "Ed25519 public keys for the authorizer (kid -> base64). Not secret."); err != nil {
		return err
	}
	if err := putConfig(ctx, ddb, *stage, config.KeyAuthSigningKeyParam, name, config.TypeSecretRef, "SSM SecureString holding the signing key. Reference only."); err != nil {
		return err
	}
	fmt.Printf("signing key stored in SSM %s (value not shown)\npublished public key kid=%s in %s\n", name, kid, configTable(*stage))
	return nil
}

func putConfig(ctx context.Context, ddb *dynamodb.Client, stage, key, value, typ, desc string) error {
	version := int64(1)
	cur, err := ddb.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(configTable(stage)),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: config.Partition}, "sk": &types.AttributeValueMemberS{Value: key},
		},
	})
	if err != nil {
		return err
	}
	if v, ok := cur.Item["version"].(*types.AttributeValueMemberN); ok {
		n, _ := strconv.ParseInt(v.Value, 10, 64)
		version = n + 1
	}
	item, err := attributevalue.MarshalMap(config.Entry{
		Key: key, Value: value, Type: typ, Visibility: "private", Version: version,
		UpdatedAt: time.Now().In(clock.Location).Format(time.RFC3339), Description: desc,
	})
	if err != nil {
		return err
	}
	item["pk"] = &types.AttributeValueMemberS{Value: config.Partition}
	_, err = ddb.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String(configTable(stage)), Item: item})
	return err
}

// createFamily creates the first family and its admin account (no public sign-up).
func createFamily(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("create-family", flag.ExitOnError)
	stage := fs.String("stage", "", "stg or prod")
	phoneIn := fs.String("phone", "", "admin phone number")
	name := fs.String("name", "", "admin display name")
	family := fs.String("family", "", "family name")
	_ = fs.Parse(args)
	if err := validStage(*stage); err != nil {
		return err
	}
	// Ask for anything not given as a flag: typing the phone number at a
	// prompt keeps it out of the shell history (it is personal data).
	in := bufio.NewReader(os.Stdin)
	if *phoneIn == "" {
		*phoneIn = prompt(in, "Số điện thoại (vd 0912345678): ")
	}
	phone, err := user.NormalizePhone(*phoneIn)
	if err != nil {
		return errors.New("phone is not a Vietnamese mobile number")
	}
	if *name == "" {
		*name = prompt(in, "Tên hiển thị (vd Di): ")
	}
	if *family == "" {
		*family = prompt(in, "Tên gia đình (vd Nhà Di): ")
	}
	if *name == "" || *family == "" {
		return errors.New("display name and family name are required")
	}
	password, err := readPassword()
	if err != nil {
		return err
	}

	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	ddb := dynamodb.NewFromConfig(cfg)
	repo := config.NewRepository(config.DynamoLoader{Client: ddb, Table: configTable(*stage)}, clock.System{}, logx.New(io.Discard, nil))
	passwords, err := user.NewPasswords(user.PasswordParams{
		MemoryKiB:   uint32(repo.Int(ctx, config.KeyAuthArgon2MemoryKiB, int64(user.DefaultPasswordParams.MemoryKiB))),
		Iterations:  uint32(repo.Int(ctx, config.KeyAuthArgon2Iterations, int64(user.DefaultPasswordParams.Iterations))),
		Parallelism: uint8(repo.Int(ctx, config.KeyAuthArgon2Threads, int64(user.DefaultPasswordParams.Parallelism))),
	})
	if err != nil {
		return err
	}
	hash, err := passwords.Hash(password)
	if err != nil {
		return err
	}

	userID, familyID := uuid.NewString(), uuid.NewString()
	now := time.Now().In(clock.Location).Format(time.RFC3339)
	put := func(pk, sk string, v any, mustBeNew bool) (types.TransactWriteItem, error) {
		item, err := attributevalue.MarshalMap(v)
		if err != nil {
			return types.TransactWriteItem{}, err
		}
		item["pk"] = &types.AttributeValueMemberS{Value: pk}
		item["sk"] = &types.AttributeValueMemberS{Value: sk}
		p := &types.Put{TableName: aws.String(userTable()), Item: item}
		if mustBeNew {
			p.ConditionExpression = aws.String("attribute_not_exists(pk)")
		}
		return types.TransactWriteItem{Put: p}, nil
	}
	var items []types.TransactWriteItem
	for _, it := range []struct {
		pk, sk string
		v      any
	}{
		{user.PhoneKey(phone), "ACCOUNT", user.Account{UserID: userID, FamilyID: familyID, Role: authctx.RoleAdmin, DisplayName: *name, PasswordHash: hash}},
		{"USER#" + userID, "PROFILE", map[string]any{"userId": userID, "familyId": familyID, "role": authctx.RoleAdmin, "displayName": *name, "phone": phone, "createdAt": now}},
		{"FAMILY#" + familyID, "META", map[string]any{"familyId": familyID, "name": *family, "createdAt": now}},
		{"FAMILY#" + familyID, "MEMBER#" + userID, map[string]any{"userId": userID, "role": authctx.RoleAdmin, "displayName": *name, "joinedAt": now}},
	} {
		w, err := put(it.pk, it.sk, it.v, true)
		if err != nil {
			return err
		}
		items = append(items, w)
	}
	if _, err := ddb.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items}); err != nil {
		var cancelled *types.TransactionCanceledException
		if errors.As(err, &cancelled) {
			return errors.New("an account with this phone number already exists")
		}
		return err
	}
	fmt.Printf("created family %s and admin user %s in %s\n", familyID, userID, userTable())
	return nil
}

func prompt(in *bufio.Reader, label string) string {
	fmt.Fprint(os.Stderr, label)
	line, _ := in.ReadString('\n')
	return strings.TrimSpace(line)
}

func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("run this in a terminal: the password is typed on a hidden prompt")
	}
	fmt.Fprintf(os.Stderr, "Mật khẩu (%d-%d ký tự): ", user.MinPasswordLength, user.MaxPasswordLength)
	first, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Nhập lại mật khẩu: ")
	second, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(first) != string(second) {
		return "", errors.New("passwords do not match")
	}
	if len(first) < user.MinPasswordLength || len(first) > user.MaxPasswordLength {
		return "", fmt.Errorf("password must be %d-%d characters", user.MinPasswordLength, user.MaxPasswordLength)
	}
	return string(first), nil
}

const clearConfirmation = "XOA HET DU LIEU"

// clearData deletes every item of the shared data tables (accounts, sessions,
// notes, cards, events...). Tables, config and keys stay. Asked for by Di
// before launch; it cannot be undone except through PITR.
func clearData(ctx context.Context) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("run this in a terminal: it asks for a typed confirmation")
	}
	fmt.Fprintf(os.Stderr, "Xoá TOÀN BỘ dữ liệu trong %v (dùng chung stg và prod).\nGõ \"%s\" để tiếp tục: ", sharedTables, clearConfirmation)
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(buf)
		if n == 0 || err != nil || buf[0] == '\n' {
			break
		}
		line = append(line, buf[0])
	}
	if string(line) != clearConfirmation {
		return errors.New("cancelled")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	ddb := dynamodb.NewFromConfig(cfg)
	for _, table := range sharedTables {
		deleted := 0
		p := dynamodb.NewScanPaginator(ddb, &dynamodb.ScanInput{TableName: aws.String(table), ProjectionExpression: aws.String("pk, sk")})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return err
			}
			for i := 0; i < len(page.Items); i += 25 {
				batch := page.Items[i:min(i+25, len(page.Items))]
				var reqs []types.WriteRequest
				for _, key := range batch {
					reqs = append(reqs, types.WriteRequest{DeleteRequest: &types.DeleteRequest{Key: key}})
				}
				for len(reqs) > 0 {
					out, err := ddb.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{RequestItems: map[string][]types.WriteRequest{table: reqs}})
					if err != nil {
						return err
					}
					reqs = out.UnprocessedItems[table]
				}
				deleted += len(batch)
			}
		}
		fmt.Printf("%s: deleted %d items\n", table, deleted)
	}
	return nil
}

// migrateR1 moves MVP 1 cards in family-hub-user-personality to the R1 model.
func migrateR1(ctx context.Context) error {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	n, err := personality.MigrateR1(ctx, dynamodb.NewFromConfig(cfg), "family-hub-user-personality")
	fmt.Printf("moved %d cards\n", n)
	return err
}
