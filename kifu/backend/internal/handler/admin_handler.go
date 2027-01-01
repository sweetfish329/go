package handler

import (
	"crypto/subtle"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
)

type loginAttemptEntry struct {
	count   int
	resetAt time.Time
}

var (
	adminLoginLimiterMu sync.Mutex
	adminLoginAttempts  = make(map[string]loginAttemptEntry)
)

const (
	adminLoginMaxAttempts = 5
	adminLoginWindow      = 5 * time.Minute
)

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isAdminLoginRateLimited(ip string) bool {
	adminLoginLimiterMu.Lock()
	defer adminLoginLimiterMu.Unlock()
	entry, ok := adminLoginAttempts[ip]
	if !ok {
		return false
	}
	if time.Now().After(entry.resetAt) {
		delete(adminLoginAttempts, ip)
		return false
	}
	return entry.count >= adminLoginMaxAttempts
}

func recordAdminLoginFailure(ip string) {
	adminLoginLimiterMu.Lock()
	defer adminLoginLimiterMu.Unlock()
	now := time.Now()
	entry, ok := adminLoginAttempts[ip]
	if !ok || now.After(entry.resetAt) {
		adminLoginAttempts[ip] = loginAttemptEntry{count: 1, resetAt: now.Add(adminLoginWindow)}
		return
	}
	entry.count++
	adminLoginAttempts[ip] = entry
}

func clearAdminLoginFailures(ip string) {
	adminLoginLimiterMu.Lock()
	defer adminLoginLimiterMu.Unlock()
	delete(adminLoginAttempts, ip)
}

func subtleConstantTimeCompare(a, b string) int {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b))
}

type AdminHandler struct {
	oauthRepo       *repository.OAuthRepository
	siteSettingRepo *repository.SiteSettingRepository
}

func NewAdminHandler(oauthRepo *repository.OAuthRepository, siteSettingRepo *repository.SiteSettingRepository) *AdminHandler {
	return &AdminHandler{
		oauthRepo:       oauthRepo,
		siteSettingRepo: siteSettingRepo,
	}
}

type AdminLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type AdminLoginResponse struct {
	Token string `json:"token"`
}

func (h *AdminHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/admin/login", h.Login)
	mux.Handle("POST /api/admin/logout", AdminMiddleware(http.HandlerFunc(h.Logout)))

	// Public site settings read API
	mux.HandleFunc("GET /api/site-settings", h.GetSiteSettings)

	// Protected Admin routes
	mux.Handle("GET /api/admin/oauth-settings", AdminMiddleware(http.HandlerFunc(h.GetOAuthSettings)))
	mux.Handle("PUT /api/admin/oauth-settings", AdminMiddleware(http.HandlerFunc(h.SaveOAuthSettings)))
	mux.Handle("PUT /api/admin/site-settings", AdminMiddleware(http.HandlerFunc(h.SaveSiteSettings)))
}

func (h *AdminHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if tokenStr := extractToken(r); tokenStr != "" {
		if claims, err := ValidateToken(tokenStr); err == nil {
			revokeAdminToken(claims)
		}
	}
	clearAuthCookies(w, r)
	respondWithJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

func (h *AdminHandler) Login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if isAdminLoginRateLimited(ip) {
		respondWithError(w, http.StatusTooManyRequests, "Too many failed login attempts. Please try again later.")
		return
	}

	// Add simple delay to mitigate brute force
	time.Sleep(500 * time.Millisecond)

	var req AdminLoginRequest
	if err := decodeJSONLimited(w, r, &req, 4*1024); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	adminUser := os.Getenv("ADMIN_USERNAME")
	adminPass := os.Getenv("ADMIN_PASSWORD")
	if adminUser == "" || adminPass == "" {
		respondWithError(w, http.StatusInternalServerError, "Admin credentials not configured")
		return
	}

	// Convert strings to byte slices for subtle comparison
	// Note: username check is also done in constant-time to avoid revealing username existence via timing
	usernameMatch := subtleConstantTimeCompare(req.Username, adminUser)
	passwordMatch := subtleConstantTimeCompare(req.Password, adminPass)

	if usernameMatch != 1 || passwordMatch != 1 {
		recordAdminLoginFailure(ip)
		respondWithError(w, http.StatusUnauthorized, "Invalid admin credentials")
		return
	}
	clearAdminLoginFailures(ip)

	// Generate a dynamic and unique UserID using UUIDv7
	uID, err := uuid.NewV7()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate UUIDv7: "+err.Error())
		return
	}
	adminUserID := uID.String()

	token, err := GenerateAdminToken(adminUserID, adminUser)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate admin token")
		return
	}

	setSessionCookie(w, r, token, AdminTokenTTL)

	respondWithJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

func (h *AdminHandler) GetOAuthSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := h.oauthRepo.FindAll()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sanitized := make([]*model.OAuthSetting, 0, len(settings))
	for _, s := range settings {
		cp := *s
		cp.ClientSecret = ""
		sanitized = append(sanitized, &cp)
	}
	respondWithJSON(w, http.StatusOK, sanitized)
}

func (h *AdminHandler) SaveOAuthSettings(w http.ResponseWriter, r *http.Request) {
	var req model.OAuthSetting
	if err := decodeJSONLimited(w, r, &req, 16*1024); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	if req.Provider == "" || req.ClientID == "" {
		respondWithError(w, http.StatusBadRequest, "Provider and client_id are required")
		return
	}

	if req.ClientSecret == "" {
		existing, err := h.oauthRepo.FindByProvider(req.Provider)
		if err != nil {
			respondWithError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if existing == nil || existing.ClientSecret == "" {
			respondWithError(w, http.StatusBadRequest, "All oauth setting fields are required")
			return
		}
		req.ClientSecret = existing.ClientSecret
	}

	if req.RedirectURL == "" {
		req.RedirectURL = "http://dummy" // Fallback to satisfy DB NOT NULL constraint
	}

	if err := h.oauthRepo.Save(&req); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	req.ClientSecret = ""
	respondWithJSON(w, http.StatusOK, req)
}

func (h *AdminHandler) GetSiteSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := h.siteSettingRepo.FindAll()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondWithJSON(w, http.StatusOK, settings)
}

func (h *AdminHandler) SaveSiteSettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := decodeJSONLimited(w, r, &req, 256*1024); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	for k, v := range req {
		if k == "title" || k == "tab_name" || k == "favicon" || k == "theme_color" || k == "external_url" {
			if k == "theme_color" {
				if !isValidHexColor(v) {
					respondWithError(w, http.StatusBadRequest, "Invalid theme color format")
					return
				}
			}
			if err := h.siteSettingRepo.Save(k, v); err != nil {
				respondWithError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}

	respondWithJSON(w, http.StatusOK, req)
}
