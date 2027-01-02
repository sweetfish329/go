import GoBoard from "@sabaki/go-board";
import { parseVertex as sgfParseVertex, parseCompressedVertices } from "@sabaki/sgf";
import * as GtpCommand from "@sabaki/gtp/src/Command";
import * as GtpResponse from "@sabaki/gtp/src/Response";
import type { SgfNode } from "./sgfPlayer";
import { parseBoardCoords, type AIAnalysisCandidate, type AIAnalysisMove } from "./aiAnalysis";

export type EngineType = "katago_ws" | "gtp_ws" | "katago_http" | "katagui_http";

export interface EngineExtraConfig {
  rules?: string; // "japanese" | "chinese" | "korean" | "tromp-taylor"
  reportWinratesAs?: "BLACK" | "SIDETOMOVE" | "WHITE";
  gtpTimeSec?: number; // per-position search duration for gtp_ws
  gtpCommand?: "auto" | "kata-analyze" | "lz-analyze";
  httpMovesFormat?: "pairs" | "flat"; // pairs: [["B","Q16"]], flat: ["Q16"] (goban-app/katago-server)
  wsTokenQueryParam?: string; // e.g. "token" -> appends ?token=...
}

export interface EngineProfile {
  id: string;
  user_id?: string;
  name: string;
  engine_type: EngineType;
  endpoint_url: string;
  auth_token?: string;
  has_auth_token?: boolean;
  default_visits: number;
  max_candidates: number;
  extra_config: string;
  is_default: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface NormalizedCandidate {
  move: string; // GTP coord (e.g. "R16" or "pass")
  winrate: number; // Black winrate (0 - 100)
  scoreLead: number; // Black score lead
  loss: number; // Point loss relative to best move (>= 0)
  visits: number;
  prior?: number; // 0 - 1
  rank: number; // 1-indexed
  pv: string[]; // GTP coords
}

export interface EnginePositionResult {
  turnNumber: number; // Number of moves played (0 = initial board)
  turnColor: "B" | "W"; // Side to move at turnNumber
  winrate: number; // Black winrate (0 - 100)
  scoreLead: number; // Black score lead
  visits: number;
  candidates: NormalizedCandidate[];
}

export interface MoveAnalysisPayload {
  move_number: number;
  winrate: number;
  score_lead: number;
  loss: number;
  visits: number;
  played_rank?: number;
  played_prior?: number;
  best_move?: string;
  best_score_lead?: number;
  turn_color?: "B" | "W";
  candidates?: {
    move: string;
    winrate: number;
    score_lead: number;
    loss: number;
    visits: number;
    prior?: number;
    rank: number;
    pv?: string[];
  }[];
  next_move_only?: boolean;
}

export interface EngineGameInput {
  boardSize: number;
  komi: number;
  initialStones: ["B" | "W", string][];
  initialPlayer: "B" | "W";
  moves: ["B" | "W", string][];
  // Maps history node index (0 = root) -> number of moves played so far (handles non-move comment nodes)
  turnByNodeIndex?: number[];
}

export interface AnalyzeOptions {
  visits?: number;
  maxCandidates?: number;
  signal?: AbortSignal;
  onResult?: (result: EnginePositionResult, done: number, total: number) => void;
}

export interface ConnectionTestResult {
  ok: boolean;
  latencyMs: number;
  engineInfo: string;
  capabilities?: string[];
  error?: string;
}

export function parseExtraConfig(raw?: string): EngineExtraConfig {
  if (!raw) return {};
  try {
    const parsed = JSON.parse(raw);
    return typeof parsed === "object" && parsed !== null ? parsed : {};
  } catch {
    return {};
  }
}

const dimBoardCache = new Map<number, GoBoard>();
function getCachedDimBoard(boardSize: number): GoBoard {
  let b = dimBoardCache.get(boardSize);
  if (!b) {
    b = GoBoard.fromDimensions(boardSize);
    dimBoardCache.set(boardSize, b);
  }
  return b;
}

function sgfPointToGtp(coord: string, boardSize: number): string {
  if (!coord || coord === "tt") return "pass";
  const [x, y] = sgfParseVertex(coord);
  if (x < 0 || y < 0 || x >= boardSize || y >= boardSize) return "pass";
  return getCachedDimBoard(boardSize).stringifyVertex([x, y]) || "pass";
}

function extractSetupStones(
  root: SgfNode,
  prop: "AB" | "AW",
  color: "B" | "W",
  boardSize: number,
): ["B" | "W", string][] {
  const values = root.properties[prop];
  if (!values || values.length === 0) return [];
  const board = getCachedDimBoard(boardSize);
  const out: ["B" | "W", string][] = [];
  for (const val of values) {
    const vertices = parseCompressedVertices(val);
    for (const [x, y] of vertices) {
      if (x >= 0 && y >= 0 && x < boardSize && y < boardSize) {
        const gtp = board.stringifyVertex([x, y]);
        if (gtp) out.push([color, gtp]);
      }
    }
  }
  return out;
}

/**
 * Extracts initial stones, komi, boardSize, and move list along the provided history path.
 * Works identically for both main-line positions and variation branches.
 */
export function buildEngineGameInput(
  historyNodes: (SgfNode | null)[],
  boardSize: number,
  komi: number,
): EngineGameInput {
  const root = historyNodes[0];
  const initialStones: ["B" | "W", string][] = [];
  let initialPlayer: "B" | "W" = "B";

  if (root) {
    initialStones.push(...extractSetupStones(root, "AB", "B", boardSize));
    initialStones.push(...extractSetupStones(root, "AW", "W", boardSize));
    if (root.properties.PL && root.properties.PL[0]?.toUpperCase() === "W") {
      initialPlayer = "W";
    } else if (
      root.properties.AB &&
      root.properties.AB.length > 0 &&
      !(root.properties.AW && root.properties.AW.length > 0)
    ) {
      // Handicap game without explicit PL defaults to White
      initialPlayer = "W";
    }
  }

  const moves: ["B" | "W", string][] = [];
  const turnByNodeIndex: number[] = [0];
  for (let i = 1; i < historyNodes.length; i++) {
    const node = historyNodes[i];
    if (node?.properties.B) {
      moves.push(["B", sgfPointToGtp(node.properties.B[0], boardSize)]);
    } else if (node?.properties.W) {
      moves.push(["W", sgfPointToGtp(node.properties.W[0], boardSize)]);
    }
    turnByNodeIndex.push(moves.length);
  }

  if (moves.length > 0 && root && !root.properties.PL) {
    initialPlayer = moves[0][0];
  }

  return { boardSize, komi, initialStones, initialPlayer, moves, turnByNodeIndex };
}

export function getTurnColorAt(input: EngineGameInput, turnNumber: number): "B" | "W" {
  if (turnNumber < input.moves.length) {
    return input.moves[turnNumber][0];
  }
  if (input.moves.length > 0) {
    return input.moves[input.moves.length - 1][0] === "B" ? "W" : "B";
  }
  return input.initialPlayer;
}

function normalizeToBlack(
  winrate01OrPct: number,
  scoreLead: number,
  turnColor: "B" | "W",
  reportAs: "BLACK" | "SIDETOMOVE" | "WHITE",
): { winrate: number; scoreLead: number } {
  const wrPct = winrate01OrPct <= 1.0001 ? winrate01OrPct * 100 : winrate01OrPct;
  const clamped = Math.max(0, Math.min(100, wrPct));
  if (reportAs === "BLACK") {
    return { winrate: clamped, scoreLead };
  }
  if (reportAs === "WHITE") {
    return { winrate: 100 - clamped, scoreLead: -scoreLead };
  }
  // SIDETOMOVE
  return turnColor === "B"
    ? { winrate: clamped, scoreLead }
    : { winrate: 100 - clamped, scoreLead: -scoreLead };
}

function resolveReportPerspective(extra: EngineExtraConfig): "BLACK" | "SIDETOMOVE" | "WHITE" {
  // KataGo Analysis Engine defaults to BLACK when reportAnalysisWinratesAs is unspecified
  return extra.reportWinratesAs || "BLACK";
}

function normalizeKataGoResponse(
  raw: any,
  input: EngineGameInput,
  maxCandidates: number,
  extra: EngineExtraConfig,
): EnginePositionResult | null {
  if (!raw || typeof raw !== "object") return null;
  if (raw.error) {
    throw new Error(String(raw.error));
  }
  // Ignore intermediate search updates or empty no-result frames
  if (raw.isDuringSearch || raw.noResults) return null;
  const turnNumber = typeof raw.turnNumber === "number" ? raw.turnNumber : input.moves.length;
  const rootInfo = raw.rootInfo || {};
  const turnColor: "B" | "W" =
    rootInfo.currentPlayer === "B" || rootInfo.currentPlayer === "W"
      ? rootInfo.currentPlayer
      : getTurnColorAt(input, turnNumber);
  const reportAs = resolveReportPerspective(extra);

  const rootScore =
    typeof rootInfo.scoreLead === "number"
      ? rootInfo.scoreLead
      : typeof rootInfo.scoreMean === "number"
        ? rootInfo.scoreMean
        : 0;
  const rootWrRaw = typeof rootInfo.winrate === "number" ? rootInfo.winrate : 0.5;
  const rootNorm = normalizeToBlack(rootWrRaw, rootScore, turnColor, reportAs);

  const rawMoves: any[] = Array.isArray(raw.moveInfos) ? raw.moveInfos : [];
  const sorted = [...rawMoves].sort((a, b) => {
    if (typeof a.order === "number" && typeof b.order === "number") return a.order - b.order;
    return (b.visits || 0) - (a.visits || 0);
  });

  const mapped: NormalizedCandidate[] = sorted.map((m, idx) => {
    const moveCoord = String(m.move ?? m.moveCoord ?? "").trim();
    const sc =
      typeof m.scoreLead === "number"
        ? m.scoreLead
        : typeof m.scoreMean === "number"
          ? m.scoreMean
          : rootScore;
    const wr = typeof m.winrate === "number" ? m.winrate : rootWrRaw;
    const norm = normalizeToBlack(wr, sc, turnColor, reportAs);
    const pv: string[] = Array.isArray(m.pv) ? m.pv.map((p: any) => String(p).toUpperCase()) : [];
    return {
      move: moveCoord.toUpperCase() === "PASS" ? "pass" : moveCoord.toUpperCase(),
      winrate: norm.winrate,
      scoreLead: norm.scoreLead,
      loss: 0,
      visits: Number(m.visits || 0),
      prior:
        typeof m.prior === "number" ? m.prior : typeof m.policy === "number" ? m.policy : undefined,
      rank: idx + 1,
      pv,
    };
  });

  const bestScore = mapped.length > 0 ? mapped[0].scoreLead : rootNorm.scoreLead;
  for (const c of mapped) {
    const diff = turnColor === "B" ? bestScore - c.scoreLead : c.scoreLead - bestScore;
    c.loss = Math.max(0, Math.round(diff * 10) / 10);
  }

  return {
    turnNumber,
    turnColor,
    winrate:
      mapped.length > 0 && rootInfo.winrate === undefined ? mapped[0].winrate : rootNorm.winrate,
    scoreLead:
      mapped.length > 0 && rootInfo.scoreLead === undefined && rootInfo.scoreMean === undefined
        ? mapped[0].scoreLead
        : rootNorm.scoreLead,
    visits: Number(rootInfo.visits || mapped.reduce((acc, m) => acc + m.visits, 0)),
    candidates: mapped.slice(0, maxCandidates),
  };
}

/**
 * Parses `kata-analyze` / `lz-analyze` info lines from a GTP engine response.
 * Auto-detects winrate scale (0..1 float vs 0..10000 integer).
 */
export function parseGtpAnalyzeInfoLines(
  rawText: string,
  turnNumber: number,
  turnColor: "B" | "W",
  maxCandidates: number,
  reportAs: "BLACK" | "SIDETOMOVE" | "WHITE" = "SIDETOMOVE",
): EnginePositionResult {
  const lines = rawText.split(/\r?\n/);
  // Keep the latest info snapshot line (GTP analyze emits progressive updates; handle "=id info move ...")
  let lastInfoLine = "";
  for (const line of lines) {
    const infoIdx = line.indexOf("info move ");
    if (infoIdx !== -1) {
      lastInfoLine = line.slice(infoIdx).trim();
    }
  }

  const parsed: NormalizedCandidate[] = [];
  if (lastInfoLine) {
    const chunks = lastInfoLine
      .split(/(?=info move )/)
      .filter((s) => s.trim().startsWith("info move "));
    for (const chunk of chunks) {
      const tokens = chunk.trim().split(/\s+/);
      let move = "";
      let visits = 0;
      let winrateRaw = 0.5;
      let scoreLead = 0;
      let prior: number | undefined;
      let order = parsed.length;
      const pv: string[] = [];
      let inPV = false;

      for (let i = 1; i < tokens.length; i++) {
        const tok = tokens[i];
        if (inPV) {
          pv.push(tok.toUpperCase());
          continue;
        }
        if (tok === "move" && i + 1 < tokens.length) {
          move = tokens[++i];
        } else if (tok === "visits" && i + 1 < tokens.length) {
          visits = parseInt(tokens[++i], 10) || 0;
        } else if (tok === "winrate" && i + 1 < tokens.length) {
          const rawStr = tokens[++i];
          const parsedVal = parseFloat(rawStr);
          // lz-analyze uses integer 0..10000 scale (no decimal point); kata-analyze uses float 0..1
          const isIntegerScale = !/[.eE]/.test(rawStr) && parsedVal >= 1;
          winrateRaw = isIntegerScale ? parsedVal / 10000 : parsedVal;
        } else if ((tok === "scoreLead" || tok === "scoreMean") && i + 1 < tokens.length) {
          scoreLead = parseFloat(tokens[++i]) || 0;
        } else if (tok === "prior" && i + 1 < tokens.length) {
          const rawStr = tokens[++i];
          const parsedVal = parseFloat(rawStr);
          const isIntegerScale = !/[.eE]/.test(rawStr) && parsedVal >= 1;
          prior = isIntegerScale ? parsedVal / 10000 : parsedVal;
        } else if (tok === "order" && i + 1 < tokens.length) {
          order = parseInt(tokens[++i], 10);
        } else if (tok === "pv") {
          inPV = true;
        }
      }

      if (!move) continue;
      const norm = normalizeToBlack(winrateRaw, scoreLead, turnColor, reportAs);
      parsed.push({
        move: move.toUpperCase() === "PASS" ? "pass" : move.toUpperCase(),
        winrate: norm.winrate,
        scoreLead: norm.scoreLead,
        loss: 0,
        visits,
        prior,
        rank: order + 1,
        pv,
      });
    }
  }

  parsed.sort((a, b) => a.rank - b.rank || b.visits - a.visits);
  parsed.forEach((c, idx) => (c.rank = idx + 1));

  const best = parsed[0];
  if (best) {
    for (const c of parsed) {
      const diff = turnColor === "B" ? best.scoreLead - c.scoreLead : c.scoreLead - best.scoreLead;
      c.loss = Math.max(0, Math.round(diff * 10) / 10);
    }
  }

  return {
    turnNumber,
    turnColor,
    winrate: best ? best.winrate : 50,
    scoreLead: best ? best.scoreLead : 0,
    visits: parsed.reduce((acc, c) => acc + c.visits, 0),
    candidates: parsed.slice(0, maxCandidates),
  };
}

/**
 * Builds the KataGUI (hauensteina/katago-server) response into a normalized result.
 */
export function parseKataGuiResponse(
  raw: any,
  turnNumber: number,
  turnColor: "B" | "W",
  maxCandidates: number,
): EnginePositionResult {
  if (raw?.error) {
    throw new Error(String(raw.error));
  }
  const winprob = typeof raw?.winprob === "number" ? raw.winprob : 0.5;
  const scoreLeadRaw = typeof raw?.scoreLead === "number" ? raw.scoreLead : 0;
  const rootNorm = normalizeToBlack(winprob, scoreLeadRaw, turnColor, "SIDETOMOVE");
  const rawMoves: any[] = Array.isArray(raw?.moves) ? raw.moves : [];
  const candidates: NormalizedCandidate[] = rawMoves.slice(0, maxCandidates).map((m, idx) => {
    const move = String(m.move || "").toUpperCase();
    return {
      move: move === "PASS" ? "pass" : move,
      winrate: rootNorm.winrate,
      scoreLead: rootNorm.scoreLead,
      loss: 0,
      visits: 0,
      prior: typeof m.prob === "number" ? m.prob : undefined,
      rank: idx + 1,
      pv: move && move !== "PASS" ? [move] : [],
    };
  });

  return {
    turnNumber,
    turnColor,
    winrate: rootNorm.winrate,
    scoreLead: rootNorm.scoreLead,
    visits: 0,
    candidates,
  };
}

function appendWsToken(urlStr: string, token?: string, queryParam: string = "token"): string {
  if (!token) return urlStr;
  try {
    const u = new URL(urlStr);
    u.searchParams.set(queryParam || "token", token);
    return u.toString();
  } catch {
    return urlStr;
  }
}

function buildKataGoQueryPayload(
  id: string,
  input: EngineGameInput,
  analyzeTurns: number[],
  visits: number,
  extra: EngineExtraConfig,
): Record<string, any> {
  const moves =
    extra.httpMovesFormat === "flat" ? input.moves.map(([, coord]) => coord) : input.moves;

  const query: Record<string, any> = {
    id,
    rules: extra.rules || "japanese",
    komi: input.komi,
    boardXSize: input.boardSize,
    boardYSize: input.boardSize,
    moves,
    analyzeTurns,
    maxVisits: visits,
  };
  if (input.initialStones.length > 0) {
    query.initialStones = input.initialStones;
  }
  if (input.initialPlayer) {
    query.initialPlayer = input.initialPlayer;
  }
  return query;
}

function buildHttpHeaders(profile: EngineProfile): Record<string, string> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  if (profile.auth_token) {
    headers["Authorization"] = `Bearer ${profile.auth_token}`;
  }
  return headers;
}

