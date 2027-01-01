package handler

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HugoSmits86/nativewebp"
	"github.com/sweetfish329/go/kifu/backend/internal/imgutil"
	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
	"github.com/sweetfish329/go/kifu/backend/internal/sgf"
)

type KifuHandler struct {
	repo            *repository.KifuRepository
	siteSettingRepo *repository.SiteSettingRepository
}

func NewKifuHandler(repo *repository.KifuRepository, siteSettingRepo *repository.SiteSettingRepository) *KifuHandler {
	return &KifuHandler{
		repo:            repo,
		siteSettingRepo: siteSettingRepo,
	}
}

type UploadKifuRequest struct {
	Title   string `json:"title"`
	SgfData string `json:"sgf_data"`
}

type ShareKifuRequest struct {
	ExpiresInDays *int `json:"expires_in_days"` // nil or <= 0 means never expires
	Disable       bool `json:"disable"`         // true to disable sharing
}

func (h *KifuHandler) RegisterRoutes(mux *http.ServeMux) {
	// Protected routes
	mux.Handle("GET /api/kifus", AuthMiddleware(http.HandlerFunc(h.List)))
	mux.Handle("GET /api/kifus/{id}", AuthMiddleware(http.HandlerFunc(h.Get)))
	mux.Handle("POST /api/kifus", AuthMiddleware(http.HandlerFunc(h.Upload)))
	mux.Handle("POST /api/kifus/{id}/share", AuthMiddleware(http.HandlerFunc(h.Share)))
	mux.Handle("PUT /api/kifus/{id}/privacy", AuthMiddleware(http.HandlerFunc(h.UpdatePrivacy)))
	mux.Handle("PUT /api/kifus/{id}/metadata", AuthMiddleware(http.HandlerFunc(h.UpdateMetadata)))
	mux.Handle("PUT /api/kifus/{id}/ogp", AuthMiddleware(http.HandlerFunc(h.UpdateOgpImage)))
	mux.Handle("GET /api/kifus/{id}/og-image", AuthMiddleware(http.HandlerFunc(h.GetOgImage)))
	mux.Handle("GET /api/kifus/{id}/thumbnail", AuthMiddleware(http.HandlerFunc(h.GetThumbnail)))
	mux.Handle("DELETE /api/kifus/{id}", AuthMiddleware(http.HandlerFunc(h.Delete)))

	// Public routes
	mux.HandleFunc("GET /api/public/random", h.GetRandomPublic)
	mux.HandleFunc("GET /api/share/{token}", h.GetShared)
	mux.HandleFunc("GET /api/share/{token}/og-image", h.GetSharedOgImage)
	mux.HandleFunc("GET /api/share/{token}/thumbnail", h.GetSharedThumbnail)
	mux.HandleFunc("GET /api/u/{userId}/kifus", h.ListPublic)
	mux.HandleFunc("GET /api/u/{userId}/kifus/{kifuId}", h.GetPublicKifu)
	mux.HandleFunc("GET /api/u/{userId}/kifus/{kifuId}/og-image", h.GetPublicKifuOgImage)
	mux.HandleFunc("GET /api/u/{userId}/kifus/{kifuId}/thumbnail", h.GetPublicKifuThumbnail)
}

func (h *KifuHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifus, err := h.repo.FindAllByUser(userID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondWithJSON(w, http.StatusOK, kifus)
}

func (h *KifuHandler) Get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	// Verify ownership
	if kifu.UploadedBy == nil || *kifu.UploadedBy != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	respondWithJSON(w, http.StatusOK, kifu)
}

func PrepareKifuFromSgf(sgfData string, reqTitle string, userID string, isAdmin bool) (*model.Kifu, error) {
	rootNode, err := sgf.Parse(sgfData)
	if err != nil {
		return nil, fmt.Errorf("failed to parse SGF: %w", err)
	}

	meta := sgf.ExtractMetadata(rootNode)

	title := reqTitle
	if title == "" {
		title = meta.BlackPlayer + " vs " + meta.WhitePlayer
		if title == " vs " {
			title = "Untitled Game"
		}
	}

	var uploadedBy *string
	if !isAdmin {
		uploadedBy = &userID
	}

	kifu := &model.Kifu{
		Title:       title,
		BlackPlayer: meta.BlackPlayer,
		BlackRank:   meta.BlackRank,
		WhitePlayer: meta.WhitePlayer,
		WhiteRank:   meta.WhiteRank,
		GameDate:    meta.Date,
		Result:      meta.Result,
		Komi:        meta.Komi,
		Handicap:    meta.Handicap,
		SgfData:     sgfData,
		UploadedBy:  uploadedBy,
		IsPrivate:   true,
	}

	// Automatically generate PNG OGP image (1200x630) for SNS crawlers and WebP square thumbnail (600x600) for site cards
	lastNode := rootNode.GetEnd()
	board := lastNode.Board()

	ogpImg := sgf.GenerateBoardImage(board, rootNode, meta.Size)
	var ogpBuf bytes.Buffer
	if err := png.Encode(&ogpBuf, ogpImg); err == nil {
		kifu.OgpImage = ogpBuf.Bytes()
		kifu.HasOgp = true
	}

	thumbImg := sgf.GenerateSquareThumbnail(board, rootNode, meta.Size)
	if thumbBytes, err := imgutil.EncodeToWebP(thumbImg); err == nil {
		kifu.ThumbnailImage = thumbBytes
	}

	return kifu, nil
}

