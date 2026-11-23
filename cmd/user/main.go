// Command user is the family-hub-user Lambda.
package main

import (
	"context"

	"github.com/aws/aws-lambda-go/lambda"

	"family-hub/internal/platform/app"
	"family-hub/internal/platform/httpx"
	"family-hub/internal/user"
)

func main() {
	rt := app.New(context.Background())
	router := httpx.NewRouter(rt.Log)
	(&user.Service{Config: rt.Config}).Register(router)
	lambda.Start(router.Serve)
}
