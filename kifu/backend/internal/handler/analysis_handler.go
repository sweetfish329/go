package handler

import (
	"encoding/json"
	"log"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
	"github.com/sweetfish329/go/kifu/backend/internal/repository"
	"github.com/sweetfish329/go/kifu/backend/internal/sgf"
)

const (
	maxAnalysisMergeBodyBytes = 1 * 1024 * 1024
	maxAnalysisBatchMoves     = 600
	maxAnalysisCandidates     = 10
	maxAnalysisPVLen          = 20
	maxEngineLabelRunes       = 100
)

var validGTPCoordRe = regexp.MustCompile(`^(?:[A-Ta-t](?:[1-9]|1[0-9])|[Pp][Aa][Ss][Ss])$`)

type kifuLockEntry struct {
	mu   sync.Mutex
	refs int
}

type AnalysisHandler struct {
	kifuRepo *repository.KifuRepository
	locksMu  sync.Mutex
	locks    map[string]*kifuLockEntry
}

func NewAnalysisHandler(kifuRepo *repository.KifuRepository) *AnalysisHandler {
	return &AnalysisHandler{
		kifuRepo: kifuRepo,
		locks:    make(map[string]*kifuLockEntry),
	}
}

func (h *AnalysisHandler) lockKifu(kifuID string) func() {
	h.locksMu.Lock()
	entry, ok := h.locks[kifuID]
	if !ok {
		entry = &kifuLockEntry{}
		h.locks[kifuID] = entry
	}
	entry.refs++
	h.locksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		h.locksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(h.locks, kifuID)
		}
		h.locksMu.Unlock()
	}
}

type MergeAnalysisRequest struct {
	EngineLabel string                    `json:"engine_label"`
	Items       []model.MoveAnalysisInput `json:"items"`
}

func (h *AnalysisHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/kifus/{id}/analysis/merge", AuthMiddleware(http.HandlerFunc(h.Merge)))
	mux.Handle("DELETE /api/kifus/{id}/analysis", AuthMiddleware(http.HandlerFunc(h.Delete)))
}

func isValidMoveCoord(s string) bool {
	return validGTPCoordRe.MatchString(strings.TrimSpace(s))
}

func validateAnalysisRequest(req *MergeAnalysisRequest) string {
	req.EngineLabel = sgf.SanitizeEngineLabel(req.EngineLabel)
	if utf8.RuneCountInString(req.EngineLabel) > maxEngineLabelRunes {
		return "engine_label is too long"
	}
	if len(req.Items) == 0 {
		return "items must not be empty"
	}
	if len(req.Items) > maxAnalysisBatchMoves {
		return "too many analysis items in a single request"
	}

	for i := range req.Items {
		item := &req.Items[i]
		if item.MoveNumber < 0 || item.MoveNumber > sgf.MaxSGFNodes {
			return "invalid move_number"
		}
		if math.IsNaN(item.Winrate) || math.IsInf(item.Winrate, 0) || item.Winrate < 0 || item.Winrate > 100 {
			return "winrate must be between 0 and 100"
		}
		if math.IsNaN(item.ScoreLead) || math.IsInf(item.ScoreLead, 0) {
			return "invalid score_lead"
		}
		if item.BestScoreLead != nil && (math.IsNaN(*item.BestScoreLead) || math.IsInf(*item.BestScoreLead, 0)) {
			item.BestScoreLead = nil
		}
		if math.IsNaN(item.Loss) || math.IsInf(item.Loss, 0) || item.Loss < 0 {
			item.Loss = 0
		}
		if item.Visits < 0 {
			item.Visits = 0
		}
		item.BestMove = strings.TrimSpace(item.BestMove)
		if item.BestMove != "" && !isValidMoveCoord(item.BestMove) {
			item.BestMove = ""
		}
		if item.TurnColor != "" && !strings.EqualFold(item.TurnColor, "B") && !strings.EqualFold(item.TurnColor, "W") {
			item.TurnColor = ""
		}
		if len(item.Candidates) > maxAnalysisCandidates {
			item.Candidates = item.Candidates[:maxAnalysisCandidates]
		}
		filteredCands := item.Candidates[:0]
		for j := range item.Candidates {
			cand := item.Candidates[j]
			cand.Move = strings.TrimSpace(cand.Move)
			if !isValidMoveCoord(cand.Move) {
				continue
			}
			if math.IsNaN(cand.Winrate) || math.IsInf(cand.Winrate, 0) || cand.Winrate < 0 || cand.Winrate > 100 {
				return "candidate winrate must be between 0 and 100"
			}
			if math.IsNaN(cand.ScoreLead) || math.IsInf(cand.ScoreLead, 0) {
				cand.ScoreLead = 0
			}
			if math.IsNaN(cand.Loss) || math.IsInf(cand.Loss, 0) || cand.Loss < 0 {
				cand.Loss = 0
			}
			if cand.Visits < 0 {
				cand.Visits = 0
			}
			if len(cand.PV) > maxAnalysisPVLen {
				cand.PV = cand.PV[:maxAnalysisPVLen]
			}
			validPV := make([]string, 0, len(cand.PV))
			for _, pvMove := range cand.PV {
				m := strings.TrimSpace(pvMove)
				if !isValidMoveCoord(m) {
					break
				}
				validPV = append(validPV, strings.ToUpper(m))
			}
			cand.PV = validPV
			filteredCands = append(filteredCands, cand)
		}
		item.Candidates = filteredCands
	}
	return ""
}

