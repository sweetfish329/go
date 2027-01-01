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
	"log"
	"net/http"
	"os"
	"time"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
	"golang.org/x/oauth2"
)

type AuthHandler struct {
	repo             *repository.UserRepository
	oauthRepo        *repository.OAuthRepository
	siteSettingRepo  *repository.SiteSettingRepository
	refreshTokenRepo *repository.RefreshTokenRepository
}

func NewAuthHandler(
	repo *repository.UserRepository,
	oauthRepo *repository.OAuthRepository,
	siteSettingRepo *repository.SiteSettingRepository,
	refreshTokenRepo *repository.RefreshTokenRepository,
) *AuthHandler {
	return &AuthHandler{
		repo:             repo,
		oauthRepo:        oauthRepo,
		siteSettingRepo:  siteSettingRepo,
		refreshTokenRepo: refreshTokenRepo,
	}
}

type UpdateUsernameRequest struct {
	Username string `json:"username"`
}

func (h *AuthHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/register", h.Register)
	mux.HandleFunc("POST /api/auth/login", h.Login)
	mux.HandleFunc("POST /api/auth/logout", h.Logout)
	mux.HandleFunc("POST /api/auth/refresh", h.Refresh)
	mux.HandleFunc("GET /api/auth/providers", h.GetEnabledProviders)
	mux.HandleFunc("GET /api/users/{userId}/username", h.GetUsername)
	// Real OAuth2 flow endpoints
	mux.HandleFunc("GET /api/auth/oauth/redirect/{provider}", h.OAuth2Redirect)
	mux.HandleFunc("GET /api/auth/oauth/callback/{provider}", h.OAuth2Callback)

	// Protected
	mux.Handle("GET /api/auth/me", AuthMiddleware(http.HandlerFunc(h.Me)))
	mux.Handle("PUT /api/auth/username", AuthMiddleware(http.HandlerFunc(h.UpdateUsername)))
}

func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	respondWithError(w, http.StatusForbidden, "Password registration is disabled. Please use OAuth.")
}

func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	respondWithError(w, http.StatusForbidden, "Password login is disabled. Please use OAuth.")
}

func (h *AuthHandler) UpdateUsername(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	var req UpdateUsernameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	if req.Username == "" {
		respondWithError(w, http.StatusBadRequest, "Username is required")
		return
	}

	// Check name duplication
	existing, err := h.repo.FindByUsername(req.Username)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing != nil && existing.ID != userID {
		respondWithError(w, http.StatusConflict, "Username is already taken")
		return
	}

	if err := h.repo.UpdateUsername(userID, req.Username); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	updatedUser, err := h.repo.FindByID(userID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to fetch updated user info")
		return
	}

	respondWithJSON(w, http.StatusOK, updatedUser)
}

func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	user, err := h.repo.FindByID(userID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if user == nil {
		respondWithError(w, http.StatusNotFound, "User not found")
		return
	}

	respondWithJSON(w, http.StatusOK, user)
}

func (h *AuthHandler) getUniqueUsername(base string) string {
	username := base
	for {
		existing, err := h.repo.FindByUsername(username)
		if err == nil && existing == nil {
			return username
		}
		// Append random hex suffix
		bytes := make([]byte, 2)
		_, _ = rand.Read(bytes)
		username = fmt.Sprintf("%s_%s", base, hex.EncodeToString(bytes))
	}
}

func (h *AuthHandler) GetEnabledProviders(w http.ResponseWriter, r *http.Request) {
	settings, err := h.oauthRepo.FindAll()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	statuses := map[string]bool{
		"google":  false,
		"line":    false,
		"meta":    false,
		"discord": false,
	}

	for _, s := range settings {
		statuses[s.Provider] = s.Enabled
	}

	respondWithJSON(w, http.StatusOK, statuses)
}

