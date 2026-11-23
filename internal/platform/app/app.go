// Package app wires the shared runtime pieces for a Lambda entry point.
package app

import (
	"context"
	"log/slog"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/config"
	"family-hub/internal/platform/logx"
)

// Runtime holds what every HTTP service needs.
type Runtime struct {
	Log    *slog.Logger
	AWS    aws.Config
	Dynamo *dynamodb.Client
	Config *config.Repository
	Clock  clock.Clock
}

// MustEnv reads a required, non-secret environment variable (table names, stage).
func MustEnv(log *slog.Logger, name string) string {
	v := os.Getenv(name)
	if v == "" {
		log.Error("missing environment variable", "name", name)
		os.Exit(1)
	}
	return v
}

// New loads AWS configuration from the Lambda role (no static credentials, S4).
func New(ctx context.Context) *Runtime {
	log := logx.FromEnv()
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		log.Error("aws config", "err", err)
		os.Exit(1)
	}
	ddb := dynamodb.NewFromConfig(awsCfg)
	loader := config.DynamoLoader{Client: ddb, Table: MustEnv(log, "CONFIG_TABLE_NAME")}
	return &Runtime{
		Log:    log,
		AWS:    awsCfg,
		Dynamo: ddb,
		Config: config.NewRepository(loader, clock.System{}, log),
		Clock:  clock.System{},
	}
}