func (h *KifuHandler) Upload(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	// Enforce maximum request body size (10MB) for SGF uploads to prevent DoS
	r.Body = http.MaxBytesReader(w, r.Body, 10*1024*1024)

	var req UploadKifuRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload or body too large")
		return
	}

	if req.SgfData == "" {
		respondWithError(w, http.StatusBadRequest, "sgf_data is required")
		return
	}

	isAdmin, _ := r.Context().Value(IsAdminKey).(bool)

	kifu, err := PrepareKifuFromSgf(req.SgfData, req.Title, userID, isAdmin)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid SGF format: "+err.Error())
		return
	}

	if err := h.repo.Save(kifu); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusCreated, kifu)
}

func (h *KifuHandler) Share(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	// Verify ownership
	if kifu.UploadedBy == nil || *kifu.UploadedBy != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	var req ShareKifuRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	var token *string
	var expiresAt *interface{} // Using interface{} for sql query params (nil or time.Time)

	if !req.Disable {
		t, err := generateRandomToken()
		if err != nil {
			respondWithError(w, http.StatusInternalServerError, "Failed to generate share token")
			return
		}
		token = &t

		if req.ExpiresInDays != nil && *req.ExpiresInDays > 0 {
			exp := time.Now().Add(time.Duration(*req.ExpiresInDays) * 24 * time.Hour)
			var expVal interface{} = exp
			expiresAt = &expVal
		} else {
			expiresAt = nil // Infinite
		}
	} else {
		token = nil
		expiresAt = nil
	}

	if err := h.repo.UpdateShare(id, token, expiresAt); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Retrieve updated kifu to return to client
	updatedKifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to fetch updated kifu info")
		return
	}

	respondWithJSON(w, http.StatusOK, updatedKifu)
}

func (h *KifuHandler) GetShared(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		respondWithError(w, http.StatusBadRequest, "Missing token")
		return
	}

	kifu, err := h.repo.FindByShareToken(token)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Shared kifu not found")
		return
	}

	// Check expiration
	if kifu.ShareExpiresAt != nil && kifu.ShareExpiresAt.Before(time.Now()) {
		respondWithError(w, http.StatusGone, "Shared link has expired")
		return
	}

	respondWithJSON(w, http.StatusOK, kifu)
}

func (h *KifuHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	// Verify ownership
	if kifu.UploadedBy == nil || *kifu.UploadedBy != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	err = h.repo.Delete(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

func generateRandomToken() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

type UpdatePrivacyRequest struct {
	IsPrivate bool `json:"is_private"`
}

func (h *KifuHandler) UpdatePrivacy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	if kifu.UploadedBy == nil || *kifu.UploadedBy != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	var req UpdatePrivacyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	if err := h.repo.UpdatePrivacy(id, req.IsPrivate); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]interface{}{"result": "success", "is_private": req.IsPrivate})
}

type UpdateKifuMetadataRequest struct {
	Title       string  `json:"title"`
	BlackPlayer string  `json:"black_player"`
	BlackRank   string  `json:"black_rank"`
	WhitePlayer string  `json:"white_player"`
	WhiteRank   string  `json:"white_rank"`
	GameDate    string  `json:"game_date"`
	Result      string  `json:"result"`
	Komi        float64 `json:"komi"`
	Handicap    int     `json:"handicap"`
}

func (h *KifuHandler) UpdateMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	isAdmin, _ := r.Context().Value(IsAdminKey).(bool)
	if !isAdmin && (kifu.UploadedBy == nil || *kifu.UploadedBy != userID) {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	var req UpdateKifuMetadataRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	meta := &sgf.Metadata{
		BlackPlayer: strings.TrimSpace(req.BlackPlayer),
		BlackRank:   strings.TrimSpace(req.BlackRank),
		WhitePlayer: strings.TrimSpace(req.WhitePlayer),
		WhiteRank:   strings.TrimSpace(req.WhiteRank),
		Date:        sgf.CleanDate(req.GameDate),
		Result:      strings.TrimSpace(req.Result),
		Komi:        req.Komi,
		Handicap:    req.Handicap,
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		if meta.BlackPlayer != "" && meta.WhitePlayer != "" {
			title = fmt.Sprintf("%s vs %s", meta.BlackPlayer, meta.WhitePlayer)
		} else {
			title = "名称未設定の対局"
		}
	}

	newSgf, err := sgf.UpdateMetadata(kifu.SgfData, title, meta)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to update SGF metadata: "+err.Error())
		return
	}

	kifu.Title = title
	kifu.BlackPlayer = meta.BlackPlayer
	kifu.BlackRank = meta.BlackRank
	kifu.WhitePlayer = meta.WhitePlayer
	kifu.WhiteRank = meta.WhiteRank
	kifu.GameDate = meta.Date
	kifu.Result = meta.Result
	kifu.Komi = meta.Komi
	kifu.Handicap = meta.Handicap
	kifu.SgfData = newSgf

	if err := h.repo.UpdateMetadata(kifu); err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to save updated metadata: "+err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, kifu)
}