function parseHttpJsonOrNdjson(text: string): any[] {
  const trimmed = text.trim();
  if (!trimmed) return [];
  try {
    const parsed = JSON.parse(trimmed);
    return Array.isArray(parsed) ? parsed : [parsed];
  } catch {
    // Fallback to NDJSON (line-delimited JSON)
    const items: any[] = [];
    for (const line of trimmed.split(/\r?\n/)) {
      const l = line.trim();
      if (!l) continue;
      items.push(JSON.parse(l));
    }
    return items;
  }
}

async function analyzeWithKataGoWS(
  profile: EngineProfile,
  input: EngineGameInput,
  turns: number[],
  options: AnalyzeOptions,
): Promise<EnginePositionResult[]> {
  const extra = parseExtraConfig(profile.extra_config);
  const visits = options.visits || profile.default_visits || 200;
  const maxCandidates = options.maxCandidates || profile.max_candidates || 5;
  const wsUrl = appendWsToken(profile.endpoint_url, profile.auth_token, extra.wsTokenQueryParam);
  const queryId = `kifu-${Date.now()}`;
  const uniqueTurns = [...new Set(turns)];

  return new Promise((resolve, reject) => {
    const ws = new WebSocket(wsUrl);
    const results: EnginePositionResult[] = [];
    const seen = new Set<number>();
    let settled = false;
    let buffer = "";

    const connectTimer = setTimeout(() => {
      fail(new Error(`WebSocket接続タイムアウト (${profile.endpoint_url})`));
    }, 10000);

    const cleanup = () => {
      clearTimeout(connectTimer);
      options.signal?.removeEventListener("abort", onAbort);
      if (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING) {
        ws.close();
      }
    };

    const fail = (err: Error) => {
      if (settled) return;
      settled = true;
      cleanup();
      reject(err);
    };

    const finish = () => {
      if (settled) return;
      settled = true;
      cleanup();
      resolve(results.sort((a, b) => a.turnNumber - b.turnNumber));
    };

    const onAbort = () => {
      if (ws.readyState === WebSocket.OPEN) {
        try {
          ws.send(JSON.stringify({ id: `${queryId}-term`, action: "terminate_all" }) + "\n");
        } catch {
          // ignore
        }
      }
      fail(new DOMException("Analysis aborted", "AbortError"));
    };

    if (options.signal?.aborted) {
      onAbort();
      return;
    }
    options.signal?.addEventListener("abort", onAbort);

    ws.onopen = () => {
      clearTimeout(connectTimer);
      const query = buildKataGoQueryPayload(queryId, input, uniqueTurns, visits, {
        ...extra,
        httpMovesFormat: "pairs",
      });
      // Append trailing newline so line-oriented bridges like websocat flush to katago stdin
      ws.send(JSON.stringify(query) + "\n");
    };

    ws.onmessage = (event) => {
      buffer += String(event.data);
      const lines = buffer.split(/\r?\n/);
      buffer = lines.pop() ?? "";

      for (const line of lines) {
        processLine(line);
      }
      // Handle engines sending one complete JSON object per WebSocket frame without trailing newline.
      // Only clear buffer when JSON.parse succeeds so fragmented frames containing nested '}' are not dropped.
      const trimmedBuffer = buffer.trim();
      if (trimmedBuffer.startsWith("{") && trimmedBuffer.endsWith("}")) {
        try {
          const obj = JSON.parse(trimmedBuffer);
          buffer = "";
          processObject(obj, trimmedBuffer);
        } catch {
          // Incomplete JSON chunk; wait for subsequent WebSocket frames
        }
      }
    };

    const processObject = (obj: any, rawLine: string) => {
      try {
        if (obj.id && obj.id !== queryId) return;
        const norm = normalizeKataGoResponse(obj, input, maxCandidates, extra);
        if (!norm) return;
        if (!seen.has(norm.turnNumber)) {
          seen.add(norm.turnNumber);
          results.push(norm);
          options.onResult?.(norm, results.length, uniqueTurns.length);
        }
        if (seen.size >= uniqueTurns.length) {
          finish();
        }
      } catch (err: any) {
        if (err instanceof Error && rawLine.includes('"error"')) {
          fail(err);
        }
      }
    };

    const processLine = (rawLine: string) => {
      const trimmed = rawLine.trim();
      if (!trimmed) return;
      try {
        const obj = JSON.parse(trimmed);
        processObject(obj, trimmed);
      } catch {
        // Ignore non-JSON preamble/log lines
      }
    };

    ws.onerror = () => {
      fail(new Error(`WebSocket接続エラー: ${profile.endpoint_url}`));
    };

    ws.onclose = (ev) => {
      if (!settled) {
        if (seen.size >= uniqueTurns.length) {
          finish();
        } else {
          fail(
            new Error(
              `WebSocketが途中で閉じられました (${seen.size}/${uniqueTurns.length}局面完了, code: ${ev.code})`,
            ),
          );
        }
      }
    };
  });
}

