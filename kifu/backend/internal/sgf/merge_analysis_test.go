package sgf

import (
	"strings"
	"testing"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
)

func TestMergeAnalysisToSGF_PreservesCommentsAndIsIdempotent(t *testing.T) {
	input := "(;GM[1]FF[4]SZ[19]KM[6.5];B[pd]C[人間のコメント];W[dd](;B[qp]C[本線];W[dp])(;B[dp]C[変化図]))"
	bestScore := 0.8
	items := []model.MoveAnalysisInput{
		{
			MoveNumber:    1,
			Winrate:       52.4,
			ScoreLead:     0.5,
			Loss:          0.3,
			Visits:        200,
			PlayedRank:    2,
			PlayedPrior:   0.21,
			BestMove:      "R16",
			BestScoreLead: &bestScore,
			TurnColor:     "B",
			Candidates: []model.AnalysisCandidate{
				{Move: "R16", Winrate: 53.1, ScoreLead: 0.8, Loss: 0.0, Visits: 120, Rank: 1, PV: []string{"R16", "D16", "Q4"}},
				{Move: "Q16", Winrate: 52.4, ScoreLead: 0.5, Loss: 0.3, Visits: 80, Rank: 2, PV: []string{"Q16", "D4"}},
			},
		},
	}

	merged, count, err := MergeAnalysisToSGF(input, "自宅KataGo", items)
	if err != nil {
		t.Fatalf("MergeAnalysisToSGF failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected updated count 1, got %d", count)
	}
	if !strings.Contains(merged, "人間のコメント") {
		t.Errorf("expected human comment preserved, got: %s", merged)
	}
	if !strings.Contains(merged, "変化図") {
		t.Errorf("expected variation preserved, got: %s", merged)
	}
	if !strings.Contains(merged, "勝率：黒 52.4%") || !strings.Contains(merged, "PV: BR16 D16 Q4") {
		t.Errorf("expected formatted AI block, got: %s", merged)
	}

	// Re-merge with updated values (must replace, not duplicate)
	items[0].Winrate = 48.0
	items[0].ScoreLead = -1.2
	merged2, _, err := MergeAnalysisToSGF(merged, "クラウドKataGo", items)
	if err != nil {
		t.Fatalf("second MergeAnalysisToSGF failed: %v", err)
	}
	if occurrences := strings.Count(merged2, "---AI分析"); occurrences != 1 {
		t.Errorf("expected exactly 1 AI block after re-merge, got %d: %s", occurrences, merged2)
	}
	if !strings.Contains(merged2, "勝率：白 52.0%") {
		t.Errorf("expected updated winrate in white perspective, got: %s", merged2)
	}
	if !strings.Contains(merged2, "人間のコメント") {
		t.Errorf("expected human comment preserved after re-merge, got: %s", merged2)
	}

	// Strip must remove AI block while keeping human comment
	cleaned, removed, err := StripAnalysisFromSGF(merged2)
	if err != nil {
		t.Fatalf("StripAnalysisFromSGF failed: %v", err)
	}
	if removed != 1 {
		t.Errorf("expected removed count 1, got %d", removed)
	}
	if strings.Contains(cleaned, "---AI分析") {
		t.Errorf("expected AI block stripped, got: %s", cleaned)
	}
	if !strings.Contains(cleaned, "人間のコメント") {
		t.Errorf("expected human comment preserved after strip, got: %s", cleaned)
	}
	if !strings.Contains(merged, "黒勝率53.1%") {
		t.Errorf("expected candidate line to specify black winrate, got: %s", merged)
	}
}

func TestMergeAnalysisToSGF_SanitizesLabelAndPreservesSurroundingComments(t *testing.T) {
	input := "(;GM[1]FF[4]SZ[19];B[pd]C[前の行\n\n---AI分析 (old / 10v)---\n勝率：黒 50.0%\n目差：黒+0.0\n推定損失目数：0.0\n---/AI分析---\n\n後の行])"
	cleaned, removed, err := StripAnalysisFromSGF(input)
	if err != nil {
		t.Fatalf("StripAnalysisFromSGF failed: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected removed 1, got %d", removed)
	}
	if !strings.Contains(cleaned, "前の行\n\n後の行") && !strings.Contains(cleaned, "前の行\n後の行") {
		t.Errorf("expected newline preserved between surrounding comments, got: %s", cleaned)
	}

	items := []model.MoveAnalysisInput{
		{MoveNumber: 1, Winrate: 51.0, ScoreLead: 0.2, Loss: 0.0, Visits: 50, TurnColor: "B"},
	}
	merged, _, err := MergeAnalysisToSGF(cleaned, "自宅KataGo\n---evil--- (高速)", items)
	if err != nil {
		t.Fatalf("MergeAnalysisToSGF failed: %v", err)
	}
	if strings.Count(merged, "---AI分析") != 1 {
		t.Errorf("expected single AI block marker even with malicious label, got: %s", merged)
	}
	if strings.Contains(merged, "---evil---") {
		t.Errorf("expected --- sanitized from label, got: %s", merged)
	}
}

func TestMergeAnalysisToSGF_PreservesMultipleCValues(t *testing.T) {
	input := "(;GM[1]FF[4]SZ[19];B[pd]C[コメント1][コメント2])"
	items := []model.MoveAnalysisInput{
		{MoveNumber: 1, Winrate: 52.0, ScoreLead: 0.4, Loss: 0.0, Visits: 100, TurnColor: "B"},
	}
	merged, _, err := MergeAnalysisToSGF(input, "KataGo", items)
	if err != nil {
		t.Fatalf("MergeAnalysisToSGF failed: %v", err)
	}
	if !strings.Contains(merged, "コメント1") || !strings.Contains(merged, "コメント2") {
		t.Errorf("expected both C values preserved, got: %s", merged)
	}
	cleaned, removed, err := StripAnalysisFromSGF(merged)
	if err != nil {
		t.Fatalf("StripAnalysisFromSGF failed: %v", err)
	}
	if removed != 1 || !strings.Contains(cleaned, "コメント1") || !strings.Contains(cleaned, "コメント2") {
		t.Errorf("expected both C values preserved after strip, got: %s", cleaned)
	}
}
