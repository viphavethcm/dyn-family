// Package api holds the OpenAPI contract (BE-01). These tests keep it valid and
// consistent with the DoD and the error catalog.
package api

import (
	"context"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"family-hub/internal/platform/apierr"
)

func load(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("openapi.yaml")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return doc
}

// The spec and every example in it validate against their schemas.
func TestSpecAndExamplesAreValid(t *testing.T) {
	if err := load(t).Validate(context.Background(), openapi3.EnableExamplesValidation()); err != nil {
		t.Fatalf("invalid OpenAPI: %v", err)
	}
}

// BE-01: section 4 endpoints of sprint 1 and 2 are all published.
func TestBE01_Sprint1And2EndpointsPresent(t *testing.T) {
	want := []string{
		"POST /v1/auth/login", "POST /v1/auth/refresh",
		"GET /v1/topics", "POST /v1/topics",
		"GET /v1/topics/{id}/notes", "POST /v1/topics/{id}/notes",
		"GET /v1/notes/{id}", "PUT /v1/notes/{id}", "DELETE /v1/notes/{id}",
		"POST /v1/notes/{id}/cards", "GET /v1/topics/{id}/cards",
		"PUT /v1/cards/{id}", "DELETE /v1/cards/{id}",
	}
	got := map[string]bool{}
	for _, r := range RouteKeys(t) {
		got[r] = true
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing %s", w)
		}
	}
}

// DoD: every POST/PUT outside /auth requires Idempotency-Key; DELETE accepts it.
// Exempt like /v1/auth/*: their responses carry a secret (a temporary
// password or new tokens), which the idempotency store must never keep
// (BACKEND_BRIEF "Idempotency").
var secretResponses = map[string]bool{
	"/v1/family/members":                     true,
	"/v1/family/members/{id}/reset-password": true,
	"/v1/account/password":                   true,
}

func TestDoD_WritesTakeIdempotencyKey(t *testing.T) {
	for path, item := range load(t).Paths.Map() {
		for method, op := range item.Operations() {
			if method == "GET" || strings.HasPrefix(path, "/v1/auth/") || secretResponses[path] {
				continue
			}
			p := findHeader(op, "Idempotency-Key")
			switch {
			case p == nil:
				t.Errorf("%s %s has no Idempotency-Key", method, path)
			case (method == "POST" || method == "PUT") && !p.Required:
				t.Errorf("%s %s must require Idempotency-Key", method, path)
			}
		}
	}
}

// DoD: client-generated UUID on every create.
func TestDoD_CreatesCarryClientID(t *testing.T) {
	doc := load(t)
	for _, name := range []string{"CreateTopicRequest", "CreateNoteRequest", "CreateCardRequest"} {
		s := doc.Components.Schemas[name].Value
		if !contains(s.Required, "id") || s.Properties["id"].Value.Format != "uuid" {
			t.Errorf("%s must require a uuid id", name)
		}
	}
}

// NOTE-1.5: 409 on version mismatch carries the current note.
func TestNOTE15_ConflictReturnsCurrent(t *testing.T) {
	op := load(t).Paths.Find("/v1/notes/{id}").Put
	resp := op.Responses.Value("409").Value.Content["application/json"].Schema.Value
	found := false
	for _, s := range resp.AllOf {
		if _, ok := s.Value.Properties["current"]; ok {
			found = true
		}
	}
	if !found {
		t.Fatal("409 must include current")
	}
}

var codeList = regexp.MustCompile(`[A-Z][A-Z_]{3,}`)

// Codes documented in the Error schema match the code catalog exactly, and the
// messages fixed by UAC appear verbatim.
func TestErrorCodesMatchCatalog(t *testing.T) {
	doc := load(t)
	documented := codeList.FindAllString(doc.Components.Schemas["Error"].Value.Properties["code"].Value.Description, -1)
	var catalog []string
	for _, e := range apierr.Catalog {
		catalog = append(catalog, e.Code)
	}
	sort.Strings(documented)
	sort.Strings(catalog)
	if strings.Join(documented, ",") != strings.Join(catalog, ",") {
		t.Fatalf("OpenAPI codes %v\ncatalog codes  %v", documented, catalog)
	}
	raw := mustRead(t)
	for _, e := range []*apierr.Error{apierr.InvalidCredentials, apierr.AuthLocked, apierr.TopicNameTaken, apierr.TopicNotFound} {
		if !strings.Contains(raw, e.Message) {
			t.Errorf("message of %s differs between code and OpenAPI", e.Code)
		}
	}
}

// S1: examples must not look like real credentials.
func TestExamplesHoldNoRealLookingSecrets(t *testing.T) {
	raw := mustRead(t)
	for _, bad := range []string{"eyJ", "AKIA", "BEGIN PRIVATE KEY"} {
		if strings.Contains(raw, bad) {
			t.Errorf("spec contains %q", bad)
		}
	}
}

// RouteKeys returns "METHOD /path" for every operation in the spec.
func RouteKeys(t *testing.T) []string {
	var keys []string
	for path, item := range load(t).Paths.Map() {
		for method := range item.Operations() {
			keys = append(keys, method+" "+path)
		}
	}
	sort.Strings(keys)
	return keys
}

func findHeader(op *openapi3.Operation, name string) *openapi3.Parameter {
	for _, p := range op.Parameters {
		if p.Value.In == "header" && p.Value.Name == name {
			return p.Value
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func mustRead(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