class GtpWebSocketSession {
  private ws: WebSocket;
  private buffer = "";
  private waiter: ((text: string) => void) | null = null;
  private rejecter: ((err: Error) => void) | null = null;
  private nextId = 1;

  constructor(ws: WebSocket) {
    this.ws = ws;
    ws.onmessage = (event) => {
      const chunk = String(event.data).replace(/\r\n/g, "\n");
      this.buffer += chunk;
      this.flush();
    };
    ws.onerror = () => {
      if (this.rejecter) {
        const r = this.rejecter;
        this.waiter = null;
        this.rejecter = null;
        r(new Error("GTP WebSocket接続エラーが発生しました"));
      }
    };
    ws.onclose = () => {
      if (this.rejecter) {
        const r = this.rejecter;
        this.waiter = null;
        this.rejecter = null;
        r(new Error("GTP WebSocket接続が閉じられました"));
      }
    };
  }

  private flush() {
    if (!this.waiter) return;
    const sepIdx = this.buffer.indexOf("\n\n");
    if (sepIdx !== -1) {
      const block = this.buffer.slice(0, sepIdx);
      this.buffer = this.buffer.slice(sepIdx + 2);
      const w = this.waiter;
      this.waiter = null;
      this.rejecter = null;
      w(block);
    }
  }