func sanitizePublicKifu(k *model.Kifu) {
	if k == nil {
		return
	}
	k.ShareToken = nil
	k.ShareExpiresAt = nil
}

func (h *KifuHandler) ListPublic(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("userId")
	if userID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing UserID")
		return
	}

	kifus, err := h.repo.FindAllPublicByUser(userID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, k := range kifus {
		sanitizePublicKifu(k)
	}
	respondWithJSON(w, http.StatusOK, kifus)
}

func (h *KifuHandler) GetPublicKifu(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("userId")
	kifuID := r.PathValue("kifuId")
	if userID == "" || kifuID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing UserID or KifuID")
		return
	}

	kifu, err := h.repo.FindByIDAndUser(kifuID, userID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	if kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	sanitizePublicKifu(kifu)
	respondWithJSON(w, http.StatusOK, kifu)
}

// GetSharedOgImage generates and returns a PNG image representing the final board state of a shared kifu
func (h *KifuHandler) GetSharedOgImage(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		respondWithError(w, http.StatusBadRequest, "Missing token")
		return
	}

	kifu, err := h.repo.FindByShareToken(token)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Shared kifu not found")
		return
	}

	if kifu.ShareExpiresAt != nil && kifu.ShareExpiresAt.Before(time.Now()) {
		respondWithError(w, http.StatusGone, "Shared link has expired")
		return
	}

	// Try getting from DB first
	imgData, err := h.repo.GetOgpImageByShareToken(token)
	if err == nil && len(imgData) > 0 {
		w.Header().Set("Content-Type", http.DetectContentType(imgData))
		w.Header().Set("Content-Length", strconv.Itoa(len(imgData)))
		w.Header().Set("Cache-Control", "private, max-age=300")
		_, _ = w.Write(imgData)
		return
	}

	// Fallback to auto generation
	h.serveGeneratedOgImage(w, kifu, "private, max-age=300")
}

// UpdateOgpImage receives OGP image from client and saves it in database
func (h *KifuHandler) UpdateOgpImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	// Verify ownership
	if kifu.UploadedBy == nil || *kifu.UploadedBy != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	// Read image binary data (limit to 5MB)
	limitReader := io.LimitReader(r.Body, 5*1024*1024)
	imgData, err := io.ReadAll(limitReader)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
		return
	}

	if len(imgData) == 0 {
		respondWithError(w, http.StatusBadRequest, "Empty image data")
		return
	}

	const (
		maxImageDimension = 4096
		maxImagePixels    = 16 * 1024 * 1024
	)
	contentType := http.DetectContentType(imgData)
	switch contentType {
	case "image/png":
		cfg, err := png.DecodeConfig(bytes.NewReader(imgData))
		if err != nil {
			respondWithError(w, http.StatusBadRequest, "Invalid PNG image data: "+err.Error())
			return
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageDimension || cfg.Height > maxImageDimension || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
			respondWithError(w, http.StatusBadRequest, "Image dimensions exceed allowed limits")
			return
		}
		// Verify that it can be decoded as a valid PNG
		if _, err := png.Decode(bytes.NewReader(imgData)); err != nil {
			respondWithError(w, http.StatusBadRequest, "Invalid PNG image data: "+err.Error())
			return
		}
	case "image/jpeg":
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(imgData))
		if err != nil {
			respondWithError(w, http.StatusBadRequest, "Invalid JPEG image data: "+err.Error())
			return
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageDimension || cfg.Height > maxImageDimension || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
			respondWithError(w, http.StatusBadRequest, "Image dimensions exceed allowed limits")
			return
		}
		// Verify that it can be decoded as a valid JPEG
		if _, err := jpeg.Decode(bytes.NewReader(imgData)); err != nil {
			respondWithError(w, http.StatusBadRequest, "Invalid JPEG image data: "+err.Error())
			return
		}
	case "image/webp":
		cfg, err := nativewebp.DecodeConfig(bytes.NewReader(imgData))
		if err != nil {
			respondWithError(w, http.StatusBadRequest, "Invalid WebP image data: "+err.Error())
			return
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageDimension || cfg.Height > maxImageDimension || int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
			respondWithError(w, http.StatusBadRequest, "Image dimensions exceed allowed limits")
			return
		}
	default:
		respondWithError(w, http.StatusBadRequest, "Invalid image format. Only PNG, JPEG, and WebP are allowed.")
		return
	}

	// Client sends high-res PNG (or JPEG) OGP image (1200x630)
	// We preserve client's image as OGP image for Twitter/SNS crawler compatibility.
	// Note: We do NOT overwrite thumbnail_image here because thumbnails must remain pure square flat boards (600x600).
	err = h.repo.UpdateOgpImage(id, imgData)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to save OGP image: "+err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]bool{"success": true})
}

