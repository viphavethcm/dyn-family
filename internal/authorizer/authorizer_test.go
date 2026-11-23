package authorizer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/token"
)

var di = authctx.Identity{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin}

type stubVerifier map[string]authctx.Identity

func (s stubVerifier) Verify(_ context.Context, token string) (authctx.Identity, error) {
	if id, ok := s[token]; ok {
		return id, nil
	}
	return authctx.Identity{}, errors.New("bad token")
}

func call(v Verifier, header string, logs *bytes.Buffer) events.APIGatewayV2CustomAuthorizerSimpleResponse {
	h := Handler(v, logx.New(logs, slog.LevelDebug))
	req := events.APIGatewayV2CustomAuthorizerV2Request{RouteKey: "GET /v1/topics", Headers: map[string]string{"authorization": header}}
	resp, err := h(context.Background(), req)
	if err != nil {
		panic("authorizer must never return an error")
	}
	return resp
}

func TestDenyAllUntilBE03(t *testing.T) {
	if call(DenyAll{}, "Bearer anything", &bytes.Buffer{}).IsAuthorized {
		t.Fatal("DenyAll authorized a request")
	}
}

func TestValidTokenPassesIdentityToServices(t *testing.T) {
	resp := call(stubVerifier{"good-token": di}, "Bearer good-token", &bytes.Buffer{})
	if !resp.IsAuthorized || resp.Context[authctx.KeyFamilyID] != di.FamilyID || resp.Context[authctx.KeyUserID] != di.UserID {
		t.Fatalf("got %+v", resp)
	}
}

func TestRejectsMalformedHeadersAndBadIdentity(t *testing.T) {
	v := stubVerifier{"good-token": di, "no-family": {UserID: di.UserID, Role: authctx.RoleAdmin}}
	for _, h := range []string{"", "good-token", "Basic good-token", "Bearer ", "Bearer good-token extra", "Bearer " + strings.Repeat("a", maxTokenLength+1), "Bearer no-family"} {
		if call(v, h, &bytes.Buffer{}).IsAuthorized {
			t.Errorf("authorized header %q", h)
		}
	}
}

// S8: the token never reaches the logs, whether accepted or denied.
func TestTokenIsNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	call(stubVerifier{"good-token-123": di}, "Bearer good-token-123", &logs)
	call(stubVerifier{}, "Bearer bad-token-456", &logs)
	if strings.Contains(logs.String(), "good-token-123") || strings.Contains(logs.String(), "bad-token-456") {
		t.Fatalf("token leaked: %s", logs.String())
	}
}

type jsonKeys map[string]string

func (k jsonKeys) JSON(_ context.Context, key string, out any) bool {
	if key != "auth.publicKeys" || k == nil {
		return false
	}
	*(out.(*map[string]string)) = map[string]string(k)
	return true
}

func TestTokenVerifierWithPublishedKeys(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	pub := key.Public().(ed25519.PublicKey)
	now := time.Now()
	raw, _ := token.NewSigner(key, "stg").Issue(di, "s", now, now.Add(time.Hour))

	v := TokenVerifier{Keys: jsonKeys{token.KeyID(pub): token.EncodePublicKey(pub)}, Stage: "stg", Now: time.Now}
	resp := call(v, "Bearer "+raw, &bytes.Buffer{})
	if !resp.IsAuthorized || resp.Context[authctx.KeyUserID] != di.UserID {
		t.Fatalf("valid token denied: %+v", resp)
	}
	// No keys published yet, or token for another stage: deny.
	if call(TokenVerifier{Keys: jsonKeys(nil), Stage: "stg", Now: time.Now}, "Bearer "+raw, &bytes.Buffer{}).IsAuthorized {
		t.Fatal("authorized without keys")
	}
	if call(TokenVerifier{Keys: v.Keys, Stage: "prod", Now: time.Now}, "Bearer "+raw, &bytes.Buffer{}).IsAuthorized {
		t.Fatal("stg token accepted by prod")
	}
}