  sendRaw(line: string) {
    this.ws.send(line);
  }

  async sendCommand(
    name: string,
    args: string[] = [],
    opts: { timeoutMs?: number; signal?: AbortSignal } = {},
  ): Promise<{ id: number | null; content: string; error: boolean }> {
    const id = this.nextId++;
    const cmdLine = GtpCommand.toString({ id, name, args });
    const timeoutMs = opts.timeoutMs ?? 15000;

    return new Promise((resolve, reject) => {
      if (opts.signal?.aborted) {
        reject(new DOMException("Analysis aborted", "AbortError"));
        return;
      }

      const cleanup = () => {
        clearTimeout(timer);
        opts.signal?.removeEventListener("abort", onAbort);
      };

      const timer = setTimeout(() => {
        this.waiter = null;
        this.rejecter = null;
        cleanup();
        reject(new Error(`GTPコマンド "${name}" がタイムアウトしました (${timeoutMs}ms)`));
      }, timeoutMs);

      const onAbort = () => {
        this.waiter = null;
        this.rejecter = null;
        cleanup();
        reject(new DOMException("Analysis aborted", "AbortError"));
      };

      opts.signal?.addEventListener("abort", onAbort, { once: true });

      this.waiter = (block) => {
        cleanup();
        // Parse header line using @sabaki/gtp/src/Response
        const parsed = GtpResponse.fromString(block);
        resolve(parsed);
      };
      this.rejecter = (err) => {
        cleanup();
        reject(err);
      };
      this.ws.send(cmdLine + "\n");
    });
  }

