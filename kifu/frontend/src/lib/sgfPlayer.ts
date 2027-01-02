import { createBoard, placeStone, sgfToCoords, coordsToSgf } from "./goEngine";
import { parseAIAnalysis, type AIAnalysisMove } from "./aiAnalysis";
import { parse as sabakiParse, stringify as sabakiStringify } from "@sabaki/sgf";
import GameTree from "@sabaki/immutable-gametree";

export type NodeId = number | string;

export interface SgfNode {
  id?: NodeId; // Added for @sabaki/immutable-gametree support
  properties: Record<string, string[]>;
  children: SgfNode[];
  parent: SgfNode | null;
  aiAnalysis?: AIAnalysisMove | null;
}

export interface HistoryEntry {
  board: number[][];
  lastMove: { x: number; y: number } | null;
  captives: { B: number; W: number };
  node: SgfNode | null;
}

interface SabakiParseNode {
  id?: NodeId;
  data?: Record<string, string[]>;
  children?: SabakiParseNode[];
  parentId?: NodeId | null;
}

interface SabakiRawNode {
  id: NodeId;
  data: Record<string, string[]>;
  children: SabakiRawNode[];
  parentId: NodeId | null;
}

const MAX_SGF_DEPTH = 64;

// Convert Sabaki's SGF Node to our internal SgfNode structure (with parent pointers)
function convertSabakiNode(
  sabakiNode: SabakiParseNode,
  parent: SgfNode | null = null,
  nodeMap?: Map<NodeId, SgfNode>,
  depth: number = 0,
): SgfNode {
  if (depth > MAX_SGF_DEPTH) {
    throw new Error(`SGF variation depth exceeds limit (${MAX_SGF_DEPTH})`);
  }
  const node: SgfNode = {
    id: sabakiNode.id,
    properties: sabakiNode.data || {},
    children: [],
    parent: parent,
  };

  if (nodeMap && sabakiNode.id !== undefined) {
    nodeMap.set(sabakiNode.id, node);
  }

  if (sabakiNode.children && sabakiNode.children.length > 0) {
    node.children = sabakiNode.children.map((child: SabakiParseNode) =>
      convertSabakiNode(child, node, nodeMap, depth + 1),
    );
  }

  return node;
}

// Convert our SgfNode back to Sabaki Sgf node structure for serialization
function convertToSabakiNode(
  node: SgfNode,
  idCounter = { val: 1 },
  depth: number = 0,
): SabakiRawNode {
  if (depth > MAX_SGF_DEPTH) {
    throw new Error(`SGF variation depth exceeds limit (${MAX_SGF_DEPTH})`);
  }
  const currentId = node.id !== undefined ? node.id : idCounter.val++;
  const sabakiNode: SabakiRawNode = {
    id: currentId,
    data: node.properties,
    parentId: node.parent?.id || null,
    children: [],
  };

  sabakiNode.children = node.children.map((child) => {
    const childNode = convertToSabakiNode(child, idCounter, depth + 1);
    childNode.parentId = currentId;
    return childNode;
  });

  return sabakiNode;
}

function getMaxNodeId(node: SabakiParseNode): number {
  let max = typeof node.id === "number" ? node.id : 0;
  if (node.children) {
    for (const child of node.children) {
      const childMax = getMaxNodeId(child);
      if (childMax > max) max = childMax;
    }
  }
  return max;
}

export function createGameTree(rootNode?: SabakiParseNode): GameTree {
  if (!rootNode) return new GameTree();
  let maxId = getMaxNodeId(rootNode);
  return new GameTree({
    root: rootNode as Parameters<typeof GameTree.prototype.mutate>[0] extends never ? any : any,
    getId: () => ++maxId,
  });
}

// Parse SGF string into a JS tree structure using @sabaki/sgf
export function parseSgf(sgfStr: string): SgfNode | null {
  sgfStr = sgfStr.trim();
  if (!sgfStr) return null;

  try {
    const rootNodes = sabakiParse(sgfStr);
    if (!rootNodes || rootNodes.length === 0) return null;

    // Build a GameTree with collision-free ID generator
    const tree = createGameTree(rootNodes[0]);
    return convertSabakiNode(tree.root);
  } catch (err) {
    console.error("Failed to parse SGF with @sabaki/sgf:", err);
    return null;
  }
}

// Generate an SGF string from a tree using @sabaki/sgf
export function stringifySgf(rootNode: SgfNode): string {
  try {
    const sabakiRoot = convertToSabakiNode(rootNode);
    return sabakiStringify([sabakiRoot]);
  } catch (err) {
    console.error("Failed to stringify SGF with @sabaki/sgf:", err);
    return "";
  }
}

