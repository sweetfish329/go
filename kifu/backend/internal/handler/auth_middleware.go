package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	AccessTokenTTL  = 15 * time.Minute
	RefreshTokenTTL = 30 * 24 * time.Hour
	AdminTokenTTL   = 1 * time.Hour

	sessionCookieName = "session_token"
	refreshCookieName = "refresh_token"
	csrfCookieName    = "csrf_token"
)

type contextKey string

const UserIDKey contextKey = "userID"
const UsernameKey contextKey = "username"
const IsAdminKey contextKey = "isAdmin"

var (
	jwtSecret          []byte
	adminRevokeMu      sync.RWMutex
	revokedAdminTokens = make(map[string]time.Time)
)

func init() {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		secret = "kifu-default-dev-secret-key-1234567890123456"
	}
	jwtSecret = []byte(secret)
}

func currentAdminCredHash() string {
	user := os.Getenv("ADMIN_USERNAME")
	pass := os.Getenv("ADMIN_PASSWORD")
	if user == "" || pass == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(user + "\x00" + pass))
	return hex.EncodeToString(sum[:])
}

func revokeAdminToken(claims *Claims) {
	if claims == nil || !claims.IsAdmin || claims.ID == "" {
		return
	}
	exp := time.Now().Add(AdminTokenTTL)
	if claims.ExpiresAt != nil {
		exp = claims.ExpiresAt.Time
	}
	adminRevokeMu.Lock()
	defer adminRevokeMu.Unlock()
	now := time.Now()
	for id, e := range revokedAdminTokens {
		if now.After(e) {
			delete(revokedAdminTokens, id)
		}
	}
	revokedAdminTokens[claims.ID] = exp
}

func isAdminTokenValid(claims *Claims) bool {
	if claims == nil || !claims.IsAdmin {
		return true
	}
	if claims.ID != "" {
		adminRevokeMu.RLock()
		_, revoked := revokedAdminTokens[claims.ID]
		adminRevokeMu.RUnlock()
		if revoked {
			return false
		}
	}
	if claims.AdminCredHash != "" {
		expected := currentAdminCredHash()
		if expected == "" || claims.AdminCredHash != expected {
			return false
		}
	}
	return true
}

func decodeJSONLimited(w http.ResponseWriter, r *http.Request, dst interface{}, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	return json.NewDecoder(r.Body).Decode(dst)
}

type Claims struct {
	UserID        string `json:"user_id"`
	Username      string `json:"username"`
	IsAdmin       bool   `json:"is_admin,omitempty"`
	AdminCredHash string `json:"ach,omitempty"`
	jwt.RegisteredClaims
}

func GenerateToken(userID string, username string) (string, error) {
	expirationTime := time.Now().Add(AccessTokenTTL)
	claims := &Claims{
		UserID:   userID,
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expirationTime),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(jwtSecret)
}

func GenerateAdminToken(userID string, username string) (string, error) {
	expirationTime := time.Now().Add(AdminTokenTTL)
	jti := ""
	if id, err := uuid.NewV7(); err == nil {
		jti = id.String()
	}
	claims := &Claims{
		UserID:        userID,
		Username:      username,
		IsAdmin:       true,
		AdminCredHash: currentAdminCredHash(),
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			ExpiresAt: jwt.NewNumericDate(expirationTime),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(jwtSecret)
}

// GenerateRefreshToken returns a cryptographically random opaque token and its SHA-256 hex hash.
func GenerateRefreshToken() (rawToken string, tokenHash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(b)
	return rawToken, HashRefreshToken(rawToken), nil
}

// HashRefreshToken computes the SHA-256 hex hash of a raw refresh token.
func HashRefreshToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func isCookieSecure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || os.Getenv("COOKIE_SECURE") == "true"
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
		HttpOnly: true,
		Secure:   isCookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func setRefreshCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    token,
		Path:     "/api/auth",
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
		HttpOnly: true,
		Secure:   isCookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func setCSRFCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(RefreshTokenTTL.Seconds()),
		Expires:  time.Now().Add(RefreshTokenTTL),
		HttpOnly: false, // Must be readable by frontend JavaScript
		Secure:   isCookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func rotateCSRFCookie(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err == nil {
		setCSRFCookie(w, r, hex.EncodeToString(b))
	}
}

func clearAuthCookies(w http.ResponseWriter, r *http.Request) {
	secure := isCookieSecure(r)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     "/api/auth",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func ValidateToken(tokenStr string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return jwtSecret, nil
	})

	if err != nil {
		return nil, err
	}

	if !token.Valid {
		return nil, errors.New("invalid token")
	}

	return claims, nil
}