  async runAnalyze(
    cmdName: "kata-analyze" | "lz-analyze",
    turnColor: "B" | "W",
    durationMs: number,
    maxCandidates: number,
    signal?: AbortSignal,
  ): Promise<string> {
    const id = this.nextId++;
    const args =
      cmdName === "kata-analyze"
        ? [turnColor, "25", "maxmoves", String(maxCandidates)]
        : [turnColor, "25"];
    const cmdLine = GtpCommand.toString({ id, name: cmdName, args });

    return new Promise((resolve, reject) => {
      if (signal?.aborted) {
        reject(new DOMException("Analysis aborted", "AbortError"));
        return;
      }

      const stopTimer = setTimeout(() => {
        try {
          this.ws.send("\n");
        } catch {
          // ignore
        }
      }, durationMs);

      const hardTimer = setTimeout(() => {
        this.waiter = null;
        this.rejecter = null;
        signal?.removeEventListener("abort", onAbort);
        reject(new Error(`GTP分析コマンド "${cmdName}" の応答がタイムアウトしました`));
      }, durationMs + 10000);

      const cleanup = () => {
        clearTimeout(stopTimer);
        clearTimeout(hardTimer);
        signal?.removeEventListener("abort", onAbort);
      };

      const onAbort = () => {
        cleanup();
        this.waiter = null;
        this.rejecter = null;
        try {
          this.ws.send("\n");
        } catch {
          // ignore
        }
        reject(new DOMException("Analysis aborted", "AbortError"));
      };
      signal?.addEventListener("abort", onAbort, { once: true });

      this.waiter = (block) => {
        cleanup();
        const trimmed = block.trim();
        if (trimmed.startsWith("?")) {
          const parsedErr = GtpResponse.fromString(trimmed);
          reject(new Error(`GTPエラー (${cmdName}): ${parsedErr.content || trimmed}`));
          return;
        }
        resolve(block);
      };
      this.rejecter = (err) => {
        cleanup();
        reject(err);
      };
      this.ws.send(cmdLine + "\n");
    });
  }

  close() {
    if (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING) {
      this.ws.close();
    }
  }
}

function openWebSocket(url: string, timeoutMs: number = 10000): Promise<WebSocket> {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(url);
    const timer = setTimeout(() => {
      ws.close();
      reject(new Error(`WebSocket接続タイムアウト (${url})`));
    }, timeoutMs);
    ws.onopen = () => {
      clearTimeout(timer);
      resolve(ws);
    };
    ws.onerror = () => {
      clearTimeout(timer);
      reject(new Error(`WebSocket接続エラー (${url})`));
    };
  });
}

