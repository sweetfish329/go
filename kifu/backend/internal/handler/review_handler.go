package handler

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
	"github.com/sweetfish329/go/kifu/backend/internal/sgf"
)

const (
	maxReviewBodyBytes       = 256 * 1024
	maxReviewerNameRunes     = 100
	maxReviewCommentRunes    = 10000
	maxReviewVariationsBytes = 50 * 1024
)

func validateReviewFields(reviewerName, comment, variations string) string {
	if strings.TrimSpace(reviewerName) == "" {
		return "reviewer_name is required"
	}
	if utf8.RuneCountInString(reviewerName) > maxReviewerNameRunes {
		return "reviewer_name is too long"
	}
	if strings.TrimSpace(comment) == "" {
		return "comment is required"
	}
	if utf8.RuneCountInString(comment) > maxReviewCommentRunes {
		return "comment is too long"
	}
	if len(variations) > maxReviewVariationsBytes {
		return "variations is too long"
	}
	if strings.TrimSpace(variations) != "" {
		if _, err := sgf.Parse(variations); err != nil {
			return "invalid variations SGF: " + err.Error()
		}
	}
	return ""
}

type ReviewHandler struct {
	repo     *repository.ReviewRepository
	kifuRepo *repository.KifuRepository
}

func NewReviewHandler(repo *repository.ReviewRepository, kifuRepo *repository.KifuRepository) *ReviewHandler {
	return &ReviewHandler{
		repo:     repo,
		kifuRepo: kifuRepo,
	}
}

type CreateReviewRequest struct {
	MoveNumber   int    `json:"move_number"`
	NodePath     string `json:"node_path"`
	ReviewerName string `json:"reviewer_name"`
	Comment      string `json:"comment"`
	Variations   string `json:"variations"`
}

type UpdateReviewRequest struct {
	ReviewerName string `json:"reviewer_name"`
	Comment      string `json:"comment"`
	Variations   string `json:"variations"`
}

func (h *ReviewHandler) RegisterRoutes(mux *http.ServeMux) {
	// Private routes
	mux.Handle("GET /api/kifus/{id}/reviews", AuthMiddleware(http.HandlerFunc(h.ListForKifu)))
	mux.Handle("POST /api/kifus/{id}/reviews", AuthMiddleware(http.HandlerFunc(h.Create)))
	mux.Handle("PUT /api/kifus/{id}/reviews/{review_id}", AuthMiddleware(http.HandlerFunc(h.Update)))
	mux.Handle("DELETE /api/kifus/{id}/reviews/{review_id}", AuthMiddleware(http.HandlerFunc(h.Delete)))

	// Public share routes
	mux.HandleFunc("GET /api/share/{token}/reviews", h.ListForShare)
	mux.Handle("POST /api/share/{token}/reviews", OptionalAuthMiddleware(http.HandlerFunc(h.CreateForShare)))

	// Public user profile routes
	mux.HandleFunc("GET /api/u/{userId}/kifus/{kifuId}/reviews", h.ListForPublic)
	mux.Handle("POST /api/u/{userId}/kifus/{kifuId}/reviews", OptionalAuthMiddleware(http.HandlerFunc(h.CreateForPublic)))
}

func (h *ReviewHandler) ListForKifu(w http.ResponseWriter, r *http.Request) {
	kifuID := r.PathValue("id")
	if kifuID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing Kifu ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	// Verify kifu ownership
	kifu, err := h.kifuRepo.FindByID(kifuID)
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

	reviews, err := h.repo.FindByKifuID(kifuID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, reviews)
}

func (h *ReviewHandler) ListForShare(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		respondWithError(w, http.StatusBadRequest, "Missing token")
		return
	}

	// Validate share token
	kifu, err := h.kifuRepo.FindByShareToken(token)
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

	reviews, err := h.repo.FindByKifuID(kifu.ID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, reviews)
}

func (h *ReviewHandler) Create(w http.ResponseWriter, r *http.Request) {
	kifuID := r.PathValue("id")
	if kifuID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing Kifu ID")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	// Verify kifu ownership
	kifu, err := h.kifuRepo.FindByID(kifuID)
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
	if !kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Cannot add reviews to public kifu")
		return
	}

	var req CreateReviewRequest
	if err := decodeJSONLimited(w, r, &req, maxReviewBodyBytes); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	if msg := validateReviewFields(req.ReviewerName, req.Comment, req.Variations); msg != "" {
		respondWithError(w, http.StatusBadRequest, msg)
		return
	}

	review := &model.Review{
		KifuID:       kifuID,
		UserID:       &userID,
		MoveNumber:   req.MoveNumber,
		NodePath:     req.NodePath,
		ReviewerName: req.ReviewerName,
		Comment:      req.Comment,
		Variations:   req.Variations,
	}

	if err := h.repo.Save(review); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusCreated, review)
}

