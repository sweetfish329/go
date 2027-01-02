package sgf

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/sweetfish329/go/kifu/backend/internal/model"
)

const (
	aiBlockStartPrefix = "---AI分析"
	aiBlockEnd         = "---/AI分析---"
)

var (
	aiBlockRegex     = regexp.MustCompile(`(?s)\n?---AI分析[^\n]*---\n.*?---/AI分析---\n?`)
	aiNextBlockRegex = regexp.MustCompile(`(?s)\n?---AI次の一手[^\n]*---\n.*?---/AI次の一手---\n?`)
	aiLabelSanitizer = regexp.MustCompile(`[\r\n\x00-\x1f]+`)
	extraNewlinesRe  = regexp.MustCompile(`\n{3,}`)
)

// SanitizeEngineLabel strips control chars, newlines, and block delimiter tokens from engine labels.
func SanitizeEngineLabel(label string) string {
	s := aiLabelSanitizer.ReplaceAllString(strings.TrimSpace(label), " ")
	s = strings.ReplaceAll(s, "---", "—")
	s = strings.TrimSpace(s)
	if s == "" {
		return "AI"
	}
	return s
}

func formatSideWinrate(blackWinrate float64) string {
	if blackWinrate >= 50 {
		return fmt.Sprintf("黒 %.1f%%", blackWinrate)
	}
	return fmt.Sprintf("白 %.1f%%", 100-blackWinrate)
}

func formatSideScore(blackScore float64) string {
	if blackScore >= 0 {
		return fmt.Sprintf("黒+%.1f", blackScore)
	}
	return fmt.Sprintf("白+%.1f", math.Abs(blackScore))
}

func formatPV(pv []string, turnColor string) string {
	if len(pv) == 0 {
		return ""
	}
	prefix := "B"
	if strings.EqualFold(turnColor, "W") {
		prefix = "W"
	}
	parts := make([]string, 0, len(pv))
	for i, move := range pv {
		m := strings.ToUpper(strings.TrimSpace(move))
		if m == "" || m == "PASS" {
			break
		}
		if i == 0 {
			parts = append(parts, prefix+m)
		} else {
			parts = append(parts, m)
		}
	}
	return strings.Join(parts, " ")
}

func formatAnalysisBlock(engineLabel string, item model.MoveAnalysisInput) string {
	if item.NextMoveOnly {
		return formatNextMoveBlock(engineLabel, item)
	}

	headerLabel := SanitizeEngineLabel(engineLabel)
	header := fmt.Sprintf("%s (%s / %dv)---", aiBlockStartPrefix, headerLabel, item.Visits)
	if item.Visits <= 0 {
		header = fmt.Sprintf("%s (%s)---", aiBlockStartPrefix, headerLabel)
	}

	lines := []string{
		header,
		fmt.Sprintf("勝率：%s", formatSideWinrate(item.Winrate)),
		fmt.Sprintf("目差：%s", formatSideScore(item.ScoreLead)),
		fmt.Sprintf("推定損失目数：%.1f", item.Loss),
	}

	bestMove := strings.ToUpper(strings.TrimSpace(item.BestMove))
	if bestMove == "" && len(item.Candidates) > 0 {
		bestMove = strings.ToUpper(strings.TrimSpace(item.Candidates[0].Move))
	}
	if bestMove != "" && bestMove != "PASS" {
		if item.BestScoreLead != nil {
			lines = append(lines, fmt.Sprintf("最善手は%s (%s)", bestMove, formatSideScore(*item.BestScoreLead)))
		} else if len(item.Candidates) > 0 {
			lines = append(lines, fmt.Sprintf("最善手は%s (%s)", bestMove, formatSideScore(item.Candidates[0].ScoreLead)))
		} else {
			lines = append(lines, fmt.Sprintf("最善手は%s", bestMove))
		}
	}

	if item.PlayedRank > 0 {
		if item.PlayedPrior > 0 {
			lines = append(lines, fmt.Sprintf("第一感では%d位 (%.2f%%)", item.PlayedRank, item.PlayedPrior*100))
		} else {
			lines = append(lines, fmt.Sprintf("第一感では%d位", item.PlayedRank))
		}
	}

	if len(item.Candidates) > 0 {
		bestPV := formatPV(item.Candidates[0].PV, item.TurnColor)
		if bestPV != "" {
			lines = append(lines, fmt.Sprintf("予想手順：%s", bestPV))
		}
		lines = append(lines, "候補手：")
		for idx, c := range item.Candidates {
			move := strings.ToUpper(strings.TrimSpace(c.Move))
			if move == "" {
				continue
			}
			rank := c.Rank
			if rank <= 0 {
				rank = idx + 1
			}
			pvStr := formatPV(c.PV, item.TurnColor)
			candLine := fmt.Sprintf("%d. %s (黒勝率%.1f%% / %s / 損失%.1f / %dv)",
				rank, move, c.Winrate, formatSideScore(c.ScoreLead), c.Loss, c.Visits)
			if pvStr != "" {
				candLine += " PV: " + pvStr
			}
			lines = append(lines, candLine)
		}
	}

	lines = append(lines, aiBlockEnd)
	return strings.Join(lines, "\n")
}

