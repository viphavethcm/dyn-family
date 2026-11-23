package user

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/logx"
	"family-hub/internal/platform/token"
	"family-hub/internal/platform/web"
	"family-hub/internal/platform/web/webtest"
)

// memStore is an in-memory AuthStore with the same semantics as DynamoAuthStore.
type memStore struct {
	mu       sync.Mutex
	accounts map[string]Account
	locks    map[string]Lock
	sessions map[string]Session
}

func newMemStore() *memStore {
	return &memStore{accounts: map[string]Account{}, locks: map[string]Lock{}, sessions: map[string]Session{}}
}

func (m *memStore) GetAccount(_ context.Context, phone string) (Account, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[phone]
	return a, ok, nil
}
func (m *memStore) GetLock(_ context.Context, phone string) (Lock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.locks[phone], nil
}
func (m *memStore) RecordFailure(_ context.Context, phone string, now time.Time, max int, lockFor time.Duration) (Lock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.locks[phone]
	l.FailedCount++
	if l.FailedCount >= max {
		l = Lock{FailedCount: 0, LockedUntil: now.Add(lockFor).Unix()}
	}
	m.locks[phone] = l
	return l, nil
}
func (m *memStore) ClearLock(_ context.Context, phone string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.locks, phone)
	return nil
}
func (m *memStore) CreateSession(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.ID] = s
	return nil
}
func (m *memStore) GetSession(_ context.Context, id string) (Session, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok, nil
}
func (m *memStore) RotateSession(_ context.Context, id, oldHash, newHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok || s.SecretHash != oldHash {
		return ErrStale
	}
	s.SecretHash = newHash
	m.sessions[id] = s
	return nil
}
func (m *memStore) DeleteSession(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
	return nil
}

type staticSigner struct{ s *token.Signer }

func (s staticSigner) Signer(context.Context) (*token.Signer, error) { return s.s, nil }

type movingClock struct{ t time.Time }

func (c *movingClock) Now() time.Time { return c.t }

const (
	phone    = "+84912345678"
	password = "mat-khau-cua-Di-2026"
)

var di = Account{UserID: "11111111-1111-4111-8111-111111111111", FamilyID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Role: authctx.RoleAdmin, DisplayName: "Di"}

type harness struct {
	engine   *gin.Engine
	store    *memStore
	members  *memMembers
	clock    *movingClock
	verifier *token.Verifier
	logs     *bytes.Buffer
}

// Cheap argon2 costs keep tests fast; production costs come from product_config.
var testParams = PasswordParams{MemoryKiB: 1024, Iterations: 1, Parallelism: 1}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pw, err := NewPasswords(testParams)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := pw.Hash(password)
	acc := di
	acc.PasswordHash = hash
	store := newMemStore()
	store.accounts[phone] = acc
	members := newMemMembers(store)
	members.profiles[di.UserID] = Profile{UserID: di.UserID, FamilyID: di.FamilyID, Role: di.Role, DisplayName: di.DisplayName, Phone: phone}
	members.members[di.FamilyID+"/"+di.UserID] = Member{UserID: di.UserID, Role: di.Role, DisplayName: di.DisplayName}

	_, key, _ := ed25519.GenerateKey(rand.Reader)
	pub := key.Public().(ed25519.PublicKey)
	clk := &movingClock{t: time.Date(2026, 11, 23, 9, 0, 0, 0, clock.Location)}
	verifier, _ := token.NewVerifier(map[string]string{token.KeyID(pub): token.EncodePublicKey(pub)}, "stg", func() time.Time { return clk.t })

	logs := &bytes.Buffer{}
	log := logx.New(logs, slog.LevelDebug)
	engine := web.New(log)
	(&Service{Config: fakeConfig{}, Auth: &Auth{
		Store: store, Passwords: pw, Signers: staticSigner{token.NewSigner(key, "stg")},
		Clock: clk, AccessTTL: func(context.Context) time.Duration { return time.Hour }, Log: log,
	}, Members: members}).Register(engine)
	return &harness{engine: engine, store: store, members: members, clock: clk, verifier: verifier, logs: logs}
}

func (h *harness) login(t *testing.T, phoneInput, pw string) webtest.Response {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"phone": phoneInput, "password": pw})
	return webtest.Do(t, h.engine, webtest.Request{Method: "POST", Path: "/v1/auth/login", Body: string(body)})
}

func (h *harness) refresh(t *testing.T, rt string) webtest.Response {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"refreshToken": rt})
	return webtest.Do(t, h.engine, webtest.Request{Method: "POST", Path: "/v1/auth/refresh", Body: string(body)})
}

