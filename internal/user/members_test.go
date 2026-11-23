package user

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/web/webtest"
)

// memMembers is an in-memory MemberStore sharing accounts with memStore.
type memMembers struct {
	mu       sync.Mutex
	auth     *memStore
	profiles map[string]Profile
	members  map[string]Member // familyID/userID
}

func newMemMembers(a *memStore) *memMembers {
	return &memMembers{auth: a, profiles: map[string]Profile{}, members: map[string]Member{}}
}

func (m *memMembers) ListMembers(_ context.Context, familyID string) ([]Member, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Member
	for k, v := range m.members {
		if strings.HasPrefix(k, familyID+"/") {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *memMembers) GetMember(_ context.Context, familyID, userID string) (Member, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.members[familyID+"/"+userID]
	return v, ok, nil
}

func (m *memMembers) GetProfile(_ context.Context, userID string) (Profile, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[userID]
	return p, ok, nil
}

func (m *memMembers) CreateMember(_ context.Context, p Profile, acc Account, mem Member) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.auth.mu.Lock()
	defer m.auth.mu.Unlock()
	if _, taken := m.auth.accounts[p.Phone]; taken {
		return ErrPhoneTaken
	}
	m.auth.accounts[p.Phone] = acc
	m.profiles[p.UserID] = p
	m.members[p.FamilyID+"/"+p.UserID] = mem
	return nil
}

func (m *memMembers) SetPassword(_ context.Context, phone, hash string, mustChange bool) error {
	m.auth.mu.Lock()
	defer m.auth.mu.Unlock()
	a, ok := m.auth.accounts[phone]
	if !ok {
		return ErrStale
	}
	a.PasswordHash, a.MustChangePassword = hash, mustChange
	m.auth.accounts[phone] = a
	return nil
}

func (h *harness) as(t *testing.T, who authctx.Identity, method, path string, body any) webtest.Response {
	t.Helper()
	raw := ""
	if body != nil {
		b, _ := json.Marshal(body)
		raw = string(b)
	}
	return webtest.Do(t, h.engine, webtest.Request{Method: method, Path: path, Body: raw, Identity: &who})
}

var diID = authctx.Identity{UserID: di.UserID, FamilyID: di.FamilyID, Role: authctx.RoleAdmin}

func userOf(t *testing.T, r webtest.Response) map[string]any {
	t.Helper()
	var s struct {
		User map[string]any `json:"user"`
	}
	if r.Status != 200 || json.Unmarshal([]byte(r.Body), &s) != nil {
		t.Fatalf("expected session, got %d %s", r.Status, r.Body)
	}
	return s.User
}

// AUTH-2.1, AUTH-2.2: the admin creates an account; the temporary password
// works once and must be changed before anything else.
func TestAUTH21_22_CreateMemberAndFirstLogin(t *testing.T) {
	h := newHarness(t)
	r := h.as(t, diID, "POST", "/v1/family/members", map[string]any{"phone": "0383 688 896", "displayName": "Mẹ"})
	if r.Status != 201 {
		t.Fatalf("create: %d %s", r.Status, r.Body)
	}
	var created struct {
		Member       map[string]any `json:"member"`
		TempPassword string         `json:"tempPassword"`
	}
	_ = json.Unmarshal([]byte(r.Body), &created)
	if len(created.TempPassword) != tempPasswordLength || created.Member["phone"] != "••• ••• 896" {
		t.Fatalf("created: %s", r.Body)
	}
	if strings.Contains(h.logs.String(), created.TempPassword) || strings.Contains(h.logs.String(), "383688896") {
		t.Fatal("temporary password or phone in logs (S8)")
	}
	if strings.Contains(h.store.accounts["+84383688896"].PasswordHash, created.TempPassword) {
		t.Fatal("password stored in clear")
	}

	// Same phone again: refused.
	if r := h.as(t, diID, "POST", "/v1/family/members", map[string]any{"phone": "0383688896", "displayName": "X"}); r.Status != 409 || r.Code(t) != "PHONE_TAKEN" {
		t.Fatalf("duplicate phone: %d %s", r.Status, r.Body)
	}

	u := userOf(t, h.login(t, "0383688896", created.TempPassword))
	if u["mustChangePassword"] != true || u["role"] != "member" || u["familyId"] != di.FamilyID {
		t.Fatalf("first login must require a change: %v", u)
	}
	mom := authctx.Identity{UserID: u["id"].(string), FamilyID: di.FamilyID, Role: authctx.RoleMember}

	if r := h.as(t, mom, "POST", "/v1/account/password", map[string]any{"currentPassword": "sai", "newPassword": "me-moi-2026"}); r.Status != 400 || r.Code(t) != "WRONG_PASSWORD" {
		t.Fatalf("wrong current: %d %s", r.Status, r.Body)
	}
	if r := h.as(t, mom, "POST", "/v1/account/password", map[string]any{"currentPassword": created.TempPassword, "newPassword": "ngan"}); r.Status != 400 {
		t.Fatalf("short password: %d", r.Status)
	}
	after := userOf(t, h.as(t, mom, "POST", "/v1/account/password", map[string]any{"currentPassword": created.TempPassword, "newPassword": "me-moi-2026"}))
	if after["mustChangePassword"] != false {
		t.Fatalf("changed: %v", after)
	}
	if r := h.login(t, "0383688896", created.TempPassword); r.Status != 401 {
		t.Fatal("temporary password must stop working")
	}
	if u := userOf(t, h.login(t, "0383688896", "me-moi-2026")); u["mustChangePassword"] != false {
		t.Fatalf("new password login: %v", u)
	}

	// Members list: masked phones, no hashes.
	list := h.as(t, diID, "GET", "/v1/family/members", nil)
	if list.Status != 200 || strings.Contains(list.Body, "+84") || strings.Contains(list.Body, "argon2") || !strings.Contains(list.Body, "Mẹ") {
		t.Fatalf("list: %s", list.Body)
	}
}

// AUTH-2.3: reset gives a new temporary password and forces a change.
func TestAUTH23_ResetPassword(t *testing.T) {
	h := newHarness(t)
	r := h.as(t, diID, "POST", "/v1/family/members", map[string]any{"phone": "0912000111", "displayName": "Ba"})
	var created struct {
		Member       map[string]any `json:"member"`
		TempPassword string         `json:"tempPassword"`
	}
	_ = json.Unmarshal([]byte(r.Body), &created)
	id := created.Member["id"].(string)
	reset := h.as(t, diID, "POST", "/v1/family/members/"+id+"/reset-password", nil)
	var out struct {
		TempPassword string `json:"tempPassword"`
	}
	_ = json.Unmarshal([]byte(reset.Body), &out)
	if reset.Status != 200 || out.TempPassword == "" || out.TempPassword == created.TempPassword {
		t.Fatalf("reset: %d %s", reset.Status, reset.Body)
	}
	if h.login(t, "0912000111", created.TempPassword).Status != 401 {
		t.Fatal("old password must stop working")
	}
	if u := userOf(t, h.login(t, "0912000111", out.TempPassword)); u["mustChangePassword"] != true {
		t.Fatal("reset must force a change")
	}
}

// Only the family admin, only their own family (S7).
func TestMembersAdminOnlyAndIsolated(t *testing.T) {
	h := newHarness(t)
	member := authctx.Identity{UserID: "33333333-3333-4333-8333-333333333333", FamilyID: di.FamilyID, Role: authctx.RoleMember}
	if r := h.as(t, member, "POST", "/v1/family/members", map[string]any{"phone": "0912000222", "displayName": "X"}); r.Status != 403 {
		t.Fatalf("member creating: %d", r.Status)
	}
	if r := h.as(t, member, "GET", "/v1/family/members", nil); r.Status != 403 {
		t.Fatalf("member listing: %d", r.Status)
	}
	other := authctx.Identity{UserID: "22222222-2222-4222-8222-222222222222", FamilyID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", Role: authctx.RoleAdmin}
	if r := h.as(t, other, "POST", "/v1/family/members/"+di.UserID+"/reset-password", nil); r.Status != 404 {
		t.Fatalf("other family reset: %d", r.Status)
	}
	if r := h.as(t, other, "GET", "/v1/family/members", nil); strings.Contains(r.Body, "Di") {
		t.Fatal("members leaked across families")
	}
}
