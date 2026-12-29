package handler

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
)

func setupAuthHandlerTest(t *testing.T) (*AuthHandler, *repository.UserRepository, *repository.RefreshTokenRepository, *sql.DB) {
	t.Helper()
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open sqlite: %v", err)
	}
	schema := `
	CREATE TABLE users (
		id TEXT PRIMARY KEY,
		username VARCHAR(100) UNIQUE NOT NULL,
		password_hash VARCHAR(255),
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		token_hash TEXT UNIQUE NOT NULL,
		family_id TEXT NOT NULL,
		expires_at TIMESTAMP NOT NULL,
		revoked_at TIMESTAMP,
		replaced_by TEXT,
		user_agent TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	`
	if _, err := database.Exec(schema); err != nil {
		t.Fatalf("failed to create schema: %v", err)
	}
	userRepo := repository.NewUserRepository(database)
	rtRepo := repository.NewRefreshTokenRepository(database)
	h := NewAuthHandler(userRepo, nil, nil, rtRepo)
	return h, userRepo, rtRepo, database
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestRefresh_RotationAndReuseDetection(t *testing.T) {
	h, userRepo, rtRepo, database := setupAuthHandlerTest(t)
	defer func() { _ = database.Close() }()

	user := &model.User{Username: "alice"}
	if err := userRepo.Create(user); err != nil {
		t.Fatalf("create user: %v", err)
	}

	raw1, hash1, err := GenerateRefreshToken()
	if err != nil {
		t.Fatalf("generate refresh token: %v", err)
	}
	rt1 := &model.RefreshToken{
		UserID:    user.ID,
		TokenHash: hash1,
		ExpiresAt: time.Now().Add(RefreshTokenTTL),
	}
	if err := rtRepo.Create(rt1); err != nil {
		t.Fatalf("create refresh token: %v", err)
	}

	// 1. Valid refresh rotates token and issues new cookies
	req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: raw1})
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "csrf-123"})
	rr := httptest.NewRecorder()
	h.Refresh(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var body struct {
		User model.User `json:"user"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.User.ID != user.ID {
		t.Fatalf("expected user ID %s, got %s", user.ID, body.User.ID)
	}

	sessionCookie := findCookie(rr.Result().Cookies(), sessionCookieName)
	refreshCookie := findCookie(rr.Result().Cookies(), refreshCookieName)
	if sessionCookie == nil || sessionCookie.Value == "" || sessionCookie.MaxAge <= 0 {
		t.Fatalf("expected persistent session_token cookie, got %+v", sessionCookie)
	}
	if refreshCookie == nil || refreshCookie.Value == "" || refreshCookie.Value == raw1 || refreshCookie.Path != "/api/auth" {
		t.Fatalf("expected rotated refresh_token cookie, got %+v", refreshCookie)
	}

	// 2. Reuse of old token triggers family revocation
	reuseReq := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	reuseReq.AddCookie(&http.Cookie{Name: refreshCookieName, Value: raw1})
	reuseRR := httptest.NewRecorder()
	h.Refresh(reuseRR, reuseReq)
	if reuseRR.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused token, got %d", reuseRR.Code)
	}

	// 3. The newly issued token in the same family must now also be revoked
	afterReq := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	afterReq.AddCookie(&http.Cookie{Name: refreshCookieName, Value: refreshCookie.Value})
	afterRR := httptest.NewRecorder()
	h.Refresh(afterRR, afterReq)
	if afterRR.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after family revocation, got %d", afterRR.Code)
	}
}

func TestLogout_RevokesRefreshToken(t *testing.T) {
	h, userRepo, rtRepo, database := setupAuthHandlerTest(t)
	defer func() { _ = database.Close() }()

	user := &model.User{Username: "bob"}
	if err := userRepo.Create(user); err != nil {
		t.Fatalf("create user: %v", err)
	}

	raw, hash, err := GenerateRefreshToken()
	if err != nil {
		t.Fatalf("generate refresh token: %v", err)
	}
	if err := rtRepo.Create(&model.RefreshToken{
		UserID:    user.ID,
		TokenHash: hash,
		ExpiresAt: time.Now().Add(RefreshTokenTTL),
	}); err != nil {
		t.Fatalf("create refresh token: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: raw})
	rr := httptest.NewRecorder()
	h.Logout(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}

	rt, err := rtRepo.FindByTokenHash(hash)
	if err != nil || rt == nil || rt.RevokedAt == nil {
		t.Fatalf("expected refresh token to be revoked after logout, got %+v (err=%v)", rt, err)
	}
}
