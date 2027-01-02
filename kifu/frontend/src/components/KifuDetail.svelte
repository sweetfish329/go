<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import Board from './Board.svelte';
  import ShareDialog from './ShareDialog.svelte';
  import GameInfoEditModal from './GameInfoEditModal.svelte';
  import EngineSettingsModal from './EngineSettingsModal.svelte';
  import { SgfPlayer, stringifySgf } from '../lib/sgfPlayer';
  import type { SgfNode } from '../lib/sgfPlayer';
  import { auth } from '../lib/auth.svelte';
  import { coordsToBoard, splitHumanAndAIComments } from '../lib/aiAnalysis';
  import { sgfToCoords, getInfluenceMap, getDeadStones } from '../lib/goEngine';
  import {
    analyzePositions,
    buildEngineGameInput,
    buildInMemoryAIAnalysis,
    buildMergePayloads,
    buildNextMovePayload,
    positionCandidatesToAI,
    type EnginePositionResult,
    type EngineProfile,
    type MoveAnalysisPayload
  } from '../lib/engineClient';

  let {
    kifuId = "",
    shareToken = "",
    userId = "",
    engineProfilesVersion = 0,
    onBack = () => {}
  } = $props<{
    kifuId?: string;
    shareToken?: string;
    userId?: string;
    engineProfilesVersion?: number;
    onBack?: () => void;
  }>();

  let showShareDialog = $state(false);
  let showEditMetadataModal = $state(false);
  let showEngineSettingsModal = $state(false);

  // User AI engine profiles & analysis runner state
  let engineProfiles = $state.raw<EngineProfile[]>([]);
  let selectedEngineId = $state("");
  let analysisVisitsOverride = $state<number>(200);
  let isAnalyzing = $state(false);
  let analysisProgress = $state({ done: 0, total: 0, label: "" });
  let analysisError = $state<string | null>(null);
  let analysisAbortController = $state<AbortController | null>(null);
  let showFullAnalysisOptions = $state(false);
  let fullRangeStart = $state(1);
  let fullRangeEnd = $state(0);
  let fullRangeStep = $state(1);
  let skipAnalyzedMoves = $state(true);
  // Session-only analysis candidates for variation branch positions (not persisted to main-line SGF)
  let variationAnalysisCandidates = new Map<string, any[]>();

  interface KifuDetailData {
    id: string;
    title: string;
    sgf_data: string;
    handicap: number;
    komi: number;
    black_player?: string;
    black_rank?: string;
    white_player?: string;
    white_rank?: string;
    result?: string;
    game_date?: string;
    share_token?: string;
    share_expires_at?: string;
    uploaded_by?: string;
    is_private?: boolean;
  }

  interface ReviewItem {
    id: string;
    move_number: number;
    reviewer_name: string;
    comment: string;
    variations?: string;
  }

  interface CommentItem {
    author: string;
    text: string;
    reviewId?: string;
    reviewerName?: string;
    isFromVariationRoot?: boolean;
    isAI?: boolean;
  }

  interface BranchItem {
    label: string;
    node: SgfNode;
    originalIndex: number;
  }

  let kifu = $state.raw<KifuDetailData | null>(null);
  $effect(() => {
    if (kifu) {
      const parts: string[] = [];
      if (kifu.title) {
        parts.push(kifu.title);
      }
      if (kifu.black_player && kifu.white_player) {
        parts.push(`${kifu.black_player} vs ${kifu.white_player}`);
      }
      parts.push("kifu_store");
      document.title = parts.join(" | ");
    } else {
      document.title = "棋譜詳細 | kifu_store";
    }
  });
  let loading = $state(true);
  let error = $state<string | null>(null);

  // Player state
  let player = $state.raw<SgfPlayer | null>(null);
  let boardState = $state.raw<number[][]>([]);
  let lastMove = $state<{ x: number; y: number } | null>(null);
  let captives = $state({ B: 0, W: 0 });
  let currentIndex = $state(0);
  let maxIndex = $state(0);
  let comments = $state.raw<CommentItem[]>([]); // Comments at current move
  let alternativeBranches = $state.raw<BranchItem[]>([]); // Sibling nodes (alternative moves)

  // AI analysis state
  let showAiAnalysis = $state(true);
  let hasAiAnalysis = $state(false);
  let aiCandidates = $state.raw<any[]>([]);
  let aiPreviewStones = $state.raw<any[]>([]);
  let activeHoveredCandidate = $state<any | null>(null);
  let graphMode = $state<'winrate' | 'score'>('winrate');
  let graphHoverIndex = $state<number | null>(null);
  let aiData = $state<{ moveNumber: number; winrate: number; scoreLead: number }[]>([]);

  const isMobileDevice = $derived(typeof window !== 'undefined' && 
    (/Android|webOS|iPhone|iPad|iPod|BlackBerry|IEMobile|Opera Mini/i.test(navigator.userAgent) ||
     window.innerWidth < 768 || 
     window.matchMedia('(pointer: coarse)').matches));



  // Autoplay state
  let autoplayInterval = $state<any>(null);
  let isAutoplay = $state(false);
  let autoplaySpeed = $state(2000); // ms

  // Review mode state
  let reviewMode = $state(false);
  let reviewerName = $state("");
  let reviewComment = $state("");
  let isAddingReview = $state(false);
  let reviewList = $state.raw<ReviewItem[]>([]); // Review items fetched from database
  let isViewingVariation = $state(false);
  let activeReviewer = $state("");
  let isGameInfoExpanded = $state(false);
  let editingReviewId = $state<string | null>(null);

  // For board config
  let boardSize = $state(19);
  let currentTurn = $state(1); // 1: Black, 2: White (used for review mode placing stones)

  // Sabaki features state
  let showInfluenceMap = $state(false);
  let showDeadStones = $state(false);

  const influenceMap = $derived(
    showInfluenceMap && boardState.length > 0
      ? getInfluenceMap(boardState, boardSize)
      : []
  );

  let deadStones = $state<{ x: number; y: number }[]>([]);

  $effect(() => {
    let active = true;
    if (showDeadStones && boardState.length > 0) {
      getDeadStones(boardState, boardSize).then((res) => {
        if (active) {
          deadStones = res;
        }
      }).catch((err) => {
        if (active) {
          console.error("Failed to guess dead stones:", err);
          deadStones = [];
        }
      });
    } else {
      deadStones = [];
    }

    return () => {
      active = false;
    };
  });

  // 表示オプションモーダル
  let showSettingsModal = $state(false);

  const isPublicProfileMode = $derived(!!userId && !!kifuId);
  const isOwner = $derived(!!kifu && auth.isLoggedIn && kifu.uploaded_by === auth.userId);
  const isPublic = $derived(!!kifu && kifu.is_private === false);

  $effect(() => {
    if (isPublic) {
      reviewMode = false;
    }
  });

  // Type helper for Materialize global object
  const getM = () => (window as any).M;

  async function loadKifu() {
    loading = true;
    try {
      let kifuRes: Response;
      let reviewRes: Response;

      if (isPublicProfileMode) {
        kifuRes = await fetch(`/api/u/${userId}/kifus/${kifuId}`);
        if (!kifuRes.ok) throw new Error("Failed to fetch public kifu details");
        kifu = await kifuRes.json();

        reviewRes = await fetch(`/api/u/${userId}/kifus/${kifuId}/reviews`);
      } else if (shareToken) {
        kifuRes = await fetch(`/api/share/${shareToken}`);
        if (!kifuRes.ok) throw new Error("Failed to fetch shared kifu details");
        kifu = await kifuRes.json();

        reviewRes = await fetch(`/api/share/${shareToken}/reviews`);
      } else {
        kifuRes = await auth.fetchWithAuth(`/api/kifus/${kifuId}`);
        if (!kifuRes.ok) throw new Error("Failed to fetch kifu details");
        kifu = await kifuRes.json();

        reviewRes = await auth.fetchWithAuth(`/api/kifus/${kifuId}/reviews`);
      }

      if (!kifu) throw new Error("Kifu data is null");
      const szMatch = kifu.sgf_data.match(/SZ\[(\d+)\]/);
      const parsedSz = szMatch ? parseInt(szMatch[1], 10) : 19;
      boardSize = parsedSz >= 1 && parsedSz <= 19 ? parsedSz : 19;
      variationAnalysisCandidates.clear();
      
      if (reviewRes.ok) {
        reviewList = await reviewRes.json();
      }

      // Initialize SgfPlayer
      player = new SgfPlayer(kifu.sgf_data, boardSize);
      
      // Merge review comments and variations into SGF tree
      mergeReviewsIntoPlayer();

      // Extract AI Analysis data
      extractAiData();
      hasAiAnalysis = aiData.length > 0;
      fullRangeStart = 1;
      fullRangeEnd = Math.max(1, player.history.length - 1);

      updatePlayerState();
      if (auth.isLoggedIn && kifu.uploaded_by === auth.userId) {
        loadEngineProfiles();
      }
    } catch (err: any) {
      error = err.message;
    } finally {
      loading = false;
    }
  }

  // Recursively marks SGF nodes as variation branch
  function markAsVariation(node: SgfNode, reviewerName: string) {
    (node as any).is_variation = true;
    (node as any).reviewer_name = reviewerName;
    for (const child of node.children) {
      markAsVariation(child, reviewerName);
    }
  }

  // Merges comments and variation subtrees from Database into the active SgfPlayer tree
  function mergeReviewsIntoPlayer() {
    if (!player || !reviewList || reviewList.length === 0) return;

    for (const rev of reviewList) {
      // Find the parent node in SGF based on move_number
      let parentNode: SgfNode | null = player.root;
      let count = 0;
      
      // Traverse to the targeted move_number
      while (parentNode && count < rev.move_number) {
        if (parentNode.children.length > 0) {
          parentNode = parentNode.children[0];
          count++;
        } else {
          break;
        }
      }

      if (parentNode && count === rev.move_number) {
        // Add variation if present
        if (rev.variations && rev.variations.trim() !== "") {
          try {
            const varPlayer = new SgfPlayer(rev.variations, boardSize);
            if (varPlayer.root) {
              // Ensure it's not already added
              const targetProps = JSON.stringify(varPlayer.root.properties);
              const alreadyExists = parentNode.children.some(child => {
                return JSON.stringify(child.properties) === targetProps;
              });

              // Store the DB Review ID on the variation node for edit tracking
              (varPlayer.root as any).review_id = rev.id;

              if (!alreadyExists) {
                // Attach comment directly onto the variation root node
                if (rev.comment && rev.comment.trim() !== "") {
                  if (!varPlayer.root.properties["C"]) {
                    varPlayer.root.properties["C"] = [];
                  }
                  varPlayer.root.properties["C"].push(`${rev.reviewer_name}: ${rev.comment}`);
                }

                markAsVariation(varPlayer.root, rev.reviewer_name);
                varPlayer.root.parent = parentNode;
                parentNode.children.push(varPlayer.root);
              } else {
                // If already exists, find existing and update attributes
                const existingChild = parentNode.children.find(child => JSON.stringify(child.properties) === targetProps);
                if (existingChild) {
                  (existingChild as any).review_id = rev.id;
                  if (rev.comment && rev.comment.trim() !== "") {
                    existingChild.properties["C"] = [`${rev.reviewer_name}: ${rev.comment}`];
                  }
                }
              }
            }
          } catch (e) {
            console.error("Failed to parse variation SGF:", e);
          }
        } else {
          // No variation, just comment on the main path node itself
          if (!parentNode.properties["C"]) {
            parentNode.properties["C"] = [];
          }
          const commentText = `${rev.reviewer_name}: ${rev.comment}`;
          if (!parentNode.properties["C"].includes(commentText)) {
            parentNode.properties["C"].push(commentText);
          }
          (parentNode as any).review_id = rev.id;
        }
      }
    }
    
    // Recalculate main path after merge
    player.initGame();
  }

  function updatePlayerState() {
    if (!player) return;
    const state = player.getCurrentState();
    boardState = state.board;
    lastMove = state.lastMove;
    captives = state.captives;
    currentIndex = player.currentIndex;
    maxIndex = player.history.length - 1;

    // Check if currently on a variation branch and locate its root
    const currentNode = state.node;
    let variationFound = false;
    let reviewer = "";
    let variationRootNode: SgfNode | null = null;

    if (currentNode) {
      let temp: SgfNode | null = currentNode;
      while (temp) {
        if ((temp as any).is_variation) {
          variationFound = true;
          reviewer = (temp as any).reviewer_name || "";
          variationRootNode = temp; // Keep traversing up to find the highest variation node (the root)
        }
        temp = temp.parent;
      }
    }
    isViewingVariation = variationFound;
    activeReviewer = reviewer;

    // Get current comment from node
    comments = [];
    if (currentNode) {
      // Find review ID associated with this node or parent (if we are in a variation, the review ID is on the variation root)
      let associatedReviewId = (currentNode as any).review_id || "";
      let associatedReviewer = (currentNode as any).reviewer_name || "";
      
      // If we don't have review_id on current node, traverse up to find it in the variation path
      if (!associatedReviewId && isViewingVariation) {
        let temp: SgfNode | null = currentNode;
        while (temp) {
          if ((temp as any).review_id) {
            associatedReviewId = (temp as any).review_id;
            associatedReviewer = (temp as any).reviewer_name || "";
            break;
          }
          temp = temp.parent;
        }
      }

      // 1. Add current node's comments (separating AI blocks from human comments)
      const pushParsedComments = (
        rawComment: string,
        isFromVariationRoot: boolean,
      ) => {
        const { humanText, aiBlocks } = splitHumanAndAIComments(rawComment);
        if (humanText) {
          const firstLineEnd = humanText.indexOf("\n");
          const firstLine = firstLineEnd === -1 ? humanText : humanText.slice(0, firstLineEnd);
          const colonIndex = firstLine.indexOf(":");
          let author = "コメント";
          let text = humanText;
          if (colonIndex !== -1 && colonIndex < 40 && !firstLine.slice(0, colonIndex).includes("http")) {
            author = firstLine.substring(0, colonIndex).trim() || "コメント";
            text = humanText.substring(colonIndex + 1).trim();
          }
          const exists = comments.some(c => !c.isAI && c.text === text && c.author === author);
          if (!exists) {
            comments.push({
              author,
              text,
              reviewId: associatedReviewId,
              reviewerName: associatedReviewer,
              isFromVariationRoot,
              isAI: false
            });
          }
        }
        if (!isFromVariationRoot) {
          for (const block of aiBlocks) {
            const exists = comments.some(c => c.isAI && c.text === block);
            if (!exists) {
              comments.push({
                author: "AI分析",
                text: block,
                isFromVariationRoot: false,
                isAI: true
              });
            }
          }
        }
      };

      if (currentNode.properties["C"]) {
        for (const rawComment of currentNode.properties["C"]) {
          pushParsedComments(rawComment, false);
        }
      }

      // 2. If in a variation and current node is not the variation root,
      // bring the variation root comment forward so it stays visible.
      if (isViewingVariation && variationRootNode && variationRootNode !== currentNode) {
        if (variationRootNode.properties["C"]) {
          for (const rawComment of variationRootNode.properties["C"]) {
            pushParsedComments(rawComment, true);
          }
        }
      }
    }

    // Determine current turn color from actual move history (handles handicap & passes accurately)
    let resolvedTurn: number | null = null;
    let cursor: SgfNode | null = currentNode;
    while (cursor) {
      if (cursor.properties.B) {
        resolvedTurn = 2; // Black just played -> White next
        break;
      }
      if (cursor.properties.W) {
        resolvedTurn = 1; // White just played -> Black next
        break;
      }
      cursor = cursor.parent;
    }
    if (resolvedTurn === null) {
      const rootNode = player.root;
      if (rootNode?.properties.PL?.[0]?.toUpperCase() === "W") {
        resolvedTurn = 2;
      } else if (rootNode?.properties.PL?.[0]?.toUpperCase() === "B") {
        resolvedTurn = 1;
      } else if (
        (kifu && kifu.handicap > 0) ||
        (rootNode?.properties.AB?.length && !rootNode?.properties.AW?.length)
      ) {
        resolvedTurn = 2;
      } else {
        resolvedTurn = 1;
      }
    }
    currentTurn = resolvedTurn;

    // Get alternative branches (siblings)
    // Filter out primary path nodes (only show actual variation review branches)
    alternativeBranches = player.getAlternativeBranches()
      .filter((node) => (node as any).is_variation === true)
      .map((node) => {
        let moveLabel = "変化図";
        if (node.properties.B) moveLabel = `黒 ${node.properties.B[0]}`;
        else if (node.properties.W) moveLabel = `白 ${node.properties.W[0]}`;
        
        const nodeReviewer = (node as any).reviewer_name || "";
        const label = nodeReviewer ? `${nodeReviewer} さんの指導 (${moveLabel})` : `変化図 (${moveLabel})`;
        
        let originalIndex = -1;
        if (node.parent) {
          originalIndex = node.parent.children.indexOf(node);
        }
        
        return {
          label: label,
          node: node,
          originalIndex: originalIndex
        };
      });

    // AI Candidates calculation
    let cands: any[] = [];
    if (showAiAnalysis && player) {
      const varKey = getVariationPositionKey(currentNode);
      const varCands = isViewingVariation && varKey ? variationAnalysisCandidates.get(varKey) : undefined;
      if (varCands && varCands.length > 0) {
        cands = varCands;
      } else {
        const nextEntry = player.history[currentIndex + 1];
        const nextNode = nextEntry?.node;
        if (nextNode && nextNode.aiAnalysis) {
          const ai = nextNode.aiAnalysis;
          if (ai.candidates && ai.candidates.length > 0) {
            cands = ai.candidates.map((c) => ({
              x: c.x,
              y: c.y,
              scoreLead: c.scoreLead,
              loss: c.loss,
              winrate: c.winrate,
              isBest: c.isBest,
              coords: c.move,
              rank: c.rank,
              visits: c.visits,
              variation: c.variation
            }));
          } else {
            // Legacy fallback: Best move + Played move
            if (ai.bestMoveCoords) {
              cands.push({
                x: ai.bestMoveCoords.x,
                y: ai.bestMoveCoords.y,
                scoreLead: ai.scoreLead + (ai.loss || 0),
                loss: 0,
                winrate: ai.winrate,
                isBest: true,
                coords: ai.bestMove,
                rank: 1,
                variation: ai.variation
              });
            }
            let playedMoveCoords: any = null;
            if (nextNode.properties.B) {
              playedMoveCoords = sgfToCoords(nextNode.properties.B[0], boardSize);
            } else if (nextNode.properties.W) {
              playedMoveCoords = sgfToCoords(nextNode.properties.W[0], boardSize);
            }
            if (playedMoveCoords && !playedMoveCoords.pass && playedMoveCoords.x !== undefined && playedMoveCoords.y !== undefined) {
              const isAlreadyBest = cands.some(c => c.x === playedMoveCoords.x && c.y === playedMoveCoords.y);
              if (!isAlreadyBest) {
                cands.push({
                  x: playedMoveCoords.x,
                  y: playedMoveCoords.y,
                  scoreLead: ai.scoreLead,
                  loss: ai.loss || 0,
                  winrate: ai.winrate,
                  isBest: false,
                  coords: coordsToBoard(playedMoveCoords.x, playedMoveCoords.y, boardSize),
                  rank: ai.rank || 2
                });
              }
            }
          }
        } else if (currentNode && currentNode.aiAnalysis?.nextCandidates?.length) {
          // Final-position next-move candidates stored on current node
          cands = currentNode.aiAnalysis.nextCandidates.map((c) => ({
            x: c.x,
            y: c.y,
            scoreLead: c.scoreLead,
            loss: c.loss,
            winrate: c.winrate,
            isBest: c.isBest,
            coords: c.move,
            rank: c.rank,
            visits: c.visits,
            variation: c.variation
          }));
        }
      }
    }
    aiCandidates = cands;

    // Reset preview stones on move change
    aiPreviewStones = [];
    activeHoveredCandidate = null;
  }

  function handleExportPath() {
    if (!player) return;
    const sgfStr = player.exportCurrentPathAsSgf();
    if (!sgfStr) {
      getM().toast({ html: 'SGF出力に失敗しました', classes: 'red' });
      return;
    }

    navigator.clipboard.writeText(sgfStr).then(() => {
      getM().toast({ html: '現在の手順（SGF）をコピーしました！', classes: 'green' });
    }).catch(err => {
      console.error('Failed to copy SGF:', err);
      getM().toast({ html: 'コピーに失敗しました', classes: 'red' });
    });
  }

  function getMainLineNodes(): SgfNode[] {
    const nodes: SgfNode[] = [];
    let cur: SgfNode | null = player?.root ?? null;
    while (cur) {
      nodes.push(cur);
      const next = cur.children.find((c) => !(c as any).is_variation) ?? null;
      cur = next;
    }
    return nodes;
  }

  function extractAiData() {
    if (!player) return;
    const data: typeof aiData = [];
    const mainLine = getMainLineNodes();
    mainLine.forEach((node, idx) => {
      if (idx > 0 && node.aiAnalysis) {
        data.push({
          moveNumber: idx,
          winrate: node.aiAnalysis.winrate,
          scoreLead: node.aiAnalysis.scoreLead
        });
      }
    });
    aiData = data;
  }

  function handleCandidateHover(cand: any | null) {
    activeHoveredCandidate = cand;
    if (cand && cand.variation && cand.variation.length > 0) {
      aiPreviewStones = cand.variation.map((v: any, idx: number) => ({
        x: v.x,
        y: v.y,
        color: v.color,
        stepNumber: idx + 1
      }));
    } else {
      aiPreviewStones = [];
    }
  }

  function handleCandidateClick(cand: any) {
    if (!player) return;

    if (isMobileDevice && activeHoveredCandidate !== cand) {
      handleCandidateHover(cand);
      return;
    }

    // Check if the clicked candidate is actually the played move
    const nextEntry = player.history[currentIndex + 1];
    const nextNode = nextEntry?.node;
    let playedMoveCoords: any = null;
    if (nextNode) {
      if (nextNode.properties.B) playedMoveCoords = sgfToCoords(nextNode.properties.B[0], boardSize);
      else if (nextNode.properties.W) playedMoveCoords = sgfToCoords(nextNode.properties.W[0], boardSize);
    }

    if (playedMoveCoords && playedMoveCoords.x === cand.x && playedMoveCoords.y === cand.y) {
      stepForward();
    } else {
      // Expand full PV sequence (when available) as temporary AI variation branch
      const pvSteps: { x: number; y: number; color: number }[] =
        cand.variation && cand.variation.length > 0
          ? cand.variation
          : [{ x: cand.x, y: cand.y, color: currentTurn }];

      let firstIdx = -1;
      for (let i = 0; i < pvSteps.length; i++) {
        const step = pvSteps[i];
        const res = player.addMove(step.x, step.y, step.color);
        if (!res.success) break;
        if (res.isNew && res.node) {
          markAsVariation(res.node, "AI分析");
        }
        if (i === 0) {
          firstIdx = player.currentIndex;
        }
      }
      if (firstIdx !== -1 && pvSteps.length > 1) {
        player.goTo(firstIdx);
      }
      updatePlayerState();
      
      const M = getM();
      if (M) {
        M.toast({
          html: pvSteps.length > 1
            ? `AI変化図（${pvSteps.length}手）を展開しました。1手ずつ進められます`
            : 'AIの候補手変化図に入りました',
          classes: 'blue darken-2'
        });
      }
    }
  }

  function getVariationPositionKey(node: SgfNode | null): string {
    if (!node) return "";
    const parts: string[] = [];
    let cur: SgfNode | null = node;
    while (cur) {
      if (cur.properties.B) parts.push(`B:${cur.properties.B[0]}`);
      else if (cur.properties.W) parts.push(`W:${cur.properties.W[0]}`);
      else parts.push("R");
      cur = cur.parent;
    }
    return parts.reverse().join(">");
  }

  async function loadEngineProfiles(updatedList?: EngineProfile[]) {
    try {
      const list: EngineProfile[] = updatedList
        ? updatedList
        : await auth.fetchWithAuth('/api/engine-profiles').then(async (r) => (r.ok ? r.json() : []));
      engineProfiles = Array.isArray(list) ? list : [];
      if (engineProfiles.length > 0) {
        const stillExists = engineProfiles.find((p) => p.id === selectedEngineId);
        const chosen = stillExists || engineProfiles.find((p) => p.is_default) || engineProfiles[0];
        selectedEngineId = chosen.id;
        analysisVisitsOverride = chosen.default_visits || 200;
      } else {
        selectedEngineId = "";
      }
    } catch (err) {
      console.error("Failed to load engine profiles:", err);
    }
  }

  function handleEngineProfileChange(newId: string) {
    selectedEngineId = newId;
    const prof = engineProfiles.find((p) => p.id === newId);
    if (prof) {
      analysisVisitsOverride = prof.default_visits || 200;
    }
  }

  async function mergeAnalysisToBackend(engineLabel: string, items: MoveAnalysisPayload[]) {
    if (!kifu || items.length === 0) return;
    const res = await auth.fetchWithAuth(`/api/kifus/${kifu.id}/analysis/merge`, {
      method: 'POST',
      body: JSON.stringify({
        engine_label: engineLabel,
        items
      })
    });
    if (!res.ok) {
      const data = await res.json().catch(() => ({}));
      throw new Error(data.error || '分析結果の保存に失敗しました');
    }
  }

  function applyPayloadsInMemory(engineLabel: string, payloads: MoveAnalysisPayload[]) {
    if (!player) return;
    const mainLine = getMainLineNodes();
    for (const p of payloads) {
      const node = mainLine[p.move_number];
      if (!node) continue;
      node.aiAnalysis = buildInMemoryAIAnalysis(p, engineLabel, boardSize, node.aiAnalysis);
    }
    extractAiData();
    hasAiAnalysis =
      aiData.length > 0 ||
      mainLine.some((n) => !!n.aiAnalysis?.nextCandidates?.length);
    showAiAnalysis = true;
    updatePlayerState();
  }

  function cancelAnalysis() {
    if (analysisAbortController) {
      analysisAbortController.abort();
      analysisAbortController = null;
    }
  }

  // Keep KifuDetail engine dropdown synchronized when App header modal updates profiles
  let lastSeenProfilesVersion = 0;
  $effect(() => {
    const v = engineProfilesVersion;
    if (v > lastSeenProfilesVersion) {
      lastSeenProfilesVersion = v;
      if (kifu && isOwner) {
        loadEngineProfiles();
      }
    }
  });

  function rebuildPlayerPreservingAI() {
    if (!kifu) return;
    const savedAIByIndex = new Map<number, any>();
    if (player) {
      getMainLineNodes().forEach((node, idx) => {
        savedAIByIndex.set(idx, node.aiAnalysis ?? null);
      });
    }
    player = new SgfPlayer(kifu.sgf_data, boardSize);
    mergeReviewsIntoPlayer();
    const newMainLine = getMainLineNodes();
    newMainLine.forEach((node, idx) => {
      if (savedAIByIndex.has(idx)) {
        const saved = savedAIByIndex.get(idx);
        node.aiAnalysis = saved;
        if (saved === null && node.properties["C"]) {
          const cleaned = node.properties["C"]
            .map((c) => splitHumanAndAIComments(c).humanText)
            .filter((t) => t.length > 0);
          if (cleaned.length > 0) {
            node.properties["C"] = cleaned;
          } else {
            delete node.properties["C"];
          }
        }
      }
    });
    extractAiData();
    hasAiAnalysis =
      aiData.length > 0 ||
      newMainLine.some((node) => !!node.aiAnalysis?.nextCandidates?.length);
    updatePlayerState();
  }

  async function handleAnalyzeCurrentPosition() {
    if (!player || !kifu || isAnalyzing) return;
    const profile = engineProfiles.find((p) => p.id === selectedEngineId);
    if (!profile) {
      showEngineSettingsModal = true;
      return;
    }

    isAnalyzing = true;
    analysisError = null;
    const controller = new AbortController();
    analysisAbortController = controller;
    const visits = Math.max(1, Number(analysisVisitsOverride) || profile.default_visits || 200);

    try {
      const historyNodes = player.history.slice(0, currentIndex + 1).map((h) => h.node);
      const input = buildEngineGameInput(historyNodes, boardSize, kifu.komi ?? 6.5);

      if (isViewingVariation) {
        const varTurn = input.turnByNodeIndex?.[currentIndex] ?? input.moves.length;
        analysisProgress = { done: 0, total: 1, label: "変化図局面を分析中..." };
        const results = await analyzePositions(profile, input, [varTurn], {
          visits,
          maxCandidates: profile.max_candidates || 5,
          signal: controller.signal,
          onResult: (_, done, total) => {
            analysisProgress = { done, total, label: "変化図局面を分析中..." };
          }
        });
        if (results.length > 0) {
          const curNode = player.history[currentIndex]?.node || null;
          const varKey = getVariationPositionKey(curNode);
          const aiCands = positionCandidatesToAI(results[0], boardSize).map((c) => ({
            x: c.x,
            y: c.y,
            scoreLead: c.scoreLead,
            loss: c.loss,
            winrate: c.winrate,
            isBest: c.isBest,
            coords: c.move,
            rank: c.rank,
            visits: c.visits,
            variation: c.variation
          }));
          if (varKey) {
            variationAnalysisCandidates.set(varKey, aiCands);
          }
          showAiAnalysis = true;
          updatePlayerState();
          getM()?.toast({ html: `変化図の候補手を ${aiCands.length} 件取得しました`, classes: 'blue darken-2' });
        }
        return;
      }

      // Main-line single position analysis
      const hasNextMove = currentIndex < maxIndex;
      const fullHistoryNodes = player.history.map((h) => h.node);
      const fullInput = buildEngineGameInput(fullHistoryNodes, boardSize, kifu.komi ?? 6.5);
      const curTurn = fullInput.turnByNodeIndex?.[currentIndex] ?? currentIndex;
      const nextTurn = hasNextMove ? (fullInput.turnByNodeIndex?.[currentIndex + 1] ?? currentIndex + 1) : curTurn;
      const targetTurns = hasNextMove && nextTurn !== curTurn ? [curTurn, nextTurn] : [curTurn];

      analysisProgress = { done: 0, total: targetTurns.length, label: `${currentIndex}手目を分析中...` };
      const resultsMap = new Map<number, EnginePositionResult>();
      await analyzePositions(profile, fullInput, targetTurns, {
        visits,
        maxCandidates: profile.max_candidates || 5,
        signal: controller.signal,
        onResult: (res, done, total) => {
          resultsMap.set(res.turnNumber, res);
          analysisProgress = { done, total, label: `${currentIndex}手目を分析中...` };
        }
      });

      const payloads: MoveAnalysisPayload[] = [];
      if (hasNextMove && nextTurn !== curTurn) {
        payloads.push(...buildMergePayloads(fullInput, resultsMap, [currentIndex + 1]));
      } else {
        const res = resultsMap.get(curTurn);
        if (res) payloads.push(buildNextMovePayload(currentIndex, res));
      }

      if (payloads.length > 0) {
        await mergeAnalysisToBackend(profile.name, payloads);
        applyPayloadsInMemory(profile.name, payloads);
        getM()?.toast({
          html: hasNextMove && nextTurn !== curTurn
            ? `${currentIndex}手目の候補手（第${currentIndex + 1}手向け）をマージ保存しました`
            : `${currentIndex}手目の次の一手候補をマージ保存しました`,
          classes: 'green darken-1'
        });
      }
    } catch (err: any) {
      if (err?.name === 'AbortError') {
        getM()?.toast({ html: '分析を中断しました', classes: 'grey darken-1' });
      } else {
        analysisError = err?.message || '分析に失敗しました';
      }
    } finally {
      isAnalyzing = false;
      analysisAbortController = null;
    }
  }

  async function handleAnalyzeFullGame() {
    if (!player || !kifu || isAnalyzing) return;
    if (isViewingVariation) {
      analysisError = "全局分析は本線上で実行してください（「本線に戻る」から戻れます）。";
      return;
    }
    const profile = engineProfiles.find((p) => p.id === selectedEngineId);
    if (!profile) {
      showEngineSettingsModal = true;
      return;
    }

    const totalMoves = maxIndex;
    if (totalMoves <= 0) return;

    const startMove = Math.max(1, Math.min(totalMoves, Number(fullRangeStart) || 1));
    const endMove = Math.max(startMove, Math.min(totalMoves, Number(fullRangeEnd) || totalMoves));
    const step = Math.max(1, Number(fullRangeStep) || 1);

    const fullHistoryNodes = player.history.map((h) => h.node);
    const fullInput = buildEngineGameInput(fullHistoryNodes, boardSize, kifu.komi ?? 6.5);
    const turnByIdx = fullInput.turnByNodeIndex;

    const targetMoves: number[] = [];
    for (let m = startMove; m <= endMove; m += step) {
      if (skipAnalyzedMoves && player.history[m]?.node?.aiAnalysis) continue;
      if (turnByIdx && turnByIdx[m] === turnByIdx[m - 1]) continue;
      targetMoves.push(m);
    }
    if (targetMoves.length === 0) {
      getM()?.toast({ html: '分析対象の手がありません（すべて分析済み）', classes: 'grey darken-1' });
      return;
    }

    const turnSet = new Set<number>();
    for (const m of targetMoves) {
      const beforeTurn = turnByIdx ? turnByIdx[m - 1] : m - 1;
      const afterTurn = turnByIdx ? turnByIdx[m] : m;
      if (beforeTurn !== undefined) turnSet.add(beforeTurn);
      if (afterTurn !== undefined) turnSet.add(afterTurn);
    }
    const turns = [...turnSet].sort((a, b) => a - b);

    isAnalyzing = true;
    analysisError = null;
    const controller = new AbortController();
    analysisAbortController = controller;
    const visits = Math.max(1, Number(analysisVisitsOverride) || profile.default_visits || 200);

    const resultsMap = new Map<number, EnginePositionResult>();
    const flushedMoves = new Set<number>();
    const inFlightMoves = new Set<number>();
    let pendingFlushCount = 0;
    let flushChain: Promise<void> = Promise.resolve();
    const flushState: { error: Error | null } = { error: null };

    const flushReadyMoves = async () => {
      const ready: number[] = [];
      for (const m of targetMoves) {
        if (flushedMoves.has(m) || inFlightMoves.has(m)) continue;
        const beforeTurn = turnByIdx ? turnByIdx[m - 1] : m - 1;
        const afterTurn = turnByIdx ? turnByIdx[m] : m;
        if (beforeTurn !== undefined && afterTurn !== undefined && resultsMap.has(beforeTurn) && resultsMap.has(afterTurn)) {
          ready.push(m);
        }
      }
      if (ready.length === 0) return;
      for (const m of ready) inFlightMoves.add(m);
      try {
        const payloads = buildMergePayloads(fullInput, resultsMap, ready);
        if (payloads.length > 0) {
          await mergeAnalysisToBackend(profile.name, payloads);
          applyPayloadsInMemory(profile.name, payloads);
          for (const m of ready) flushedMoves.add(m);
        }
      } catch (err: any) {
        flushState.error = err instanceof Error ? err : new Error(String(err));
        throw flushState.error;
      } finally {
        for (const m of ready) inFlightMoves.delete(m);
      }
    };

    const enqueueFlush = () => {
      flushChain = flushChain.then(() => flushReadyMoves()).catch((e) => {
        console.error("Batch merge flush failed:", e);
      });
    };

    try {
      analysisProgress = { done: 0, total: turns.length, label: `全局分析 (${startMove}〜${endMove}手)` };
      await analyzePositions(profile, fullInput, turns, {
        visits,
        maxCandidates: profile.max_candidates || 5,
        signal: controller.signal,
        onResult: (res, done, total) => {
          resultsMap.set(res.turnNumber, res);
          analysisProgress = { done, total, label: `全局分析 (${done}/${total} 局面)` };
          pendingFlushCount++;
          if (pendingFlushCount >= 12) {
            pendingFlushCount = 0;
            enqueueFlush();
          }
        }
      });

      await flushChain;
      await flushReadyMoves();
      getM()?.toast({ html: `全局分析が完了し、${flushedMoves.size} 手分をマージ保存しました`, classes: 'green darken-1' });
    } catch (err: any) {
      await flushChain;
      await flushReadyMoves().catch(() => {});
      if (err?.name === 'AbortError') {
        getM()?.toast({ html: `中断しました（${flushedMoves.size} 手分を保存済み）`, classes: 'grey darken-1' });
      } else {
        analysisError = err?.message || flushState.error?.message || '全局分析に失敗しました';
      }
    } finally {
      isAnalyzing = false;
      analysisAbortController = null;
    }
  }

  async function handleDeleteAnalysis() {
    if (!kifu || !player) return;
    if (!confirm("この棋譜に保存されている AI 分析コメントを削除してもよろしいですか？（人間のコメントは保持されます）")) return;
    try {
      const res = await auth.fetchWithAuth(`/api/kifus/${kifu.id}/analysis`, { method: 'DELETE' });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || '分析コメントの削除に失敗しました');
      }
      const mainLine = getMainLineNodes();
      for (const node of mainLine) {
        node.aiAnalysis = null;
        if (node.properties["C"]) {
          const cleaned = node.properties["C"]
            .map((c) => splitHumanAndAIComments(c).humanText)
            .filter((t) => t.length > 0);
          if (cleaned.length > 0) {
            node.properties["C"] = cleaned;
          } else {
            delete node.properties["C"];
          }
        }
      }
      aiData = [];
      aiCandidates = [];
      hasAiAnalysis = false;
      updatePlayerState();
      getM()?.toast({ html: 'AI分析コメントを削除しました', classes: 'green darken-1' });
    } catch (err: any) {
      analysisError = err?.message || '削除に失敗しました';
    }
  }

  function handleGraphMouseMove(e: MouseEvent) {
    if (!player || aiData.length === 0) return;
    const container = e.currentTarget as HTMLDivElement;
    const rect = container.getBoundingClientRect();
    const clientX = e.clientX - rect.left;
    const percentage = clientX / rect.width;
    
    let targetMove = Math.round(percentage * maxIndex);
    targetMove = Math.max(1, Math.min(maxIndex, targetMove));
    
    graphHoverIndex = targetMove;
  }

  function handleGraphMouseLeave() {
    graphHoverIndex = null;
  }

  function handleGraphClick() {
    if (!player || graphHoverIndex === null) return;
    player.goTo(graphHoverIndex);
    updatePlayerState();
  }

  function handleGraphKeyDown(e: KeyboardEvent) {
    if (e.key === 'ArrowLeft') {
      e.preventDefault();
      stepBack(1);
    } else if (e.key === 'ArrowRight') {
      e.preventDefault();
      stepForward(1);
    }
  }


  const graphWidth = 400;
  const graphHeight = 100;

  function getCandidateColor(cand: any): string {
    if (cand.isBest) return "#2196F3"; // Blue for best
    if (cand.loss < 0.5) return "#4CAF50"; // Green for minor loss
    if (cand.loss < 2.0) return "#FFEB3B"; // Yellow for moderate loss
    return "#F44336"; // Red for major loss
  }

  // Derived graph coordinates and path
  const graphPoints = $derived.by(() => {
    return aiData.map((d) => {
      const x = (d.moveNumber / maxIndex) * graphWidth;
      let y = 0;
      if (graphMode === 'winrate') {
        y = (1.0 - d.winrate / 100.0) * graphHeight;
      } else {
        const scores = aiData.map(sd => sd.scoreLead);
        const maxScore = Math.max(10, ...scores);
        const minScore = Math.min(-10, ...scores);
        const scoreRange = maxScore - minScore || 1;
        y = graphHeight - ((d.scoreLead - minScore) / scoreRange) * graphHeight;
      }
      return { x, y, d };
    });
  });

  const graphPointsPath = $derived(graphPoints.map(p => `${p.x},${p.y}`).join(' '));
  const currentX = $derived((currentIndex / (maxIndex || 1)) * graphWidth);

  // Navigation handlers
  function goFirst() {
    if (player && player.goTo(0)) updatePlayerState();
  }

  function goLast() {
    if (player && player.goTo(maxIndex)) updatePlayerState();
  }

  function stepBack(steps = 1) {
    if (!player) return;
    let target = Math.max(0, currentIndex - steps);
    if (player.goTo(target)) updatePlayerState();
  }

  // eslint-disable-next-line no-undef
  function stepForward(steps = 1) {
    if (!player) return;
    let target = Math.min(maxIndex, currentIndex + steps);
    if (player.goTo(target)) updatePlayerState();
  }

  function handleSliderChange(e: Event) {
    const target = e.target as HTMLInputElement;
    const idx = parseInt(target.value);
    if (player && player.goTo(idx)) updatePlayerState();
  }

  function selectBranch(branchIndex: number) {
    if (player && player.selectBranch(branchIndex)) {
      updatePlayerState();
    }
  }

  // Autoplay controls
  function toggleAutoplay() {
    if (isAutoplay) {
      stopAutoplay();
    } else {
      startAutoplay();
    }
  }

  function startAutoplay() {
    isAutoplay = true;
    autoplayInterval = setInterval(() => {
      if (currentIndex < maxIndex) {
        stepForward();
      } else {
        stopAutoplay();
      }
    }, autoplaySpeed);
  }

  function stopAutoplay() {
    isAutoplay = false;
    if (autoplayInterval) {
      clearInterval(autoplayInterval);
      autoplayInterval = null;
    }
  }

  // Keyboard navigation for game playback
  function handleKeyDown(e: KeyboardEvent) {
    const target = e.target as HTMLElement | null;
    const tag = (target?.tagName || '').toUpperCase();
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target?.isContentEditable) {
      return;
    }
    // Disable when modals are open
    if (showShareDialog || showSettingsModal || showEditMetadataModal || showEngineSettingsModal) return;

    if (e.key === 'ArrowRight' || e.key === 'l' || e.key === 'L') {
      e.preventDefault();
      stepForward(1);
    } else if (e.key === 'ArrowLeft' || e.key === 'h' || e.key === 'H') {
      e.preventDefault();
      stepBack(1);
    } else if (e.key === ' ' || e.code === 'Space') {
      e.preventDefault();
      if (e.shiftKey) {
        toggleAutoplay();
      } else if (isAutoplay) {
        stopAutoplay();
      } else {
        stepForward(1);
      }
    } else if (e.key === 'ArrowUp' || e.key === 'k' || e.key === 'K') {
      e.preventDefault();
      stepBack(10);
    } else if (e.key === 'ArrowDown' || e.key === 'j' || e.key === 'J') {
      e.preventDefault();
      stepForward(10);
    } else if (e.key === 'Home') {
      e.preventDefault();
      goFirst();
    } else if (e.key === 'End') {
      e.preventDefault();
      goLast();
    }
  }

  // Handle board click (Review / Edit mode)
  async function handleIntersectionClick(detail: { x: number; y: number }) {
    const { x, y } = detail;

    if (!reviewMode) {
      const M = getM();
      if (M) {
        M.toast({ html: '盤面を編集するには「添削モード」を有効にしてください', classes: 'amber darken-2' });
      }
      return;
    }

    if (!player) return;

    // Add move to player
    const res = player.addMove(x, y, currentTurn);
    if (res.success) {
      if (res.isNew && res.node) {
        const reviewer = reviewerName.trim() || auth.username || "あなた";
        markAsVariation(res.node, reviewer);
      }
      updatePlayerState();
      
      // If it created a new branch/variation, notify the user
      if (res.isNew) {
        const M = getM();
        if (M) {
          M.toast({ html: '新しい変化図を作成しました', classes: 'green darken-2' });
        }
      }
    } else {
      const M = getM();
      if (M) {
        M.toast({ html: 'エラー: ' + res.error, classes: 'red' });
      }
    }
  }

  // Save or Update Review Comment
  async function handleSaveReview() {
    if (!reviewerName.trim() || !reviewComment.trim()) {
      const M = getM();
      if (M) {
        M.toast({ html: '添削者名とコメントを入力してください', classes: 'amber' });
      }
      return;
    }

    if (!player) return;

    isAddingReview = true;
    try {
      const state = player.getCurrentState();
      
      // Extract the variation SGF sub-tree from the branch start point
      let variationsSgf = "";
      let targetMoveNumber = currentIndex;
      const currentNode = state.node;
      
      if (currentNode && currentNode.parent) {
        // Find the root of this variation branch (whose parent is on the primary path)
        let variationRoot = currentNode;
        let temp = currentNode;
        while (temp && temp.parent) {
          if (!(temp.parent as any).is_variation) {
            variationRoot = temp;
            break;
          }
          temp = temp.parent;
        }

        if ((variationRoot as any).is_variation) {
          // Calculate the move number of the parent (primary path node)
          let count = 0;
          let p: SgfNode | null = player.root;
          while (p && p !== variationRoot.parent) {
            if (p.children.length > 0) {
              p = p.children[0];
              count++;
            } else {
              break;
            }
          }
          targetMoveNumber = count;
          variationsSgf = stringifySgf(variationRoot);
        }
      }

      let res: Response;
      const payload = {
        move_number: targetMoveNumber,
        node_path: String(targetMoveNumber),
        reviewer_name: reviewerName.trim(),
        comment: reviewComment.trim(),
        variations: variationsSgf
      };

      if (editingReviewId) {
        // Update existing review
        res = await auth.fetchWithAuth(`/api/kifus/${kifuId}/reviews/${editingReviewId}`, {
          method: 'PUT',
          body: JSON.stringify(payload)
        });
      } else {
        // Create new review
        if (isPublicProfileMode) {
          res = await auth.fetchWithAuth(`/api/u/${userId}/kifus/${kifuId}/reviews`, {
            method: 'POST',
            body: JSON.stringify(payload)
          });
        } else if (shareToken) {
          res = await auth.fetchWithAuth(`/api/share/${shareToken}/reviews`, {
            method: 'POST',
            body: JSON.stringify(payload)
          });
        } else {
          res = await auth.fetchWithAuth(`/api/kifus/${kifuId}/reviews`, {
            method: 'POST',
            body: JSON.stringify(payload)
          });
        }
      }

      if (!res.ok) {
        const errorData = await res.json().catch(() => ({}));
        throw new Error(errorData.error || "Failed to save review");
      }

      const savedReview = await res.json();
      
      if (editingReviewId) {
        // Replace in reviewList
        reviewList = reviewList.map(r => r.id === editingReviewId ? savedReview : r);
        editingReviewId = null;
      } else {
        reviewList = [...reviewList, savedReview];
      }

      // Re-initialize player preserving current in-memory AI analysis state
      rebuildPlayerPreservingAI();

      // Reset comment text
      reviewComment = "";
      
      const M = getM();
      if (M) {
        M.toast({ html: '添削内容を保存しました！', classes: 'green darken-1' });
      }
    } catch (err: any) {
      const M = getM();
      if (M) {
        M.toast({ html: 'エラー: ' + err.message, classes: 'red' });
      }
    } finally {
      isAddingReview = false;
    }
  }

  function handleEditReview(reviewId: string, reviewerNameVal: string, commentVal: string) {
    editingReviewId = reviewId;
    reviewMode = true;
    reviewerName = reviewerNameVal;
    reviewComment = commentVal;

    // Navigate to the branch point
    const rev = reviewList.find(r => r.id === reviewId);
    if (rev && player) {
      player.goTo(rev.move_number);
      // Select the branch with the correct review_id
      const state = player.getCurrentState();
      if (state.node) {
        const branchIdx = state.node.children.findIndex(child => (child as any).review_id === reviewId);
        if (branchIdx !== -1) {
          player.selectBranch(branchIdx);
        }
      }
      updatePlayerState();
    }

    const M = getM();
    if (M) {
      M.toast({ html: '添削の編集を開始しました。内容や変化手順を修正して「更新」を押してください。', classes: 'amber darken-2' });
    }
  }

  function handleCancelEdit() {
    editingReviewId = null;
    reviewComment = "";
    
    // Re-initialize player to reset unsaved scratch changes while keeping AI analysis
    rebuildPlayerPreservingAI();

    const M = getM();
    if (M) {
      M.toast({ html: '編集をキャンセルしました', classes: 'grey darken-1' });
    }
  }

  async function handleDeleteReview(reviewId: string) {
    if (!confirm("この指導コメントと変化図のまとまりを削除してもよろしいですか？")) return;

    try {
      const res = await auth.fetchWithAuth(`/api/kifus/${kifuId}/reviews/${reviewId}`, {
        method: 'DELETE'
      });

      if (!res.ok) {
        const errorData = await res.json().catch(() => ({}));
        throw new Error(errorData.error || "Failed to delete review");
      }

      // Filter out from local list
      reviewList = reviewList.filter(r => r.id !== reviewId);
      
      // Reload game tree while keeping AI analysis
      rebuildPlayerPreservingAI();

      const M = getM();
      if (M) {
        M.toast({ html: '添削を削除しました', classes: 'green darken-1' });
      }
    } catch (err: any) {
      const M = getM();
      if (M) {
        M.toast({ html: 'エラー: ' + err.message, classes: 'red' });
      }
    }
  }

  function handleReturnToMainPath() {
    if (!player) return;

    const state = player.getCurrentState();
    let current = state.node;
    let targetNode: SgfNode | null = null;

    // Traverse up to find the first node that is not a variation (part of the primary path)
    while (current) {
      if (!(current as any).is_variation) {
        targetNode = current;
        break;
      }
      current = current.parent;
    }

    if (targetNode) {
      // Rebuild the primary path history completely
      player.initGame();
      
      // Find the target node inside the rebuilt primary path history
      const idx = player.history.findIndex(h => h.node === targetNode);
      if (idx !== -1) {
        player.goTo(idx);
      }
      updatePlayerState();

      const M = getM();
      if (M) {
        M.toast({ html: '本線（オリジナルの棋譜）に戻りました', classes: 'grey darken-3' });
      }
    }
  }


  // Clean up timers and active analysis streams
  onDestroy(() => {
    stopAutoplay();
    cancelAnalysis();
  });

  onMount(() => {
    if (auth.username) {
      reviewerName = auth.username;
    }
    loadKifu();
  });
