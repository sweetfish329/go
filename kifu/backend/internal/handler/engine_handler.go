package handler

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
)

const (
	maxEngineProfilesPerUser = 20
	maxEngineNameRunes       = 100
	maxEngineURLLength       = 2048
	maxEngineTokenLength     = 2048
	maxEngineExtraConfigLen  = 4096
)

type EngineHandler struct {
	repo *repository.EngineProfileRepository
}

func NewEngineHandler(repo *repository.EngineProfileRepository) *EngineHandler {
	return &EngineHandler{repo: repo}
}

type engineProfileRequest struct {
	Name          string `json:"name"`
	EngineType    string `json:"engine_type"`
	EndpointURL   string `json:"endpoint_url"`
	AuthToken     string `json:"auth_token"`
	ClearToken    bool   `json:"clear_token"`
	DefaultVisits int    `json:"default_visits"`
	MaxCandidates int    `json:"max_candidates"`
	ExtraConfig   string `json:"extra_config"`
	IsDefault     bool   `json:"is_default"`
}

func (h *EngineHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/engine-profiles", AuthMiddleware(http.HandlerFunc(h.List)))
	mux.Handle("POST /api/engine-profiles", AuthMiddleware(http.HandlerFunc(h.Create)))
	mux.Handle("PUT /api/engine-profiles/{id}", AuthMiddleware(http.HandlerFunc(h.Update)))
	mux.Handle("DELETE /api/engine-profiles/{id}", AuthMiddleware(http.HandlerFunc(h.Delete)))
}

func validateEngineProfileRequest(req *engineProfileRequest) string {
	req.Name = strings.TrimSpace(req.Name)
	req.EngineType = strings.TrimSpace(req.EngineType)
	req.EndpointURL = strings.TrimSpace(req.EndpointURL)
	req.ExtraConfig = strings.TrimSpace(req.ExtraConfig)

	if req.Name == "" {
		return "name is required"
	}
	if utf8.RuneCountInString(req.Name) > maxEngineNameRunes {
		return "name is too long"
	}
	if !model.IsValidEngineType(req.EngineType) {
		return "invalid engine_type"
	}
	if req.EndpointURL == "" || len(req.EndpointURL) > maxEngineURLLength {
		return "endpoint_url is required and must be <= 2048 characters"
	}
	parsed, err := url.Parse(req.EndpointURL)
	if err != nil || parsed.Hostname() == "" {
		return "invalid endpoint_url"
	}

	switch model.EngineType(req.EngineType) {
	case model.EngineTypeKataGoWS, model.EngineTypeGTPWS:
		if parsed.Scheme != "ws" && parsed.Scheme != "wss" {
			return "WebSocket engine_type requires ws:// or wss:// URL"
		}
	case model.EngineTypeKataGoHTTP, model.EngineTypeKataGUIHTTP:
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return "HTTP engine_type requires http:// or https:// URL"
		}
	}

	if len(req.AuthToken) > maxEngineTokenLength {
		return "auth_token is too long"
	}

	if req.DefaultVisits <= 0 {
		req.DefaultVisits = 200
	}
	if req.DefaultVisits > 100000 {
		return "default_visits must be between 1 and 100000"
	}

	if req.MaxCandidates <= 0 {
		req.MaxCandidates = 5
	}
	if req.MaxCandidates > 10 {
		return "max_candidates must be between 1 and 10"
	}

	if req.ExtraConfig == "" {
		req.ExtraConfig = "{}"
	}
	if len(req.ExtraConfig) > maxEngineExtraConfigLen {
		return "extra_config is too long"
	}
	if !json.Valid([]byte(req.ExtraConfig)) {
		return "extra_config must be valid JSON"
	}

	return ""
}

func (h *EngineHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	profiles, err := h.repo.FindByUserID(userID)
	if err != nil {
		log.Printf("Failed to list engine profiles for user %s: %v", userID, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to load engine profiles")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	respondWithJSON(w, http.StatusOK, profiles)
}

func (h *EngineHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	var req engineProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	if msg := validateEngineProfileRequest(&req); msg != "" {
		respondWithError(w, http.StatusBadRequest, msg)
		return
	}

	profile := &model.UserEngineProfile{
		UserID:        userID,
		Name:          req.Name,
		EngineType:    req.EngineType,
		EndpointURL:   req.EndpointURL,
		AuthToken:     req.AuthToken,
		DefaultVisits: req.DefaultVisits,
		MaxCandidates: req.MaxCandidates,
		ExtraConfig:   req.ExtraConfig,
		IsDefault:     req.IsDefault,
	}

	if err := h.repo.CreateWithLimit(profile, maxEngineProfilesPerUser); err != nil {
		if errors.Is(err, repository.ErrMaxEngineProfilesReached) {
			respondWithError(w, http.StatusBadRequest, "Maximum number of engine profiles (20) reached")
			return
		}
		log.Printf("Failed to create engine profile for user %s: %v", userID, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to create engine profile")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	created, err := h.repo.FindByID(profile.ID)
	if err != nil || created == nil {
		respondWithJSON(w, http.StatusCreated, profile)
		return
	}
	respondWithJSON(w, http.StatusCreated, created)
}

func (h *EngineHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing profile ID")
		return
	}

	existing, err := h.repo.FindByID(id)
	if err != nil {
		log.Printf("Failed to fetch engine profile %s: %v", id, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to load engine profile")
		return
	}
	if existing == nil {
		respondWithError(w, http.StatusNotFound, "Engine profile not found")
		return
	}
	if existing.UserID != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	var req engineProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	if msg := validateEngineProfileRequest(&req); msg != "" {
		respondWithError(w, http.StatusBadRequest, msg)
		return
	}

	keepExistingToken := !req.ClearToken && req.AuthToken == ""
	newToken := req.AuthToken
	if req.ClearToken {
		newToken = ""
	}

	profile := &model.UserEngineProfile{
		ID:            id,
		UserID:        userID,
		Name:          req.Name,
		EngineType:    req.EngineType,
		EndpointURL:   req.EndpointURL,
		AuthToken:     newToken,
		DefaultVisits: req.DefaultVisits,
		MaxCandidates: req.MaxCandidates,
		ExtraConfig:   req.ExtraConfig,
		IsDefault:     req.IsDefault,
	}

	if err := h.repo.Update(profile, keepExistingToken); err != nil {
		log.Printf("Failed to update engine profile %s: %v", id, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to update engine profile")
		return
	}

	updated, err := h.repo.FindByID(id)
	if err != nil || updated == nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to reload updated profile")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	respondWithJSON(w, http.StatusOK, updated)
}

func (h *EngineHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing profile ID")
		return
	}

	existing, err := h.repo.FindByID(id)
	if err != nil {
		log.Printf("Failed to fetch engine profile %s: %v", id, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to load engine profile")
		return
	}
	if existing == nil {
		respondWithError(w, http.StatusNotFound, "Engine profile not found")
		return
	}
	if existing.UserID != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	if err := h.repo.Delete(id, userID); err != nil {
		log.Printf("Failed to delete engine profile %s: %v", id, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to delete engine profile")
		return
	}
	respondWithJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
