// Command user is the family-hub-user Lambda.
package main

import (
	"context"
	"os"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"family-hub/internal/platform/app"
	"family-hub/internal/platform/config"
	"family-hub/internal/platform/web"
	"family-hub/internal/user"
)

func main() {
	ctx := context.Background()
	rt := app.New(ctx)
	stage := app.MustEnv(rt.Log, "STAGE")

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		rt.Log.Error("aws config", "err", err)
		os.Exit(1)
	}
	params := user.PasswordParams{
		MemoryKiB:   uint32(rt.Config.Int(ctx, config.KeyAuthArgon2MemoryKiB, int64(user.DefaultPasswordParams.MemoryKiB))),
		Iterations:  uint32(rt.Config.Int(ctx, config.KeyAuthArgon2Iterations, int64(user.DefaultPasswordParams.Iterations))),
		Parallelism: uint8(rt.Config.Int(ctx, config.KeyAuthArgon2Threads, int64(user.DefaultPasswordParams.Parallelism))),
	}
	passwords, err := user.NewPasswords(params)
	if err != nil {
		rt.Log.Error("password hasher", "err", err)
		os.Exit(1)
	}
	auth := &user.Auth{
		Store:     user.DynamoAuthStore{Client: rt.Dynamo, Table: app.MustEnv(rt.Log, "TABLE_NAME")},
		Passwords: passwords,
		Signers: &user.SSMSigners{
			Client: ssm.NewFromConfig(awsCfg),
			Name: func(ctx context.Context) string {
				return rt.Config.SecretRef(ctx, config.KeyAuthSigningKeyParam, user.DefaultSigningKeyParam(stage))
			},
			Stage: stage,
			Clock: rt.Clock,
		},
		Clock: rt.Clock,
		AccessTTL: func(ctx context.Context) time.Duration {
			return rt.Config.Duration(ctx, config.KeyAuthAccessTokenTTL, user.DefaultAccessTokenTTL)
		},
		Log: rt.Log,
	}

	r := web.New(rt.Log)
	members := user.DynamoMemberStore{Client: rt.Dynamo, Table: app.MustEnv(rt.Log, "TABLE_NAME")}
	(&user.Service{Config: rt.Config, Auth: auth, Members: members}).Register(r)
	lambda.Start(web.Lambda(r, stage))
}