type session struct {
	AccessToken          string `json:"accessToken"`
	AccessTokenExpiresAt string `json:"accessTokenExpiresAt"`
	RefreshToken         string `json:"refreshToken"`
	SessionExpiresAt     string `json:"sessionExpiresAt"`
	User                 struct {
		ID, FamilyID, DisplayName, Role string
	} `json:"user"`
}

func decodeSession(t *testing.T, r webtest.Response) session {
	t.Helper()
	var s session
	if r.Status != 200 || json.Unmarshal([]byte(r.Body), &s) != nil {
		t.Fatalf("expected session, got %d %s", r.Status, r.Body)
	}
	return s
}

// AUTH-1.1
func TestAUTH11_NormalizePhone(t *testing.T) {
	for _, in := range []string{"0912345678", "912345678", "+84912345678", "84912345678", "0912 345 678", "+84 912-345-678", " (091) 234.5678 "} {
		got, err := NormalizePhone(in)
		if err != nil || got != "+84912345678" {
			t.Errorf("%q -> %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "abc", "12345", "0212345678", "+1912345678", "09123456789", "+849123456789", "091234567a"} {
		if got, err := NormalizePhone(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

// AUTH-1.1 + AUTH-1.3: every accepted phone form logs in; the session lasts 30 days
// and the access token is valid for the authorizer.
func TestAUTH13_LoginGivesThirtyDaySession(t *testing.T) {
	h := newHarness(t)
	for _, form := range []string{"0912345678", "912345678", "+84912345678"} {
		s := decodeSession(t, h.login(t, form, password))
		end, _ := time.Parse(time.RFC3339, s.SessionExpiresAt)
		if !end.Equal(h.clock.t.Add(30 * 24 * time.Hour)) {
			t.Fatalf("session end %v", end)
		}
		id, _, err := h.verifier.Verify(s.AccessToken)
		if err != nil || id.UserID != di.UserID || id.FamilyID != di.FamilyID {
			t.Fatalf("access token: %+v %v", id, err)
		}
		if s.User.DisplayName != "Di" || !strings.Contains(s.RefreshToken, ".") {
			t.Fatalf("response %+v", s)
		}
	}
}

// AUTH-1.4: wrong password and unknown phone give the same single message.
func TestAUTH14_SameErrorForWrongPasswordAndUnknownPhone(t *testing.T) {
	h := newHarness(t)
	wrong := h.login(t, "0912345678", "sai-mat-khau")
	unknown := h.login(t, "0987654321", password)
	invalid := h.login(t, "not-a-phone", password)
	for _, r := range []webtest.Response{wrong, unknown, invalid} {
		if r.Status != 401 || r.Body != wrong.Body {
			t.Fatalf("responses differ: %d %s vs %s", r.Status, r.Body, wrong.Body)
		}
	}
	if !strings.Contains(wrong.Body, "Số điện thoại hoặc mật khẩu không đúng") || !strings.Contains(wrong.Body, "AUTH_INVALID_CREDENTIALS") {
		t.Fatalf("body %s", wrong.Body)
	}
}

// AUTH-1.5: 5 consecutive failures lock for 15 minutes; during the lock even the
// right password is refused; after 15 minutes it unlocks by itself.
func TestAUTH15_LockAfterFiveFailures(t *testing.T) {
	h := newHarness(t)
	for i := 1; i <= 4; i++ {
		if r := h.login(t, "0912345678", "sai"); r.Status != 401 {
			t.Fatalf("failure %d: %d", i, r.Status)
		}
	}
	fifth := h.login(t, "0912345678", "sai")
	if fifth.Status != 429 || fifth.Code(t) != "AUTH_LOCKED" || !strings.Contains(fifth.Body, "Thử lại sau 15 phút") || fifth.Headers["Retry-After"] != "900" {
		t.Fatalf("fifth failure: %d %s %v", fifth.Status, fifth.Body, fifth.Headers)
	}
	h.clock.t = h.clock.t.Add(14 * time.Minute)
	if r := h.login(t, "+84912345678", password); r.Status != 429 {
		t.Fatalf("correct password during lock: %d", r.Status)
	}
	h.clock.t = h.clock.t.Add(time.Minute + time.Second)
	decodeSession(t, h.login(t, "0912345678", password))
	if _, ok := h.store.locks[phone]; ok {
		t.Fatal("success must reset the failure counter")
	}
}

func TestAUTH15_SuccessResetsConsecutiveCount(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 4; i++ {
		h.login(t, "0912345678", "sai")
	}
	decodeSession(t, h.login(t, "0912345678", password))
	for i := 0; i < 4; i++ {
		if r := h.login(t, "0912345678", "sai"); r.Status != 401 {
			t.Fatalf("count was not reset: %d", r.Status)
		}
	}
}

// S9: unknown phone numbers lock exactly like real ones, so locking does not
// reveal which numbers have accounts.
func TestS9_UnknownPhoneLocksTheSameWay(t *testing.T) {
	h := newHarness(t)
	var last webtest.Response
	for i := 0; i < 5; i++ {
		last = h.login(t, "0987654321", "x")
	}
	if last.Status != 429 {
		t.Fatalf("unknown phone did not lock: %d", last.Status)
	}
}

// AUTH-1.6: refresh works inside 30 days, rotates the refresh token, and fails
// after 30 days; an access token never outlives the session.
func TestAUTH16_RefreshAndExpiry(t *testing.T) {
	h := newHarness(t)
	first := decodeSession(t, h.login(t, "0912345678", password))

	h.clock.t = h.clock.t.Add(29*24*time.Hour + 23*time.Hour + 30*time.Minute)
	second := decodeSession(t, h.refresh(t, first.RefreshToken))
	if second.RefreshToken == first.RefreshToken || second.SessionExpiresAt != first.SessionExpiresAt {
		t.Fatalf("rotation/session end wrong: %+v", second)
	}
	accessEnd, _ := time.Parse(time.RFC3339, second.AccessTokenExpiresAt)
	sessionEnd, _ := time.Parse(time.RFC3339, second.SessionExpiresAt)
	if accessEnd.After(sessionEnd) {
		t.Fatal("access token outlives session")
	}

	h.clock.t = sessionEnd.Add(time.Second)
	if r := h.refresh(t, second.RefreshToken); r.Status != 401 || r.Code(t) != "SESSION_EXPIRED" {
		t.Fatalf("expired session refreshed: %d %s", r.Status, r.Body)
	}
	h.clock.t = sessionEnd.Add(token.Leeway + time.Second) // verifier tolerates 30s clock skew
	if _, _, err := h.verifier.Verify(second.AccessToken); err == nil {
		t.Fatal("authorizer accepted an access token after the session ended")
	}
}

// A replayed (already rotated) refresh token revokes the whole session.
func TestRefreshReuseRevokesSession(t *testing.T) {
	h := newHarness(t)
	first := decodeSession(t, h.login(t, "0912345678", password))
	second := decodeSession(t, h.refresh(t, first.RefreshToken))
	if r := h.refresh(t, first.RefreshToken); r.Status != 401 {
		t.Fatalf("reuse accepted: %d", r.Status)
	}
	if r := h.refresh(t, second.RefreshToken); r.Status != 401 {
		t.Fatalf("session must be revoked after reuse: %d", r.Status)
	}
	for _, bad := range []string{"", "nodot", ".x", "x.", "unknown.secret"} {
		if r := h.refresh(t, bad); r.Status != 401 {
			t.Errorf("%q: %d", bad, r.Status)
		}
	}
}

func TestLoginValidation(t *testing.T) {
	h := newHarness(t)
	for _, body := range []string{`{}`, `{"phone":"0912345678"}`, `{"password":"x"}`, `not json`, `{"phone":"0912345678","password":"x","role":"admin"}`} {
		r := webtest.Do(t, h.engine, webtest.Request{Method: "POST", Path: "/v1/auth/login", Body: body})
		if r.Status != 400 || r.Code(t) != "VALIDATION_FAILED" {
			t.Errorf("%s: %d %s", body, r.Status, r.Body)
		}
	}
}

// S8: phone, password and tokens never reach the logs.
func TestS8_AuthLogsHoldNoSecrets(t *testing.T) {
	h := newHarness(t)
	s := decodeSession(t, h.login(t, "0912345678", password))
	h.login(t, "0912345678", "sai-mat-khau")
	h.refresh(t, s.RefreshToken)
	for _, leak := range []string{"912345678", password, "sai-mat-khau", s.AccessToken, s.RefreshToken, strings.Split(s.RefreshToken, ".")[1]} {
		if strings.Contains(h.logs.String(), leak) {
			t.Fatalf("log leaked %q", leak)
		}
	}
}

// S9: the dummy hash is used for unknown accounts and never verifies.
func TestS9_PasswordsDummyAndLimits(t *testing.T) {
	pw, _ := NewPasswords(testParams)
	if pw.Verify(password, "") {
		t.Fatal("empty hash must fail")
	}
	hash, _ := pw.Hash(password)
	if !pw.Verify(password, hash) || pw.Verify(password+"x", hash) {
		t.Fatal("verify")
	}
	if pw.Verify(strings.Repeat("a", MaxPasswordLength+1), hash) {
		t.Fatal("over-long password accepted")
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("not argon2id: %s", hash)
	}
}