func (h *AuthHandler) OAuth2Redirect(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if provider == "" {
		respondWithError(w, http.StatusBadRequest, "Missing provider")
		return
	}

	setting, err := h.oauthRepo.FindByProvider(provider)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if setting == nil || !setting.Enabled {
		respondWithError(w, http.StatusBadRequest, "Provider not configured or disabled")
		return
	}

	config := h.getOAuthConfig(provider, setting, r)
	if config == nil {
		respondWithError(w, http.StatusBadRequest, "Unsupported provider")
		return
	}

	stateBytes := make([]byte, 16)
	_, _ = rand.Read(stateBytes)
	state := hex.EncodeToString(stateBytes)

	secure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || os.Getenv("COOKIE_SECURE") == "true"
	http.SetCookie(w, &http.Cookie{
		Name:     "oauth_state_" + provider,
		Value:    state,
		Path:     "/",
		MaxAge:   300, // 5 minutes
		HttpOnly: true,
		Secure:   secure,
	})

	// PKCE
	verifier, err := generateVerifier()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate verifier")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     "oauth_verifier_" + provider,
		Value:    verifier,
		Path:     "/",
		MaxAge:   300, // 5 minutes
		HttpOnly: true,
		Secure:   secure,
	})

	challenge := generateChallenge(verifier)
	url := config.AuthCodeURL(state,
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)
	http.Redirect(w, r, url, http.StatusFound)
}

