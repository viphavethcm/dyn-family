package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"unicode"
)

var catalog = []*Error{
	ValidationFailed, InvalidCursor, IdempotencyKeyRequired, Unauthorized, InvalidCredentials,
	Forbidden, NotFound, RouteNotFound, IDConflict, VersionConflict, IdempotencyInProgress,
	PayloadTooLarge, IdempotencyKeyReused, AuthLocked, TooManyRequests, Internal,
	NotImplemented, ServiceUnavailable,
}

func TestCatalogIsCompleteAndVietnamese(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range catalog {
		if e.Code == "" || e.Message == "" || e.Status < 400 {
			t.Fatalf("incomplete error %+v", e)
		}
		if seen[e.Code] {
			t.Fatalf("duplicate code %s", e.Code)
		}
		seen[e.Code] = true
		if !hasVietnameseLetter(e.Message) {
			t.Errorf("%s message is not Vietnamese: %q", e.Code, e.Message)
		}
	}
}

func TestUAC_AuthMessagesMatchSpec(t *testing.T) {
	// AUTH-1.4 and AUTH-1.5 fix these exact sentences.
	if InvalidCredentials.Message != "Số điện thoại hoặc mật khẩu không đúng" {
		t.Fatal("AUTH-1.4 message changed")
	}
	if AuthLocked.Message != "Thử lại sau 15 phút" {
		t.Fatal("AUTH-1.5 message changed")
	}
}

func TestFromHidesInternalErrors(t *testing.T) {
	got := From(fmt.Errorf("dynamodb: ResourceNotFoundException: table family-hub-user-prod"))
	if got != Internal {
		t.Fatalf("expected Internal, got %+v", got)
	}
	body := got.Body()
	if len(body) != 2 || body["code"] != "INTERNAL_ERROR" {
		t.Fatalf("unexpected body %v", body)
	}
}

func TestFromKeepsWrappedAPIError(t *testing.T) {
	wrapped := fmt.Errorf("handler: %w", NotFound)
	if From(wrapped) != NotFound {
		t.Fatal("wrapped API error must be preserved")
	}
	if !errors.Is(wrapped, NotFound) {
		t.Fatal("errors.Is must work")
	}
}

func TestWithAddsExtraWithoutMutatingCatalog(t *testing.T) {
	e := VersionConflict.With("current", map[string]any{"version": 3})
	if e.Body()["current"] == nil || VersionConflict.Extra != nil {
		t.Fatal("With must copy")
	}
	if e.Status != http.StatusConflict {
		t.Fatal("status lost")
	}
}

func hasVietnameseLetter(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII && unicode.IsLetter(r) {
			return true
		}
	}
	return false
}
