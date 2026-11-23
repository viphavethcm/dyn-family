// Package token issues and verifies access tokens: JWT signed with Ed25519
// (EdDSA). family-hub-user signs with the private key read from SSM
// SecureString; family-hub-user-authorizer verifies with public keys only (S3).
package token

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"family-hub/internal/platform/authctx"
)

// Audience is the only audience access tokens are valid for.
const Audience = "family-hub-api"

// Leeway tolerates small clock differences between Lambdas.
const Leeway = 30 * time.Second

// ErrInvalid is returned for every verification failure (no detail leaks).
var ErrInvalid = errors.New("token: invalid")

// Claims carried by an access token.
type Claims struct {
	jwt.RegisteredClaims
	FamilyID  string `json:"fid"`
	Role      string `json:"role"`
	SessionID string `json:"sid"`
}

// Issuer names the stage that minted the token, so stg tokens fail on prod.
func Issuer(stage string) string { return "family-hub-" + stage }

// KeyID derives a short stable id from a public key (JWT "kid" header).
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// ParsePrivateKey reads the SSM value: a base64 (std) Ed25519 32-byte seed.
func ParsePrivateKey(value string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("token: signing key must be a base64 Ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// EncodePublicKey is the format stored in product_config (auth.publicKeys).
func EncodePublicKey(pub ed25519.PublicKey) string { return base64.StdEncoding.EncodeToString(pub) }

// Signer mints access tokens.
type Signer struct {
	key    ed25519.PrivateKey
	kid    string
	issuer string
}

// NewSigner builds a signer for one stage.
func NewSigner(key ed25519.PrivateKey, stage string) *Signer {
	return &Signer{key: key, kid: KeyID(key.Public().(ed25519.PublicKey)), issuer: Issuer(stage)}
}

// Issue signs an access token for id and session sid, valid until exp.
func (s *Signer) Issue(id authctx.Identity, sid string, now, exp time.Time) (string, error) {
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.issuer,
			Subject:   id.UserID,
			Audience:  jwt.ClaimStrings{Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
		FamilyID:  id.FamilyID,
		Role:      id.Role,
		SessionID: sid,
	}
	t := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	t.Header["kid"] = s.kid
	return t.SignedString(s.key)
}

// Verifier checks tokens against a set of public keys (by kid), which allows
// key rotation: publish the new key, switch the signer, drop the old key later.
type Verifier struct {
	keys   map[string]ed25519.PublicKey
	issuer string
	now    func() time.Time
}

// NewVerifier builds a verifier from base64 public keys keyed by kid.
func NewVerifier(encoded map[string]string, stage string, now func() time.Time) (*Verifier, error) {
	keys := make(map[string]ed25519.PublicKey, len(encoded))
	for kid, b64 := range encoded {
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("token: bad public key %s", kid)
		}
		pub := ed25519.PublicKey(raw)
		if KeyID(pub) != kid {
			return nil, fmt.Errorf("token: kid %s does not match its key", kid)
		}
		keys[kid] = pub
	}
	return &Verifier{keys: keys, issuer: Issuer(stage), now: now}, nil
}

// Verify returns the identity of a valid token.
func (v *Verifier) Verify(raw string) (authctx.Identity, string, error) {
	var claims Claims
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(Audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(Leeway),
		jwt.WithTimeFunc(v.now),
	)
	_, err := parser.ParseWithClaims(raw, &claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		key, ok := v.keys[kid]
		if !ok {
			return nil, ErrInvalid
		}
		return key, nil
	})
	if err != nil {
		return authctx.Identity{}, "", ErrInvalid
	}
	id := authctx.Identity{UserID: claims.Subject, FamilyID: claims.FamilyID, Role: claims.Role}
	if id.Validate() != nil || claims.SessionID == "" {
		return authctx.Identity{}, "", ErrInvalid
	}
	return id, claims.SessionID, nil
}