// SgfPlayer class manages navigation and board state transitions using @sabaki/immutable-gametree
export class SgfPlayer {
  boardSize: number;
  root: SgfNode | null;
  history: HistoryEntry[];
  currentIndex: number;
  tree: GameTree;
  nodeMap: Map<NodeId, SgfNode>;

  constructor(sgfText: string, boardSize: number = 19) {
    this.boardSize = boardSize;
    this.nodeMap = new Map();

    const rootNodes = sabakiParse(sgfText.trim());
    if (rootNodes && rootNodes.length > 0) {
      this.tree = createGameTree(rootNodes[0]);
      this.root = convertSabakiNode(this.tree.root, null, this.nodeMap);
      this.attachAIAnalysis(this.root);
    } else {
      this.tree = createGameTree();
      this.root = null;
    }

    this.history = [];
    this.currentIndex = 0;
    this.initGame();
  }

  // Update GameTree state and rebuild the SgfNode tree while preserving runtime metadata and branching selection
  updateTree(newTree: GameTree, selectNodeId?: NodeId): void {
    const oldCurrentNode = this.getCurrentState()?.node;
    const oldCurrentId = oldCurrentNode ? oldCurrentNode.id : null;

    // Preserve runtime metadata (aiAnalysis, variation flags, reviewer metadata) across node reconstruction
    const preservedMeta = new Map<
      NodeId,
      {
        aiAnalysis?: AIAnalysisMove | null;
        is_variation?: boolean;
        reviewer_name?: string;
        review_id?: string;
      }
    >();
    this.nodeMap.forEach((n, id) => {
      const anyNode = n as any;
      if (
        n.aiAnalysis !== undefined ||
        anyNode.is_variation !== undefined ||
        anyNode.reviewer_name !== undefined ||
        anyNode.review_id !== undefined
      ) {
        preservedMeta.set(id, {
          aiAnalysis: n.aiAnalysis,
          is_variation: anyNode.is_variation,
          reviewer_name: anyNode.reviewer_name,
          review_id: anyNode.review_id,
        });
      }
    });

    this.tree = newTree;
    this.nodeMap.clear();
    this.root = convertSabakiNode(this.tree.root, null, this.nodeMap);

    // Restore runtime metadata first; only run attachAIAnalysis if not already preserved
    this.nodeMap.forEach((n, id) => {
      const meta = preservedMeta.get(id);
      if (!meta) return;
      if (meta.aiAnalysis !== undefined) n.aiAnalysis = meta.aiAnalysis;
      if (meta.is_variation !== undefined) (n as any).is_variation = meta.is_variation;
      if (meta.reviewer_name !== undefined) (n as any).reviewer_name = meta.reviewer_name;
      if (meta.review_id !== undefined) (n as any).review_id = meta.review_id;
    });
    if (this.root) {
      this.attachAIAnalysis(this.root);
    }

    const targetId = selectNodeId !== undefined ? selectNodeId : oldCurrentId;
    const targetNode =
      targetId !== null && targetId !== undefined ? this.nodeMap.get(targetId) : undefined;

    if (targetNode && this.root) {
      // Rebuild history along the exact path root -> targetNode so newly added variation branches are selected
      const path: SgfNode[] = [];
      let cur: SgfNode | null = targetNode;
      while (cur) {
        path.push(cur);
        cur = cur.parent;
      }
      path.reverse();

      const initialBoard = createBoard(this.boardSize);
      const captives = { B: 0, W: 0 };
      if (this.root.properties.AB) {
        for (const coord of this.root.properties.AB) {
          const { x, y, pass } = sgfToCoords(coord, this.boardSize);
          if (!pass && x !== undefined && y !== undefined) initialBoard[y][x] = 1;
        }
      }
      if (this.root.properties.AW) {
        for (const coord of this.root.properties.AW) {
          const { x, y, pass } = sgfToCoords(coord, this.boardSize);
          if (!pass && x !== undefined && y !== undefined) initialBoard[y][x] = 2;
        }
      }

      const rebuilt: HistoryEntry[] = [
        { board: initialBoard, lastMove: null, captives, node: path[0] },
      ];
      let valid = true;
      for (let i = 1; i < path.length; i++) {
        const nextState = this.calculateNextState(rebuilt[rebuilt.length - 1], path[i]);
        if (!nextState) {
          valid = false;
          break;
        }
        rebuilt.push(nextState);
      }

      if (valid) {
        this.history = rebuilt;
        this.currentIndex = rebuilt.length - 1;
        this.calculateMainPath();
        return;
      }
    }

    // Fallback: update references in existing history
    for (const entry of this.history) {
      if (entry.node && entry.node.id !== undefined) {
        const newNode = this.nodeMap.get(entry.node.id);
        if (newNode) {
          entry.node = newNode;
        }
      }
    }
    this.calculateMainPath();
  }

