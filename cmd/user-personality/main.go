// Command user-personality is the family-hub-user-personality Lambda.
package main

import (
	"context"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"family-hub/internal/personality"
	"family-hub/internal/platform/app"
	"family-hub/internal/platform/idempotency"
	"family-hub/internal/platform/media"
	"family-hub/internal/platform/store"
	"family-hub/internal/platform/web"
)

func main() {
	rt := app.New(context.Background())
	table := store.NewDynamo(rt.Dynamo, app.MustEnv(rt.Log, "TABLE_NAME"))
	photos := media.NewS3(s3.NewFromConfig(rt.AWS), app.MustEnv(rt.Log, "MEDIA_BUCKET"))
	r := web.New(rt.Log)
	personality.NewService(idempotency.Options{
		Store: table,
		Clock: rt.Clock,
		TTL:   rt.Config.IdempotencyTTL,
		Log:   rt.Log,
	}, photos).Register(r)
	lambda.Start(web.Lambda(r, app.MustEnv(rt.Log, "STAGE")))
}