// GetOgImage retrieves and returns OGP PNG image for owner's kifu
func (h *KifuHandler) GetOgImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	// Verify ownership
	if kifu.UploadedBy == nil || *kifu.UploadedBy != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	// Try getting from DB first
	imgData, err := h.repo.GetOgpImage(id)
	if err == nil && len(imgData) > 0 {
		w.Header().Set("Content-Type", http.DetectContentType(imgData))
		w.Header().Set("Content-Length", strconv.Itoa(len(imgData)))
		w.Header().Set("Cache-Control", "private, no-store")
		_, _ = w.Write(imgData)
		return
	}

	// Fallback to auto generation
	h.serveGeneratedOgImage(w, kifu, "private, no-store")
}

// GetPublicKifuOgImage retrieves and returns OGP PNG image for public kifu
func (h *KifuHandler) GetPublicKifuOgImage(w http.ResponseWriter, r *http.Request) {
	userId := r.PathValue("userId")
	kifuId := r.PathValue("kifuId")

	kifu, err := h.repo.FindByIDAndUser(kifuId, userId)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}
	if kifu == nil || kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	// Try getting from DB first
	imgData, err := h.repo.GetOgpImage(kifuId)
	if err == nil && len(imgData) > 0 {
		w.Header().Set("Content-Type", http.DetectContentType(imgData))
		w.Header().Set("Content-Length", strconv.Itoa(len(imgData)))
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(imgData)
		return
	}

	// Fallback to auto generation
	h.serveGeneratedOgImage(w, kifu, "public, max-age=300")
}

func (h *KifuHandler) serveGeneratedOgImage(w http.ResponseWriter, kifu *model.Kifu, cacheControl string) {
	rootNode, err := sgf.Parse(kifu.SgfData)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to parse SGF: "+err.Error())
		return
	}

	meta := sgf.ExtractMetadata(rootNode)
	lastNode := rootNode.GetEnd()
	board := lastNode.Board()

	img := sgf.GenerateBoardImage(board, rootNode, meta.Size)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to encode PNG: "+err.Error())
		return
	}

	pngData := buf.Bytes()
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(pngData)))
	w.Header().Set("Cache-Control", cacheControl)
	_, _ = w.Write(pngData)
}

func resolveSchemeAndHost(r *http.Request) (string, string) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); proto == "http" || proto == "https" {
		scheme = proto
	}
	return scheme, r.Host
}

func escapePathSegment(s string) string {
	return html.EscapeString(url.PathEscape(s))
}