  attachAIAnalysis(node: SgfNode): void {
    if (node.aiAnalysis === undefined && node.properties.C && node.properties.C.length > 0) {
      const combinedComment = node.properties.C.join("\n");
      const ai = parseAIAnalysis(combinedComment, this.boardSize);
      if (ai) {
        node.aiAnalysis = ai;
      }
    }
    for (const child of node.children) {
      this.attachAIAnalysis(child);
    }
  }

  initGame(): void {
    const initialBoard = createBoard(this.boardSize);
    let board = initialBoard;
    const captives = { B: 0, W: 0 };

    if (this.root) {
      if (this.root.properties.AB) {
        for (const coord of this.root.properties.AB) {
          const { x, y, pass } = sgfToCoords(coord, this.boardSize);
          if (!pass && x !== undefined && y !== undefined) board[y][x] = 1;
        }
      }
      if (this.root.properties.AW) {
        for (const coord of this.root.properties.AW) {
          const { x, y, pass } = sgfToCoords(coord, this.boardSize);
          if (!pass && x !== undefined && y !== undefined) board[y][x] = 2;
        }
      }
    }

    this.history = [
      {
        board: board,
        lastMove: null,
        captives: captives,
        node: this.root,
      },
    ];
    this.currentIndex = 0;
    this.calculateMainPath();
  }

  calculateMainPath(): void {
    let current = this.history[this.currentIndex];
    let node = current.node;

    this.history = this.history.slice(0, this.currentIndex + 1);

    while (node && node.children.length > 0) {
      // On the main line, do not auto-promote variation nodes (e.g. AI variations appended to final move)
      const isCurrentVariation = Boolean((node as any).is_variation);
      const nextNode = isCurrentVariation
        ? node.children[0]
        : node.children.find((c) => !(c as any).is_variation);
      if (!nextNode) break;
      const nextState = this.calculateNextState(current, nextNode);
      if (!nextState) break;

      this.history.push(nextState);
      current = nextState;
      node = nextNode;
    }
  }

  calculateNextState(currentState: HistoryEntry, nextNode: SgfNode): HistoryEntry | null {
    let color = 0;
    let coordStr = "";

    if (nextNode.properties.B) {
      color = 1;
      coordStr = nextNode.properties.B[0];
    } else if (nextNode.properties.W) {
      color = 2;
      coordStr = nextNode.properties.W[0];
    }

    if (color === 0) {
      return {
        board: currentState.board,
        lastMove: currentState.lastMove,
        captives: { ...currentState.captives },
        node: nextNode,
      };
    }

    const { x, y, pass } = sgfToCoords(coordStr, this.boardSize);
    if (pass) {
      return {
        board: currentState.board,
        lastMove: null,
        captives: { ...currentState.captives },
        node: nextNode,
      };
    }

    if (x === undefined || y === undefined) {
      return null;
    }

    const res = placeStone(currentState.board, x, y, color, this.boardSize);
    if (!res.success || !res.board || res.captured === undefined) {
      console.warn("Invalid SGF move:", res.error, `at [${x}, ${y}]`);
      return {
        board: currentState.board,
        lastMove: { x, y },
        captives: { ...currentState.captives },
        node: nextNode,
      };
    }

    const newCaptives = { ...currentState.captives };
    if (color === 1) {
      newCaptives.W += res.captured;
    } else {
      newCaptives.B += res.captured;
    }

    return {
      board: res.board,
      lastMove: { x, y },
      captives: newCaptives,
      node: nextNode,
    };
  }

  getCurrentState(): HistoryEntry {
    return this.history[this.currentIndex];
  }

  stepForward(): boolean {
    if (this.currentIndex < this.history.length - 1) {
      this.currentIndex++;
      return true;
    }
    return false;
  }

  stepBackward(): boolean {
    if (this.currentIndex > 0) {
      this.currentIndex--;
      return true;
    }
    return false;
  }

  goTo(index: number): boolean {
    if (index >= 0 && index < this.history.length) {
      this.currentIndex = index;
      return true;
    }
    return false;
  }

  getAlternativeBranches(): SgfNode[] {
    const currentState = this.getCurrentState();
    const node = currentState.node;
    if (!node || !node.parent) return [];
    return node.parent.children.filter((child) => child !== node);
  }

