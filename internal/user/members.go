package user

import (
	"crypto/rand"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/web"
)

// Family accounts (BE-17, AUTH-2.1..2.3). There is no public sign-up: the
// family admin creates each account with a temporary password shown once,
// and the first login with it must set a new password. Resetting a
// forgotten password works the same way.
//
// None of these routes use the idempotency store: a temporary password must
// never be written anywhere but its argon2id hash (S8, S9).

const (
	tempPasswordLength = 10
	// No 0/O, 1/l/I: easy to read aloud and type.
	tempPasswordAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	maxDisplayName       = 40
)

func newTempPassword() (string, error) {
	var b strings.Builder
	n := big.NewInt(int64(len(tempPasswordAlphabet)))
	for range tempPasswordLength {
		i, err := rand.Int(rand.Reader, n)
		if err != nil {
			return "", err
		}
		b.WriteByte(tempPasswordAlphabet[i.Int64()])
	}
	return b.String(), nil
}

// maskPhone keeps the last 3 digits: "••• ••• 896".
func maskPhone(phone string) string {
	if len(phone) < 3 {
		return "•••"
	}
	return "••• ••• " + phone[len(phone)-3:]
}

type memberView struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
	Phone       string `json:"phone"` // masked
}

func requireAdmin(c *gin.Context) (authctx.Identity, bool) {
	id := web.Identity(c)
	if id.Role != authctx.RoleAdmin {
		web.Fail(c, apierr.Forbidden)
		return id, false
	}
	return id, true
}

// listMembers: everyone in the caller's family (admin only).
func (s *Service) listMembers(c *gin.Context) {
	id, ok := requireAdmin(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	members, err := s.Members.ListMembers(ctx, id.FamilyID)
	if err != nil {
		web.Fail(c, err)
		return
	}
	out := []memberView{}
	for _, m := range members {
		v := memberView{ID: m.UserID, DisplayName: m.DisplayName, Role: m.Role}
		if p, found, err := s.Members.GetProfile(ctx, m.UserID); err == nil && found {
			v.Phone = maskPhone(p.Phone)
		}
		out = append(out, v)
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}

// createMember: AUTH-2.1. Returns the temporary password once.
func (s *Service) createMember(c *gin.Context) {
	id, ok := requireAdmin(c)
	if !ok {
		return
	}
	var req struct {
		Phone       string `json:"phone"`
		DisplayName string `json:"displayName"`
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	phone, err := NormalizePhone(req.Phone)
	if err != nil {
		web.Fail(c, apierr.Validation("Số điện thoại không hợp lệ."))
		return
	}
	name := strings.TrimSpace(req.DisplayName)
	if name == "" || utf8.RuneCountInString(name) > maxDisplayName {
		web.Fail(c, apierr.Validation("Tên hiển thị từ 1 đến 40 ký tự."))
		return
	}
	temp, err := newTempPassword()
	if err != nil {
		web.Fail(c, err)
		return
	}
	hash, err := s.Auth.Passwords.Hash(temp)
	if err != nil {
		web.Fail(c, err)
		return
	}
	now := s.Auth.Clock.Now().Format(time.RFC3339)
	userID := uuid.NewString()
	err = s.Members.CreateMember(c.Request.Context(),
		Profile{UserID: userID, FamilyID: id.FamilyID, Role: authctx.RoleMember, DisplayName: name, Phone: phone, CreatedAt: now},
		Account{UserID: userID, FamilyID: id.FamilyID, Role: authctx.RoleMember, DisplayName: name, PasswordHash: hash, MustChangePassword: true},
		Member{UserID: userID, Role: authctx.RoleMember, DisplayName: name, JoinedAt: now},
	)
	if errors.Is(err, ErrPhoneTaken) {
		web.Fail(c, apierr.PhoneTaken)
		return
	}
	if err != nil {
		web.Fail(c, err)
		return
	}
	s.Auth.Log.InfoContext(c.Request.Context(), "member created", "userId", userID)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{
		"member":       memberView{ID: userID, DisplayName: name, Role: authctx.RoleMember, Phone: maskPhone(phone)},
		"tempPassword": temp,
	})
}

// resetPassword: AUTH-2.3. A new temporary password for someone in the
// admin's family; the next login must change it.
func (s *Service) resetPassword(c *gin.Context) {
	id, ok := requireAdmin(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	target := c.Param("id")
	if _, found, err := s.Members.GetMember(ctx, id.FamilyID, target); err != nil || !found {
		if err != nil {
			web.Fail(c, err)
		} else {
			web.Fail(c, apierr.NotFound)
		}
		return
	}
	p, found, err := s.Members.GetProfile(ctx, target)
	if err != nil || !found || p.FamilyID != id.FamilyID {
		web.Fail(c, apierr.NotFound)
		return
	}
	temp, err := newTempPassword()
	if err != nil {
		web.Fail(c, err)
		return
	}
	hash, err := s.Auth.Passwords.Hash(temp)
	if err != nil {
		web.Fail(c, err)
		return
	}
	if err := s.Members.SetPassword(ctx, p.Phone, hash, true); err != nil {
		web.Fail(c, err)
		return
	}
	_ = s.Auth.Store.ClearLock(ctx, p.Phone)
	s.Auth.Log.InfoContext(ctx, "password reset", "userId", target)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"tempPassword": temp})
}

// changePassword: AUTH-2.2. Needs the current password; returns a new
// session without the "must change" flag.
func (s *Service) changePassword(c *gin.Context) {
	id := web.Identity(c)
	ctx := c.Request.Context()
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	n := utf8.RuneCountInString(req.NewPassword)
	switch {
	case n < MinPasswordLength || n > MaxPasswordLength:
		web.Fail(c, apierr.Validation("Mật khẩu mới từ 8 đến 128 ký tự."))
		return
	case req.NewPassword == req.CurrentPassword:
		web.Fail(c, apierr.Validation("Mật khẩu mới phải khác mật khẩu hiện tại."))
		return
	}
	p, found, err := s.Members.GetProfile(ctx, id.UserID)
	if err != nil {
		web.Fail(c, err)
		return
	}
	if !found {
		web.Fail(c, apierr.NotFound)
		return
	}
	acc, found, err := s.Auth.Store.GetAccount(ctx, p.Phone)
	if err != nil {
		web.Fail(c, err)
		return
	}
	hash := ""
	if found && acc.UserID == id.UserID {
		hash = acc.PasswordHash
	}
	now := s.Auth.Clock.Now()
	if !s.Auth.Passwords.Verify(req.CurrentPassword, hash) {
		// Guessing counts like a login, with the same lock.
		if _, err := s.Auth.Store.RecordFailure(ctx, p.Phone, now, MaxFailures, LockDuration); err != nil {
			web.Fail(c, err)
			return
		}
		web.Fail(c, apierr.WrongPassword)
		return
	}
	newHash, err := s.Auth.Passwords.Hash(req.NewPassword)
	if err != nil {
		web.Fail(c, err)
		return
	}
	if err := s.Members.SetPassword(ctx, p.Phone, newHash, false); err != nil {
		web.Fail(c, err)
		return
	}
	acc.MustChangePassword = false
	resp, err := s.Auth.newSession(ctx, acc, now)
	if err != nil {
		web.Fail(c, err)
		return
	}
	s.Auth.Log.InfoContext(ctx, "password changed", "userId", id.UserID)
	c.JSON(http.StatusOK, resp)
}
