package user

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"family-hub/internal/platform/apierr"
	"family-hub/internal/platform/authctx"
	"family-hub/internal/platform/clock"
	"family-hub/internal/platform/token"
	"family-hub/internal/platform/web"
)

// Fixed by UAC, intentionally not configurable.
const (
	MaxFailures     = 5                   // AUTH-1.5
	LockDuration    = 15 * time.Minute    // AUTH-1.5
	SessionDuration = 30 * 24 * time.Hour // AUTH-1.3, AUTH-1.6
)

// DefaultAccessTokenTTL applies when product_config has no auth.accessTokenTtl.
const DefaultAccessTokenTTL = time.Hour

// SignerSource returns the current signer (the key is loaded from SSM lazily).
type SignerSource interface {
	Signer(ctx context.Context) (*token.Signer, error)
}

// Auth serves POST /v1/auth/login and POST /v1/auth/refresh.
type Auth struct {
	Store     AuthStore
	Passwords *Passwords
	Signers   SignerSource
	Clock     clock.Clock
	AccessTTL func(ctx context.Context) time.Duration
	Log       *slog.Logger
}

type loginRequest struct {
	Phone    string `json:"phone"`
	Password string `json:"password"`
}

type refreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

type sessionUser struct {
	ID                 string `json:"id"`
	FamilyID           string `json:"familyId"`
	DisplayName        string `json:"displayName"`
	Role               string `json:"role"`
	MustChangePassword bool   `json:"mustChangePassword"`
}

type sessionResponse struct {
	AccessToken          string      `json:"accessToken"`
	AccessTokenExpiresAt string      `json:"accessTokenExpiresAt"`
	RefreshToken         string      `json:"refreshToken"`
	SessionExpiresAt     string      `json:"sessionExpiresAt"`
	User                 sessionUser `json:"user"`
}

func locked(until, now time.Time) *apierr.Error {
	e := *apierr.AuthLocked
	if s := int(until.Sub(now).Seconds()); s > 0 {
		e.RetryAfterSeconds = s
	}
	return &e
}

func (a *Auth) login(c *gin.Context) {
	ctx := c.Request.Context()
	var req loginRequest
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	if strings.TrimSpace(req.Phone) == "" || req.Password == "" {
		web.Fail(c, apierr.Validation("Vui lòng nhập số điện thoại và mật khẩu."))
		return
	}
	now := a.Clock.Now()

	phone, err := NormalizePhone(req.Phone)
	if err != nil {
		a.Passwords.Verify(req.Password, "") // same cost as a real attempt
		a.outcome(ctx, "invalid", "")
		web.Fail(c, apierr.InvalidCredentials)
		return
	}
	lock, err := a.Store.GetLock(ctx, phone)
	if err != nil {
		web.Fail(c, err)
		return
	}
	if until := time.Unix(lock.LockedUntil, 0); until.After(now) {
		a.Passwords.Verify(req.Password, "") // even a correct password is refused while locked
		a.outcome(ctx, "locked", "")
		web.Fail(c, locked(until, now))
		return
	}

	acc, found, err := a.Store.GetAccount(ctx, phone)
	if err != nil {
		web.Fail(c, err)
		return
	}
	hash := ""
	if found {
		hash = acc.PasswordHash
	}
	if !a.Passwords.Verify(req.Password, hash) {
		// Unknown phones count too, so a lock does not reveal which numbers exist.
		l, err := a.Store.RecordFailure(ctx, phone, now, MaxFailures, LockDuration)
		if err != nil {
			web.Fail(c, err)
			return
		}
		if until := time.Unix(l.LockedUntil, 0); until.After(now) {
			a.outcome(ctx, "locked", "")
			web.Fail(c, locked(until, now))
			return
		}
		a.outcome(ctx, "invalid", "")
		web.Fail(c, apierr.InvalidCredentials)
		return
	}
	if lock.FailedCount > 0 || lock.LockedUntil > 0 {
		if err := a.Store.ClearLock(ctx, phone); err != nil {
			web.Fail(c, err)
			return
		}
	}

	resp, err := a.newSession(ctx, acc, now)
	if err != nil {
		web.Fail(c, err)
		return
	}
	a.outcome(ctx, "success", acc.UserID)
	c.JSON(http.StatusOK, resp)
}