  selectBranch(branchIndex: number): boolean {
    const currentState = this.getCurrentState();
    if (!currentState.node) return false;
    const parentNode = currentState.node.parent;
    if (!parentNode || branchIndex < 0 || branchIndex >= parentNode.children.length) return false;

    this.stepBackward();
    const prevAppState = this.getCurrentState();

    const targetNode = parentNode.children[branchIndex];
    const nextState = this.calculateNextState(prevAppState, targetNode);
    if (!nextState) return false;

    this.history = this.history.slice(0, this.currentIndex + 1);
    this.history.push(nextState);
    this.currentIndex++;
    this.calculateMainPath();

    return true;
  }

  addMove(
    x: number,
    y: number,
    color: number,
  ): { success: boolean; isNew?: boolean; node?: SgfNode; error?: string } {
    const currentState = this.getCurrentState();
    const currentNode = currentState.node;

    if (!currentNode) {
      return { success: false, error: "No active node to play on" };
    }

    const coordStr = coordsToSgf(x, y);
    const key = color === 1 ? "B" : "W";

    const existingChild = currentNode.children.find((child) => {
      return child.properties[key] && child.properties[key][0] === coordStr;
    });

    if (existingChild) {
      const idx = this.history.findIndex((h) => h.node && h.node.id === existingChild.id);
      if (idx !== -1) {
        this.currentIndex = idx;
      } else {
        const nextState = this.calculateNextState(currentState, existingChild);
        if (nextState) {
          this.history = this.history.slice(0, this.currentIndex + 1);
          this.history.push(nextState);
          this.currentIndex++;
          this.calculateMainPath();
        }
      }
      return { success: true, isNew: false };
    }

    const res = placeStone(currentState.board, x, y, color, this.boardSize);
    if (!res.success || !res.board || res.captured === undefined) {
      return { success: false, error: res.error };
    }

    let newNodeId: NodeId | null = null;
    const newTree = this.tree.mutate((draft) => {
      newNodeId = draft.appendNode(currentNode.id, {
        [key]: [coordStr],
      });
    });

    this.updateTree(newTree, newNodeId ?? undefined);

    const newNode = newNodeId !== null ? this.nodeMap.get(newNodeId) : undefined;
    return { success: true, isNew: true, node: newNode };
  }

  addComment(reviewerName: string, commentText: string): boolean {
    const currentState = this.getCurrentState();
    const node = currentState.node;
    if (!node || node.id === undefined) return false;

    const commentVal = `${reviewerName}: ${commentText}`;

    const newTree = this.tree.mutate((draft) => {
      const draftNode = draft.get(node.id);
      if (draftNode) {
        draftNode.data["C"] = [commentVal];
      }
    });

    this.updateTree(newTree);
    return true;
  }

  getComment(): { author: string; text: string } | null {
    const currentState = this.getCurrentState();
    const node = currentState.node;
    if (!node || !node.properties["C"]) return null;

    const rawComment = node.properties["C"][0];
    const colonIndex = rawComment.indexOf(":");
    if (colonIndex !== -1) {
      return {
        author: rawComment.substring(0, colonIndex).trim(),
        text: rawComment.substring(colonIndex + 1).trim(),
      };
    }
    return {
      author: "Unknown",
      text: rawComment,
    };
  }

  getSgfString(): string {
    try {
      return sabakiStringify([this.tree.root]);
    } catch (err) {
      console.error("Failed to stringify GameTree:", err);
      return "";
    }
  }

  // Export current path as a new SGF string (only includes the moves played in the current history path)
  exportCurrentPathAsSgf(): string {
    if (this.history.length === 0) return "";

    const origRoot = this.root;
    const rootProperties = origRoot ? { ...origRoot.properties } : {};

    // Remove the play properties from the root to make it clean,
    // but keep initial setups (like AW, AB, SZ, KM, etc.)
    delete rootProperties.B;
    delete rootProperties.W;

    const newTree = new GameTree({
      root: {
        id: 1,
        data: rootProperties,
        parentId: null,
        children: [],
      },
    });

    let currentId = 1;
    const finalTree = newTree.mutate((draft) => {
      for (let i = 1; i <= this.currentIndex; i++) {
        const entry = this.history[i];
        if (!entry.node) continue;

        const nodeProperties: Record<string, string[]> = {};
        if (entry.node.properties.B) {
          nodeProperties.B = [...entry.node.properties.B];
        } else if (entry.node.properties.W) {
          nodeProperties.W = [...entry.node.properties.W];
        }

        if (entry.node.properties.C) {
          nodeProperties.C = [...entry.node.properties.C];
        }

        const nextId = draft.appendNode(currentId, nodeProperties);
        currentId = nextId;
      }
    });

    try {
      return sabakiStringify([finalTree.root]);
    } catch (err) {
      console.error("Failed to stringify current path GameTree:", err);
      return "";
    }
  }
}
