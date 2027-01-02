import GoBoard from "@sabaki/go-board";

export interface AIAnalysisCandidate {
  move: string; // GTP coordinate (e.g. "R16")
  x: number;
  y: number;
  winrate: number; // Black winrate (0 - 100)
  scoreLead: number; // Black perspective score lead
  loss: number; // Loss relative to best move (>= 0)
  visits: number;
  rank: number; // 1-indexed
  isBest: boolean;
  variation?: { x: number; y: number; color: number }[];
}

export interface AIAnalysisMove {
  winrate: number; // 黒の勝率 (0 - 100)
  scoreLead: number; // 黒から見た目数差
  loss: number; // この手の損失目数
  isBest: boolean; // この手が最善手かどうか
  bestMove?: string; // 最善手座標 (例: "R16")
  bestMoveCoords?: { x: number; y: number };
  variation?: { x: number; y: number; color: number }[]; // 予想手順
  rawComment: string; // 生のコメント
  rank?: number; // 第一感での順位
  visits?: number;
  engineLabel?: string;
  candidates?: AIAnalysisCandidate[]; // この手を打つ直前局面の上位候補手
  nextCandidates?: AIAnalysisCandidate[]; // この局面（主に最終手）の次の一手候補
}

const boardCache = new Map<number, GoBoard>();
function getDimBoard(boardSize: number): GoBoard {
  let b = boardCache.get(boardSize);
  if (!b) {
    b = GoBoard.fromDimensions(boardSize);
    boardCache.set(boardSize, b);
  }
  return b;
}

// 囲碁座標 ("R16"など) を { x, y } に変換 (@sabaki/go-board 利用)
export function parseBoardCoords(
  coordStr: string,
  boardSize: number = 19,
): { x: number; y: number } | null {
  if (!coordStr) return null;
  const trimmed = coordStr.trim().toUpperCase();
  if (!trimmed || trimmed === "PASS") return null;
  const [x, y] = getDimBoard(boardSize).parseVertex(trimmed);
  if (x < 0 || y < 0 || x >= boardSize || y >= boardSize) {
    return null;
  }
  return { x, y };
}

// { x, y } を囲碁座標 ("R16"など) に変換 (@sabaki/go-board 利用)
export function coordsToBoard(x: number, y: number, boardSize: number = 19): string {
  return getDimBoard(boardSize).stringifyVertex([x, y]);
}

// 予想手順の文字列をパースする
// 例: "BR16 D4 P16 D16 Q4 R3 Q3 R4 R6 S6 R7 R5 Q5 S7 R8 S8"
export function parseVariation(
  variationStr: string,
  boardSize: number = 19,
): { x: number; y: number; color: number }[] {
  if (!variationStr) return [];
  const tokens = variationStr.trim().split(/\s+/);
  if (tokens.length === 0 || !tokens[0]) return [];

  const result: { x: number; y: number; color: number }[] = [];
  let firstToken = tokens[0];
  const firstColorChar = firstToken.charAt(0).toUpperCase();
  let currentColor = 1; // デフォルト黒

  if (firstColorChar === "B" || firstColorChar === "W") {
    currentColor = firstColorChar === "B" ? 1 : 2;
    firstToken = firstToken.slice(1);
  }

  const firstCoords = parseBoardCoords(firstToken, boardSize);
  if (firstCoords) {
    result.push({ ...firstCoords, color: currentColor });
  }

  for (let i = 1; i < tokens.length; i++) {
    const coords = parseBoardCoords(tokens[i], boardSize);
    if (coords) {
      currentColor = currentColor === 1 ? 2 : 1; // 交互
      result.push({ ...coords, color: currentColor });
    }
  }

  return result;
}

const CANDIDATE_LINE_RE =
  /^(\d+)\.\s+([A-T]\d+|PASS)\s+\((?:黒)?勝率(\d+(?:\.\d+)?)%\s*\/\s*(黒|白)\+?(-?\d+(?:\.\d+)?)\s*\/\s*損失(\d+(?:\.\d+)?)\s*\/\s*(\d+)v\)(?:\s+PV:\s*([A-Z0-9\s]+))?/i;

function parseCandidateBlock(
  comment: string,
  headerLabel: string,
  boardSize: number,
): AIAnalysisCandidate[] {
  const headerIdx = comment.indexOf(headerLabel);
  if (headerIdx === -1) return [];

  const afterHeader = comment.slice(headerIdx + headerLabel.length);
  const lines = afterHeader.split(/\r?\n/);
  const result: AIAnalysisCandidate[] = [];
  let matchedAnyLine = false;

  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line) continue;
    if (line.startsWith("---/AI")) break;
    const m = line.match(CANDIDATE_LINE_RE);
    if (!m) {
      if (matchedAnyLine) break;
      continue;
    }
    matchedAnyLine = true;
    const move = m[2].toUpperCase();
    // Skip PASS candidate for board marker placement without aborting subsequent candidates
    if (move === "PASS") continue;
    const coords = parseBoardCoords(move, boardSize);
    if (!coords) continue;
    const rank = parseInt(m[1], 10);
    const winrate = parseFloat(m[3]);
    const scoreVal = parseFloat(m[5]);
    const scoreLead = m[4] === "黒" ? scoreVal : -scoreVal;
    const loss = parseFloat(m[6]);
    const visits = parseInt(m[7], 10);
    const variation = m[8] ? parseVariation(m[8], boardSize) : undefined;

    result.push({
      move,
      x: coords.x,
      y: coords.y,
      winrate,
      scoreLead,
      loss,
      visits,
      rank,
      isBest: rank === 1,
      variation: variation && variation.length > 0 ? variation : undefined,
    });
  }

  return result;
}