func (h *ReviewHandler) CreateForShare(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		respondWithError(w, http.StatusBadRequest, "Missing token")
		return
	}

	// Validate share token
	kifu, err := h.kifuRepo.FindByShareToken(token)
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

	if !kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Cannot add reviews to public kifu")
		return
	}

	var req CreateReviewRequest
	if err := decodeJSONLimited(w, r, &req, maxReviewBodyBytes); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	// Auto-fill reviewer name if logged in as a regular user (never leak ADMIN_USERNAME)
	reviewerName := req.ReviewerName
	isAdmin, _ := r.Context().Value(IsAdminKey).(bool)
	if !isAdmin {
		if loggedInUsername, exists := r.Context().Value(UsernameKey).(string); exists {
			reviewerName = loggedInUsername
		}
	}

	if msg := validateReviewFields(reviewerName, req.Comment, req.Variations); msg != "" {
		respondWithError(w, http.StatusBadRequest, msg)
		return
	}

	var rUserID *string
	if !isAdmin {
		if loggedInUID, exists := r.Context().Value(UserIDKey).(string); exists {
			rUserID = &loggedInUID
		}
	}

	review := &model.Review{
		KifuID:       kifu.ID,
		UserID:       rUserID,
		MoveNumber:   req.MoveNumber,
		NodePath:     req.NodePath,
		ReviewerName: reviewerName,
		Comment:      req.Comment,
		Variations:   req.Variations,
	}

	if err := h.repo.Save(review); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusCreated, review)
}

func (h *ReviewHandler) Update(w http.ResponseWriter, r *http.Request) {
	kifuID := r.PathValue("id")
	reviewID := r.PathValue("review_id")
	if kifuID == "" || reviewID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing IDs")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	review, err := h.repo.FindByID(reviewID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if review == nil || review.KifuID != kifuID {
		respondWithError(w, http.StatusNotFound, "Review not found")
		return
	}

	kifu, err := h.kifuRepo.FindByID(kifuID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}
	if !kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Cannot update reviews for public kifu")
		return
	}

	isKifuOwner := kifu.UploadedBy != nil && *kifu.UploadedBy == userID
	isReviewCreator := review.UserID != nil && *review.UserID == userID

	if !isKifuOwner && !isReviewCreator {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	var req UpdateReviewRequest
	if err := decodeJSONLimited(w, r, &req, maxReviewBodyBytes); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	if msg := validateReviewFields(req.ReviewerName, req.Comment, req.Variations); msg != "" {
		respondWithError(w, http.StatusBadRequest, msg)
		return
	}

	review.ReviewerName = req.ReviewerName
	review.Comment = req.Comment
	review.Variations = req.Variations

	if err := h.repo.Update(review); err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, review)
}

func (h *ReviewHandler) Delete(w http.ResponseWriter, r *http.Request) {
	kifuID := r.PathValue("id")
	reviewID := r.PathValue("review_id")
	if kifuID == "" || reviewID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing IDs")
		return
	}

	userID, ok := r.Context().Value(UserIDKey).(string)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	review, err := h.repo.FindByID(reviewID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if review == nil || review.KifuID != kifuID {
		respondWithError(w, http.StatusNotFound, "Review not found")
		return
	}

	kifu, err := h.kifuRepo.FindByID(kifuID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if kifu == nil {
		respondWithError(w, http.StatusNotFound, "Kifu not found")
		return
	}
	if !kifu.IsPrivate {
		respondWithError(w, http.StatusForbidden, "Cannot delete reviews for public kifu")
		return
	}

	isKifuOwner := kifu.UploadedBy != nil && *kifu.UploadedBy == userID
	isReviewCreator := review.UserID != nil && *review.UserID == userID

	if !isKifuOwner && !isReviewCreator {
		respondWithError(w, http.StatusForbidden, "Forbidden")
		return
	}

	err = h.repo.Delete(reviewID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

func (h *ReviewHandler) ListForPublic(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("userId")
	kifuID := r.PathValue("kifuId")
	if userID == "" || kifuID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing UserID or KifuID")
		return
	}

	kifu, err := h.kifuRepo.FindByIDAndUser(kifuID, userID)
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

	reviews, err := h.repo.FindByKifuID(kifuID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondWithJSON(w, http.StatusOK, reviews)
}

func (h *ReviewHandler) CreateForPublic(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("userId")
	kifuID := r.PathValue("kifuId")
	if userID == "" || kifuID == "" {
		respondWithError(w, http.StatusBadRequest, "Missing UserID or KifuID")
		return
	}

	kifu, err := h.kifuRepo.FindByIDAndUser(kifuID, userID)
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
	respondWithError(w, http.StatusForbidden, "Cannot add reviews to public kifu")
}