func (h *AuthHandler) OAuth2Callback(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	code := r.FormValue("code")
	state := r.FormValue("state")

	// Helper to clear oauth cookies
	clearOAuthCookies := func() {
		if provider != "" {
			http.SetCookie(w, &http.Cookie{
				Name:     "oauth_state_" + provider,
				Value:    "",
				Path:     "/",
				MaxAge:   -1,
				HttpOnly: true,
			})
			http.SetCookie(w, &http.Cookie{
				Name:     "oauth_verifier_" + provider,
				Value:    "",
				Path:     "/",
				MaxAge:   -1,
				HttpOnly: true,
			})
		}
	}

	if provider == "" || code == "" || state == "" {
		clearOAuthCookies()
		respondWithError(w, http.StatusBadRequest, "Missing parameters")
		return
	}

	cookie, err := r.Cookie("oauth_state_" + provider)
	if err != nil || cookie.Value != state {
		clearOAuthCookies()
		respondWithError(w, http.StatusBadRequest, "Invalid OAuth state")
		return
	}

	// Retrieve PKCE verifier
	verifierCookie, err := r.Cookie("oauth_verifier_" + provider)
	if err != nil {
		clearOAuthCookies()
		respondWithError(w, http.StatusBadRequest, "Missing OAuth verifier")
		return
	}
	verifier := verifierCookie.Value

	// Clear cookies now that we successfully read them
	clearOAuthCookies()

	setting, err := h.oauthRepo.FindByProvider(provider)
	if err != nil || setting == nil || !setting.Enabled {
		respondWithError(w, http.StatusBadRequest, "Provider settings error")
		return
	}

	config := h.getOAuthConfig(provider, setting, r)
	if config == nil {
		respondWithError(w, http.StatusBadRequest, "Unsupported provider")
		return
	}

	// Exchange using PKCE verifier with bounded timeout
	oauthCtx, cancelOAuth := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancelOAuth()
	oauthCtx = context.WithValue(oauthCtx, oauth2.HTTPClient, &http.Client{Timeout: 10 * time.Second})

	token, err := config.Exchange(oauthCtx, code, oauth2.SetAuthURLParam("code_verifier", verifier))
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to exchange token: "+err.Error())
		return
	}

	client := config.Client(oauthCtx, token)
	userInfoURL := getUserInfoURL(provider)
	resp, err := client.Get(userInfoURL)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to fetch user profile: "+err.Error())
		return
	}
	defer func() { _ = resp.Body.Close() }()

	var profile struct {
		ID          string `json:"id"`
		Sub         string `json:"sub"`
		UserId      string `json:"userId"`
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
		Username    string `json:"username"`
		GlobalName  string `json:"global_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&profile); err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to decode user profile: "+err.Error())
		return
	}

	var providerUserID string
	var defaultUsername string

	switch provider {
	case "google":
		providerUserID = profile.ID
		if providerUserID == "" {
			providerUserID = profile.Sub
		}
		defaultUsername = profile.Name
	case "line":
		providerUserID = profile.UserId
		defaultUsername = profile.DisplayName
	case "meta":
		providerUserID = profile.ID
		defaultUsername = profile.Name
	case "discord":
		providerUserID = profile.ID
		defaultUsername = profile.GlobalName
		if defaultUsername == "" {
			defaultUsername = profile.Username
		}
	}

	if providerUserID == "" {
		respondWithError(w, http.StatusInternalServerError, "Could not retrieve user identity from provider")
		return
	}

	if defaultUsername == "" {
		defaultUsername = provider + "_user"
	}

	user, err := h.repo.FindByOAuth(provider, providerUserID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if user == nil {
		uniqueName := h.getUniqueUsername(defaultUsername)
		user = &model.User{
			Username: uniqueName,
		}
		oauthRecord := &model.UserOAuth{
			Provider:       provider,
			ProviderUserID: providerUserID,
		}
		if err := h.repo.CreateWithOAuth(user, oauthRecord); err != nil {
			respondWithError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	jwtToken, err := GenerateToken(user.ID, user.Username)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate token")
		return
	}

	rawRefresh, refreshHash, err := GenerateRefreshToken()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate refresh token")
		return
	}

	rt := &model.RefreshToken{
		UserID:    user.ID,
		TokenHash: refreshHash,
		ExpiresAt: time.Now().Add(RefreshTokenTTL),
		UserAgent: r.UserAgent(),
	}
	if err := h.refreshTokenRepo.Create(rt); err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to persist refresh token")
		return
	}

	// Revoke any previous browser refresh token family before issuing a new session
	if prevCookie, err := r.Cookie(refreshCookieName); err == nil && prevCookie.Value != "" {
		if prevRT, err := h.refreshTokenRepo.FindByTokenHash(HashRefreshToken(prevCookie.Value)); err == nil && prevRT != nil {
			if err := h.refreshTokenRepo.RevokeFamily(prevRT.FamilyID); err != nil {
				log.Printf("Warning: failed to revoke previous refresh token family: %v", err)
			}
		}
	}

	// Best-effort cleanup of expired tokens
	_ = h.refreshTokenRepo.DeleteExpired(time.Now())

	setSessionCookie(w, r, jwtToken, AccessTokenTTL)
	setRefreshCookie(w, r, rawRefresh, RefreshTokenTTL)
	rotateCSRFCookie(w, r)

	// Redirect to frontend with success query parameter
	redirectURL := "/?oauth_success=true"
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func (h *AuthHandler) getOAuthConfig(provider string, setting *model.OAuthSetting, r *http.Request) *oauth2.Config {
	var endpoint oauth2.Endpoint
	var scopes []string

	switch provider {
	case "google":
		endpoint = oauth2.Endpoint{
			AuthURL:  "https://accounts.google.com/o/oauth2/auth",
			TokenURL: "https://oauth2.googleapis.com/token",
		}
		scopes = []string{"profile", "email"}
	case "line":
		endpoint = oauth2.Endpoint{
			AuthURL:  "https://access.line.me/oauth2/v2.1/authorize",
			TokenURL: "https://api.line.me/oauth2/v2.1/token",
		}
		scopes = []string{"profile"}
	case "meta":
		endpoint = oauth2.Endpoint{
			AuthURL:  "https://www.facebook.com/v12.0/dialog/oauth",
			TokenURL: "https://graph.facebook.com/v12.0/oauth/access_token",
		}
		scopes = []string{"public_profile"}
	case "discord":
		endpoint = oauth2.Endpoint{
			AuthURL:  "https://discord.com/oauth2/authorize",
			TokenURL: "https://discord.com/api/oauth2/token",
		}
		scopes = []string{"identify"}
	default:
		return nil
	}

	redirectURL := h.getRedirectURL(provider, r)

	return &oauth2.Config{
		ClientID:     setting.ClientID,
		ClientSecret: setting.ClientSecret,
		RedirectURL:  redirectURL,
		Endpoint:     endpoint,
		Scopes:       scopes,
	}
}

func (h *AuthHandler) getRedirectURL(provider string, r *http.Request) string {
	settings, err := h.siteSettingRepo.FindAll()
	var externalURL string
	if err == nil {
		externalURL = settings["external_url"]
	}

	if externalURL != "" {
		if externalURL[len(externalURL)-1] == '/' {
			externalURL = externalURL[:len(externalURL)-1]
		}
	} else {
		// Auto-resolve base URL from request with validated scheme
		scheme, host := resolveSchemeAndHost(r)
		externalURL = fmt.Sprintf("%s://%s", scheme, host)
	}

	return fmt.Sprintf("%s/api/auth/oauth/callback/%s", externalURL, provider)
}

func getUserInfoURL(provider string) string {
	switch provider {
	case "google":
		return "https://www.googleapis.com/oauth2/v2/userinfo"
	case "line":
		return "https://api.line.me/v2/profile"
	case "meta":
		return "https://graph.facebook.com/me?fields=id,name"
	case "discord":
		return "https://discord.com/api/users/@me"
	default:
		return ""
	}
}

// Refresh validates the refresh_token cookie, rotates it atomically, and issues a new access token.
// Presenting an already-revoked token triggers family-wide revocation to mitigate token theft.
func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(refreshCookieName)
	if err != nil || cookie.Value == "" {
		clearAuthCookies(w, r)
		respondWithError(w, http.StatusUnauthorized, "Refresh token missing")
		return
	}

	tokenHash := HashRefreshToken(cookie.Value)
	rt, err := h.refreshTokenRepo.FindByTokenHash(tokenHash)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to verify refresh token")
		return
	}
	if rt == nil {
		clearAuthCookies(w, r)
		respondWithError(w, http.StatusUnauthorized, "Invalid refresh token")
		return
	}

	// Reuse detection: revoked token presented again -> revoke entire token family
	if rt.RevokedAt != nil {
		if err := h.refreshTokenRepo.RevokeFamily(rt.FamilyID); err != nil {
			log.Printf("Error: failed to revoke reused refresh token family %s: %v", rt.FamilyID, err)
			respondWithError(w, http.StatusInternalServerError, "Failed to revoke token family")
			return
		}
		clearAuthCookies(w, r)
		respondWithError(w, http.StatusUnauthorized, "Refresh token has been revoked")
		return
	}

	if time.Now().After(rt.ExpiresAt) {
		if err := h.refreshTokenRepo.RevokeByTokenHash(tokenHash); err != nil {
			log.Printf("Warning: failed to revoke expired refresh token: %v", err)
		}
		clearAuthCookies(w, r)
		respondWithError(w, http.StatusUnauthorized, "Refresh token expired")
		return
	}

	user, err := h.repo.FindByID(rt.UserID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to load user")
		return
	}
	if user == nil {
		if err := h.refreshTokenRepo.RevokeFamily(rt.FamilyID); err != nil {
			log.Printf("Warning: failed to revoke refresh token family for deleted user: %v", err)
		}
		clearAuthCookies(w, r)
		respondWithError(w, http.StatusUnauthorized, "User not found")
		return
	}

	newRawRefresh, newRefreshHash, err := GenerateRefreshToken()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate refresh token")
		return
	}

	newRT := &model.RefreshToken{
		UserID:    user.ID,
		TokenHash: newRefreshHash,
		FamilyID:  rt.FamilyID,
		ExpiresAt: time.Now().Add(RefreshTokenTTL),
		UserAgent: r.UserAgent(),
	}
	if err := h.refreshTokenRepo.Rotate(rt.ID, newRT); err != nil {
		if errors.Is(err, repository.ErrRefreshTokenAlreadyUsed) {
			_ = h.refreshTokenRepo.RevokeFamily(rt.FamilyID)
			clearAuthCookies(w, r)
			respondWithError(w, http.StatusUnauthorized, "Refresh token already used")
			return
		}
		respondWithError(w, http.StatusInternalServerError, "Failed to rotate refresh token")
		return
	}

	jwtToken, err := GenerateToken(user.ID, user.Username)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate access token")
		return
	}

	setSessionCookie(w, r, jwtToken, AccessTokenTTL)
	setRefreshCookie(w, r, newRawRefresh, RefreshTokenTTL)
	// Keep existing CSRF token alive with updated expiry
	if csrfCookie, err := r.Cookie(csrfCookieName); err == nil && csrfCookie.Value != "" {
		setCSRFCookie(w, r, csrfCookie.Value)
	} else {
		rotateCSRFCookie(w, r)
	}

	respondWithJSON(w, http.StatusOK, map[string]interface{}{
		"user": user,
	})
}

func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(refreshCookieName); err == nil && cookie.Value != "" {
		if err := h.refreshTokenRepo.RevokeByTokenHash(HashRefreshToken(cookie.Value)); err != nil {
			log.Printf("Warning: failed to revoke refresh token on logout: %v", err)
		}
	}

	clearAuthCookies(w, r)
	respondWithJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

func generateVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func generateChallenge(verifier string) string {
	sha := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sha[:])
}

func (h *AuthHandler) GetUsername(w http.ResponseWriter, r *http.Request) {
	userId := r.PathValue("userId")
	if userId == "" {
		respondWithError(w, http.StatusBadRequest, "Missing UserID")
		return
	}

	user, err := h.repo.FindByID(userId)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if user == nil {
		respondWithError(w, http.StatusNotFound, "User not found")
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]string{"username": user.Username})
}