func BuildKifuOgpMeta(kifu *model.Kifu, userId string, kifuId string, scheme string, host string, escapedTabName string) string {
	title := html.EscapeString(kifu.Title)
	escapedBlack := html.EscapeString(kifu.BlackPlayer)
	escapedWhite := html.EscapeString(kifu.WhitePlayer)
	escapedResult := html.EscapeString(kifu.Result)
	description := fmt.Sprintf("対局者: 黒 %s vs 白 %s", escapedBlack, escapedWhite)
	if kifu.Result != "" {
		description += fmt.Sprintf(" (結果: %s)", escapedResult)
	}
	description += "。囲碁の棋譜記録・添削ツール kifu_store で記録された棋譜です。"

	keywords := fmt.Sprintf("囲碁, 棋譜, 棋譜記録, 囲碁棋譜, 棋譜管理, %s, %s", escapedBlack, escapedWhite)

	robotsTag := ""
	if kifu.IsPrivate {
		robotsTag = `<meta name="robots" content="noindex, nofollow" />`
	} else {
		robotsTag = `<meta name="robots" content="index, follow" />`
	}

	safeScheme := "http"
	if scheme == "https" {
		safeScheme = "https"
	}
	safeHost := html.EscapeString(host)
	safeUserId := escapePathSegment(userId)
	safeKifuId := escapePathSegment(kifuId)

	ogImageUrl := ""
	if !kifu.IsPrivate {
		ogImageUrl = fmt.Sprintf("%s://%s/api/u/%s/kifus/%s/og-image?t=%d", safeScheme, safeHost, safeUserId, safeKifuId, kifu.UpdatedAt.Unix())
	} else if kifu.ShareToken != nil && *kifu.ShareToken != "" {
		ogImageUrl = fmt.Sprintf("%s://%s/api/share/%s/og-image?t=%d", safeScheme, safeHost, escapePathSegment(*kifu.ShareToken), kifu.UpdatedAt.Unix())
	}

	ogUrl := fmt.Sprintf("%s://%s/u/%s/%s", safeScheme, safeHost, safeUserId, safeKifuId)

	canonicalTag := ""
	if !kifu.IsPrivate {
		canonicalTag = fmt.Sprintf("\n\t<link rel=\"canonical\" href=\"%s\" />", ogUrl)
	}

	ogpMeta := fmt.Sprintf(`
	%s%s
	<meta name="description" content="%s" />
	<meta name="keywords" content="%s" />
	<meta property="og:title" content="%s | %s" />
	<meta property="og:description" content="%s" />
	<meta property="og:url" content="%s" />
	<meta property="og:site_name" content="%s" />
	<meta property="og:type" content="website" />
	<meta name="twitter:card" content="summary_large_image" />
	<meta name="twitter:title" content="%s | %s" />
	<meta name="twitter:description" content="%s" />
	<meta name="twitter:url" content="%s" />`,
		robotsTag, canonicalTag, description, keywords, title, escapedTabName, description,
		ogUrl, escapedTabName,
		title, escapedTabName, description, ogUrl,
	)

	if ogImageUrl != "" {
		ogpMeta += fmt.Sprintf(`
		<meta property="og:image" content="%s" />
		<meta name="twitter:image" content="%s" />`, ogImageUrl, ogImageUrl)
	}
	return ogpMeta
}

func BuildSharedKifuOgpMeta(kifu *model.Kifu, shareToken string, scheme string, host string, escapedTabName string) string {
	title := html.EscapeString(kifu.Title)
	escapedBlack := html.EscapeString(kifu.BlackPlayer)
	escapedWhite := html.EscapeString(kifu.WhitePlayer)
	escapedResult := html.EscapeString(kifu.Result)
	description := fmt.Sprintf("対局者: 黒 %s vs 白 %s", escapedBlack, escapedWhite)
	if kifu.Result != "" {
		description += fmt.Sprintf(" (結果: %s)", escapedResult)
	}

	safeScheme := "http"
	if scheme == "https" {
		safeScheme = "https"
	}
	safeHost := html.EscapeString(host)
	ogImageUrl := fmt.Sprintf("%s://%s/api/share/%s/og-image?t=%d", safeScheme, safeHost, escapePathSegment(shareToken), kifu.UpdatedAt.Unix())
	ogUrl := fmt.Sprintf("%s://%s/?share=%s", safeScheme, safeHost, html.EscapeString(url.QueryEscape(shareToken)))

	return fmt.Sprintf(`
	<meta name="robots" content="noindex, nofollow" />
	<meta property="og:title" content="%s | %s" />
	<meta property="og:description" content="%s" />
	<meta property="og:image" content="%s" />
	<meta property="og:url" content="%s" />
	<meta property="og:site_name" content="%s" />
	<meta property="og:type" content="website" />
	<meta name="twitter:card" content="summary_large_image" />
	<meta name="twitter:title" content="%s | %s" />
	<meta name="twitter:description" content="%s" />
	<meta name="twitter:image" content="%s" />
	<meta name="twitter:url" content="%s" />`,
		title, escapedTabName, description, ogImageUrl, ogUrl, escapedTabName,
		title, escapedTabName, description, ogImageUrl, ogUrl,
	)
}

func BuildUserListOgpMeta(escapedTabName string, ogUrl string, ogImageUrl string) string {
	description := "公開棋譜の一覧です。棋譜の管理や記録、対局の再生・検討や添削を行えます。"
	keywords := "囲碁, 棋譜, 棋譜記録, 囲碁棋譜, 棋譜管理, 公開棋譜"
	imageMeta := ""
	cardType := "summary"
	if ogImageUrl != "" {
		cardType = "summary_large_image"
		imageMeta = fmt.Sprintf(`
	<meta property="og:image" content="%s" />
	<meta property="og:image:width" content="1200" />
	<meta property="og:image:height" content="630" />
	<meta name="twitter:image" content="%s" />`, ogImageUrl, ogImageUrl)
	}

	return fmt.Sprintf(`
	<meta name="robots" content="index, follow" />
	<link rel="canonical" href="%s" />
	<meta name="description" content="%s" />
	<meta name="keywords" content="%s" />
	<meta property="og:title" content="公開棋譜一覧 | %s" />
	<meta property="og:description" content="%s" />%s
	<meta property="og:url" content="%s" />
	<meta property="og:site_name" content="%s" />
	<meta property="og:type" content="website" />
	<meta name="twitter:card" content="%s" />
	<meta name="twitter:title" content="公開棋譜一覧 | %s" />
	<meta name="twitter:description" content="%s" />
	<meta name="twitter:url" content="%s" />`,
		ogUrl, description, keywords, escapedTabName, description, imageMeta, ogUrl, escapedTabName, cardType, escapedTabName, description, ogUrl)
}

