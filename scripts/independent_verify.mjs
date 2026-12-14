// Completely independent, dead-simple 2D-array chess rule verifier in pure JS.
// Shares ZERO code, ZERO bitboards, and ZERO logic with the Go/Rust solver.
// Usage:
//   node independent_verify.mjs <proof_file>
//   node independent_verify.mjs --perft <depth> <fen>

import fs from "node:fs";

const DIMS = {
  silverman4x4: [4, 4],
  microchess4x5: [4, 5],
  "microchess4x5-rbnk": [4, 5],
  gardner5x5: [5, 5],
  losalamos6x6: [6, 6],
  standard8x8: [8, 8],
};

function makeRules(variant) {
  const dim = DIMS[variant];
  if (!dim) throw new Error(`Unsupported variant ${variant}`);
  const [W, H] = dim;
  const PROMOS = variant === "losalamos6x6" ? ["q", "r", "n"] : ["q", "r", "b", "n"];
  const allowCastling = variant === "standard8x8";
  const allowDoublePush = variant === "standard8x8";

  const colorOf = (ch) => (!ch ? null : ch === ch.toUpperCase() ? "w" : "b");
  const opp = (c) => (c === "w" ? "b" : "w");
  const inBounds = (r, f) => r >= 0 && r < H && f >= 0 && f < W;
  const sqName = (r, f) => String.fromCharCode(97 + f) + String.fromCharCode(49 + r);
  const parseSq = (s) => [s.charCodeAt(1) - 49, s.charCodeAt(0) - 97];

  function canonicalCastling(c) {
    if (!c || c === "-") return "-";
    let out = "";
    for (const ch of ["K", "Q", "k", "q"]) {
      if (c.includes(ch)) out += ch;
    }
    return out || "-";
  }

  function parseFen(fen) {
    const parts = fen.trim().split(/\s+/);
    if (parts.length < 2) throw new Error(`Malformed FEN: ${fen}`);
    const placement = parts[0];
    const side = parts[1];
    if (side !== "w" && side !== "b") throw new Error(`Bad side in FEN: ${fen}`);
    const castling = allowCastling ? canonicalCastling(parts[2] || "-") : "-";
    const ep = parts[3] || "-";
    const halfmove = parts[4] !== undefined ? Number(parts[4]) : 0;
    if (!Number.isInteger(halfmove) || halfmove < 0) {
      throw new Error(`Bad halfmove clock in FEN: ${fen}`);
    }
    const rows = placement.split("/");
    if (rows.length !== H) throw new Error(`Bad FEN height: ${fen}`);
    const grid = Array.from({ length: H }, () => Array(W).fill(null));
    for (let ri = 0; ri < H; ri++) {
      const r = H - 1 - ri;
      let f = 0;
      for (const ch of rows[ri]) {
        if (ch >= "1" && ch <= "9") f += Number(ch);
        else {
          if (f >= W) throw new Error(`Bad FEN width overflow: ${fen}`);
          grid[r][f++] = ch;
        }
      }
      if (f !== W) throw new Error(`Bad FEN width: ${fen}`);
    }
    return { grid, side, castling, ep, halfmove };
  }

  function toFenNoClocks(pos) {
    const ranks = [];
    for (let r = H - 1; r >= 0; r--) {
      let s = "";
      let empty = 0;
      for (let f = 0; f < W; f++) {
        const p = pos.grid[r][f];
        if (!p) empty++;
        else {
          if (empty) { s += empty; empty = 0; }
          s += p;
        }
      }
      if (empty) s += empty;
      ranks.push(s);
    }
    return `${ranks.join("/")} ${pos.side} ${pos.castling || "-"} ${pos.ep || "-"}`;
  }

  function isAttacked(grid, tr, tf, byColor) {
    for (let r = 0; r < H; r++) {
      for (let f = 0; f < W; f++) {
        const ch = grid[r][f];
        if (colorOf(ch) !== byColor) continue;
        const t = ch.toUpperCase();
        if (t === "P") {
          const dr = byColor === "w" ? 1 : -1;
          if (r + dr === tr && Math.abs(f - tf) === 1) return true;
        } else if (t === "N") {
          const dr = Math.abs(r - tr), df = Math.abs(f - tf);
          if ((dr === 2 && df === 1) || (dr === 1 && df === 2)) return true;
        } else if (t === "K") {
          if (Math.max(Math.abs(r - tr), Math.abs(f - tf)) === 1) return true;
        } else {
          const dirs = [];
          if (t === "R" || t === "Q") dirs.push([1, 0], [-1, 0], [0, 1], [0, -1]);
          if (t === "B" || t === "Q") dirs.push([1, 1], [1, -1], [-1, 1], [-1, -1]);
          for (const [dr, df] of dirs) {
            let nr = r + dr, nf = f + df;
            while (inBounds(nr, nf)) {
              if (nr === tr && nf === tf) return true;
              if (grid[nr][nf]) break;
              nr += dr; nf += df;
            }
          }
        }
      }
    }
    return false;
  }

  function inCheck(grid, color) {
    const k = color === "w" ? "K" : "k";
    for (let r = 0; r < H; r++)
      for (let f = 0; f < W; f++)
        if (grid[r][f] === k) return isAttacked(grid, r, f, opp(color));
    throw new Error(`Missing king for ${color}`);
  }

  function assertLegalPosition(pos) {
    let wk = null, bk = null;
    for (let r = 0; r < H; r++) {
      for (let f = 0; f < W; f++) {
        const ch = pos.grid[r][f];
        if (!ch) continue;
        if (ch === "K") { if (wk) throw new Error("ILLEGAL: multiple white kings"); wk = [r, f]; }
        else if (ch === "k") { if (bk) throw new Error("ILLEGAL: multiple black kings"); bk = [r, f]; }
        else if ((ch === "P" || ch === "p") && (r === 0 || r === H - 1)) throw new Error("ILLEGAL: edge pawn");
      }
    }
    if (!wk || !bk) throw new Error("ILLEGAL: missing king");
    if (Math.max(Math.abs(wk[0] - bk[0]), Math.abs(wk[1] - bk[1])) <= 1) throw new Error("ILLEGAL: adjacent kings");
    if (inCheck(pos.grid, opp(pos.side))) throw new Error("ILLEGAL: non-moving side in check");
  }

  function isInsufficientMaterial(grid) {
    const pieces = [];
    for (let r = 0; r < H; r++)
      for (let f = 0; f < W; f++) {
        const ch = grid[r][f];
        if (ch && ch.toUpperCase() !== "K") pieces.push(ch.toUpperCase());
      }
    if (pieces.length === 0) return true;
    if (pieces.length === 1) return pieces[0] === "B" || pieces[0] === "N";
    return false;
  }

  function stripCastling(c, removeChars) {
    if (!c || c === "-") return "-";
    let out = "";
    for (const ch of c) {
      if (!removeChars.includes(ch)) out += ch;
    }
    return out || "-";
  }

  function applyMove(pos, mv) {
    const grid = pos.grid.map((row) => row.slice());
    let piece = grid[mv.fr][mv.ff];
    const isPawn = piece.toUpperCase() === "P";
    const isCap = grid[mv.tr][mv.tf] !== null || !!mv.epCap;
    grid[mv.fr][mv.ff] = null;
    if (mv.epCap) grid[mv.epCap[0]][mv.epCap[1]] = null;
    if (mv.promo) {
      piece = pos.side === "w" ? mv.promo.toUpperCase() : mv.promo.toLowerCase();
    }
    grid[mv.tr][mv.tf] = piece;

    if (mv.castleRook) {
      const [rfr, rff, rtr, rtf] = mv.castleRook;
      grid[rtr][rtf] = grid[rfr][rff];
      grid[rfr][rff] = null;
    }

    let castling = pos.castling || "-";
    if (allowCastling && castling !== "-") {
      for (const [r, f] of [[mv.fr, mv.ff], [mv.tr, mv.tf]]) {
        if (r === 0 && f === 0) castling = stripCastling(castling, "Q");
        else if (r === 0 && f === 4) castling = stripCastling(castling, "KQ");
        else if (r === 0 && f === 7) castling = stripCastling(castling, "K");
        else if (r === 7 && f === 0) castling = stripCastling(castling, "q");
        else if (r === 7 && f === 4) castling = stripCastling(castling, "kq");
        else if (r === 7 && f === 7) castling = stripCastling(castling, "k");
      }
    }

    return {
      grid,
      side: opp(pos.side),
      castling,
      ep: mv.newEp || "-",
      halfmove: isPawn || isCap ? 0 : (pos.halfmove || 0) + 1,
    };
  }

  function legalMoves(pos) {
    const moves = [];
    const us = pos.side;
    const them = opp(us);
    const promoRank = us === "w" ? H - 1 : 0;
    let epR = -1, epF = -1;
    if (pos.ep && pos.ep !== "-") [epR, epF] = parseSq(pos.ep);

    const pushMove = (fr, ff, tr, tf, promo = "", epCap = null, newEp = "-", castleRook = null) => {
      const mv = { fr, ff, tr, tf, promo, epCap, newEp, castleRook, uci: sqName(fr, ff) + sqName(tr, tf) + promo };
      const next = applyMove(pos, mv);
      if (!inCheck(next.grid, us)) moves.push(mv);
    };

    for (let r = 0; r < H; r++) {
      for (let f = 0; f < W; f++) {
        const ch = pos.grid[r][f];
        if (colorOf(ch) !== us) continue;
        const t = ch.toUpperCase();
        if (t === "P") {
          const dr = us === "w" ? 1 : -1;
          const startRank = us === "w" ? 1 : H - 2;
          const enemyPawn = us === "w" ? "p" : "P";
          if (inBounds(r + dr, f) && !pos.grid[r + dr][f]) {
            if (r + dr === promoRank) PROMOS.forEach((pr) => pushMove(r, f, r + dr, f, pr));
            else {
              pushMove(r, f, r + dr, f);
              if (allowDoublePush && r === startRank && inBounds(r + 2 * dr, f) && !pos.grid[r + 2 * dr][f]) {
                pushMove(r, f, r + 2 * dr, f, "", null, sqName(r + dr, f));
              }
            }
          }
          for (const df of [-1, 1]) {
            const nr = r + dr, nf = f + df;
            if (!inBounds(nr, nf)) continue;
            if (colorOf(pos.grid[nr][nf]) === them) {
              if (nr === promoRank) PROMOS.forEach((pr) => pushMove(r, f, nr, nf, pr));
              else pushMove(r, f, nr, nf);
            } else if (nr === epR && nf === epF && pos.grid[r][nf] === enemyPawn) {
              pushMove(r, f, nr, nf, "", [r, nf]);
            }
          }
        } else if (t === "N") {
          for (const [dr, df] of [[-2, -1], [-2, 1], [-1, -2], [-1, 2], [1, -2], [1, 2], [2, -1], [2, 1]]) {
            const nr = r + dr, nf = f + df;
            if (inBounds(nr, nf) && colorOf(pos.grid[nr][nf]) !== us) pushMove(r, f, nr, nf);
          }
        } else if (t === "K") {
          for (let dr = -1; dr <= 1; dr++) for (let df = -1; df <= 1; df++) {
            if (dr === 0 && df === 0) continue;
            const nr = r + dr, nf = f + df;
            if (inBounds(nr, nf) && colorOf(pos.grid[nr][nf]) !== us) pushMove(r, f, nr, nf);
          }
          // Full FIDE castling checks (king/rook squares, empty path, not in/through/into check)
          if (allowCastling && pos.castling && pos.castling !== "-") {
            const cr = us === "w" ? 0 : 7;
            const ourRook = us === "w" ? "R" : "r";
            const kFlag = us === "w" ? "K" : "k";
            const qFlag = us === "w" ? "Q" : "q";
            if (r === cr && f === 4 && !isAttacked(pos.grid, cr, 4, them)) {
              if (
                pos.castling.includes(kFlag) &&
                pos.grid[cr][7] === ourRook &&
                !pos.grid[cr][5] && !pos.grid[cr][6] &&
                !isAttacked(pos.grid, cr, 5, them) &&
                !isAttacked(pos.grid, cr, 6, them)
              ) {
                pushMove(cr, 4, cr, 6, "", null, "-", [cr, 7, cr, 5]);
              }
              if (
                pos.castling.includes(qFlag) &&
                pos.grid[cr][0] === ourRook &&
                !pos.grid[cr][1] && !pos.grid[cr][2] && !pos.grid[cr][3] &&
                !isAttacked(pos.grid, cr, 3, them) &&
                !isAttacked(pos.grid, cr, 2, them)
              ) {
                pushMove(cr, 4, cr, 2, "", null, "-", [cr, 0, cr, 3]);
              }
            }
          }
        } else {
          const dirs = [];
          if (t === "R" || t === "Q") dirs.push([1, 0], [-1, 0], [0, 1], [0, -1]);
          if (t === "B" || t === "Q") dirs.push([1, 1], [1, -1], [-1, 1], [-1, -1]);
          for (const [dr, df] of dirs) {
            let nr = r + dr, nf = f + df;
            while (inBounds(nr, nf)) {
              const c = colorOf(pos.grid[nr][nf]);
              if (c === us) break;
              pushMove(r, f, nr, nf);
              if (c === them) break;
              nr += dr; nf += df;
            }
          }
        }
      }
    }
    return moves;
  }

  function perft(pos, depth) {
    if (depth === 0) return 1;
    const moves = legalMoves(pos);
    if (depth === 1) return moves.length;
    let total = 0;
    for (const mv of moves) total += perft(applyMove(pos, mv), depth - 1);
    return total;
  }

  return { parseFen, toFenNoClocks, inCheck, assertLegalPosition, isInsufficientMaterial, applyMove, legalMoves, perft };
}