// コメントテキストをパースして AIAnalysisMove オブジェクトを返す
export function parseAIAnalysis(comment: string, boardSize: number = 19): AIAnalysisMove | null {
  if (!comment) return null;

  // 「勝率：黒 90.0%」または「勝率：白 50.6%」
  const winrateMatch = comment.match(/勝率：(黒|白)\s*(\d+(?:\.\d+)?)%/);
  if (!winrateMatch) return null;

  const winner = winrateMatch[1];
  const winrateVal = parseFloat(winrateMatch[2]);
  const winrate = winner === "黒" ? winrateVal : 100 - winrateVal;

  // 「目差：黒+5.3」または「目差：白+0.0」
  const scoreMatch = comment.match(/目差：(黒|白)\+?(-?\d+(?:\.\d+)?)/);
  let scoreLead = 0;
  if (scoreMatch) {
    const side = scoreMatch[1];
    const scoreVal = parseFloat(scoreMatch[2]);
    scoreLead = side === "黒" ? scoreVal : -scoreVal;
  }

  // 「推定損失目数：1.3」
  const lossMatch = comment.match(/推定損失目数：(\d+(?:\.\d+)?)/);
  const loss = lossMatch ? parseFloat(lossMatch[1]) : 0;

  // 「最善手はR16 (黒+5.3)」
  const bestMatch = comment.match(/最善手は([A-T]\d+)/i);
  const bestMove = bestMatch ? bestMatch[1].toUpperCase() : undefined;
  const bestMoveCoords = bestMove ? parseBoardCoords(bestMove, boardSize) || undefined : undefined;

  // 「予想手順：...」
  const varMatch = comment.match(/予想手順：([^\r\n]+)/i);
  const variation = varMatch ? parseVariation(varMatch[1], boardSize) : undefined;

  // 「第一感では17位  (3.43%)」
  const rankMatch = comment.match(/第一感では(\d+)位/);
  const rank = rankMatch ? parseInt(rankMatch[1], 10) : undefined;

  // 「---AI分析 (ラベル (補足) / 200v)---」
  const headerMatch = comment.match(/---AI(?:分析|次の一手)\s*\((.+?)(?:\s*\/\s*(\d+)v)?\)\s*---/);
  const engineLabel = headerMatch ? headerMatch[1].trim() : undefined;
  const visits = headerMatch && headerMatch[2] ? parseInt(headerMatch[2], 10) : undefined;

  const candidates = parseCandidateBlock(comment, "候補手：", boardSize);
  const nextCandidates = parseCandidateBlock(comment, "次の一手候補：", boardSize);

  const isBest = loss === 0;

  return {
    winrate,
    scoreLead,
    loss,
    isBest,
    bestMove,
    bestMoveCoords,
    variation: variation && variation.length > 0 ? variation : undefined,
    rawComment: comment,
    rank,
    visits,
    engineLabel,
    candidates: candidates.length > 0 ? candidates : undefined,
    nextCandidates: nextCandidates.length > 0 ? nextCandidates : undefined,
  };
}

const AI_ANALYSIS_BLOCK_RE = /\n?---AI分析[^\n]*---\n[\s\S]*?---\/AI分析---\n?/g;
const AI_NEXT_BLOCK_RE = /\n?---AI次の一手[^\n]*---\n[\s\S]*?---\/AI次の一手---\n?/g;

/**
 * Splits a raw SGF C property comment into human comment text and extracted AI analysis blocks.
 * Prevents AI block contents (which include colons such as "PV: ...") from breaking author:text parsing.
 */
export function splitHumanAndAIComments(rawComment: string): {
  humanText: string;
  aiBlocks: string[];
} {
  if (!rawComment) return { humanText: "", aiBlocks: [] };
  const aiBlocks: string[] = [];
  const collect = (match: string) => {
    const trimmed = match.trim();
    if (trimmed) aiBlocks.push(trimmed);
    return "\n";
  };
  const stripped = rawComment
    .replace(AI_ANALYSIS_BLOCK_RE, collect)
    .replace(AI_NEXT_BLOCK_RE, collect)
    .replace(/\n{3,}/g, "\n\n")
    .trim();
  return { humanText: stripped, aiBlocks };
}