func formatNextMoveBlock(engineLabel string, item model.MoveAnalysisInput) string {
	headerLabel := SanitizeEngineLabel(engineLabel)
	header := fmt.Sprintf("---AI次の一手 (%s / %dv)---", headerLabel, item.Visits)
	if item.Visits <= 0 {
		header = fmt.Sprintf("---AI次の一手 (%s)---", headerLabel)
	}
	lines := []string{
		header,
		fmt.Sprintf("勝率：%s", formatSideWinrate(item.Winrate)),
		fmt.Sprintf("目差：%s", formatSideScore(item.ScoreLead)),
		"次の一手候補：",
	}
	for idx, c := range item.Candidates {
		move := strings.ToUpper(strings.TrimSpace(c.Move))
		if move == "" {
			continue
		}
		rank := c.Rank
		if rank <= 0 {
			rank = idx + 1
		}
		pvStr := formatPV(c.PV, item.TurnColor)
		candLine := fmt.Sprintf("%d. %s (黒勝率%.1f%% / %s / 損失%.1f / %dv)",
			rank, move, c.Winrate, formatSideScore(c.ScoreLead), c.Loss, c.Visits)
		if pvStr != "" {
			candLine += " PV: " + pvStr
		}
		lines = append(lines, candLine)
	}
	lines = append(lines, "---/AI次の一手---")
	return strings.Join(lines, "\n")
}

func replaceOrAppendBlock(existing string, block string, re *regexp.Regexp) string {
	trimmed := strings.TrimSpace(existing)
	if re.MatchString(existing) {
		replaced := re.ReplaceAllStringFunc(existing, func(_ string) string {
			return "\n" + block + "\n"
		})
		return strings.TrimSpace(replaced)
	}
	if trimmed == "" {
		return block
	}
	return trimmed + "\n\n" + block
}

// mainLineNodes collects the primary path starting from root (index 0 = root).
func mainLineNodes(root *Node) []*Node {
	nodes := []*Node{}
	cur := root.GetRoot()
	for cur != nil {
		nodes = append(nodes, cur)
		cur = cur.MainChild()
	}
	return nodes
}

// MergeAnalysisToSGF merges lightweight move analysis entries into the main-line
// nodes' C properties of the provided SGF string, preserving human comments and branches.
func MergeAnalysisToSGF(sgfStr string, engineLabel string, items []model.MoveAnalysisInput) (string, int, error) {
	root, err := Parse(sgfStr)
	if err != nil {
		return "", 0, fmt.Errorf("failed to parse SGF: %w", err)
	}

	line := mainLineNodes(root)
	updated := 0

	for _, item := range items {
		if item.MoveNumber < 0 || item.MoveNumber >= len(line) {
			continue
		}
		node := line[item.MoveNumber]
		existing := strings.Join(node.AllValues("C"), "\n")
		block := formatAnalysisBlock(engineLabel, item)
		re := aiBlockRegex
		if item.NextMoveOnly {
			re = aiNextBlockRegex
		}
		merged := replaceOrAppendBlock(existing, block, re)
		node.SetValue("C", merged)
		updated++
	}

	return root.GetRoot().SGF(), updated, nil
}

// StripAnalysisFromSGF removes all AI analysis comment blocks written by MergeAnalysisToSGF
// from the main-line nodes while keeping any human comments intact.
func StripAnalysisFromSGF(sgfStr string) (string, int, error) {
	root, err := Parse(sgfStr)
	if err != nil {
		return "", 0, fmt.Errorf("failed to parse SGF: %w", err)
	}

	line := mainLineNodes(root)
	removed := 0

	for _, node := range line {
		allC := node.AllValues("C")
		if len(allC) == 0 {
			continue
		}
		existing := strings.Join(allC, "\n")
		if existing == "" {
			continue
		}
		hasAI := aiBlockRegex.MatchString(existing) || aiNextBlockRegex.MatchString(existing)
		if !hasAI {
			continue
		}
		cleaned := aiBlockRegex.ReplaceAllString(existing, "\n")
		cleaned = aiNextBlockRegex.ReplaceAllString(cleaned, "\n")
		cleaned = extraNewlinesRe.ReplaceAllString(cleaned, "\n\n")
		cleaned = strings.TrimSpace(cleaned)
		if cleaned == "" {
			node.DeleteKey("C")
		} else {
			node.SetValue("C", cleaned)
		}
		removed++
	}

	return root.GetRoot().SGF(), removed, nil
}