func BuildDefaultOgpMeta(escapedTabName string, ogUrl string, ogImageUrl string) string {
	description := "「碁盤・棋譜ストア」は、ブラウザで囲碁の対局を再生・検討できるWebツールです。SGFの作成・ダウンロード、URL共有やSNS向け盤面画像の自動生成に対応しています。"
	keywords := "囲碁,棋譜,碁盤,SGF,SGFダウンロード,棋譜共有,棋譜保存,対局検討,AI分析,kifu_store"
	imageMeta := ""
	cardType := "summary"
	if ogImageUrl != "" {
		cardType = "summary_large_image"
		imageMeta = fmt.Sprintf(`
	<meta property="og:image" content="%s" />
	<meta property="og:image:width" content="1200" />
	<meta property="og:image:height" content="630" />
	<meta name="twitter:image" content="%s" />`, ogImageUrl, ogImageUrl)
	}

	return fmt.Sprintf(`
	<meta name="robots" content="index, follow" />
	<link rel="canonical" href="%s" />
	<meta name="description" content="%s" />
	<meta name="keywords" content="%s" />
	<meta property="og:title" content="%s" />
	<meta property="og:description" content="%s" />%s
	<meta property="og:url" content="%s" />
	<meta property="og:site_name" content="%s" />
	<meta property="og:type" content="website" />
	<meta name="twitter:card" content="%s" />
	<meta name="twitter:title" content="%s" />
	<meta name="twitter:description" content="%s" />
	<meta name="twitter:url" content="%s" />`,
		ogUrl, description, keywords, escapedTabName, description, imageMeta, ogUrl, escapedTabName, cardType, escapedTabName, description, ogUrl)
}

// RootHandler handles serving the index.html and dynamically injecting site settings and OGP tags
func (h *KifuHandler) RootHandler(w http.ResponseWriter, r *http.Request) {
	// Retrieve site settings
	settings, err := h.siteSettingRepo.FindAll()
	if err != nil {
		settings = map[string]string{
			"title":       "kifu_store",
			"tab_name":    "kifu_store",
			"favicon":     "",
			"theme_color": "#4e342e",
		}
	}

	htmlBytes, err := os.ReadFile("./dist/index.html")
	if err != nil {
		http.ServeFile(w, r, "./dist/index.html")
		return
	}

	htmlContent := string(htmlBytes)

	// Replace title tag
	tabName := settings["tab_name"]
	if tabName == "" || tabName == "kifu_store" {
		tabName = "碁盤・棋譜ストア (kifu_store) - 囲碁の棋譜記録・共有・SGFダウンロード"
	}
	escapedTabName := html.EscapeString(tabName)
	htmlContent = strings.Replace(htmlContent, "<title>kifu_store</title>", "<title>"+escapedTabName+"</title>", 1)

	// Replace favicon if configured
	favicon := settings["favicon"]
	if favicon != "" {
		// Validate that the favicon starts with http://, https://, or a safe relative path (e.g. /) to prevent javascript: XSS
		isSafeFavicon := strings.HasPrefix(favicon, "http://") || strings.HasPrefix(favicon, "https://") || strings.HasPrefix(favicon, "/")
		if !isSafeFavicon {
			favicon = "/kifu-favicon.ico"
		}
		escapedFavicon := html.EscapeString(favicon)
		htmlContent = strings.Replace(htmlContent, `<link rel="icon" type="image/svg+xml" href="/vite.svg" />`, `<link rel="icon" href="`+escapedFavicon+`" />`, 1)
	}

	// Inject CSS variable for theme color
	themeColor := settings["theme_color"]
	if !isValidHexColor(themeColor) {
		themeColor = "#4e342e"
	}
	themeStyle := fmt.Sprintf("\n\t<style>:root { --theme-color: %s; }</style>", themeColor)
	htmlContent = strings.Replace(htmlContent, "</head>", themeStyle+"\n</head>", 1)

	userId := r.PathValue("userId")
	kifuId := r.PathValue("kifuId")

	var ogpMeta string

	if kifuId != "" && userId != "" {
		kifu, err := h.repo.FindByIDAndUser(kifuId, userId)
		if err == nil && kifu != nil {
			if kifu.IsPrivate {
				// Do not leak private kifu title/players into HTML meta tags
				ogpMeta = `<meta name="robots" content="noindex, nofollow" />`
			} else {
				scheme, host := resolveSchemeAndHost(r)
				ogpMeta = BuildKifuOgpMeta(kifu, userId, kifuId, scheme, host, escapedTabName)
			}
		}
	} else if userId != "" {
		scheme, host := resolveSchemeAndHost(r)
		safeHost := html.EscapeString(host)
		ogUrl := fmt.Sprintf("%s://%s/u/%s", scheme, safeHost, escapePathSegment(userId))
		ogImageUrl := fmt.Sprintf("%s://%s/ogp-default.png", scheme, safeHost)
		ogpMeta = BuildUserListOgpMeta(escapedTabName, ogUrl, ogImageUrl)
	} else {
		// Fallback to share token if any
		shareToken := r.URL.Query().Get("share")
		if shareToken != "" {
			if strings.HasSuffix(shareToken, "/sgf") {
				tokenOnly := strings.TrimSuffix(shareToken, "/sgf")
				kifu, err := h.repo.FindByShareToken(tokenOnly)
				if err == nil && kifu != nil && (kifu.ShareExpiresAt == nil || kifu.ShareExpiresAt.After(time.Now())) {
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					w.Header().Set("Content-Length", strconv.Itoa(len(kifu.SgfData)))
					_, _ = w.Write([]byte(kifu.SgfData))
					return
				}
				respondWithError(w, http.StatusNotFound, "Shared kifu not found")
				return
			}

			kifu, err := h.repo.FindByShareToken(shareToken)
			if err == nil && kifu != nil && (kifu.ShareExpiresAt == nil || kifu.ShareExpiresAt.After(time.Now())) {
				scheme, host := resolveSchemeAndHost(r)
				ogpMeta = BuildSharedKifuOgpMeta(kifu, shareToken, scheme, host, escapedTabName)
			}
		}
	}

	if ogpMeta == "" {
		// Default homepage / login page / user page fallback
		// Let's check if it's the admin page to noindex it.
		isAdmin := r.URL.Query().Has("admin")
		if isAdmin {
			ogpMeta = `<meta name="robots" content="noindex, nofollow" />`
		} else {
			scheme, host := resolveSchemeAndHost(r)
			ogUrl := fmt.Sprintf("%s://%s%s", scheme, html.EscapeString(host), html.EscapeString(r.URL.Path))
			ogImageUrl := fmt.Sprintf("%s://%s/ogp-default.png", scheme, html.EscapeString(host))
			ogpMeta = BuildDefaultOgpMeta(escapedTabName, ogUrl, ogImageUrl)
		}
	}

	if ogpMeta != "" {
		htmlContent = strings.Replace(htmlContent, "</head>", ogpMeta+"\n</head>", 1)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(htmlContent))
}

