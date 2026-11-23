// Command user-authorizer is the family-hub-user-authorizer Lambda.
package main

import (
	"github.com/aws/aws-lambda-go/lambda"

	"family-hub/internal/authorizer"
	"family-hub/internal/platform/logx"
)

func main() {
	// Deny-all until BE-03 introduces the real token verifier.
	lambda.Start(authorizer.Handler(authorizer.DenyAll{}, logx.FromEnv()))
}