// CLI mode 1: Perft self-check for standard8x8 rule engine
if (process.argv[2] === "--perft") {
  const depth = Number(process.argv[3]);
  const fen = process.argv[4];
  const R = makeRules("standard8x8");
  const pos = R.parseFen(fen);
  R.assertLegalPosition(pos);
  const n = R.perft(pos, depth);
  console.log(`JS_PERFT(${depth}) = ${n}`);
  process.exit(0);
}

// CLI mode 2: Verify proof certificate
const proofPath = process.argv[2];
if (!proofPath) {
  console.error("Usage: node independent_verify.mjs <proof_file>");
  process.exit(1);
}

const lines = fs
  .readFileSync(proofPath, "utf8")
  .split(/\r?\n/)
  .map((s) => s.trim())
  .filter(Boolean);

if (lines[0] !== "CHESS_SOLVER_PROOF_V1") {
  throw new Error(`Bad header: ${lines[0]}`);
}
const variant = lines[1].replace("VARIANT ", "");
const rootFen = lines[2].replace("ROOT ", "");
const claim = lines[3].replace("CLAIM ", "");
const VALID_CLAIMS = new Set(["WHITE_WINS", "BLACK_WINS", "WHITE_AT_LEAST_DRAW", "BLACK_AT_LEAST_DRAW"]);
if (!VALID_CLAIMS.has(claim)) {
  throw new Error(`Invalid claim: ${claim}`);
}

