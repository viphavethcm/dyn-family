// Package logx is the only logger the services use. It writes JSON lines and
// redacts personal data and credentials before anything leaves the process (S8):
// phone numbers, passwords, tokens, Authorization headers and note content.
package logx

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
)

// Redacted replaces every sensitive value.
const Redacted = "[REDACTED]"

// sensitiveKeys are compared after normalising the key (lowercase, no '-', '_', '.').
var sensitiveKeys = map[string]bool{
	"phone": true, "phonenumber": true, "msisdn": true, "mobile": true,
	"password": true, "newpassword": true, "oldpassword": true, "currentpassword": true,
	"temppassword": true, "passwordhash": true, "pepper": true, "salt": true,
	"token": true, "accesstoken": true, "refreshtoken": true, "idtoken": true,
	"sessiontoken": true, "devicetoken": true, "authorization": true, "cookie": true,
	"setcookie": true, "secret": true, "clientsecret": true, "apikey": true,
	"privatekey": true, "signingkey": true, "signature": true, "otp": true,
	"content": true, "blocks": true, "body": true, "notecontent": true, "text": true,
}

var (
	// Vietnamese mobile numbers: +84/84/0 prefix with optional separators, or the
	// bare 9-digit form the login screen also accepts (AUTH-1.1).
	phonePattern  = regexp.MustCompile(`(?:(?:\+?84|\b0)(?:[\s.-]?\d){9}|\b[35789]\d{8})\b`)
	bearerPattern = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`)
	jwtPattern    = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
)

// IsSensitiveKey reports whether a field with this name must never be logged.
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	k = strings.NewReplacer("-", "", "_", "", ".", "").Replace(k)
	return sensitiveKeys[k]
}

// ScrubString masks phone numbers, bearer credentials and JWTs inside free text.
func ScrubString(s string) string {
	s = bearerPattern.ReplaceAllString(s, Redacted)
	s = jwtPattern.ReplaceAllString(s, Redacted)
	return phonePattern.ReplaceAllString(s, Redacted)
}

// New returns a JSON logger writing to w with redaction enabled.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: replaceAttr,
	}))
}

// FromEnv builds the default service logger. LOG_LEVEL accepts debug|info|warn|error.
func FromEnv() *slog.Logger {
	var level slog.Level
	if err := level.UnmarshalText([]byte(os.Getenv("LOG_LEVEL"))); err != nil {
		level = slog.LevelInfo
	}
	return New(os.Stdout, level)
}

func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	for _, g := range groups {
		if IsSensitiveKey(g) {
			return slog.String(a.Key, Redacted)
		}
	}
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, ScrubString(a.Value.String()))
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok {
			return slog.String(a.Key, ScrubString(err.Error()))
		}
		return slog.Any(a.Key, sanitizeAny(a.Value.Any()))
	}
	return a
}

// sanitizeAny round-trips structs and maps through JSON so nested sensitive
// fields are redacted too. Values that cannot be encoded are dropped.
func sanitizeAny(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return "[UNLOGGABLE]"
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return "[UNLOGGABLE]"
	}
	return walk(generic)
}

func walk(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if IsSensitiveKey(k) {
				t[k] = Redacted
				continue
			}
			t[k] = walk(child)
		}
		return t
	case []any:
		for i, child := range t {
			t[i] = walk(child)
		}
		return t
	case string:
		return ScrubString(t)
	default:
		return v
	}
}
