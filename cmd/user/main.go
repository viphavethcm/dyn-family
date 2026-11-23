// Command user is the family-hub-user Lambda.
package main

import (
	"context"

	"github.com/aws/aws-lambda-go/lambda"

	"family-hub/internal/platform/app"
	"family-hub/internal/platform/web"
	"family-hub/internal/user"
)

func main() {
	rt := app.New(context.Background())
	r := web.New(rt.Log)
	(&user.Service{Config: rt.Config}).Register(r)
	lambda.Start(web.Lambda(r, app.MustEnv(rt.Log, "STAGE")))
}