func (a *Auth) refresh(c *gin.Context) {
	ctx := c.Request.Context()
	var req refreshRequest
	if err := web.DecodeJSON(c, &req); err != nil {
		web.Fail(c, err)
		return
	}
	sid, secret, ok := strings.Cut(req.RefreshToken, ".")
	if !ok || sid == "" || secret == "" || len(req.RefreshToken) > 256 {
		web.Fail(c, apierr.SessionExpired)
		return
	}
	now := a.Clock.Now()
	s, found, err := a.Store.GetSession(ctx, sid)
	if err != nil {
		web.Fail(c, err)
		return
	}
	if !found || now.Unix() >= s.SessionExpiresAt {
		web.Fail(c, apierr.SessionExpired)
		return
	}
	presented := hashSecret(secret)
	if subtle.ConstantTimeCompare([]byte(presented), []byte(s.SecretHash)) != 1 {
		// An old refresh token was replayed: assume it leaked and end the session.
		if err := a.Store.DeleteSession(ctx, sid); err != nil {
			a.Log.WarnContext(ctx, "revoke session failed", "err", err)
		}
		a.Log.WarnContext(ctx, "refresh token reuse, session revoked", "userId", s.UserID)
		web.Fail(c, apierr.SessionExpired)
		return
	}
	_, next, err := newSessionSecret()
	if err != nil {
		web.Fail(c, err)
		return
	}
	if err := a.Store.RotateSession(ctx, sid, s.SecretHash, hashSecret(next)); err != nil {
		if errors.Is(err, ErrStale) {
			web.Fail(c, apierr.SessionExpired)
			return
		}
		web.Fail(c, err)
		return
	}
	resp, err := a.respond(ctx, s, next, now)
	if err != nil {
		web.Fail(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// newSession starts a 30-day session for acc (login, password change).
func (a *Auth) newSession(ctx context.Context, acc Account, now time.Time) (sessionResponse, error) {
	sid, secret, err := newSessionSecret()
	if err != nil {
		return sessionResponse{}, err
	}
	s := Session{
		ID: sid, UserID: acc.UserID, FamilyID: acc.FamilyID, Role: acc.Role,
		DisplayName: acc.DisplayName, MustChangePassword: acc.MustChangePassword,
		SecretHash: hashSecret(secret), CreatedAt: now.Unix(),
		SessionExpiresAt: now.Add(SessionDuration).Unix(),
	}
	s.ExpiresAt = s.SessionExpiresAt
	if err := a.Store.CreateSession(ctx, s); err != nil {
		return sessionResponse{}, err
	}
	return a.respond(ctx, s, secret, now)
}

func (a *Auth) respond(ctx context.Context, s Session, secret string, now time.Time) (sessionResponse, error) {
	signer, err := a.Signers.Signer(ctx)
	if err != nil {
		return sessionResponse{}, err
	}
	sessionEnd := time.Unix(s.SessionExpiresAt, 0)
	exp := now.Add(a.AccessTTL(ctx))
	if exp.After(sessionEnd) {
		exp = sessionEnd // an access token never outlives its session (AUTH-1.6)
	}
	id := authctx.Identity{UserID: s.UserID, FamilyID: s.FamilyID, Role: s.Role}
	access, err := signer.Issue(id, s.ID, now, exp)
	if err != nil {
		return sessionResponse{}, err
	}
	return sessionResponse{
		AccessToken:          access,
		AccessTokenExpiresAt: exp.In(clock.Location).Format(time.RFC3339),
		RefreshToken:         s.ID + "." + secret,
		SessionExpiresAt:     sessionEnd.In(clock.Location).Format(time.RFC3339),
		User: sessionUser{
			ID: s.UserID, FamilyID: s.FamilyID, DisplayName: s.DisplayName,
			Role: s.Role, MustChangePassword: s.MustChangePassword,
		},
	}, nil
}

// outcome logs the result only: never the phone number, password or tokens (S8).
func (a *Auth) outcome(ctx context.Context, result, userID string) {
	a.Log.InfoContext(ctx, "login", "result", result, "userId", userID)
}

func newSessionSecret() (sid, secret string, err error) {
	buf := make([]byte, 16+32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:16]), base64.RawURLEncoding.EncodeToString(buf[16:]), nil
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