</script>
<svelte:window onkeydown={handleKeyDown} />

<div class="row kifu-detail-root">
  <!-- Header Navigation（PC表示・スマホでは非表示） -->
  <div class="col s12 d-flex align-center justify-between kifu-header-nav" style="display: flex; align-items: center; justify-content: space-between; margin-bottom: 1.2rem; flex-wrap: wrap; gap: 12px; border-bottom: 2px solid var(--wc-border-solid, var(--wc-text)); padding-bottom: 12px; position: relative; z-index: 10;">
    <div style="display: flex; align-items: center; flex-wrap: wrap; gap: 16px; position: relative;">
      <button class="em-collage-tag-pastel em-float-badge" onclick={onBack} style="cursor: pointer; display: inline-flex; align-items: center; gap: 4px; font-family: 'JetBrains Mono', sans-serif; font-size: 0.68rem; text-transform: uppercase; font-weight: bold; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text));">
        <i class="material-icons" style="font-size: 0.85rem; vertical-align: middle;">arrow_back</i>Back
      </button>
      {#if kifu}
        <h1 class="em-newspaper-headline" style="margin: 0; font-size: 1.6rem; font-family: 'Shippori Mincho B1', serif; font-weight: 700; color: var(--wc-text); line-height: 1.2;">
          {kifu.title}
        </h1>
      {/if}
    </div>
    {#if kifu && isOwner}
      <div style="display: flex; align-items: center; gap: 8px;">
        <button
          type="button"
          class="nm-btn-flat"
          onclick={() => showEditMetadataModal = true}
          title="対局情報を編集"
          aria-label="対局情報を編集"
          style="display: inline-flex; align-items: center; gap: 4px; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; border-radius: 0 !important; background: var(--wc-surface) !important; color: var(--wc-text); font-weight: 700; font-size: 0.82rem; padding: 0 12px; height: 36px; box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));"
        >
          <i class="material-icons" style="font-size: 1.1rem; color: var(--wc-accent);">edit_note</i>対局情報を編集
        </button>
        <button class="share-settings-btn nm-btn em-pulse-button" onclick={() => showShareDialog = true}>
          <i class="material-icons" style="font-size: 0.95rem; vertical-align: middle; margin-right: 4px;">share</i>Share settings
        </button>
      </div>
    {/if}
  </div>

  {#if loading}
    <div class="col s12 center-align" style="margin-top: 5rem;">
      <div class="preloader-wrapper big active">
        <div class="spinner-layer spinner-brown-only">
          <div class="circle-clipper left"><div class="circle"></div></div>
          <div class="gap-patch"><div class="circle"></div></div>
          <div class="circle-clipper right"><div class="circle"></div></div>
        </div>
      </div>
      <p class="grey-text">棋譜を構築中...</p>
    </div>
  {:else if error}
    <div class="col s12">
      <div class="card-panel red lighten-4 red-text text-darken-4">
        <i class="material-icons left">error</i>
        エラーが発生しました: {error}
      </div>
    </div>
  {:else}
    <!-- Main UI Grid -->
    <!-- Left Column: Go Board & Controls -->
    <div class="col s12 l7 center-align kifu-board-column" style="margin-bottom: 2rem; padding-bottom: 3.5rem; position: relative;">
      <div class="board-wrapper {isViewingVariation ? 'viewing-variation' : ''}" style="position: relative; display: inline-block;">
        {#if isViewingVariation}
          <div class="wc-variation-badge animate-fade-in" style="position: absolute; top: 15px; left: 15px; z-index: 10;">
            <i class="material-icons" style="font-size: 0.9rem; vertical-align: middle;">call_split</i>
            <span>指導手順: {activeReviewer ? `${activeReviewer} さん` : 'あなた'}</span>
          </div>
        {/if}

        <!-- Huge Vogue Background Deco Text overlapping under board -->
        <div style="position: absolute; top: 50%; left: 50%; transform: translate(-50%, -50%) rotate(-4deg); opacity: 0.08; font-size: 8rem; font-weight: 900; font-family: 'Cormorant Garamond', serif; text-transform: uppercase; letter-spacing: 0.15em; color: var(--wc-text); pointer-events: none; white-space: nowrap; z-index: 0; user-select: none;">
          {#if kifu}{kifu.result || 'THE GAME'}{:else}THE GAME{/if}
        </div>

        <div style="position: relative; z-index: 2;">
          <Board
            board={boardState}
            size={boardSize}
            lastMove={lastMove}
            interactive={reviewMode}
            turnColor={currentTurn}
            candidates={aiCandidates}
            previewStones={aiPreviewStones}
            influenceMap={influenceMap}
            showInfluence={showInfluenceMap}
            deadStones={deadStones}
            showDeadStones={showDeadStones}
            onIntersectionClick={handleIntersectionClick}
            onCandidateHover={handleCandidateHover}
            onCandidateClick={handleCandidateClick}
          />
        </div>
      </div>

      <!-- Playback Controls -->
      <div class="em-portfolio-section" style="margin-top: 2rem; border-color: var(--wc-border-solid, var(--wc-text)) !important; padding: 28px 20px 20px 20px !important;">
        <!-- Overlapping Badge -->
        <span class="em-collage-tag" style="position: absolute; top: -14px; left: 16px; z-index: 10; font-size: 0.72rem; transform: rotate(-1deg);">
          Playback Controls — Navigation
        </span>

        <div class="card-content" style="padding: 12px 0 0 0;">
          <!-- Slider & Info -->
          <div class="range-field" style="display: flex; flex-direction: column; margin-bottom: 0.75rem; gap: 6px; width: 100%;">
            <div class="range-info-row" style="display: flex; justify-content: space-between; align-items: center; width: 100%;">
              <span style="font-weight: 700; min-width: 70px; color: var(--wc-text); font-size: 0.88rem; font-family: 'JetBrains Mono', monospace; background: var(--wc-surface-alt); border: 1.5px solid var(--wc-border-solid, var(--wc-text)); padding: 2px 8px; text-align: center; box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text)); transform: rotate(-0.5deg);">{currentIndex} / {maxIndex}手</span>
              <!-- 表示オプションアイコンボタン -->
              <button
                type="button"
                class="nm-btn-flat settings-icon-btn"
                class:active={showSettingsModal}
                onclick={() => showSettingsModal = true}
                title="表示オプション"
                aria-label="表示オプションを開く"
              >
                <i class="material-icons" aria-hidden="true" style="font-size: 1.15rem; color: var(--wc-text);">tune</i>
              </button>
            </div>
            <input
              type="range"
              min="0"
              max={maxIndex}
              value={currentIndex}
              oninput={handleSliderChange}
              style="margin: 4px 0 0 0; width: 100%; flex-grow: 1;"
            />
          </div>


          <!-- Buttons Row -->
          <div class="buttons-row" style="display: flex; justify-content: center; gap: 8px; flex-wrap: wrap; margin-top: 14px; align-items: center;">
            <button type="button" class="nm-btn-flat" onclick={goFirst} title="最初へ" aria-label="最初の手へ移動">
              <i class="material-icons" aria-hidden="true" style="font-size: 1.2rem; color: var(--wc-text);">first_page</i>
            </button>
            <button type="button" class="nm-btn-flat" onclick={() => stepBack(10)} title="10手戻る" aria-label="10手戻る">
              <i class="material-icons" aria-hidden="true" style="font-size: 1.2rem; color: var(--wc-text);">fast_rewind</i>
            </button>
            <button type="button" class="nm-btn-flat" onclick={() => stepBack(1)} title="1手戻る" aria-label="1手戻る">
              <i class="material-icons" aria-hidden="true" style="font-size: 1.2rem; color: var(--wc-text);">navigate_before</i>
            </button>
            <button type="button" class="nm-btn-primary em-pulse-button" onclick={toggleAutoplay} title={isAutoplay ? '一時停止' : '自動再生'} aria-label={isAutoplay ? '自動再生を一時停止する' : '自動再生を開始する'}>
              <i class="material-icons" aria-hidden="true" style="font-size: 1.25rem;">{isAutoplay ? 'pause' : 'play_arrow'}</i>
            </button>
            <button type="button" class="nm-btn-flat" onclick={() => stepForward(1)} title="1手進む" aria-label="1手進む">
              <i class="material-icons" aria-hidden="true" style="font-size: 1.2rem; color: var(--wc-text);">navigate_next</i>
            </button>
            <button type="button" class="nm-btn-flat" onclick={() => stepForward(10)} title="10手進む" aria-label="10手進む">
              <i class="material-icons" aria-hidden="true" style="font-size: 1.2rem; color: var(--wc-text);">fast_forward</i>
            </button>
            <button type="button" class="nm-btn-flat" onclick={goLast} title="最後へ" aria-label="最後の手へ移動">
              <i class="material-icons" aria-hidden="true" style="font-size: 1.2rem; color: var(--wc-text);">last_page</i>
            </button>
          </div>

          {#if isViewingVariation}
            <div class="animate-fade-in" style="margin-top: 16px; display: flex; justify-content: center;">
              <button type="button" class="nm-btn" onclick={handleReturnToMainPath} style="border-radius: 0px !important; border: 1px solid var(--wc-border-solid, var(--wc-text)) !important; background: var(--wc-surface) !important; font-weight: 600; display: inline-flex; align-items: center; gap: 6px; padding: 6px 16px;">
                <i class="material-icons" aria-hidden="true" style="font-size: 1.15rem;">assignment_return</i>
                本線（元の棋譜）に戻る
              </button>
            </div>
          {/if}
        </div>
      </div>
    </div>

    <!-- Right Column: Game Info, Comments & Variations -->
    <div class="col s12 l5 text-left kifu-right-column" style="text-align: left; position: relative;">
      <!-- Game Info Card (Collapsible) -->
      {#if kifu}
      <div class="em-vogue-editorial-section game-info-card hoverable" style="margin-top: 1.5rem; margin-bottom: 2rem; border-bottom: 1.5px solid var(--wc-border); padding: 24px 0 20px 0 !important; position: relative;">
        <!-- Card Header Toggle (Click to Toggle) - Slanted Collage Tag overlapping top border -->
        <button type="button" class="card-header-toggle cursor-pointer" onclick={() => isGameInfoExpanded = !isGameInfoExpanded} aria-expanded={isGameInfoExpanded} aria-controls="game-info-details" style="width: 100%; border: none; background: none; display: flex; align-items: center; justify-content: space-between; cursor: pointer; user-select: none; text-align: left; padding: 0;">
          <span class="em-collage-tag" style="position: absolute; top: -14px; left: 0; z-index: 10; font-size: 0.72rem; box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));">
            Info — Record Specs
          </span>
          <span style="font-weight: 700; font-size: 0.95rem; color: var(--wc-text); font-family: 'Shippori Mincho B1', serif; padding-top: 6px;">
            ● {kifu.black_player || 'Unknown'} vs ○ {kifu.white_player || 'Unknown'}
          </span>
          <div class="nm-btn-flat" style="width: 28px; height: 28px; min-width: 28px; padding: 0; border: 1px solid var(--wc-border-solid, var(--wc-text)) !important; border-radius: 0 !important; background: var(--wc-surface) !important; display: flex; align-items: center; justify-content: center;">
            <i class="material-icons" aria-hidden="true" style="font-size: 1.1rem; transition: transform 0.25s cubic-bezier(0.4, 0, 0.2, 1); transform: {isGameInfoExpanded ? 'rotate(180deg)' : 'rotate(0deg)'}; color: var(--wc-text);">keyboard_arrow_down</i>
          </div>
        </button>

        <!-- Expanded details -->
        {#if isGameInfoExpanded}
          <div id="game-info-details" class="card-content" style="padding: 16px 0 0 0; border-top: 1.5px solid var(--wc-border-solid, var(--wc-text)); margin-top: 14px; transition: all 0.3s ease;">
            <table class="em-table">
              <tbody>
                <tr>
                  <th style="font-weight: 700; color: var(--wc-text); border-bottom-color: var(--wc-border-solid, var(--wc-text));">● 黒番 (PB)</th>
                  <td style="border-bottom-color: var(--wc-border-solid, var(--wc-text));">
                    <span style="font-weight: 700; color: var(--wc-text);">{kifu.black_player || '不明'}</span>
                    {#if kifu.black_rank}
                      <span class="wc-tag" style="margin-left: 6px; font-size: 0.72rem; padding: 1px 6px; border: 1px solid var(--wc-border-solid, var(--wc-text)); border-radius: 0; background: var(--wc-surface-alt);">{kifu.black_rank}</span>
                    {/if}
                    <div style="font-size: 0.8rem; color: var(--wc-text-muted); margin-top: 2px;">
                      アゲハマ: <strong style="font-family: 'JetBrains Mono', monospace; font-size: 0.85rem; color: var(--wc-text);">{captives.W}</strong> 子
                    </div>
                  </td>
                </tr>
                <tr>
                  <th style="font-weight: 700; color: var(--wc-text); border-bottom-color: var(--wc-border-solid, var(--wc-text));">○ 白番 (PW)</th>
                  <td style="border-bottom-color: var(--wc-border-solid, var(--wc-text));">
                    <span style="font-weight: 700; color: var(--wc-text);">{kifu.white_player || '不明'}</span>
                    {#if kifu.white_rank}
                      <span class="wc-tag" style="margin-left: 6px; font-size: 0.72rem; padding: 1px 6px; border: 1px solid var(--wc-border-solid, var(--wc-text)); border-radius: 0; background: var(--wc-surface-alt);">{kifu.white_rank}</span>
                    {/if}
                    <div style="font-size: 0.8rem; color: var(--wc-text-muted); margin-top: 2px;">
                      アゲハマ: <strong style="font-family: 'JetBrains Mono', monospace; font-size: 0.85rem; color: var(--wc-text);">{captives.B}</strong> 子
                    </div>
                  </td>
                </tr>
                <tr>
                  <th style="font-weight: 700; color: var(--wc-text); border-bottom-color: var(--wc-border-solid, var(--wc-text));">コミ / 置き石</th>
                  <td style="font-family: 'JetBrains Mono', monospace; border-bottom-color: var(--wc-border-solid, var(--wc-text));">コミ: {kifu.komi}目 / {kifu.handicap}子</td>
                </tr>
                <tr>
                  <th style="font-weight: 700; color: var(--wc-text); border-bottom-color: var(--wc-border-solid, var(--wc-text));">対局結果</th>
                  <td style="font-weight: 700; color: var(--wc-accent); border-bottom-color: var(--wc-border-solid, var(--wc-text));">{kifu.result || '対局中'}</td>
                </tr>
                <tr>
                  <th style="font-weight: 700; color: var(--wc-text); border-bottom-color: var(--wc-border-solid, var(--wc-text));">対局日</th>
                  <td style="border-bottom-color: var(--wc-border-solid, var(--wc-text));">{kifu.game_date || '未登録'}</td>
                </tr>
              </tbody>
            </table>
            {#if isOwner}
              <div style="margin-top: 14px; text-align: right;">
                <button
                  type="button"
                  class="nm-btn-flat"
                  onclick={() => showEditMetadataModal = true}
                  style="display: inline-flex; align-items: center; gap: 4px; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; border-radius: 0 !important; background: var(--wc-surface) !important; color: var(--wc-text); font-weight: 700; font-size: 0.78rem; padding: 6px 12px; box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));"
                >
                  <i class="material-icons" style="font-size: 1rem; color: var(--wc-accent);">edit_note</i>対局情報を編集
                </button>
              </div>
            {/if}
          </div>
        {/if}
      </div>
      {/if}

      <!-- AI Analysis Chart, Runner & Candidates -->
      {#if isOwner || (hasAiAnalysis && aiData.length > 0) || aiCandidates.length > 0}
        <div class="em-vogue-editorial-section animate-fade-in" style="margin-top: 1.5rem; margin-bottom: 2rem; border-bottom: 1.5px solid var(--wc-border); padding: 24px 0 20px 0 !important; position: relative;">
          <!-- Slanted Collage Tag -->
          <span class="em-collage-tag-pastel" style="position: absolute; top: -14px; left: 0; z-index: 10; font-size: 0.72rem; box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text)); background: var(--wc-accent-warm) !important; color: var(--wc-text) !important;">
            AI Analysis — 分析グラフ
          </span>
          
          <div class="card-content" style="padding: 16px 0 0 0;">
            {#if isOwner}
              <div class="ai-runner-panel">
                <div class="ai-runner-row">
                  {#if engineProfiles.length > 0}
                    <select
                      class="ai-engine-select"
                      value={selectedEngineId}
                      onchange={(e) => handleEngineProfileChange((e.currentTarget as HTMLSelectElement).value)}
                      disabled={isAnalyzing}
                      aria-label="使用するAIエンジン"
                    >
                      {#each engineProfiles as prof (prof.id)}
                        <option value={prof.id}>
                          {prof.is_default ? '★ ' : ''}{prof.name}
                        </option>
                      {/each}
                    </select>
                    <input
                      type="number"
                      class="ai-visits-input"
                      min="1"
                      max="100000"
                      bind:value={analysisVisitsOverride}
                      disabled={isAnalyzing}
                      title="探索数 (visits)"
                      aria-label="探索数 (visits)"
                    />
                  {:else}
                    <span class="ai-no-engine-msg">AIエンジン未登録</span>
                  {/if}
                  <button
                    type="button"
                    class="nm-btn-flat ai-settings-trigger"
                    onclick={() => showEngineSettingsModal = true}
                    title="AIエンジン設定"
                    aria-label="AIエンジン設定を開く"
                  >
                    <i class="material-icons" style="font-size: 1rem;">settings</i>
                  </button>
                </div>

                <div class="ai-runner-actions">
                  <button
                    type="button"
                    class="ai-action-btn"
                    onclick={handleAnalyzeCurrentPosition}
                    disabled={isAnalyzing}
                  >
                    <i class="material-icons" style="font-size: 0.95rem;">search</i>
                    {isViewingVariation ? '変化図を分析' : 'この局面を分析'}
                  </button>
                  <button
                    type="button"
                    class="ai-action-btn secondary"
                    onclick={handleAnalyzeFullGame}
                    disabled={isAnalyzing || isViewingVariation}
                  >
                    <i class="material-icons" style="font-size: 0.95rem;">auto_awesome</i>
                    全局分析
                  </button>
                  <button
                    type="button"
                    class="ai-action-btn ghost"
                    onclick={() => showFullAnalysisOptions = !showFullAnalysisOptions}
                    title="全局分析の範囲設定"
                    aria-label="全局分析の範囲設定"
                  >
                    <i class="material-icons" style="font-size: 0.95rem;">tune</i>
                  </button>
                  {#if hasAiAnalysis && !isAnalyzing}
                    <button
                      type="button"
                      class="ai-action-btn danger"
                      onclick={handleDeleteAnalysis}
                      title="AI分析コメントを削除"
                      aria-label="AI分析コメントを削除"
                    >
                      <i class="material-icons" style="font-size: 0.95rem;">delete_outline</i>
                    </button>
                  {/if}
                </div>

                {#if showFullAnalysisOptions}
                  <div class="ai-range-box">
                    <div class="ai-range-inputs">
                      <label>
                        開始
                        <input type="number" min="1" max={maxIndex || 1} bind:value={fullRangeStart} />
                      </label>
                      <label>
                        終了
                        <input type="number" min="1" max={maxIndex || 1} bind:value={fullRangeEnd} />
                      </label>
                      <label>
                        間隔
                        <input type="number" min="1" max="50" bind:value={fullRangeStep} />
                      </label>
                    </div>
                    <label class="ai-skip-check">
                      <input type="checkbox" bind:checked={skipAnalyzedMoves} />
                      <span>未分析の手のみ分析（中断後の再開に便利）</span>
                    </label>
                  </div>
                {/if}

                {#if isAnalyzing}
                  <div class="ai-progress-box">
                    <div class="ai-progress-info">
                      <span>{analysisProgress.label}</span>
                      <span>{analysisProgress.done} / {analysisProgress.total}</span>
                    </div>
                    <div class="ai-progress-track">
                      <div
                        class="ai-progress-fill"
                        style="width: {analysisProgress.total > 0 ? Math.min(100, (analysisProgress.done / analysisProgress.total) * 100) : 0}%;"
                      ></div>
                    </div>
                    <button type="button" class="ai-abort-btn" onclick={cancelAnalysis}>
                      中断（完了分は保存済み）
                    </button>
                  </div>
                {/if}

                {#if analysisError}
                  <div class="ai-error-msg" role="alert">{analysisError}</div>
                {/if}
              </div>
            {/if}

            {#if hasAiAnalysis && aiData.length > 0}
            <!-- Toggle Display Mode -->
            <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 12px; flex-wrap: wrap; gap: 8px;">
              <div style="display: flex; gap: 6px;">
                <button 
                  class="nm-btn-flat {graphMode === 'winrate' ? 'active-tab' : ''}" 
                  onclick={() => graphMode = 'winrate'}
                  style="padding: 3px 8px; font-size: 0.75rem; font-weight: bold; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; border-radius: 0; background: {graphMode === 'winrate' ? 'var(--wc-text)' : 'var(--wc-surface)'} !important; color: {graphMode === 'winrate' ? 'var(--wc-surface)' : 'var(--wc-text)'} !important; cursor: pointer;"
                >
                  勝率
                </button>
                <button 
                  class="nm-btn-flat {graphMode === 'score' ? 'active-tab' : ''}" 
                  onclick={() => graphMode = 'score'}
                  style="padding: 3px 8px; font-size: 0.75rem; font-weight: bold; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; border-radius: 0; background: {graphMode === 'score' ? 'var(--wc-text)' : 'var(--wc-surface)'} !important; color: {graphMode === 'score' ? 'var(--wc-surface)' : 'var(--wc-text)'} !important; cursor: pointer;"
                >
                  目数差
                </button>
              </div>
              
              <!-- Toggle show candidates on board removed (moved to display options accordion) -->
            </div>

            <!-- Graph Container -->
            <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
            <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
            <div 
              class="ai-graph-container" 
              style="position: relative; height: 120px; border: 2.5px solid var(--wc-border-solid, var(--wc-text)); background: var(--wc-surface-alt); padding: 8px; box-sizing: border-box; box-shadow: 3px 3px 0px var(--wc-shadow-solid, var(--wc-text)); cursor: crosshair;"
              onmousemove={handleGraphMouseMove}
              onmouseleave={handleGraphMouseLeave}
              onclick={handleGraphClick}
              onkeydown={handleGraphKeyDown}
              tabindex="0"
              role="application"
              aria-label="勝率と目数差の推移グラフ。左右の矢印キーで手数を移動できます。"
            >
              <!-- Render SVG Graph -->
              <svg 
                viewBox="0 0 {graphWidth} {graphHeight}" 
                width="100%" 
                height="100%" 
                preserveAspectRatio="none"
                style="display: block; overflow: visible; pointer-events: none;"
              >
                <!-- Draw zero-line for score lead -->
                {#if graphMode === 'score'}
                  {@const scores = aiData.map(d => d.scoreLead)}
                  {@const maxScore = Math.max(10, ...scores)}
                  {@const minScore = Math.min(-10, ...scores)}
                  {@const scoreRange = maxScore - minScore}
                  {@const zeroY = graphHeight - ((0 - minScore) / scoreRange) * graphHeight}
                  {#if zeroY >= 0 && zeroY <= graphHeight}
                    <line x1="0" y1={zeroY} x2={graphWidth} y2={zeroY} stroke="#aaa" stroke-width="1.2" stroke-dasharray="3,3" />
                  {/if}
                {/if}
                
                <!-- Draw winrate 50% line -->
                {#if graphMode === 'winrate'}
                  <line x1="0" y1={graphHeight / 2} x2={graphWidth} y2={graphHeight / 2} stroke="#aaa" stroke-width="1.2" stroke-dasharray="3,3" />
                {/if}

                <!-- Grid Lines (vertical, every 50 moves) -->
                {#each Array(Math.ceil(maxIndex / 50)) as _, i}
                  {@const idx = (i + 1) * 50}
                  {@const x = (idx / maxIndex) * graphWidth}
                  {#if x < graphWidth}
                    <line x1={x} y1="0" x2={x} y2={graphHeight} stroke="rgba(0,0,0,0.06)" stroke-width="1" />
                  {/if}
                {/each}

                <!-- Draw Points and Path -->
                <!-- Fill Area under graph (Winrate) -->
                {#if graphMode === 'winrate' && graphPoints.length > 0}
                  <polygon 
                    points="0,{graphHeight} {graphPointsPath} {graphWidth},{graphHeight}" 
                    fill="rgba(33, 150, 243, 0.08)"
                  />
                {/if}

                <!-- Line (or single point marker when only 1 move is analyzed) -->
                {#if graphPoints.length > 1}
                  <polyline 
                    points={graphPointsPath} 
                    fill="none" 
                    stroke="var(--wc-text)" 
                    stroke-width="1.8" 
                  />
                {:else if graphPoints.length === 1}
                  <circle
                    cx={graphPoints[0].x}
                    cy={graphPoints[0].y}
                    r="3.5"
                    fill="var(--wc-text)"
                  />
                {/if}

                <!-- Current Move Indicator (vertical accent line) -->
                {#if currentX >= 0 && currentX <= graphWidth}
                  <line 
                    x1={currentX} 
                    y1="0" 
                    x2={currentX} 
                    y2={graphHeight} 
                    stroke="var(--wc-accent)" 
                    stroke-width="1.8" 
                  />
                  {@const curPt = graphPoints.find(p => p.d.moveNumber === currentIndex)}
                  {#if curPt}
                    <circle 
                      cx={currentX} 
                      cy={curPt.y} 
                      r="4" 
                      fill="var(--wc-accent)"
                      stroke="var(--wc-surface)"
                      stroke-width="1.5"
                    />
                  {/if}
                {/if}

                <!-- Hover Indicator -->
                {#if graphHoverIndex !== null}
                  {@const hoverX = (graphHoverIndex / maxIndex) * graphWidth}
                  <line 
                    x1={hoverX} 
                    y1="0" 
                    x2={hoverX} 
                    y2={graphHeight} 
                    stroke="var(--wc-text-muted)" 
                    stroke-width="1" 
                    stroke-dasharray="2,2" 
                  />
                {/if}
              </svg>
            </div>

            <!-- Graph Hover Tooltip / Status -->
            <div style="margin-top: 14px; font-family: 'JetBrains Mono', monospace; font-size: 0.78rem; color: var(--wc-text); display: flex; justify-content: space-between; align-items: center; border: 1.5px solid var(--wc-border-solid, var(--wc-text)); padding: 6px 12px; background: var(--wc-surface-alt); box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text));">
              {#if graphHoverIndex !== null}
                {@const hoverD = aiData.find(d => d.moveNumber === graphHoverIndex)}
                <span style="font-weight: 700;">{graphHoverIndex}手目 ({graphHoverIndex % 2 === 0 ? '○白' : '●黒'})</span>
                {#if hoverD}
                  <span>勝率: <strong>{hoverD.winrate.toFixed(1)}%</strong></span>
                  <span>目数差: <strong>{hoverD.scoreLead > 0 ? `黒+${hoverD.scoreLead.toFixed(1)}` : `白+${Math.abs(hoverD.scoreLead).toFixed(1)}`}</strong>目</span>
                {:else}
                  <span style="opacity: 0.5;">データなし</span>
                {/if}
              {:else}
                {@const curD = aiData.find(d => d.moveNumber === currentIndex)}
                {@const nextCandCount = aiCandidates.length}
                <span style="font-weight: 700;">現在: {currentIndex}手目 ({currentIndex % 2 === 0 ? '○白' : '●黒'})</span>
                {#if curD}
                  <span>勝率: <strong>{curD.winrate.toFixed(1)}%</strong></span>
                  <span>目数差: <strong>{curD.scoreLead > 0 ? `黒+${curD.scoreLead.toFixed(1)}` : `白+${Math.abs(curD.scoreLead).toFixed(1)}`}</strong>目</span>
                {:else if nextCandCount > 0}
                  <span>候補手: <strong>{nextCandCount}件</strong>（次手向け）</span>
                {:else}
                  <span style="opacity: 0.5;">AI分析なし</span>
                {/if}
              {/if}
            </div>
            {/if}
            
            <!-- Candidates List Detail -->
            {#if aiCandidates && aiCandidates.length > 0}
              <div style="margin-top: 14px; border: 1.5px solid var(--wc-border-solid, var(--wc-text)); padding: 10px; background: var(--wc-surface);">
                <div style="font-size: 0.8rem; font-weight: bold; margin-bottom: 6px; border-bottom: 1px solid var(--wc-border); padding-bottom: 4px;">AI候補手リスト</div>
                <div style="display: flex; flex-direction: column; gap: 6px;">
                  {#each aiCandidates as cand}
                    <button 
                      type="button"
                      class="candidate-row"
                      onmouseover={() => !isMobileDevice && handleCandidateHover(cand)}
                      onmouseleave={() => !isMobileDevice && handleCandidateHover(null)}
                      onfocus={() => !isMobileDevice && handleCandidateHover(cand)}
                      onblur={() => !isMobileDevice && handleCandidateHover(null)}
                      onclick={() => handleCandidateClick(cand)}
                      style="display: flex; align-items: center; justify-content: space-between; font-size: 0.78rem; padding: 4px 6px; cursor: pointer; border: 1px solid transparent; transition: background 0.15s; background: none; width: 100%; border-radius: 0; text-align: left; color: inherit; font-family: inherit;"
                      class:hovered={activeHoveredCandidate === cand}
                    >
                      <div style="display: flex; align-items: center; gap: 8px;">
                        <span 
                          style="display: inline-block; width: 14px; height: 14px; border-radius: 50%; border: 1px solid var(--wc-border-solid, var(--wc-text)); background: {getCandidateColor(cand)};"
                        ></span>
                        <span style="font-family: 'JetBrains Mono', monospace; font-weight: bold;">
                          {cand.isBest ? '最善手' : `候補 ${cand.rank}`} ({cand.coords})
                        </span>
                      </div>
                      <div style="font-family: 'JetBrains Mono', monospace; opacity: 0.85;">
                        {#if cand.loss > 0}
                          <span style="color: var(--wc-accent); font-weight: bold;">-{cand.loss.toFixed(1)}目</span>
                        {:else}
                          <span style="color: #4CAF50; font-weight: bold;">最善</span>
                        {/if}
                      </div>
                    </button>
                  {/each}
                </div>
                <div style="font-size: 0.65rem; color: var(--wc-text-muted); margin-top: 6px; text-align: right;">
                  {#if isMobileDevice}
                    ※候補手をタップすると変化図をプレビュー、もう一度タップすると変化図を表示
                  {:else}
                    ※候補手をホバーすると変化図をプレビュー、クリックすると変化図を表示
                  {/if}
                </div>
              </div>
            {/if}
          </div>
        </div>
      {/if}

      <!-- Branches & Variations Card -->
      {#if alternativeBranches.length > 0}
        <div class="em-vogue-editorial-section animate-fade-in" style="margin-top: 1.5rem; margin-bottom: 2rem; border-bottom: 1.5px solid var(--wc-border); padding: 24px 0 20px 0 !important; position: relative;">
          <!-- Slanted Collage Tag -->
          <span class="em-collage-tag-pastel" style="position: absolute; top: -14px; left: 0; z-index: 10; font-size: 0.72rem; box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text)); background: var(--wc-accent-warm) !important; color: var(--wc-text) !important;">
            Variations — 変化図
          </span>
          <div class="card-content" style="padding: 16px 0 0 0;">
            <div style="display: flex; gap: 10px; flex-wrap: wrap;">
              <!-- Main branch return button if not on primary branch -->
              {#if isViewingVariation}
                <button type="button" class="share-settings-btn" onclick={handleReturnToMainPath} style="display: inline-flex; align-items: center; gap: 4px; font-weight: bold; background: var(--wc-surface) !important; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important;">
                  <i class="material-icons" aria-hidden="true" style="font-size: 1.05rem; vertical-align: middle;">assignment_return</i>
                  本線に戻る
                </button>
              {/if}
              <!-- Display other branch buttons -->
              {#each alternativeBranches as branch}
                <button type="button" class="share-settings-btn" onclick={() => selectBranch(branch.originalIndex)} style="background: var(--wc-surface-alt) !important; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; display: inline-flex; align-items: center; gap: 4px;">
                  <i class="material-icons" aria-hidden="true" style="font-size: 1.05rem; vertical-align: middle;">call_split</i>
                  {branch.label}
                </button>
              {/each}
            </div>
          </div>
        </div>
      {/if}

      <!-- Comments / Review Card -->
      <div class="em-vogue-editorial-section" style="min-height: 180px; display: flex; flex-direction: column; margin-bottom: 2rem; border-bottom: 1.5px solid var(--wc-border); padding: 24px 0 20px 0 !important; position: relative;">
        <div class="card-content" style="padding: 16px 0 0 0; flex-grow: 1; position: relative;">
          <!-- Overlapping Title with Collage style -->
          <span class="em-collage-tag-pastel" style="position: absolute; top: -38px; left: 0; z-index: 10; font-size: 0.72rem; box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text));">
            Reviews (第 {currentIndex} 手)
          </span>

          {#if comments.length === 0}
            <div class="center-align" style="padding: 2.5rem 0; opacity: 0.5;">
              <i class="material-icons" aria-hidden="true" style="font-size: 2.6rem; color: var(--wc-text-muted);">chat_bubble_outline</i>
              <p style="margin: 8px 0 0 0; font-size: 0.88rem; color: var(--wc-text-muted); font-family: 'DM Sans', sans-serif;">この手に対するコメントはありません</p>
            </div>
          {:else}
            <div class="comments-list" style="max-height: 250px; overflow-y: auto; padding-right: 4px;">
              {#each comments as comment}
                <div class="comment-item" style="border-bottom: 1.5px dashed var(--wc-border); padding: 14px 0; display: flex; justify-content: space-between; align-items: flex-start;">
                  <div style="flex-grow: 1; text-align: left; min-width: 0;">
                    {#if comment.isAI}
                      <details class="ai-comment-details">
                        <summary class="ai-comment-summary">
                          <span class="wc-tag" style="font-weight: 700; padding: 2px 10px; font-size: 0.7rem; letter-spacing: 0.05em; border: 1px solid var(--wc-border-solid, var(--wc-text)); border-radius: 0; background: var(--wc-surface-alt); color: var(--wc-accent);">
                            AI分析ログ
                          </span>
                          <span style="font-size: 0.74rem; color: var(--wc-text-muted); margin-left: 6px;">クリックして展開</span>
                        </summary>
                        <pre class="ai-comment-pre">{comment.text}</pre>
                      </details>
                    {:else}
                      <span class="wc-tag" style="font-weight: 700; margin-bottom: 8px; padding: 2px 10px; font-size: 0.7rem; letter-spacing: 0.05em; border: 1px solid var(--wc-border-solid, var(--wc-text)); border-radius: 0; background: var(--wc-surface-alt); color: var(--wc-text);">
                        {comment.author}
                      </span>
                      {#if comment.isFromVariationRoot}
                        <span class="wc-tag animate-fade-in" style="margin-left: 6px; font-weight: 700; margin-bottom: 8px; padding: 2px 10px; font-size: 0.7rem; letter-spacing: 0.05em; border: 1.5px solid var(--wc-border-solid, var(--wc-text)); border-radius: 0; background: var(--wc-surface); color: var(--wc-accent); box-shadow: 1.5px 1.5px 0px var(--wc-shadow-solid, var(--wc-text)); display: inline-block;">
                          変化図の開始コメント
                        </span>
                      {/if}
                      <p style="margin: 0; padding-left: 2px; font-size: 0.92rem; white-space: pre-wrap; color: var(--wc-text); line-height: 1.6; font-family: 'DM Sans', 'Noto Sans JP', sans-serif;">{comment.text}</p>
                    {/if}
                  </div>
                  {#if comment.reviewId && !isPublic && (isOwner || auth.username === comment.reviewerName)}
                    <div style="display: flex; gap: 6px; margin-left: 12px;">
                      <button type="button" class="nm-btn-flat" onclick={() => handleEditReview(comment.reviewId || '', comment.reviewerName || '', comment.text)} title="指導を編集" aria-label="指導を編集" style="width: 28px; height: 28px; min-width: 28px; padding: 0; border: 1px solid var(--wc-border-solid, var(--wc-text)) !important; border-radius: 0 !important; background: var(--wc-surface) !important; display: flex; align-items: center; justify-content: center;">
                        <i class="material-icons" aria-hidden="true" style="font-size: 1rem; color: var(--wc-text);">edit</i>
                      </button>
                      <button type="button" class="nm-btn-flat" onclick={() => handleDeleteReview(comment.reviewId || '')} title="指導を削除" aria-label="指導を削除" style="width: 28px; height: 28px; min-width: 28px; padding: 0; border: 1px solid var(--wc-border-solid, var(--wc-text)) !important; border-radius: 0 !important; background: var(--wc-surface) !important; display: flex; align-items: center; justify-content: center;">
                        <i class="material-icons" aria-hidden="true" style="font-size: 1rem; color: #e53935;">delete</i>
                      </button>
                    </div>
                  {/if}
                </div>
              {/each}
            </div>
          {/if}
        </div>

        <!-- Mode Toggle & Edit Panel Footer -->
        <div class="card-action" style="border-top: 1.5px solid var(--wc-border-solid, var(--wc-text)); padding: 16px 0 0 0; margin-top: 16px; background: transparent;">
          {#if isPublic}
            <div class="wc-info-banner animate-fade-in" style="margin-bottom: 16px; background: rgba(37,53,48,0.05); border: 1.5px solid var(--wc-border); padding: 12px; font-size: 0.78rem; color: var(--wc-text-muted); display: flex; align-items: center; gap: 6px; box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text)); margin-top: 8px;">
              <i class="material-icons" style="font-size: 0.95rem; color: var(--wc-accent-warm); vertical-align: middle;">info_outline</i>
              <span>一般公開中の棋譜は添削できません。添削を追加・編集するには限定公開に変更してください。</span>
            </div>
          {/if}

          <div class="switch" style="margin-bottom: 12px;">
            <label style="font-weight: 500; display: inline-flex; align-items: center; gap: 8px; color: var(--wc-text); font-family: 'DM Sans', 'Noto Sans JP', sans-serif;">
              <span style="color: var(--wc-text-muted); font-size: 0.88rem;">通常再生</span>
              <input type="checkbox" bind:checked={reviewMode} disabled={isPublic}>
              <span class="lever" style="background-color: var(--wc-border); border: 1px solid var(--wc-border-solid, var(--wc-text));"></span>
              <span style="color: var(--wc-text); font-weight: 700; font-size: 0.88rem;">添削モード (盤面入力)</span>
            </label>
          </div>

          {#if reviewMode}
            <div class="review-edit-panel animate-fade-in" style="margin-top: 12px; border-top: 1.5px dashed var(--wc-border-solid, var(--wc-text)); padding-top: 16px;">
              <p style="font-size: 0.78rem; margin: 0 0 16px 0; color: var(--wc-text-muted); display: inline-flex; align-items: center; gap: 6px; font-family: 'DM Sans', 'Noto Sans JP', sans-serif; line-height: 1.45;">
                <i class="material-icons" style="font-size: 0.95rem; color: var(--wc-accent-warm);">info_outline</i>
                盤面をクリックして着手し、解説コメントを入力してください。
              </p>
              
              <div class="row" style="margin-bottom: 0; display: flex; flex-direction: column; gap: 12px;">
                <div class="input-field col s12" style="margin-top: 0; margin-bottom: 0;">
                  <input id="reviewer_name" type="text" class="nm-input" bind:value={reviewerName} placeholder="添削者名を入力" style="margin-bottom: 0; border-radius: 0 !important; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; background: var(--wc-surface) !important;" />
                  <label for="reviewer_name" class="active" style="transform: translateY(-12px) scale(0.8); left: 0.75rem; color: var(--wc-text); font-weight: 600;">添削者 (Reviewer)</label>
                </div>
                <div class="input-field col s12" style="margin-top: 4px; margin-bottom: 0;">
                  <input id="review_comment" type="text" class="nm-input" bind:value={reviewComment} placeholder="指導・変化図の解説を入力" style="margin-bottom: 0; border-radius: 0 !important; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; background: var(--wc-surface) !important;" />
                  <label for="review_comment" class="active" style="transform: translateY(-12px) scale(0.8); left: 0.75rem; color: var(--wc-text); font-weight: 600;">コメント (Comment)</label>
                </div>
                <div class="col s12 right-align" style="display: flex; justify-content: flex-end; gap: 10px; margin-top: 10px;">
                  {#if editingReviewId}
                    <button class="nm-btn-flat" style="border-radius: 0 !important;" onclick={handleCancelEdit} disabled={isAddingReview}>
                      キャンセル
                    </button>
                    <button class="nm-btn-primary" style="border-radius: 0 !important; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text)) !important;" disabled={!reviewerName || !reviewComment || isAddingReview} onclick={handleSaveReview}>
                      <i class="material-icons" style="font-size: 1.1rem; vertical-align: middle; margin-right: 4px;">save</i>添削を更新
                    </button>
                  {:else}
                    <button class="nm-btn-primary" style="border-radius: 0 !important; border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important; box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text)) !important;" disabled={!reviewerName || !reviewComment || isAddingReview} onclick={handleSaveReview}>
                      <i class="material-icons" style="font-size: 1.1rem; vertical-align: middle; margin-right: 4px;">save</i>添削を保存
                    </button>
                  {/if}
                </div>
              </div>
            </div>
          {/if}
        </div>
      </div>
    </div>
  {/if}

  <!-- スマホ専用ボトムナビバー（PCでは非表示） -->
  <div class="kifu-bottom-nav">
    <button class="kifu-bottom-nav-back" onclick={onBack}>
      <i class="material-icons" style="font-size: 1.1rem;">arrow_back</i>
      <span>Back</span>
    </button>
    {#if kifu}
      <span class="kifu-bottom-nav-title">{kifu.title}</span>
    {/if}
    {#if kifu && isOwner}
      <button class="kifu-bottom-nav-share" onclick={() => showShareDialog = true}>
        <i class="material-icons" style="font-size: 1.1rem;">share</i>
      </button>
    {/if}
  </div>
</div>

{#if showShareDialog && kifu}
  <ShareDialog 
    kifu={kifu} 
    currentPlayIndex={currentIndex}
    onClose={() => showShareDialog = false} 
    onUpdate={(updatedKifu: any) => {
      if (kifu) {
        kifu = { ...kifu, ...updatedKifu } as KifuDetailData;
      }
    }} 
  />
{/if}

{#if showEditMetadataModal && kifu}
  <GameInfoEditModal
    kifu={kifu}
    onClose={() => showEditMetadataModal = false}
    onSuccess={(updatedKifu: any) => {
      if (kifu) {
        kifu = { ...kifu, ...updatedKifu } as KifuDetailData;
        if (updatedKifu.sgf_data) {
          const preservedIndex = currentIndex;
          player = new SgfPlayer(updatedKifu.sgf_data, boardSize);
          mergeReviewsIntoPlayer();
          extractAiData();
          hasAiAnalysis =
            aiData.length > 0 ||
            getMainLineNodes().some((node) => !!node.aiAnalysis?.nextCandidates?.length);
          player.goTo(preservedIndex);
          updatePlayerState();
        }
      }
    }}
  />
{/if}

{#if showEngineSettingsModal}
  <EngineSettingsModal
    onClose={() => showEngineSettingsModal = false}
    onUpdated={(profiles) => loadEngineProfiles(profiles)}
  />
{/if}

<!-- 表示オプション ボトムシートモーダル -->
{#if showSettingsModal}
  <!-- Backdrop -->
  <div
    class="settings-backdrop"
    onclick={() => showSettingsModal = false}
    role="presentation"
  ></div>
  <!-- Sheet -->
  <div class="settings-sheet animate-slide-up" role="dialog" aria-modal="true" aria-label="表示オプション" tabindex="-1">
    <!-- Handle bar -->
    <div class="settings-sheet-handle"></div>
    <div class="settings-sheet-header">
      <span class="settings-sheet-title">
        <i class="material-icons" style="font-size: 1.1rem; vertical-align: middle; margin-right: 6px;">tune</i>
        表示オプション
      </span>
      <button type="button" class="settings-sheet-close" onclick={() => showSettingsModal = false} aria-label="閉じる">
        <i class="material-icons" style="font-size: 1.1rem;">close</i>
      </button>
    </div>
    <div class="settings-sheet-body">
      <!-- トグル行 -->
      <label class="settings-toggle-row">
        <span class="settings-toggle-label">
          <i class="material-icons settings-toggle-icon">blur_on</i>
          勢力図 <span class="settings-toggle-sub">Influence Map</span>
        </span>
        <button
          type="button"
          class="settings-switch {showInfluenceMap ? 'on' : ''}"
          onclick={() => showInfluenceMap = !showInfluenceMap}
          role="switch"
          aria-checked={showInfluenceMap}
          aria-label="勢力図を表示"
        >
          <span class="settings-switch-thumb"></span>
        </button>
      </label>

      <label class="settings-toggle-row">
        <span class="settings-toggle-label">
          <i class="material-icons settings-toggle-icon">circle</i>
          死活判定 <span class="settings-toggle-sub">Dead Stones</span>
        </span>
        <button
          type="button"
          class="settings-switch {showDeadStones ? 'on' : ''}"
          onclick={() => showDeadStones = !showDeadStones}
          role="switch"
          aria-checked={showDeadStones}
          aria-label="死活判定を表示"
        >
          <span class="settings-switch-thumb"></span>
        </button>
      </label>

      <label class="settings-toggle-row">
        <span class="settings-toggle-label">
          <i class="material-icons settings-toggle-icon">auto_fix_high</i>
          AI候補手 <span class="settings-toggle-sub">AI Moves</span>
        </span>
        <button
          type="button"
          class="settings-switch {showAiAnalysis ? 'on' : ''}"
          onclick={() => { showAiAnalysis = !showAiAnalysis; updatePlayerState(); }}
          role="switch"
          aria-checked={showAiAnalysis}
          aria-label="AI候補手を表示"
        >
          <span class="settings-switch-thumb"></span>
        </button>
      </label>

      <!-- 区切り線 -->
      <div class="settings-divider"></div>

      <!-- SGF出力ボタン -->
      <button
        type="button"
        class="settings-action-btn"
        onclick={() => { handleExportPath(); showSettingsModal = false; }}
      >
        <i class="material-icons" style="font-size: 1.1rem;">file_download</i>
        現在の手順をSGF出力
      </button>
    </div>
  </div>
{/if}


  <style>
  .ai-runner-panel {
    margin-bottom: 14px;
    padding: 10px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface-alt);
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .ai-runner-row {
    display: flex;
    align-items: center;
    gap: 6px;
  }
  .ai-engine-select {
    display: block;
    flex: 1;
    min-width: 0;
    height: 32px;
    padding: 0 8px;
    margin: 0;
    font-size: 0.78rem;
    font-weight: 700;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    color: var(--wc-text);
    border-radius: 0;
  }
  .ai-visits-input {
    display: block;
    width: 72px;
    height: 32px;
    padding: 0 6px;
    margin: 0;
    font-size: 0.78rem;
    font-family: 'JetBrains Mono', monospace;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    color: var(--wc-text);
    border-radius: 0;
    box-sizing: border-box;
  }
  .ai-no-engine-msg {
    flex: 1;
    font-size: 0.78rem;
    color: var(--wc-text-muted);
    font-weight: 600;
  }
  .ai-settings-trigger {
    width: 32px;
    height: 32px;
    min-width: 32px;
    padding: 0;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important;
    background: var(--wc-surface) !important;
    color: var(--wc-text);
    border-radius: 0 !important;
    cursor: pointer;
  }
  .ai-runner-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
  }
  .ai-action-btn {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    height: 30px;
    padding: 0 10px;
    font-size: 0.76rem;
    font-weight: 700;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-text);
    color: var(--wc-surface);
    cursor: pointer;
    box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text));
  }
  .ai-action-btn.secondary {
    background: var(--wc-surface);
    color: var(--wc-text);
  }
  .ai-action-btn.ghost {
    padding: 0 7px;
    background: transparent;
    color: var(--wc-text);
    box-shadow: none;
  }
  .ai-action-btn.danger {
    padding: 0 7px;
    background: var(--wc-surface);
    color: #e53935;
    box-shadow: none;
  }
  .ai-action-btn:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }
  .ai-range-box {
    border-top: 1px dashed var(--wc-border);
    padding-top: 8px;
    display: flex;
    flex-direction: column;
    gap: 6px;
    font-size: 0.74rem;
  }
  .ai-range-inputs {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
  }
  .ai-range-inputs label {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-weight: 600;
    color: var(--wc-text);
  }
  .ai-range-inputs input {
    width: 58px;
    height: 26px;
    margin: 0;
    padding: 0 4px;
    font-size: 0.74rem;
    border: 1px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    color: var(--wc-text);
    box-sizing: border-box;
  }
  .ai-skip-check {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    cursor: pointer;
    color: var(--wc-text);
  }
  .ai-skip-check input[type="checkbox"] {
    position: static;
    opacity: 1;
    pointer-events: auto;
    width: 14px;
    height: 14px;
  }
  .ai-progress-box {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .ai-progress-info {
    display: flex;
    justify-content: space-between;
    font-size: 0.72rem;
    font-family: 'JetBrains Mono', monospace;
  }
  .ai-progress-track {
    height: 8px;
    border: 1px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    overflow: hidden;
  }
  .ai-progress-fill {
    height: 100%;
    background: var(--wc-accent);
    transition: width 0.2s ease;
  }
  .ai-abort-btn {
    align-self: flex-end;
    font-size: 0.72rem;
    font-weight: 700;
    padding: 2px 8px;
    border: 1px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    color: var(--wc-text);
    cursor: pointer;
  }
  .ai-error-msg {
    font-size: 0.74rem;
    color: #c62828;
    background: rgba(229, 57, 53, 0.1);
    padding: 6px 8px;
    border: 1px solid #e53935;
  }
  .ai-comment-details {
    width: 100%;
  }
  .ai-comment-summary {
    cursor: pointer;
    list-style: none;
    display: inline-flex;
    align-items: center;
    user-select: none;
  }
  .ai-comment-summary::-webkit-details-marker {
    display: none;
  }
  .ai-comment-pre {
    margin: 8px 0 0 0;
    padding: 8px 10px;
    background: var(--wc-surface-alt);
    border: 1px solid var(--wc-border);
    font-family: 'JetBrains Mono', monospace;
    font-size: 0.74rem;
    line-height: 1.5;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--wc-text);
  }
  .animate-fade-in {
    animation: fadeIn 0.25s ease-out;
  }
  @keyframes fadeIn {
    from { opacity: 0; transform: translateY(5px); }
    to { opacity: 1; transform: translateY(0); }
  }
  .comments-list::-webkit-scrollbar {
    width: 6px;
  }
  .comments-list::-webkit-scrollbar-track {
    background: var(--wc-bg);
  }
  .comments-list::-webkit-scrollbar-thumb {
    background: var(--wc-mid);
    border-radius: 3px;
  }
  .comments-list {
    scrollbar-width: thin;
  }

  /* Playback controls buttons styling */
  .buttons-row button {
    width: 38px;
    height: 38px;
    min-width: 38px;
    padding: 0 !important;
    background-color: var(--wc-surface) !important;
    color: var(--wc-text) !important;
    transition: transform 0.1s ease, background-color 0.1s ease, box-shadow 0.1s ease !important;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important;
    box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
    display: inline-flex !important;
    align-items: center;
    justify-content: center;
    touch-action: manipulation; /* タップ遅延防止 */
    border-radius: 0px !important;
  }

  /* Hover micro-animations (PC/マウスホバー環境のみ) */
  @media (hover: hover) {
    .buttons-row button:hover {
      background-color: var(--wc-surface-alt) !important;
      color: var(--wc-accent) !important;
      transform: scale(1.08) translateY(-1px) !important;
      box-shadow: var(--nm-shadow-outset-sm-hover) !important;
    }
  }

  .buttons-row button:active {
    transform: scale(0.95) !important;
    box-shadow: var(--nm-shadow-inset) !important;
    background-color: var(--wc-surface-alt) !important;
  }

  /* Layout alignment and sizing */
  .kifu-board-column {
    display: flex;
    flex-direction: column;
    align-items: center;
  }

  .board-wrapper {
    border: 4px solid transparent;
    border-radius: 12px;
    padding: 4px;
    transition: all 0.3s cubic-bezier(0.25, 0.8, 0.25, 1);
    display: inline-block;
    width: 100%;
    max-width: min(78vh, 720px);
    box-sizing: border-box;
  }

  .em-portfolio-section {
    width: 100%;
    max-width: min(78vh, 720px);
    box-sizing: border-box;
  }

  /* Touch and Tablet responsive adjustments (拡大ボタン・全幅スライダー) */
  @media (pointer: coarse), only screen and (max-width: 1024px) {
    .range-field {
      flex-direction: column !important;
      align-items: center !important;
      gap: 12px !important;
    }
    .range-field input[type=range] {
      width: 100% !important;
      margin: 0 !important;
    }
    .range-field span {
      font-size: 1.05rem !important;
      padding: 4px 16px !important;
    }
    .buttons-row {
      display: flex !important;
      flex-wrap: nowrap !important;
      justify-content: center !important;
      gap: 6px !important;
    }
    .buttons-row button {
      width: 44px !important;
      height: 44px !important;
      line-height: 44px !important;
      min-width: 44px !important;
      padding: 0 !important;
      flex: 0 1 auto !important;
    }
    .buttons-row button i {
      font-size: 1.5rem !important;
      line-height: 44px !important;
    }
  }

  /* 極小スマホ画面 (width: 360px以下) でのさらなる微調整 */
  @media only screen and (max-width: 360px) {
    .buttons-row {
      gap: 4px !important;
    }
    .buttons-row button {
      width: 38px !important;
      height: 38px !important;
      line-height: 38px !important;
      min-width: 38px !important;
    }
    .buttons-row button i {
      font-size: 1.3rem !important;
      line-height: 38px !important;
    }
  }

  /* Mobile screen responsive adjustments (狭い画面での余白・碁盤枠線調整) */
  @media only screen and (max-width: 600px) {
    .kifu-board-column {
      padding-left: 6px !important;
      padding-right: 6px !important;
    }
    .board-wrapper {
      border-width: 2px !important;
      padding: 2px !important;
      border-radius: 6px !important;
      max-width: 100% !important;
    }
    .em-portfolio-section {
      padding: 20px 10px 14px 10px !important;
      margin-top: 1rem !important;
      max-width: 100% !important;
    }
    :global(.card-content) {
      padding: 12px !important;
    }
    :global(.card-action) {
      padding: 12px !important;
    }
    .review-edit-panel .row .input-field {
      margin-bottom: 5px !important;
    }
  }

  .board-wrapper.viewing-variation {
    border-color: var(--wc-accent-warm) !important;
    background-color: var(--wc-surface-alt) !important;
    box-shadow: 6px 6px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
  }

  /* Washi Clay Variation Badge */
  .wc-variation-badge {
    background: var(--wc-surface-alt);
    border: 1px solid var(--wc-accent-warm);
    padding: 4px 12px;
    border-radius: var(--wc-radius-sm);
    font-size: 0.8rem;
    font-weight: 600;
    color: var(--wc-accent-warm);
    display: inline-flex;
    align-items: center;
    gap: 4px;
    font-family: 'DM Sans', 'Noto Sans JP', sans-serif;
  }

  /* Share Settings Button custom hover and active animations */
  .share-settings-btn {
    border-radius: 0 !important;
    font-family: 'JetBrains Mono', sans-serif;
    font-size: 0.72rem;
    text-transform: uppercase;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important;
    background: var(--wc-surface) !important;
    box-shadow: 2.5px 2.5px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
    font-weight: bold;
    padding: 4px 14px !important;
    color: var(--wc-text) !important;
    transition: transform 0.15s cubic-bezier(0.25, 0.46, 0.45, 0.94), box-shadow 0.15s cubic-bezier(0.25, 0.46, 0.45, 0.94), background-color 0.15s ease !important;
    touch-action: manipulation; /* タップ遅延防止 */
  }

  @media (hover: hover) {
    .share-settings-btn:hover {
      animation-play-state: paused !important; /* Pause pulse-btn animation on hover */
      transform: translate(-1.5px, -1.5px) scale(1.03) !important;
      box-shadow: 4px 4px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
      background-color: var(--wc-surface-alt) !important;
    }
  }

  .share-settings-btn:active {
    transform: translate(1px, 1px) scale(0.97) !important;
    box-shadow: 1px 1px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
  }

  @media (min-width: 993px) {
    .kifu-right-column {
      padding-left: 2rem !important;
      border-left: 1.5px dashed var(--wc-border);
    }
  }

  .candidate-row:hover, .candidate-row.hovered {
    background: var(--wc-surface-alt);
    border-color: var(--wc-border-solid, var(--wc-text)) !important;
  }
  /* ---- スマホ：ヘッダーナビ非表示 / ボトムバー表示 ---- */
  @media only screen and (max-width: 600px) {
    .kifu-header-nav {
      display: none !important;
    }
    .kifu-detail-root {
      margin-top: 0 !important;
    }
  }

  /* ---- PC：ボトムバー非表示 ---- */
  .kifu-bottom-nav {
    display: none;
  }
  @media only screen and (max-width: 600px) {
    .kifu-bottom-nav {
      display: flex;
      align-items: center;
      gap: 10px;
      position: fixed;
      bottom: 0;
      left: 0;
      right: 0;
      z-index: 200;
      background: var(--wc-surface);
      border-top: 2px solid var(--wc-border-solid, var(--wc-text));
      box-shadow: 0 -3px 0 0 var(--wc-shadow-solid, var(--wc-text));
      padding: 6px 12px;
      padding-bottom: max(6px, env(safe-area-inset-bottom));
      min-height: 48px;
    }
    .kifu-bottom-nav-back {
      display: inline-flex;
      align-items: center;
      gap: 4px;
      font-family: 'JetBrains Mono', sans-serif;
      font-size: 0.68rem;
      font-weight: bold;
      text-transform: uppercase;
      letter-spacing: 0.05em;
      background: var(--wc-surface-alt);
      border: 1.5px solid var(--wc-border-solid, var(--wc-text));
      box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));
      padding: 4px 10px;
      color: var(--wc-text);
      cursor: pointer;
      flex-shrink: 0;
    }
    .kifu-bottom-nav-title {
      flex: 1;
      font-family: 'Shippori Mincho B1', serif;
      font-size: 0.78rem;
      font-weight: 700;
      color: var(--wc-text);
      overflow: hidden;
      white-space: nowrap;
      text-overflow: ellipsis;
      text-align: center;
      opacity: 0.75;
    }
    .kifu-bottom-nav-share {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 36px;
      height: 36px;
      background: var(--wc-surface-alt);
      border: 1.5px solid var(--wc-border-solid, var(--wc-text));
      box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));
      color: var(--wc-text);
      cursor: pointer;
      flex-shrink: 0;
    }
  }

  /* ---- 表示オプション モーダルシート ---- */
  :global(.settings-backdrop) {
    position: fixed;
    inset: 0;
    background: rgba(37, 53, 48, 0.35);
    z-index: 900;
    backdrop-filter: blur(2px);
  }

  :global(.settings-sheet) {
    position: fixed;
    left: 0;
    right: 0;
    bottom: 0;
    margin: 0 auto;
    width: min(480px, 100%);
    max-height: 80dvh;
    overflow-y: auto;
    z-index: 901;
    background: var(--wc-surface);
    border: 2px solid var(--wc-border-solid, var(--wc-text));
    border-bottom: none;
    box-shadow: 0 -4px 0 0 var(--wc-shadow-solid, var(--wc-text));
    padding-bottom: max(16px, env(safe-area-inset-bottom));
    border-radius: 0;
    will-change: transform;
  }

  @keyframes -global-slideUp {
    from { transform: translateY(100%); }
    to   { transform: translateY(0); }
  }
  :global(.animate-slide-up) {
    animation: slideUp 0.22s cubic-bezier(0.25, 0.8, 0.25, 1) both;
  }

  :global(.settings-sheet-handle) {
    width: 36px;
    height: 4px;
    background: var(--wc-border);
    border-radius: 2px;
    margin: 10px auto 6px;
  }

  :global(.settings-sheet-header) {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 8px 16px 10px;
    border-bottom: 1.5px solid var(--wc-border-solid, var(--wc-text));
  }

  :global(.settings-sheet-title) {
    font-family: 'Shippori Mincho B1', serif;
    font-size: 0.9rem;
    font-weight: 700;
    color: var(--wc-text);
    display: inline-flex;
    align-items: center;
  }

  :global(.settings-sheet-close) {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 30px;
    height: 30px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface-alt);
    box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));
    color: var(--wc-text);
    cursor: pointer;
  }

  :global(.settings-sheet-body) {
    padding: 8px 16px 4px;
  }

  :global(.settings-toggle-row) {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 12px 0;
    border-bottom: 1px solid var(--wc-border);
    cursor: pointer;
    user-select: none;
  }

  :global(.settings-toggle-label) {
    display: inline-flex;
    align-items: center;
    gap: 10px;
    font-family: 'Shippori Mincho B1', serif;
    font-size: 0.88rem;
    font-weight: 600;
    color: var(--wc-text);
  }

  :global(.settings-toggle-icon) {
    font-size: 1.15rem;
    color: var(--wc-text);
    opacity: 0.7;
  }

  :global(.settings-toggle-sub) {
    font-family: 'JetBrains Mono', monospace;
    font-size: 0.65rem;
    font-weight: 400;
    opacity: 0.5;
    margin-left: 4px;
  }

  /* トグルスイッチ */
  :global(.settings-switch) {
    position: relative;
    width: 42px;
    height: 24px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface-alt);
    box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));
    cursor: pointer;
    flex-shrink: 0;
    transition: background 0.15s ease;
    padding: 0;
  }
  :global(.settings-switch.on) {
    background: var(--wc-text);
  }
  :global(.settings-switch-thumb) {
    position: absolute;
    top: 2px;
    left: 2px;
    width: 16px;
    height: 16px;
    background: var(--wc-text);
    transition: transform 0.15s ease, background 0.15s ease;
  }
  :global(.settings-switch.on .settings-switch-thumb) {
    transform: translateX(18px);
    background: var(--wc-surface);
  }

  :global(.settings-divider) {
    height: 1px;
    background: var(--wc-text);
    margin: 6px 0 10px;
    opacity: 0.2;
  }

  :global(.settings-action-btn) {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    padding: 10px 12px;
    background: var(--wc-surface-alt);
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    box-shadow: 2px 2px 0 var(--wc-shadow-solid, var(--wc-text));
    font-family: 'JetBrains Mono', monospace;
    font-size: 0.78rem;
    font-weight: 600;
    color: var(--wc-text);
    cursor: pointer;
    margin-bottom: 8px;
    text-align: left;
    letter-spacing: 0.03em;
  }

  /* ⚙ アイコンボタン アクティブ時 */
  .settings-icon-btn.active {
    background: var(--wc-text) !important;
    color: var(--wc-surface) !important;
  }
  .settings-icon-btn.active i {
    color: var(--wc-surface) !important;
  }

  /* Playback Settings Button style */
  .settings-icon-btn {
    display: inline-flex !important;
    align-items: center !important;
    justify-content: center !important;
    height: 32px !important;
    width: 32px !important;
    min-width: 32px !important;
    padding: 0 !important;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text)) !important;
    box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
    background: var(--wc-surface) !important;
    border-radius: 0 !important;
    cursor: pointer;
    transition: all 0.2s ease;
  }
  .settings-icon-btn:hover {
    background: var(--wc-surface-alt) !important;
    transform: translate(-1px, -1px);
    box-shadow: 3px 3px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
  }
  .settings-icon-btn:active {
    transform: translate(1px, 1px);
    box-shadow: 1px 1px 0px var(--wc-shadow-solid, var(--wc-text)) !important;
  }
</style>
