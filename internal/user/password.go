package user

import (
	"crypto/rand"
	"encoding/base64"

	"github.com/alexedwards/argon2id"
)

// PasswordParams are the argon2id costs (product_config auth.argon2.*, S9).
type PasswordParams struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
}

// DefaultPasswordParams follow the OWASP argon2id minimum (19 MiB, t=2, p=1).
var DefaultPasswordParams = PasswordParams{MemoryKiB: 19456, Iterations: 2, Parallelism: 1}

// Password limits.
const (
	MinPasswordLength = 8
	MaxPasswordLength = 128
)

// Passwords hashes and verifies passwords. Verification always costs one
// argon2id run, also for unknown accounts, so response time does not reveal
// whether a phone number exists (S9).
type Passwords struct {
	params *argon2id.Params
	dummy  string
}

// NewPasswords prepares a hasher; the dummy hash uses the same costs.
func NewPasswords(p PasswordParams) (*Passwords, error) {
	params := &argon2id.Params{
		Memory:      p.MemoryKiB,
		Iterations:  p.Iterations,
		Parallelism: p.Parallelism,
		SaltLength:  16,
		KeyLength:   32,
	}
	random := make([]byte, 24)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	dummy, err := argon2id.CreateHash(base64.RawStdEncoding.EncodeToString(random), params)
	if err != nil {
		return nil, err
	}
	return &Passwords{params: params, dummy: dummy}, nil
}

// Hash returns a PHC-encoded argon2id hash (costs and salt included).
func (p *Passwords) Hash(password string) (string, error) {
	return argon2id.CreateHash(password, p.params)
}

// Verify compares in constant time. An empty hash (unknown account) is
// checked against the dummy hash and always fails.
func (p *Passwords) Verify(password, hash string) bool {
	if len(password) > MaxPasswordLength {
		password = password[:MaxPasswordLength] // bound the work; still one full run
		hash = ""
	}
	known := hash != ""
	if !known {
		hash = p.dummy
	}
	ok, err := argon2id.ComparePasswordAndHash(password, hash)
	return known && ok && err == nil
}
