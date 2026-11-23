package token

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"family-hub/internal/platform/authctx"
)

var di = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func verifierFor(t *testing.T, stage string, now time.Time, keys ...ed25519.PrivateKey) *Verifier {
	t.Helper()
	enc := map[string]string{}
	for _, k := range keys {
		pub := k.Public().(ed25519.PublicKey)
		enc[KeyID(pub)] = EncodePublicKey(pub)
	}
	v, err := NewVerifier(enc, stage, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestIssueAndVerify(t *testing.T) {
	key := newKey(t)
	now := time.Now()
	raw, err := NewSigner(key, "stg").Issue(di, "sess-1", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	id, sid, err := verifierFor(t, "stg", now, key).Verify(raw)
	if err != nil || id != di || sid != "sess-1" {
		t.Fatalf("got %+v %s %v", id, sid, err)
	}
}

func TestRejects(t *testing.T) {
	key, other := newKey(t), newKey(t)
	now := time.Now()
	signer := NewSigner(key, "stg")
	valid, _ := signer.Issue(di, "s", now, now.Add(time.Hour))
	expired, _ := signer.Issue(di, "s", now.Add(-2*time.Hour), now.Add(-time.Hour))
	prodToken, _ := NewSigner(key, "prod").Issue(di, "s", now, now.Add(time.Hour))
	foreign, _ := NewSigner(other, "stg").Issue(di, "s", now, now.Add(time.Hour))
	badIdentity, _ := signer.Issue(authctx.Identity{UserID: "x", FamilyID: di.FamilyID, Role: "root"}, "s", now, now.Add(time.Hour))
	noSession, _ := signer.Issue(di, "", now, now.Add(time.Hour))

	// alg=none and HS256 tokens must never pass.
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"sub": di.UserID}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	parts := strings.Split(valid, ".")
	tampered := parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"`+di.UserID+`","fid":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}`)) + "." + parts[2]

	v := verifierFor(t, "stg", now, key)
	for name, raw := range map[string]string{
		"expired": expired, "other stage": prodToken, "unknown key": foreign, "bad identity": badIdentity,
		"no session": noSession, "alg none": none, "tampered payload": tampered, "garbage": "a.b.c", "empty": "",
	} {
		if _, _, err := v.Verify(raw); err != ErrInvalid {
			t.Errorf("%s: expected ErrInvalid, got %v", name, err)
		}
	}
}

func TestKeyRotationAcceptsBothKeys(t *testing.T) {
	oldKey, newKey := newKey(t), newKey(t)
	now := time.Now()
	v := verifierFor(t, "prod", now, oldKey, newKey)
	for _, k := range []ed25519.PrivateKey{oldKey, newKey} {
		raw, _ := NewSigner(k, "prod").Issue(di, "s", now, now.Add(time.Hour))
		if _, _, err := v.Verify(raw); err != nil {
			t.Fatalf("rotation: %v", err)
		}
	}
}

func TestParsePrivateKeyAndBadPublicKeys(t *testing.T) {
	key := newKey(t)
	parsed, err := ParsePrivateKey(base64.StdEncoding.EncodeToString(key.Seed()))
	if err != nil || !parsed.Equal(key) {
		t.Fatalf("parse: %v", err)
	}
	if _, err := ParsePrivateKey("not-base64!"); err == nil {
		t.Fatal("bad seed accepted")
	}
	pub := key.Public().(ed25519.PublicKey)
	if _, err := NewVerifier(map[string]string{"wrong-kid": EncodePublicKey(pub)}, "stg", time.Now); err == nil {
		t.Fatal("kid mismatch accepted")
	}
}
