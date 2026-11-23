package user

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/token"
)

// ParameterAPI is the SSM call this package needs.
type ParameterAPI interface {
	GetParameter(context.Context, *ssm.GetParameterInput, ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
}

// signerCacheTTL lets a rotated key take effect without a redeploy.
const signerCacheTTL = 5 * time.Minute

// SSMSigners loads the Ed25519 signing key from an SSM SecureString (S3). The
// key lives only in memory; it is never logged or returned.
type SSMSigners struct {
	Client ParameterAPI
	// Name returns the parameter name (product_config auth.signingKeyParam).
	Name  func(ctx context.Context) string
	Stage string
	Clock clock.Clock

	mu       sync.Mutex
	signer   *token.Signer
	loadedAt time.Time
}

// Signer returns the cached signer, reloading it after signerCacheTTL.
func (s *SSMSigners) Signer(ctx context.Context) (*token.Signer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Clock.Now()
	if s.signer != nil && now.Sub(s.loadedAt) < signerCacheTTL {
		return s.signer, nil
	}
	out, err := s.Client.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(s.Name(ctx)), WithDecryption: aws.Bool(true)})
	if err != nil {
		if s.signer != nil {
			return s.signer, nil // keep signing with the last good key
		}
		return nil, fmt.Errorf("load signing key: %w", err)
	}
	key, err := token.ParsePrivateKey(aws.ToString(out.Parameter.Value))
	if err != nil {
		return nil, err
	}
	s.signer, s.loadedAt = token.NewSigner(key, s.Stage), now
	return s.signer, nil
}

// DefaultSigningKeyParam is used when product_config has no auth.signingKeyParam.
func DefaultSigningKeyParam(stage string) string { return "/family-hub/" + stage + "/auth/signing-key" }