// GetPublicKifuSgf returns raw SGF data for a public kifu
func (h *KifuHandler) GetPublicKifuSgf(w http.ResponseWriter, r *http.Request) {
	userId := r.PathValue("userId")
	kifuId := r.PathValue("kifuId")

	kifu, err := h.repo.FindByIDAndUser(kifuId, userId)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}
	if kifu == nil || kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(kifu.SgfData)))
	_, _ = w.Write([]byte(kifu.SgfData))
}

// GetSharedSgf returns raw SGF data for a shared kifu by token
func (h *KifuHandler) GetSharedSgf(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		respondWithError(w, http.StatusBadRequest, "Missing token")
		return
	}

	kifu, err := h.repo.FindByShareToken(token)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Shared kifu not found")
		return
	}

	if kifu.ShareExpiresAt != nil && kifu.ShareExpiresAt.Before(time.Now()) {
		respondWithError(w, http.StatusGone, "Shared link has expired")
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(kifu.SgfData)))
	_, _ = w.Write([]byte(kifu.SgfData))
}

// GetRandomPublic returns a random public kifu
func (h *KifuHandler) GetRandomPublic(w http.ResponseWriter, r *http.Request) {
	kifu, err := h.repo.FindRandomPublic()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "No public kifus found")
		return
	}
	sanitizePublicKifu(kifu)
	respondWithJSON(w, http.StatusOK, kifu)
}

// GetThumbnail retrieves and returns thumbnail image for owner's kifu
func (h *KifuHandler) GetThumbnail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		respondWithError(w, http.StatusBadRequest, "Missing ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	kifu, err := h.repo.FindByID(id)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}

	// Verify ownership
	if kifu.UploadedBy == nil || *kifu.UploadedBy != userID {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	// Try getting from DB first
	imgData, err := h.repo.GetThumbnailImage(id)
	if err == nil && len(imgData) > 0 {
		contentType := http.DetectContentType(imgData)
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(imgData)))
		w.Header().Set("Cache-Control", "private, no-store")
		_, _ = w.Write(imgData)
		return
	}

	// Fallback to auto generation
	h.serveGeneratedThumbnail(w, kifu, "private, no-store")
}

