// Command user-personality is the family-hub-user-personality Lambda.
package main

import (
	"context"

	"github.com/aws/aws-lambda-go/lambda"

	"family-hub/internal/personality"
	"family-hub/internal/platform/app"
	"family-hub/internal/platform/httpx"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/store"
)

func main() {
	rt := app.New(context.Background())
	table := store.NewDynamo(rt.Dynamo, app.MustEnv(rt.Log, "TABLE_NAME"))
	router := httpx.NewRouter(rt.Log)
	personality.NewService(idempotency.Options{
		Store: table,
		Clock: rt.Clock,
		TTL:   rt.Config.IdempotencyTTL,
		Log:   rt.Log,
	}).Register(router)
	lambda.Start(router.Serve)
}
