package model

import "time"

// EngineType identifies the wire protocol used to communicate with a Go AI engine.
type EngineType string

const (
	EngineTypeKataGoWS    EngineType = "katago_ws"
	EngineTypeGTPWS       EngineType = "gtp_ws"
	EngineTypeKataGoHTTP  EngineType = "katago_http"
	EngineTypeKataGUIHTTP EngineType = "katagui_http"
)

// IsValidEngineType reports whether t is one of the supported engine adapter types.
func IsValidEngineType(t string) bool {
	switch EngineType(t) {
	case EngineTypeKataGoWS, EngineTypeGTPWS, EngineTypeKataGoHTTP, EngineTypeKataGUIHTTP:
		return true
	default:
		return false
	}
}

// UserEngineProfile stores a user-configured Go AI engine connection profile.
type UserEngineProfile struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id"`
	Name          string    `json:"name"`
	EngineType    string    `json:"engine_type"`
	EndpointURL   string    `json:"endpoint_url"`
	AuthToken     string    `json:"auth_token,omitempty"`
	HasAuthToken  bool      `json:"has_auth_token"`
	DefaultVisits int       `json:"default_visits"`
	MaxCandidates int       `json:"max_candidates"`
	ExtraConfig   string    `json:"extra_config"`
	IsDefault     bool      `json:"is_default"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// AnalysisCandidate represents a single candidate move evaluated by an AI engine.
type AnalysisCandidate struct {
	Move      string   `json:"move"`            // GTP coordinate (e.g., "R16" or "pass")
	Winrate   float64  `json:"winrate"`         // Black winrate (0.0 - 100.0)
	ScoreLead float64  `json:"score_lead"`      // Score lead from Black's perspective
	Loss      float64  `json:"loss"`            // Estimated point loss relative to best move (>= 0)
	Visits    int      `json:"visits"`          // Search visits allocated to this move
	Prior     float64  `json:"prior,omitempty"` // Policy prior (0.0 - 1.0)
	Rank      int      `json:"rank"`            // 1-indexed rank (1 = best)
	PV        []string `json:"pv,omitempty"`    // Principal variation in GTP coordinates
}

// MoveAnalysisInput represents the lightweight analysis diff payload for one move number.
type MoveAnalysisInput struct {
	MoveNumber    int                 `json:"move_number"`
	Winrate       float64             `json:"winrate"`                   // Black winrate (0.0 - 100.0)
	ScoreLead     float64             `json:"score_lead"`                // Score lead from Black's perspective
	Loss          float64             `json:"loss"`                      // Estimated point loss of the played move
	Visits        int                 `json:"visits"`                    // Total visits at root / move
	PlayedRank    int                 `json:"played_rank,omitempty"`     // Rank of played move before move was played (1-indexed)
	PlayedPrior   float64             `json:"played_prior,omitempty"`    // Policy prior of played move (0.0 - 1.0)
	BestMove      string              `json:"best_move,omitempty"`       // Best move GTP coordinate for the position BEFORE move_number
	BestScoreLead *float64            `json:"best_score_lead,omitempty"` // Black score lead for BestMove
	TurnColor     string              `json:"turn_color,omitempty"`      // "B" or "W" (player who moved at move_number / next turn for next_move_only)
	Candidates    []AnalysisCandidate `json:"candidates,omitempty"`      // Top candidates for the position BEFORE move_number
	NextMoveOnly  bool                `json:"next_move_only,omitempty"`  // True when storing next-move candidates on the final node
}