func extractToken(r *http.Request) string {
	cookie, err := r.Cookie("session_token")
	if err == nil && cookie.Value != "" {
		return cookie.Value
	}
	authHeader := r.Header.Get("Authorization")
	if authHeader != "" {
		parts := strings.Split(authHeader, " ")
		if len(parts) == 2 && parts[0] == "Bearer" {
			return parts[1]
		}
	}
	return ""
}

// AuthMiddleware protects routes that require authentication
func AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenStr := extractToken(r)
		if tokenStr == "" {
			respondWithError(w, http.StatusUnauthorized, "Authorization required")
			return
		}

		claims, err := ValidateToken(tokenStr)
		if err != nil || !isAdminTokenValid(claims) {
			respondWithError(w, http.StatusUnauthorized, "Invalid or expired token")
			return
		}

		ctx := context.WithValue(r.Context(), UserIDKey, claims.UserID)
		ctx = context.WithValue(ctx, UsernameKey, claims.Username)
		ctx = context.WithValue(ctx, IsAdminKey, claims.IsAdmin)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// OptionalAuthMiddleware parses the token if present, but does not reject requests if missing
func OptionalAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenStr := extractToken(r)
		if tokenStr == "" {
			next.ServeHTTP(w, r)
			return
		}

		claims, err := ValidateToken(tokenStr)
		if err == nil && isAdminTokenValid(claims) {
			ctx := context.WithValue(r.Context(), UserIDKey, claims.UserID)
			ctx = context.WithValue(ctx, UsernameKey, claims.Username)
			ctx = context.WithValue(ctx, IsAdminKey, claims.IsAdmin)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		next.ServeHTTP(w, r)
	})
}

// AdminMiddleware protects routes that require admin privileges
func AdminMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenStr := extractToken(r)
		if tokenStr == "" {
			respondWithError(w, http.StatusUnauthorized, "Authorization required")
			return
		}

		claims, err := ValidateToken(tokenStr)
		if err != nil || !isAdminTokenValid(claims) {
			respondWithError(w, http.StatusUnauthorized, "Invalid or expired token")
			return
		}

		if !claims.IsAdmin {
			respondWithError(w, http.StatusForbidden, "Admin privileges required")
			return
		}

		ctx := context.WithValue(r.Context(), UserIDKey, claims.UserID)
		ctx = context.WithValue(ctx, UsernameKey, claims.Username)
		ctx = context.WithValue(ctx, IsAdminKey, claims.IsAdmin)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// CSRFMiddleware handles CSRF protection using Double-Submit Cookie pattern for stateful API endpoints
func CSRFMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip CSRF check for safe methods
		if r.Method == "GET" || r.Method == "OPTIONS" || r.Method == "HEAD" {
			// Generate or reuse CSRF token and set in cookie if not present or empty
			cookie, err := r.Cookie(csrfCookieName)
			if err != nil || cookie.Value == "" {
				rotateCSRFCookie(w, r)
			}
			next.ServeHTTP(w, r)
			return
		}

		// Verify CSRF token for mutative requests
		cookie, err := r.Cookie(csrfCookieName)
		if err != nil || cookie.Value == "" {
			respondWithError(w, http.StatusForbidden, "CSRF token missing")
			return
		}

		headerToken := r.Header.Get("X-CSRF-Token")
		if headerToken == "" || headerToken != cookie.Value {
			respondWithError(w, http.StatusForbidden, "Invalid CSRF token")
			return
		}

		next.ServeHTTP(w, r)
	})
}