async function detectGtpAnalyzeCommand(
  session: GtpWebSocketSession,
  preferred: "auto" | "kata-analyze" | "lz-analyze" = "auto",
  signal?: AbortSignal,
): Promise<"kata-analyze" | "lz-analyze"> {
  if (preferred === "kata-analyze" || preferred === "lz-analyze") {
    return preferred;
  }
  const res = await session.sendCommand("list_commands", [], { signal });
  if (!res.error) {
    const cmds = res.content.split(/\s+/);
    if (cmds.includes("kata-analyze")) return "kata-analyze";
    if (cmds.includes("lz-analyze")) return "lz-analyze";
  }
  return "kata-analyze";
}

async function assertGtpOk(
  session: GtpWebSocketSession,
  name: string,
  args: string[] = [],
  signal?: AbortSignal,
): Promise<void> {
  const res = await session.sendCommand(name, args, { signal });
  if (res.error) {
    throw new Error(`GTPコマンド "${name} ${args.join(" ")}" が失敗しました: ${res.content}`);
  }
}

async function analyzeWithGtpWS(
  profile: EngineProfile,
  input: EngineGameInput,
  turns: number[],
  options: AnalyzeOptions,
): Promise<EnginePositionResult[]> {
  const extra = parseExtraConfig(profile.extra_config);
  const maxCandidates = options.maxCandidates || profile.max_candidates || 5;
  const durationMs = Math.max(500, Math.round((extra.gtpTimeSec || 2) * 1000));
  const wsUrl = appendWsToken(profile.endpoint_url, profile.auth_token, extra.wsTokenQueryParam);
  const ws = await openWebSocket(wsUrl);
  const session = new GtpWebSocketSession(ws);

  try {
    const analyzeCmd = await detectGtpAnalyzeCommand(session, extra.gtpCommand, options.signal);
    await assertGtpOk(session, "boardsize", [String(input.boardSize)], options.signal);
    await assertGtpOk(session, "clear_board", [], options.signal);
    await assertGtpOk(session, "komi", [String(input.komi)], options.signal);

    for (const [color, coord] of input.initialStones) {
      await assertGtpOk(session, "play", [color, coord], options.signal);
    }

    const sortedTurns = [...new Set(turns)].sort((a, b) => a - b);
    let played = 0;
    const results: EnginePositionResult[] = [];

    for (const turn of sortedTurns) {
      if (options.signal?.aborted) {
        throw new DOMException("Analysis aborted", "AbortError");
      }
      while (played < turn && played < input.moves.length) {
        const [c, v] = input.moves[played];
        await assertGtpOk(session, "play", [c, v], options.signal);
        played++;
      }
      const turnColor = getTurnColorAt(input, turn);
      const rawBlock = await session.runAnalyze(
        analyzeCmd,
        turnColor,
        durationMs,
        maxCandidates,
        options.signal,
      );
      const parsed = parseGtpAnalyzeInfoLines(
        rawBlock,
        turn,
        turnColor,
        maxCandidates,
        extra.reportWinratesAs || "SIDETOMOVE",
      );
      results.push(parsed);
      options.onResult?.(parsed, results.length, sortedTurns.length);
    }

    return results;
  } finally {
    session.close();
  }
}

async function analyzeWithKataGoHTTP(
  profile: EngineProfile,
  input: EngineGameInput,
  turns: number[],
  options: AnalyzeOptions,
): Promise<EnginePositionResult[]> {
  const extra = parseExtraConfig(profile.extra_config);
  const visits = options.visits || profile.default_visits || 200;
  const maxCandidates = options.maxCandidates || profile.max_candidates || 5;
  const headers = buildHttpHeaders(profile);
  const chunkSize = extra.httpMovesFormat === "flat" ? 1 : 10;
  const results: EnginePositionResult[] = [];

  for (let i = 0; i < turns.length; i += chunkSize) {
    if (options.signal?.aborted) {
      throw new DOMException("Analysis aborted", "AbortError");
    }
    const chunk = turns.slice(i, i + chunkSize);

    if (extra.httpMovesFormat === "flat") {
      // goban-app/katago-server analyzes final position of `moves`
      const turn = chunk[0];
      const subInput: EngineGameInput = { ...input, moves: input.moves.slice(0, turn) };
      const body = {
        moves: subInput.moves.map(([, c]) => c),
        komi: subInput.komi,
        rules: extra.rules || "japanese",
        boardXSize: subInput.boardSize,
        boardYSize: subInput.boardSize,
        initialStones: subInput.initialStones.length > 0 ? subInput.initialStones : undefined,
        initialPlayer: subInput.initialPlayer || undefined,
        maxVisits: visits,
      };
      const res = await fetch(profile.endpoint_url, {
        method: "POST",
        headers,
        body: JSON.stringify(body),
        signal: options.signal,
      });
      if (!res.ok) {
        throw new Error(`HTTP ${res.status}: ${await res.text().catch(() => res.statusText)}`);
      }
      const data = await res.json();
      const norm = normalizeKataGoResponse(
        { ...data, turnNumber: turn },
        input,
        maxCandidates,
        extra,
      );
      if (norm) {
        results.push(norm);
        options.onResult?.(norm, results.length, turns.length);
      }
    } else {
      const payload = buildKataGoQueryPayload(
        `kifu-${Date.now()}-${i}`,
        input,
        chunk,
        visits,
        extra,
      );
      const res = await fetch(profile.endpoint_url, {
        method: "POST",
        headers,
        body: JSON.stringify(payload),
        signal: options.signal,
      });
      if (!res.ok) {
        throw new Error(`HTTP ${res.status}: ${await res.text().catch(() => res.statusText)}`);
      }
      const items = parseHttpJsonOrNdjson(await res.text());
      for (const item of items) {
        const norm = normalizeKataGoResponse(item, input, maxCandidates, extra);
        if (norm) {
          results.push(norm);
          options.onResult?.(norm, results.length, turns.length);
        }
      }
    }
  }

  return results.sort((a, b) => a.turnNumber - b.turnNumber);
}