const strategy = new Map();
for (let i = 5; i < lines.length; i++) {
  const parts = lines[i].split(" | ");
  if (parts.length !== 2) throw new Error(`Malformed strategy line: ${lines[i]}`);
  strategy.set(parts[0].trim(), parts[1].trim());
}

const R = makeRules(variant);
const isWinClaim = claim === "WHITE_WINS" || claim === "BLACK_WINS";
const pro = (claim === "WHITE_WINS" || claim === "WHITE_AT_LEAST_DRAW") ? "w" : "b";
const rootPos = R.parseFen(rootFen);
R.assertLegalPosition(rootPos);

if (isWinClaim) {
  // Exact DAG verification (Kahn topological acyclicity + longest-path 50-move clock check from root.halfmove!)
  const nodeId = new Map();
  const nodes = [];
  const adj = [];
  let orNodes = 0, andNodes = 0, mateLeaves = 0;

  const getOrAdd = (pos) => {
    const f = R.toFenNoClocks(pos);
    if (nodeId.has(f)) return nodeId.get(f);
    const id = nodes.length;
    nodeId.set(f, id);
    nodes.push({ pos, fen: f });
    adj.push([]);
    return id;
  };

  getOrAdd(rootPos);
  for (let head = 0; head < nodes.length; head++) {
    const { pos, fen } = nodes[head];
    const moves = R.legalMoves(pos);
    if (moves.length === 0) {
      if (R.inCheck(pos.grid, pos.side) && pos.side !== pro) { mateLeaves++; continue; }
      throw new Error(`Non-winning terminal (stalemate/pro-mated) at ${fen}`);
    }
    if (R.isInsufficientMaterial(pos.grid)) throw new Error(`Insufficient material in WIN proof at ${fen}`);

    if (pos.side === pro) {
      orNodes++;
      const uci = strategy.get(fen);
      if (!uci) throw new Error(`Missing strategy move at ${fen}`);
      const mv = moves.find((m) => m.uci === uci);
      if (!mv) throw new Error(`ILLEGAL move ${uci} at ${fen}`);
      const resets = pos.grid[mv.fr][mv.ff].toUpperCase() === "P" || pos.grid[mv.tr][mv.tf] !== null || !!mv.epCap;
      adj[head].push({ to: getOrAdd(R.applyMove(pos, mv)), resets });
    } else {
      andNodes++;
      for (const mv of moves) {
        const resets = pos.grid[mv.fr][mv.ff].toUpperCase() === "P" || pos.grid[mv.tr][mv.tf] !== null || !!mv.epCap;
        adj[head].push({ to: getOrAdd(R.applyMove(pos, mv)), resets });
      }
    }
  }

  // Kahn's topological sort -> strictly proves ACYCLICITY!
  const n = nodes.length;
  const indeg = new Int32Array(n);
  for (let u = 0; u < n; u++) for (const e of adj[u]) indeg[e.to]++;
  const q = [];
  for (let i = 0; i < n; i++) if (indeg[i] === 0) q.push(i);
  const topo = [];
  for (let h = 0; h < q.length; h++) {
    const u = q[h];
    topo.push(u);
    for (const e of adj[u]) if (--indeg[e.to] === 0) q.push(e.to);
  }
  if (topo.length !== n) throw new Error(`CYCLE detected in WIN proof (${n - topo.length} nodes in cycle)!`);

  const maxDepth = new Int32Array(n);
  const maxHM = new Int32Array(n);
  maxHM[0] = rootPos.halfmove;
  let gDepth = 0, gHM = rootPos.halfmove;
  for (const u of topo) {
    // Non-terminal nodes with halfmove >= 100 are 50-move draws (FIDE: checkmate at leaf u with 100 supersedes draw!)
    if (adj[u].length > 0 && maxHM[u] >= 100) {
      throw new Error(`50-move rule draw reached (${maxHM[u]}) at non-terminal ${nodes[u].fen}`);
    }
    if (maxDepth[u] > gDepth) gDepth = maxDepth[u];
    if (maxHM[u] > gHM) gHM = maxHM[u];
    for (const e of adj[u]) {
      if (maxDepth[u] + 1 > maxDepth[e.to]) maxDepth[e.to] = maxDepth[u] + 1;
      const nhm = e.resets ? 0 : maxHM[u] + 1;
      if (nhm > maxHM[e.to]) maxHM[e.to] = nhm;
    }
  }
  console.log(
    `[INDEPENDENT JS VERIFIER] PASS! file=${proofPath} | claim=${claim} | OR=${orNodes} AND=${andNodes} mates=${mateLeaves} max_depth=${gDepth} plies max_hm=${gHM}`
  );
} else {
  // Exact >=DRAW closure verification (allows cycles, stalemate, insufficient material, and pro-mates!)
  const visited = new Set([R.toFenNoClocks(rootPos)]);
  const queue = [{ pos: rootPos, depth: 0 }];
  let orNodes = 0, andNodes = 0, mateLeaves = 0, drawLeaves = 0, cycles = 0, maxDepth = 0;

  for (let head = 0; head < queue.length; head++) {
    const { pos, depth } = queue[head];
    if (depth > maxDepth) maxDepth = depth;
    const fen = R.toFenNoClocks(pos);
    const moves = R.legalMoves(pos);
    if (moves.length === 0) {
      if (R.inCheck(pos.grid, pos.side)) {
        if (pos.side === pro) throw new Error(`Protagonist checkmated in >=DRAW proof at ${fen}`);
        mateLeaves++;
      } else {
        drawLeaves++;
      }
      continue;
    }
    if (R.isInsufficientMaterial(pos.grid)) { drawLeaves++; continue; }

    if (pos.side === pro) {
      orNodes++;
      const uci = strategy.get(fen);
      if (!uci) throw new Error(`Missing strategy move at ${fen}`);
      const mv = moves.find((m) => m.uci === uci);
      if (!mv) throw new Error(`ILLEGAL move ${uci} at ${fen}`);
      const next = R.applyMove(pos, mv);
      const nf = R.toFenNoClocks(next);
      if (!visited.has(nf)) { visited.add(nf); queue.push({ pos: next, depth: depth + 1 }); }
      else cycles++;
    } else {
      andNodes++;
      for (const mv of moves) {
        const next = R.applyMove(pos, mv);
        const nf = R.toFenNoClocks(next);
        if (!visited.has(nf)) { visited.add(nf); queue.push({ pos: next, depth: depth + 1 }); }
        else cycles++;
      }
    }
  }
  console.log(
    `[INDEPENDENT JS VERIFIER] PASS! file=${proofPath} | claim=${claim} | OR=${orNodes} AND=${andNodes} mates=${mateLeaves} stalemates/draws=${drawLeaves} cycles=${cycles} max_depth=${maxDepth} plies`
  );
}
