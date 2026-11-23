package logx

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func logLine(t *testing.T, fn func(l *slog.Logger)) string {
	t.Helper()
	var buf bytes.Buffer
	fn(New(&buf, slog.LevelDebug))
	return buf.String()
}

func assertAbsent(t *testing.T, out string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Fatalf("log leaked %q: %s", s, out)
		}
	}
}

func TestRedactsSensitiveKeys(t *testing.T) {
	out := logLine(t, func(l *slog.Logger) {
		l.Info("login attempt",
			"phone", "+84912345678",
			"password", "hunter2-Secret",
			"Authorization", "Bearer abc.def.ghi",
			"refresh_token", "rt-123456",
			"note-content", "bí mật gia đình",
			"userId", "3f1c2b9e-1111-4222-8333-444455556666",
		)
	})
	assertAbsent(t, out, "912345678", "hunter2-Secret", "abc.def.ghi", "rt-123456", "bí mật gia đình")
	if !strings.Contains(out, "3f1c2b9e-1111-4222-8333-444455556666") {
		t.Fatalf("non-sensitive id must be kept: %s", out)
	}
	if strings.Count(out, Redacted) != 5 {
		t.Fatalf("expected 5 redactions, got: %s", out)
	}
}

func TestScrubsPhoneAndTokensInFreeText(t *testing.T) {
	out := logLine(t, func(l *slog.Logger) {
		l.Warn("user 0912 345 678 sent Bearer xyz123 and eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl",
			"detail", "call +84 912345678 or 987654321",
		)
	})
	assertAbsent(t, out, "0912 345 678", "xyz123", "eyJhbGciOi", "+84 912345678", "987654321")
}

func TestRedactsNestedStructsMapsAndGroups(t *testing.T) {
	type creds struct {
		Phone    string `json:"phone"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	out := logLine(t, func(l *slog.Logger) {
		l.Info("payload",
			"req", creds{Phone: "0987654321", Password: "p@ss", Name: "Di"},
			"headers", map[string]any{"authorization": "Bearer zzz", "x-request-id": "r-1"},
			slog.Group("password", "value", "grouped-secret"),
		)
	})
	assertAbsent(t, out, "0987654321", "p@ss", "zzz", "grouped-secret")
	for _, keep := range []string{`"name":"Di"`, `"x-request-id":"r-1"`} {
		if !strings.Contains(out, keep) {
			t.Fatalf("expected %s in %s", keep, out)
		}
	}
}

func TestScrubsErrors(t *testing.T) {
	out := logLine(t, func(l *slog.Logger) {
		l.Error("failed", "err", errors.New("lookup +84912345678 failed"))
	})
	assertAbsent(t, out, "912345678")
}

func TestIsSensitiveKeyNormalises(t *testing.T) {
	for _, k := range []string{"Phone", "PHONE_NUMBER", "access-token", "Set-Cookie", "api.key"} {
		if !IsSensitiveKey(k) {
			t.Errorf("%s should be sensitive", k)
		}
	}
	for _, k := range []string{"userId", "familyId", "route", "status"} {
		if IsSensitiveKey(k) {
			t.Errorf("%s should not be sensitive", k)
		}
	}
}