async function analyzeWithKataGuiHTTP(
  profile: EngineProfile,
  input: EngineGameInput,
  turns: number[],
  options: AnalyzeOptions,
): Promise<EnginePositionResult[]> {
  const maxCandidates = options.maxCandidates || profile.max_candidates || 5;
  const headers = buildHttpHeaders(profile);
  const results: EnginePositionResult[] = [];

  for (const turn of turns) {
    if (options.signal?.aborted) {
      throw new DOMException("Analysis aborted", "AbortError");
    }
    const movesFlat = input.moves.slice(0, turn).map(([, coord]) => coord);
    const res = await fetch(profile.endpoint_url, {
      method: "POST",
      headers,
      body: JSON.stringify({ board_size: input.boardSize, moves: movesFlat }),
      signal: options.signal,
    });
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}: ${await res.text().catch(() => res.statusText)}`);
    }
    const data = await res.json();
    const norm = parseKataGuiResponse(data, turn, getTurnColorAt(input, turn), maxCandidates);
    results.push(norm);
    options.onResult?.(norm, results.length, turns.length);
  }

  return results.sort((a, b) => a.turnNumber - b.turnNumber);
}

export async function analyzePositions(
  profile: EngineProfile,
  input: EngineGameInput,
  turns: number[],
  options: AnalyzeOptions = {},
): Promise<EnginePositionResult[]> {
  if (turns.length === 0) return [];
  switch (profile.engine_type) {
    case "katago_ws":
      return analyzeWithKataGoWS(profile, input, turns, options);
    case "gtp_ws":
      return analyzeWithGtpWS(profile, input, turns, options);
    case "katago_http":
      return analyzeWithKataGoHTTP(profile, input, turns, options);
    case "katagui_http":
      return analyzeWithKataGuiHTTP(profile, input, turns, options);
    default:
      throw new Error(`未対応のエンジン種別: ${profile.engine_type}`);
  }
}

export async function testEngineConnection(profile: EngineProfile): Promise<ConnectionTestResult> {
  const start = performance.now();
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 15000);

  try {
    if (profile.engine_type === "gtp_ws") {
      const extra = parseExtraConfig(profile.extra_config);
      const wsUrl = appendWsToken(
        profile.endpoint_url,
        profile.auth_token,
        extra.wsTokenQueryParam,
      );
      const ws = await openWebSocket(wsUrl, 10000);
      const session = new GtpWebSocketSession(ws);
      try {
        const nameRes = await session.sendCommand("name", [], {
          signal: controller.signal,
          timeoutMs: 10000,
        });
        if (nameRes.error) {
          throw new Error(`GTP name コマンド失敗: ${nameRes.content}`);
        }
        const verRes = await session.sendCommand("version", [], {
          signal: controller.signal,
          timeoutMs: 10000,
        });
        const cmdRes = await session.sendCommand("list_commands", [], {
          signal: controller.signal,
          timeoutMs: 10000,
        });
        const cmds = !cmdRes.error ? cmdRes.content.split(/\s+/) : [];
        const caps = ["kata-analyze", "lz-analyze"].filter((c) => cmds.includes(c));
        return {
          ok: true,
          latencyMs: Math.round(performance.now() - start),
          engineInfo: `${nameRes.content || "GTP Engine"} ${verRes.content || ""}`.trim(),
          capabilities: caps,
        };
      } finally {
        session.close();
      }
    }

    const dummyInput: EngineGameInput = {
      boardSize: 19,
      komi: 6.5,
      initialStones: [],
      initialPlayer: "B",
      moves: [["B", "Q16"]],
    };
    const res = await analyzePositions(profile, dummyInput, [1], {
      visits: 1,
      maxCandidates: 2,
      signal: controller.signal,
    });
    if (res.length === 0) {
      throw new Error("応答に分析データが含まれていません");
    }
    return {
      ok: true,
      latencyMs: Math.round(performance.now() - start),
      engineInfo: `接続成功 (最善候補: ${res[0].candidates[0]?.move || "-"}, 勝率 ${res[0].winrate.toFixed(1)}%)`,
    };
  } catch (err: any) {
    return {
      ok: false,
      latencyMs: Math.round(performance.now() - start),
      engineInfo: "",
      error: err?.message || "接続に失敗しました",
    };
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Converts analyzed position results into lightweight backend merge payloads.
 * For move N (N >= 1):
 *   - winrate / score_lead come from result[N] (position AFTER move N)
 *   - best_move / candidates / loss come from result[N - 1] (position BEFORE move N)
 */
export function buildMergePayloads(
  input: EngineGameInput,
  resultsMap: Map<number, EnginePositionResult>,
  targetMoves: number[],
): MoveAnalysisPayload[] {
  const payloads: MoveAnalysisPayload[] = [];
  const turnByIdx = input.turnByNodeIndex;

  for (const moveNumber of targetMoves) {
    const afterTurn = turnByIdx ? turnByIdx[moveNumber] : moveNumber;
    const beforeTurn = turnByIdx ? turnByIdx[moveNumber - 1] : moveNumber - 1;
    if (
      afterTurn === undefined ||
      beforeTurn === undefined ||
      afterTurn < 1 ||
      afterTurn > input.moves.length ||
      afterTurn === beforeTurn
    ) {
      continue;
    }
    const after = resultsMap.get(afterTurn);
    const before = resultsMap.get(beforeTurn);
    if (!after && !before) continue;

    const playedMove = input.moves[afterTurn - 1]; // [color, gtpCoord]
    const turnColor = playedMove[0];
    const playedCoord = playedMove[1].toUpperCase();

    const winrate = after ? after.winrate : before!.winrate;
    const scoreLead = after ? after.scoreLead : before!.scoreLead;
    const visits = after ? after.visits : before!.visits;

    let loss = 0;
    let playedRank: number | undefined;
    let playedPrior: number | undefined;
    let bestMove: string | undefined;
    let bestScoreLead: number | undefined;
    let candidates: MoveAnalysisPayload["candidates"] | undefined;

    if (before && before.candidates.length > 0) {
      const best = before.candidates[0];
      bestMove = best.move;
      bestScoreLead = best.scoreLead;
      const diff = turnColor === "B" ? best.scoreLead - scoreLead : scoreLead - best.scoreLead;
      loss = Math.max(0, Math.round(diff * 10) / 10);

      const matched = before.candidates.find((c) => c.move.toUpperCase() === playedCoord);
      if (matched) {
        playedRank = matched.rank;
        playedPrior = matched.prior;
        if (!after) {
          loss = matched.loss;
        }
      }

      candidates = before.candidates.map((c) => ({
        move: c.move,
        winrate: Math.round(c.winrate * 10) / 10,
        score_lead: Math.round(c.scoreLead * 10) / 10,
        loss: Math.round(c.loss * 10) / 10,
        visits: c.visits,
        prior: c.prior,
        rank: c.rank,
        pv: c.pv,
      }));
    }

    payloads.push({
      move_number: moveNumber,
      winrate: Math.round(winrate * 10) / 10,
      score_lead: Math.round(scoreLead * 10) / 10,
      loss,
      visits,
      played_rank: playedRank,
      played_prior: playedPrior,
      best_move: bestMove,
      best_score_lead:
        bestScoreLead !== undefined ? Math.round(bestScoreLead * 10) / 10 : undefined,
      turn_color: turnColor,
      candidates,
    });
  }

  return payloads;
}

export function buildNextMovePayload(
  moveNumber: number,
  result: EnginePositionResult,
): MoveAnalysisPayload {
  return {
    move_number: moveNumber,
    winrate: Math.round(result.winrate * 10) / 10,
    score_lead: Math.round(result.scoreLead * 10) / 10,
    loss: 0,
    visits: result.visits,
    turn_color: result.turnColor,
    next_move_only: true,
    candidates: result.candidates.map((c) => ({
      move: c.move,
      winrate: Math.round(c.winrate * 10) / 10,
      score_lead: Math.round(c.scoreLead * 10) / 10,
      loss: Math.round(c.loss * 10) / 10,
      visits: c.visits,
      prior: c.prior,
      rank: c.rank,
      pv: c.pv,
    })),
  };
}

function pvToVariation(
  pv: string[],
  turnColor: "B" | "W",
  boardSize: number,
): { x: number; y: number; color: number }[] {
  const out: { x: number; y: number; color: number }[] = [];
  let c = turnColor === "B" ? 1 : 2;
  for (const move of pv) {
    const pt = parseBoardCoords(move, boardSize);
    if (!pt) break;
    out.push({ x: pt.x, y: pt.y, color: c });
    c = c === 1 ? 2 : 1;
  }
  return out;
}

export function positionCandidatesToAI(
  result: EnginePositionResult,
  boardSize: number,
): AIAnalysisCandidate[] {
  const out: AIAnalysisCandidate[] = [];
  for (const c of result.candidates) {
    const pt = parseBoardCoords(c.move, boardSize);
    if (!pt) continue;
    const variation = pvToVariation(c.pv, result.turnColor, boardSize);
    out.push({
      move: c.move,
      x: pt.x,
      y: pt.y,
      winrate: c.winrate,
      scoreLead: c.scoreLead,
      loss: c.loss,
      visits: c.visits,
      rank: c.rank,
      isBest: c.rank === 1,
      variation: variation.length > 0 ? variation : undefined,
    });
  }
  return out;
}

export function buildInMemoryAIAnalysis(
  payload: MoveAnalysisPayload,
  engineLabel: string,
  boardSize: number,
  existing?: AIAnalysisMove | null,
): AIAnalysisMove {
  const turnColor = payload.turn_color || "B";
  const mappedCands: AIAnalysisCandidate[] = [];
  for (const c of payload.candidates || []) {
    const pt = parseBoardCoords(c.move, boardSize);
    if (!pt) continue;
    const variation = c.pv ? pvToVariation(c.pv, turnColor, boardSize) : undefined;
    mappedCands.push({
      move: c.move.toUpperCase(),
      x: pt.x,
      y: pt.y,
      winrate: c.winrate,
      scoreLead: c.score_lead,
      loss: c.loss,
      visits: c.visits,
      rank: c.rank,
      isBest: c.rank === 1,
      variation: variation && variation.length > 0 ? variation : undefined,
    });
  }

  if (payload.next_move_only) {
    return {
      winrate: existing?.winrate ?? payload.winrate,
      scoreLead: existing?.scoreLead ?? payload.score_lead,
      loss: existing?.loss ?? 0,
      isBest: existing?.isBest ?? true,
      bestMove: existing?.bestMove,
      bestMoveCoords: existing?.bestMoveCoords,
      variation: existing?.variation,
      rawComment: existing?.rawComment ?? "",
      rank: existing?.rank,
      visits: payload.visits,
      engineLabel,
      candidates: existing?.candidates,
      nextCandidates: mappedCands.length > 0 ? mappedCands : undefined,
    };
  }

  const bestMove = payload.best_move?.toUpperCase() || mappedCands[0]?.move;
  const bestMoveCoords = bestMove ? parseBoardCoords(bestMove, boardSize) || undefined : undefined;
  return {
    winrate: payload.winrate,
    scoreLead: payload.score_lead,
    loss: payload.loss,
    isBest: payload.loss === 0,
    bestMove,
    bestMoveCoords,
    variation: mappedCands[0]?.variation,
    rawComment: existing?.rawComment ?? "",
    rank: payload.played_rank,
    visits: payload.visits,
    engineLabel,
    candidates: mappedCands.length > 0 ? mappedCands : undefined,
    nextCandidates: existing?.nextCandidates,
  };
}