func (h *AnalysisHandler) Merge(w http.ResponseWriter, r *http.Request) {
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

	r.Body = http.MaxBytesReader(w, r.Body, maxAnalysisMergeBodyBytes)
	var req MergeAnalysisRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	if msg := validateAnalysisRequest(&req); msg != "" {
		respondWithError(w, http.StatusBadRequest, msg)
		return
	}

	// Serialize Read-Modify-Write per kifu ID to prevent lost updates from concurrent batch merges
	unlock := h.lockKifu(kifuID)
	defer unlock()

	kifu, err := h.kifuRepo.FindByID(kifuID)
	if err != nil {
		log.Printf("Failed to fetch kifu %s for analysis merge: %v", kifuID, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to load kifu")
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

	mergedSgf, updatedCount, err := sgf.MergeAnalysisToSGF(kifu.SgfData, req.EngineLabel, req.Items)
	if err != nil {
		log.Printf("Failed to merge analysis into SGF for kifu %s: %v", kifuID, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to merge analysis into SGF")
		return
	}

	if err := h.kifuRepo.UpdateSgfData(kifuID, mergedSgf); err != nil {
		log.Printf("Failed to save merged SGF for kifu %s: %v", kifuID, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to save merged SGF")
		return
	}

	respondWithJSON(w, http.StatusOK, map[string]any{
		"merged_moves": updatedCount,
		"engine_label": req.EngineLabel,
		"updated_at":   time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *AnalysisHandler) Delete(w http.ResponseWriter, r *http.Request) {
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

	unlock := h.lockKifu(kifuID)
	defer unlock()

	kifu, err := h.kifuRepo.FindByID(kifuID)
	if err != nil {
		log.Printf("Failed to fetch kifu %s for analysis delete: %v", kifuID, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to load kifu")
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

	cleanedSgf, removedCount, err := sgf.StripAnalysisFromSGF(kifu.SgfData)
	if err != nil {
		log.Printf("Failed to remove analysis from SGF for kifu %s: %v", kifuID, err)
		respondWithError(w, http.StatusInternalServerError, "Failed to remove analysis from SGF")
		return
	}

	if removedCount > 0 {
		if err := h.kifuRepo.UpdateSgfData(kifuID, cleanedSgf); err != nil {
			log.Printf("Failed to save cleaned SGF for kifu %s: %v", kifuID, err)
			respondWithError(w, http.StatusInternalServerError, "Failed to save cleaned SGF")
			return
		}
	}

	respondWithJSON(w, http.StatusOK, map[string]any{
		"removed_moves": removedCount,
		"updated_at":    time.Now().UTC().Format(time.RFC3339),
	})
}