// GetSharedThumbnail retrieves and returns thumbnail image for shared kifu
func (h *KifuHandler) GetSharedThumbnail(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		respondWithError(w, http.StatusBadRequest, "Missing token")
		return
	}

	kifu, err := h.repo.FindByShareToken(token)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Shared kifu not found")
		return
	}

	if kifu.ShareExpiresAt != nil && kifu.ShareExpiresAt.Before(time.Now()) {
		respondWithError(w, http.StatusGone, "Shared link has expired")
		return
	}

	// Try getting from DB first
	imgData, err := h.repo.GetThumbnailImageByShareToken(token)
	if err == nil && len(imgData) > 0 {
		contentType := http.DetectContentType(imgData)
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(imgData)))
		w.Header().Set("Cache-Control", "private, max-age=300")
		_, _ = w.Write(imgData)
		return
	}

	// Fallback to auto generation
	h.serveGeneratedThumbnail(w, kifu, "private, max-age=300")
}

// GetPublicKifuThumbnail retrieves and returns thumbnail image for public kifu
func (h *KifuHandler) GetPublicKifuThumbnail(w http.ResponseWriter, r *http.Request) {
	userId := r.PathValue("userId")
	kifuId := r.PathValue("kifuId")

	kifu, err := h.repo.FindByIDAndUser(kifuId, userId)
	if err != nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}
	if kifu == nil || kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	// Try getting from DB first
	imgData, err := h.repo.GetThumbnailImage(kifuId)
	if err == nil && len(imgData) > 0 {
		contentType := http.DetectContentType(imgData)
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(imgData)))
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(imgData)
		return
	}

	// Fallback to auto generation
	h.serveGeneratedThumbnail(w, kifu, "public, max-age=300")
}

func (h *KifuHandler) serveGeneratedThumbnail(w http.ResponseWriter, kifu *model.Kifu, cacheControl string) {
	rootNode, err := sgf.Parse(kifu.SgfData)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to parse SGF: "+err.Error())
		return
	}

	meta := sgf.ExtractMetadata(rootNode)
	lastNode := rootNode.GetEnd()
	board := lastNode.Board()

	img := sgf.GenerateSquareThumbnail(board, rootNode, meta.Size)

	webpData, err := imgutil.EncodeToWebP(img)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to encode WebP: "+err.Error())
		return
	}

	w.Header().Set("Content-Type", "image/webp")
	w.Header().Set("Content-Length", strconv.Itoa(len(webpData)))
	w.Header().Set("Cache-Control", cacheControl)
	_, _ = w.Write(webpData)
}

type sitemapURLSet struct {
	XMLName xml.Name     `xml:"urlset"`
	XMLNS   string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

type sitemapURL struct {
	Loc        string `xml:"loc"`
	LastMod    string `xml:"lastmod,omitempty"`
	ChangeFreq string `xml:"changefreq,omitempty"`
	Priority   string `xml:"priority,omitempty"`
}

// BuildSitemapXML generates sitemap.xml bytes for the homepage, users who have
// at least one public kifu, and public kifus only.
func BuildSitemapXML(scheme string, host string, entries []repository.SitemapEntry) ([]byte, error) {
	baseURL := fmt.Sprintf("%s://%s", scheme, host)
	urls := []sitemapURL{
		{
			Loc:        baseURL + "/",
			ChangeFreq: "weekly",
			Priority:   "1.0",
		},
	}

	seenUsers := make(map[string]struct{})
	for _, e := range entries {
		if e.UploadedBy == "" || e.ID == "" {
			continue
		}
		if _, exists := seenUsers[e.UploadedBy]; !exists {
			seenUsers[e.UploadedBy] = struct{}{}
			urls = append(urls, sitemapURL{
				Loc:        fmt.Sprintf("%s/u/%s", baseURL, e.UploadedBy),
				LastMod:    e.UpdatedAt,
				ChangeFreq: "daily",
				Priority:   "0.7",
			})
		}
		urls = append(urls, sitemapURL{
			Loc:        fmt.Sprintf("%s/u/%s/%s", baseURL, e.UploadedBy, e.ID),
			LastMod:    e.UpdatedAt,
			ChangeFreq: "monthly",
			Priority:   "0.6",
		})
	}

	doc := sitemapURLSet{
		XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9",
		URLs:  urls,
	}

	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

// SitemapHandler serves /sitemap.xml containing only public pages.
func (h *KifuHandler) SitemapHandler(w http.ResponseWriter, r *http.Request) {
	entries, err := h.repo.FindPublicSitemapEntries()
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to generate sitemap")
		return
	}

	scheme, host := resolveSchemeAndHost(r)
	if settings, err := h.siteSettingRepo.FindAll(); err == nil {
		if ext := strings.TrimSpace(settings["external_url"]); ext != "" {
			if parsed, err := url.Parse(ext); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
				scheme = parsed.Scheme
				host = parsed.Host
			}
		}
	}
	xmlBytes, err := BuildSitemapXML(scheme, host, entries)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to marshal sitemap")
		return
	}

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(xmlBytes)
}
