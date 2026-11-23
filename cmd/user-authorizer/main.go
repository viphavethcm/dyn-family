// Command user-authorizer is the family-hub-user-authorizer Lambda.
package main

import (
	"context"
	"time"

	"github.com/aws/aws-lambda-go/lambda"

	"family-hub/internal/authorizer"
	"family-hub/internal/platform/app"
)

func main() {
	rt := app.New(context.Background())
	v := authorizer.TokenVerifier{Keys: rt.Config, Stage: app.MustEnv(rt.Log, "STAGE"), Now: time.Now}
	lambda.Start(authorizer.Handler(v, rt.Log))
}
