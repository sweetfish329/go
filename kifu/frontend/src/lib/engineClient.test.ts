import { describe, it, expect } from "bun:test";
import {
  analyzePositions,
  buildEngineGameInput,
  buildMergePayloads,
  parseGtpAnalyzeInfoLines,
  parseKataGuiResponse,
  type EnginePositionResult,
  type EngineProfile,
} from "./engineClient";
import type { SgfNode } from "./sgfPlayer";

describe("engineClient", () => {
  describe("buildEngineGameInput", () => {
    it("extracts compressed handicap stones, moves, and passes using @sabaki/sgf & @sabaki/go-board", () => {
      const root: SgfNode = {
        properties: { SZ: ["19"], AB: ["dp:dd"], KM: ["0.5"] },
        children: [],
        parent: null,
      };
      const m1: SgfNode = { properties: { W: ["pd"] }, children: [], parent: root };
      const m2: SgfNode = { properties: { B: ["tt"] }, children: [], parent: m1 };

      const input = buildEngineGameInput([root, m1, m2], 19, 0.5);
      expect(input.boardSize).toBe(19);
      expect(input.komi).toBe(0.5);
      expect(input.initialStones.length).toBeGreaterThan(1);
      expect(input.initialStones[0][0]).toBe("B");
      expect(input.moves).toEqual([
        ["W", "Q16"],
        ["B", "pass"],
      ]);
    });
  });

  describe("parseGtpAnalyzeInfoLines", () => {
    it("parses kata-analyze float winrate and scoreLead", () => {
      const raw = [
        "info move Q16 visits 100 winrate 0.55 scoreLead 1.4 order 0 pv Q16 D16",
        "info move Q16 visits 200 winrate 0.52 scoreLead 0.8 order 0 pv Q16 D16 Q4 info move D4 visits 80 winrate 0.49 scoreLead -0.2 order 1 pv D4 Q16",
      ].join("\n");

      const res = parseGtpAnalyzeInfoLines(raw, 2, "B", 5, "SIDETOMOVE");
      expect(res.candidates).toHaveLength(2);
      expect(res.candidates[0].move).toBe("Q16");
      expect(res.candidates[0].winrate).toBeCloseTo(52, 1);
      expect(res.candidates[0].scoreLead).toBeCloseTo(0.8, 1);
      expect(res.candidates[0].loss).toBe(0);
      expect(res.candidates[0].pv).toEqual(["Q16", "D16", "Q4"]);
      expect(res.candidates[1].move).toBe("D4");
      expect(res.candidates[1].loss).toBeCloseTo(1.0, 1);
    });

    it("parses lz-analyze 0..10000 integer winrate scale (including 1) and GTP header prefix", () => {
      const raw =
        "=5 info move R16 visits 150 winrate 6200 prior 1 order 0 pv R16 D4 info move Q16 visits 10 winrate 1 order 1 pv Q16";
      const res = parseGtpAnalyzeInfoLines(raw, 3, "W", 5, "SIDETOMOVE");
      expect(res.candidates[0].winrate).toBeCloseTo(38, 1); // White 62% -> Black 38%
      expect(res.candidates[0].prior).toBeCloseTo(0.0001, 6);
      expect(res.candidates[1].winrate).toBeCloseTo(99.99, 2); // White 0.01% -> Black 99.99%
    });
  });

  describe("parseKataGuiResponse", () => {
    it("normalizes hauensteina/katago-server response", () => {
      const res = parseKataGuiResponse(
        {
          moves: [
            { move: "c3", prob: 0.45 },
            { move: "q3", prob: 0.25 },
          ],
          winprob: 0.6,
          scoreLead: 2.5,
        },
        1,
        "W",
        5,
      );
      expect(res.winrate).toBeCloseTo(40, 1);
      expect(res.scoreLead).toBeCloseTo(-2.5, 1);
      expect(res.candidates[0].move).toBe("C3");
    });

    it("throws when KataGUI returns an error field", () => {
      expect(() => parseKataGuiResponse({ error: "model busy" }, 1, "B", 5)).toThrow(/model busy/);
    });
  });

  describe("buildMergePayloads", () => {
    it("computes loss and attaches prior candidates to move_number", () => {
      const input = {
        boardSize: 19,
        komi: 6.5,
        initialStones: [] as ["B" | "W", string][],
        initialPlayer: "B" as const,
        moves: [["B", "D16"]] as ["B" | "W", string][],
      };
      const map = new Map<number, EnginePositionResult>();
      map.set(0, {
        turnNumber: 0,
        turnColor: "B",
        winrate: 53,
        scoreLead: 1.0,
        visits: 200,
        candidates: [
          {
            move: "Q16",
            winrate: 53,
            scoreLead: 1.0,
            loss: 0,
            visits: 120,
            rank: 1,
            pv: ["Q16", "D4"],
          },
          {
            move: "D16",
            winrate: 50,
            scoreLead: 0.0,
            loss: 1.0,
            visits: 80,
            rank: 2,
            pv: ["D16", "Q4"],
          },
        ],
      });
      map.set(1, {
        turnNumber: 1,
        turnColor: "W",
        winrate: 49.5,
        scoreLead: -0.2,
        visits: 200,
        candidates: [],
      });

      const payloads = buildMergePayloads(input, map, [1]);
      expect(payloads).toHaveLength(1);
      expect(payloads[0].move_number).toBe(1);
      expect(payloads[0].winrate).toBe(49.5);
      expect(payloads[0].best_move).toBe("Q16");
      expect(payloads[0].played_rank).toBe(2);
      expect(payloads[0].loss).toBeCloseTo(1.2, 1);
      expect(payloads[0].candidates).toHaveLength(2);
    });

    it("keeps move alignment when non-move comment nodes exist on main line", () => {
      const root: SgfNode = { properties: { SZ: ["19"] }, children: [], parent: null };
      const commentOnly: SgfNode = { properties: { C: ["序盤メモ"] }, children: [], parent: root };
      const m1: SgfNode = { properties: { B: ["pd"] }, children: [], parent: commentOnly };

      const input = buildEngineGameInput([root, commentOnly, m1], 19, 6.5);
      expect(input.moves).toEqual([["B", "Q16"]]);
      expect(input.turnByNodeIndex).toEqual([0, 0, 1]);

      const map = new Map<number, EnginePositionResult>();
      map.set(0, {
        turnNumber: 0,
        turnColor: "B",
        winrate: 51,
        scoreLead: 0.3,
        visits: 50,
        candidates: [],
      });
      map.set(1, {
        turnNumber: 1,
        turnColor: "W",
        winrate: 52,
        scoreLead: 0.6,
        visits: 50,
        candidates: [],
      });

      const payloads = buildMergePayloads(input, map, [1, 2]);
      expect(payloads).toHaveLength(1);
      expect(payloads[0].move_number).toBe(2);
      expect(payloads[0].winrate).toBe(52);
    });
  });

  describe("WebSocket edge cases", () => {
    it("handles fragmented katago_ws JSON frames containing nested braces", async () => {
      const OrigWS = globalThis.WebSocket;
      class MockWS {
        static OPEN = 1;
        static CONNECTING = 0;
        readyState = 1;
        onopen: (() => void) | null = null;
        onmessage: ((ev: { data: string }) => void) | null = null;
        onerror: (() => void) | null = null;
        onclose: ((ev: { code: number }) => void) | null = null;
        constructor() {
          queueMicrotask(() => this.onopen?.());
        }
        send(raw: string) {
          const req = JSON.parse(raw);
          const full = JSON.stringify({
            id: req.id,
            turnNumber: 1,
            rootInfo: { currentPlayer: "W", winrate: 0.48, scoreLead: -0.4, visits: 50 },
            moveInfos: [
              { move: "D16", order: 0, visits: 50, winrate: 0.48, scoreLead: -0.4, pv: ["D16"] },
            ],
          });
          // Split right after a nested '}' to ensure buffer isn't prematurely cleared
          const splitAt = full.indexOf("}") + 1;
          queueMicrotask(() => this.onmessage?.({ data: full.slice(0, splitAt) }));
          queueMicrotask(() => this.onmessage?.({ data: full.slice(splitAt) }));
        }
        close() {
          this.readyState = 3;
          this.onclose?.({ code: 1000 });
        }
      }
      (globalThis as any).WebSocket = MockWS;
      try {
        const profile: EngineProfile = {
          id: "t1",
          name: "Test WS",
          engine_type: "katago_ws",
          endpoint_url: "ws://127.0.0.1:9999",
          default_visits: 50,
          max_candidates: 3,
          extra_config: "{}",
          is_default: true,
        };
        const input = {
          boardSize: 19,
          komi: 6.5,
          initialStones: [] as ["B" | "W", string][],
          initialPlayer: "B" as const,
          moves: [["B", "Q16"]] as ["B" | "W", string][],
        };
        const results = await analyzePositions(profile, input, [1], { visits: 50 });
        expect(results).toHaveLength(1);
        expect(results[0].turnNumber).toBe(1);
        expect(results[0].candidates[0].move).toBe("D16");
      } finally {
        globalThis.WebSocket = OrigWS;
      }
    });

    it("rejects when katago_ws closes prematurely before all turns arrive", async () => {
      const OrigWS = globalThis.WebSocket;
      class MockWS {
        static OPEN = 1;
        static CONNECTING = 0;
        readyState = 1;
        onopen: (() => void) | null = null;
        onmessage: ((ev: { data: string }) => void) | null = null;
        onerror: (() => void) | null = null;
        onclose: ((ev: { code: number }) => void) | null = null;
        constructor() {
          queueMicrotask(() => this.onopen?.());
        }
        send(raw: string) {
          const req = JSON.parse(raw);
          queueMicrotask(() => {
            this.onmessage?.({
              data:
                JSON.stringify({
                  id: req.id,
                  turnNumber: 0,
                  rootInfo: { currentPlayer: "B", winrate: 0.5, scoreLead: 0, visits: 10 },
                  moveInfos: [],
                }) + "\n",
            });
            this.readyState = 3;
            this.onclose?.({ code: 1006 });
          });
        }
        close() {
          this.readyState = 3;
        }
      }
      (globalThis as any).WebSocket = MockWS;
      try {
        const profile: EngineProfile = {
          id: "t2",
          name: "Test WS",
          engine_type: "katago_ws",
          endpoint_url: "ws://127.0.0.1:9999",
          default_visits: 10,
          max_candidates: 3,
          extra_config: "{}",
          is_default: true,
        };
        const input = {
          boardSize: 19,
          komi: 6.5,
          initialStones: [] as ["B" | "W", string][],
          initialPlayer: "B" as const,
          moves: [["B", "Q16"]] as ["B" | "W", string][],
        };
        await expect(analyzePositions(profile, input, [0, 1])).rejects.toThrow(
          /途中で閉じられました/,
        );
      } finally {
        globalThis.WebSocket = OrigWS;
      }
    });

    it("rejects when gtp_ws returns an error response for play", async () => {
      const OrigWS = globalThis.WebSocket;
      class MockWS {
        static OPEN = 1;
        static CONNECTING = 0;
        readyState = 1;
        onopen: (() => void) | null = null;
        onmessage: ((ev: { data: string }) => void) | null = null;
        onerror: (() => void) | null = null;
        onclose: ((ev: { code: number }) => void) | null = null;
        constructor() {
          queueMicrotask(() => this.onopen?.());
        }
        send(line: string) {
          const match = line.match(/^(\d+)\s+(\S+)/);
          const id = match ? match[1] : "";
          const cmd = match ? match[2] : "";
          queueMicrotask(() => {
            if (cmd === "list_commands") {
              this.onmessage?.({ data: `=${id} kata-analyze\n\n` });
            } else if (cmd === "play") {
              this.onmessage?.({ data: `?${id} illegal move\n\n` });
            } else {
              this.onmessage?.({ data: `=${id}\n\n` });
            }
          });
        }
        close() {
          this.readyState = 3;
        }
      }
      (globalThis as any).WebSocket = MockWS;
      try {
        const profile: EngineProfile = {
          id: "t3",
          name: "Test GTP",
          engine_type: "gtp_ws",
          endpoint_url: "ws://127.0.0.1:9999",
          default_visits: 10,
          max_candidates: 3,
          extra_config: "{}",
          is_default: true,
        };
        const input = {
          boardSize: 19,
          komi: 6.5,
          initialStones: [] as ["B" | "W", string][],
          initialPlayer: "B" as const,
          moves: [["B", "Q16"]] as ["B" | "W", string][],
        };
        await expect(analyzePositions(profile, input, [1])).rejects.toThrow(/play B Q16/);
      } finally {
        globalThis.WebSocket = OrigWS;
      }
    });

    it("appends trailing newline for katago_ws queries and deduplicates turns", async () => {
      const OrigWS = globalThis.WebSocket;
      const sentMessages: string[] = [];
      class MockWS {
        static OPEN = 1;
        static CONNECTING = 0;
        readyState = 1;
        onopen: (() => void) | null = null;
        onmessage: ((ev: { data: string }) => void) | null = null;
        onerror: (() => void) | null = null;
        onclose: ((ev: { code: number }) => void) | null = null;
        constructor() {
          queueMicrotask(() => this.onopen?.());
        }
        send(raw: string) {
          sentMessages.push(raw);
          const req = JSON.parse(raw);
          queueMicrotask(() => {
            this.onmessage?.({
              data:
                JSON.stringify({
                  id: req.id,
                  turnNumber: 1,
                  rootInfo: { currentPlayer: "W", winrate: 0.5, scoreLead: 0, visits: 10 },
                  moveInfos: [],
                }) + "\n",
            });
          });
        }
        close() {
          this.readyState = 3;
          this.onclose?.({ code: 1000 });
        }
      }
      (globalThis as any).WebSocket = MockWS;
      try {
        const profile: EngineProfile = {
          id: "t4",
          name: "Test WS Newline",
          engine_type: "katago_ws",
          endpoint_url: "ws://127.0.0.1:9999",
          default_visits: 10,
          max_candidates: 3,
          extra_config: "{}",
          is_default: true,
        };
        const input = {
          boardSize: 19,
          komi: 6.5,
          initialStones: [] as ["B" | "W", string][],
          initialPlayer: "B" as const,
          moves: [["B", "Q16"]] as ["B" | "W", string][],
        };
        const results = await analyzePositions(profile, input, [1, 1], { visits: 10 });
        expect(results).toHaveLength(1);
        expect(sentMessages).toHaveLength(1);
        expect(sentMessages[0].endsWith("\n")).toBe(true);
        const parsed = JSON.parse(sentMessages[0]);
        expect(parsed.analyzeTurns).toEqual([1]);
      } finally {
        globalThis.WebSocket = OrigWS;
      }
    });

    it("ignores isDuringSearch and noResults intermediate katago_ws responses", async () => {
      const OrigWS = globalThis.WebSocket;
      class MockWS {
        static OPEN = 1;
        static CONNECTING = 0;
        readyState = 1;
        onopen: (() => void) | null = null;
        onmessage: ((ev: { data: string }) => void) | null = null;
        onerror: (() => void) | null = null;
        onclose: ((ev: { code: number }) => void) | null = null;
        constructor() {
          queueMicrotask(() => this.onopen?.());
        }
        send(raw: string) {
          const req = JSON.parse(raw);
          queueMicrotask(() => {
            this.onmessage?.({
              data:
                JSON.stringify({
                  id: req.id,
                  turnNumber: 1,
                  isDuringSearch: true,
                  rootInfo: { currentPlayer: "W", winrate: 0.1, scoreLead: -9, visits: 5 },
                  moveInfos: [],
                }) + "\n",
            });
            this.onmessage?.({
              data:
                JSON.stringify({
                  id: req.id,
                  turnNumber: 1,
                  noResults: true,
                }) + "\n",
            });
            this.onmessage?.({
              data:
                JSON.stringify({
                  id: req.id,
                  turnNumber: 1,
                  rootInfo: { currentPlayer: "W", winrate: 0.55, scoreLead: 1.2, visits: 100 },
                  moveInfos: [
                    {
                      move: "D16",
                      order: 0,
                      visits: 100,
                      winrate: 0.55,
                      scoreLead: 1.2,
                      pv: ["D16"],
                    },
                  ],
                }) + "\n",
            });
          });
        }
        close() {
          this.readyState = 3;
          this.onclose?.({ code: 1000 });
        }
      }
      (globalThis as any).WebSocket = MockWS;
      try {
        const profile: EngineProfile = {
          id: "t5",
          name: "Test WS Final",
          engine_type: "katago_ws",
          endpoint_url: "ws://127.0.0.1:9999",
          default_visits: 100,
          max_candidates: 3,
          extra_config: "{}",
          is_default: true,
        };
        const input = {
          boardSize: 19,
          komi: 6.5,
          initialStones: [] as ["B" | "W", string][],
          initialPlayer: "B" as const,
          moves: [["B", "Q16"]] as ["B" | "W", string][],
        };
        const results = await analyzePositions(profile, input, [1], { visits: 100 });
        expect(results).toHaveLength(1);
        expect(results[0].visits).toBe(100);
        // Default perspective for KataGo Analysis is BLACK
        expect(results[0].winrate).toBeCloseTo(55, 1);
      } finally {
        globalThis.WebSocket = OrigWS;
      }
    });
  });
});
