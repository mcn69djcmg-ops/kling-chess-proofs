// Completely independent, zero-shared-code 2D-array Standard 8x8 Fortress Proof Verifier in pure JS.
// Shares ZERO code, ZERO bitboards, and ZERO logic with the Go solver.
//
// Supports ALL THREE Theorem Classes:
//   1. ABSTRACT_FORTRESS_V4A_1 (Theorem v4A All-Piece Entombed Prison / v1 Passive — e.g. Penrose 2017!)
//   2. REACTIVE_FORTRESS_V4B_1 (Theorem v4B Exact Co-Inductive Closed-Invariant Strategy Graph + Well-Founded Exits!)
//   3. HYBRID_FORTRESS_V5_1    (Theorem v5 Hybrid Abstract BG + Exact Co-Inductive Frontline + Tempo-Pass Closure!)
//
// Usage: node independent_fortress_verify.mjs <cert.json>

import fs from "node:fs";
import { execFileSync } from "node:child_process";

const certPath = process.argv[2];
if (!certPath) {
  console.error("Usage: node independent_fortress_verify.mjs <cert.json> [--tb8-bin <chess-solver> --tb8-dir <dir>]");
  process.exit(1);
}
const getArg = (flag) => {
  const i = process.argv.indexOf(flag);
  return i >= 0 && i + 1 < process.argv.length ? process.argv[i + 1] : null;
};
const tb8Bin = getArg("--tb8-bin");
const tb8Dir = getArg("--tb8-dir");

const cert = JSON.parse(fs.readFileSync(certPath, "utf8"));

const inBounds = (r, f) => r >= 0 && r < 8 && f >= 0 && f < 8;
const colorOf = (ch) => (!ch ? null : ch === ch.toUpperCase() ? "w" : "b");
const opp = (c) => (c === "w" ? "b" : "w");
const sqName = (r, f) => String.fromCharCode(97 + f) + String.fromCharCode(49 + r);
const parseSq = (s) => [s.charCodeAt(1) - 49, s.charCodeAt(0) - 97];
const sqIdx = (r, f) => r * 8 + f;

function parseFen(fen) {
  const parts = fen.trim().split(/\s+/);
  const rows = parts[0].split("/");
  if (rows.length !== 8) throw new Error(`Bad FEN rows: ${fen}`);
  const grid = Array.from({ length: 8 }, () => Array(8).fill(null));
  for (let ri = 0; ri < 8; ri++) {
    const r = 7 - ri;
    let f = 0;
    for (const ch of rows[ri]) {
      if (ch >= "1" && ch <= "8") f += Number(ch);
      else grid[r][f++] = ch;
    }
    if (f !== 8) throw new Error(`Bad FEN rank width: ${fen}`);
  }
  const side = parts[1];
  const castling = parts[2] || "-";
  const ep = parts[3] || "-";
  return { grid, side, castling, ep };
}

function toFenNoClocks(pos) {
  const ranks = [];
  for (let r = 7; r >= 0; r--) {
    let s = "";
    let empty = 0;
    for (let f = 0; f < 8; f++) {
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

function cloneGrid(g) {
  return g.map((row) => row.slice());
}

function isAttacked(grid, tr, tf, byColor) {
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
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
  for (let r = 0; r < 8; r++)
    for (let f = 0; f < 8; f++)
      if (grid[r][f] === k) return isAttacked(grid, r, f, opp(color));
  throw new Error(`Missing king for ${color}`);
}

function assertLegalPosition(pos) {
  let wk = null, bk = null;
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = pos.grid[r][f];
      if (!ch) continue;
      if (ch === "K") { if (wk) throw new Error("ILLEGAL: multiple white kings"); wk = [r, f]; }
      else if (ch === "k") { if (bk) throw new Error("ILLEGAL: multiple black kings"); bk = [r, f]; }
      else if ((ch === "P" || ch === "p") && (r === 0 || r === 7)) {
        throw new Error(`ILLEGAL: pawn on rank ${r + 1}`);
      }
    }
  }
  if (!wk || !bk) throw new Error("ILLEGAL: missing king");
  if (Math.max(Math.abs(wk[0] - bk[0]), Math.abs(wk[1] - bk[1])) <= 1) {
    throw new Error("ILLEGAL: adjacent kings");
  }
  if (inCheck(pos.grid, opp(pos.side))) {
    throw new Error(`ILLEGAL: non-moving side ${opp(pos.side)} is already in check`);
  }
}

function generateLegalMoves(pos) {
  const { grid, side, ep } = pos;
  const enemy = opp(side);
  const moves = [];
  const pushIfLegal = (r0, f0, r1, f1, promo = null, epCap = null, newEp = "-") => {
    const ng = cloneGrid(grid);
    const piece = ng[r0][f0];
    ng[r0][f0] = null;
    if (epCap) ng[epCap[0]][epCap[1]] = null;
    ng[r1][f1] = promo ? (side === "w" ? promo.toUpperCase() : promo.toLowerCase()) : piece;
    if (!inCheck(ng, side)) {
      const uci = sqName(r0, f0) + sqName(r1, f1) + (promo ? promo.toLowerCase() : "");
      moves.push({ uci, next: { grid: ng, side: enemy, castling: "-", ep: newEp } });
    }
  };

  let epR = -1, epF = -1;
  if (ep && ep !== "-") [epR, epF] = parseSq(ep);

  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = grid[r][f];
      if (colorOf(ch) !== side) continue;
      const t = ch.toUpperCase();
      if (t === "P") {
        const dr = side === "w" ? 1 : -1;
        const startRank = side === "w" ? 1 : 6;
        const promoRank = side === "w" ? 7 : 0;
        const nr = r + dr;
        if (inBounds(nr, f) && !grid[nr][f]) {
          if (nr === promoRank) {
            for (const p of ["q", "r", "b", "n"]) pushIfLegal(r, f, nr, f, p);
          } else {
            pushIfLegal(r, f, nr, f);
            const nr2 = r + 2 * dr;
            if (r === startRank && inBounds(nr2, f) && !grid[nr2][f]) {
              // Standard FIDE: only set ep if an adjacent enemy pawn exists (or keep Go's rule — check!)
              pushIfLegal(r, f, nr2, f, null, null, sqName(nr, f));
            }
          }
        }
        for (const df of [-1, 1]) {
          const nf = f + df;
          if (!inBounds(nr, nf)) continue;
          if (colorOf(grid[nr][nf]) === enemy) {
            if (nr === promoRank) {
              for (const p of ["q", "r", "b", "n"]) pushIfLegal(r, f, nr, nf, p);
            } else {
              pushIfLegal(r, f, nr, nf);
            }
          } else if (nr === epR && nf === epF) {
            pushIfLegal(r, f, nr, nf, null, [r, nf]);
          }
        }
      } else if (t === "N") {
        for (const [dr, df] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]]) {
          const nr = r + dr, nf = f + df;
          if (inBounds(nr, nf) && colorOf(grid[nr][nf]) !== side) pushIfLegal(r, f, nr, nf);
        }
      } else if (t === "K") {
        for (const [dr, df] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
          const nr = r + dr, nf = f + df;
          if (inBounds(nr, nf) && colorOf(grid[nr][nf]) !== side) pushIfLegal(r, f, nr, nf);
        }
      } else {
        const dirs = [];
        if (t === "R" || t === "Q") dirs.push([1,0],[-1,0],[0,1],[0,-1]);
        if (t === "B" || t === "Q") dirs.push([1,1],[1,-1],[-1,1],[-1,-1]);
        for (const [dr, df] of dirs) {
          let nr = r + dr, nf = f + df;
          while (inBounds(nr, nf)) {
            const target = grid[nr][nf];
            if (!target) {
              pushIfLegal(r, f, nr, nf);
            } else {
              if (colorOf(target) === enemy) pushIfLegal(r, f, nr, nf);
              break;
            }
            nr += dr; nf += df;
          }
        }
      }
    }
  }
  return moves;
}

function isInsufficientMaterial(grid) {
  const pieces = [];
  for (let r = 0; r < 8; r++)
    for (let f = 0; f < 8; f++) {
      const ch = grid[r][f];
      if (ch && ch.toUpperCase() !== "K") pieces.push({ ch, r, f });
    }
  if (pieces.length === 0) return true;
  if (pieces.length === 1) {
    const t = pieces[0].ch.toUpperCase();
    return t === "B" || t === "N";
  }
  if (pieces.length === 2) {
    const a = pieces[0], b = pieces[1];
    if (a.ch.toUpperCase() === "B" && b.ch.toUpperCase() === "B" && colorOf(a.ch) !== colorOf(b.ch)) {
      return ((a.r + a.f) & 1) === ((b.r + b.f) & 1);
    }
  }
  return false;
}

function isAttackerBareKing(grid, defender) {
  const att = opp(defender);
  let attCount = 0;
  for (let r = 0; r < 8; r++)
    for (let f = 0; f < 8; f++) {
      const ch = grid[r][f];
      if (colorOf(ch) === att) {
        if (ch.toUpperCase() !== "K") return false;
        attCount++;
      }
    }
  return attCount === 1;
}

function irrevMeasure(grid) {
  let pieces = 0, pawnDist = 0;
  for (let r = 0; r < 8; r++)
    for (let f = 0; f < 8; f++) {
      const ch = grid[r][f];
      if (!ch) continue;
      pieces++;
      if (ch === "P") pawnDist += 7 - r;
      else if (ch === "p") pawnDist += r;
    }
  return [pieces, pawnDist];
}

function measureLess(a, b) {
  return a[0] !== b[0] ? a[0] < b[0] : a[1] < b[1];
}

// ============================================================================
// INDEPENDENT VERIFIER 1: Theorem v4A / v1 Passive + All-Piece Entombed Prison
// ============================================================================
function verifyPassiveOrV4AOnBoard(pos, defender, moverChar, sqAStr, sqBStr, extraMobileZones = null) {
  assertLegalPosition(pos);
  if (pos.ep !== "-" || pos.castling !== "-") {
    throw new Error(`v4A REJECT: castling/ep must be clear (${toFenNoClocks(pos)})`);
  }
  const attacker = opp(defender);
  const [ar, af] = parseSq(sqAStr);
  const [br, bf] = parseSq(sqBStr);
  const aIdx = sqIdx(ar, af), bIdx = sqIdx(br, bf);
  if (pos.grid[ar][af] !== moverChar) {
    throw new Error(`v4A REJECT: mover ${moverChar} not found on ${sqAStr}`);
  }
  if (pos.grid[br][bf] !== null) {
    throw new Error(`v4A REJECT: cycle target ${sqBStr} is occupied`);
  }

  const defFixed = new Set();
  const defUnion = new Set([aIdx, bIdx]);
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      if (colorOf(pos.grid[r][f]) === defender) {
        const idx = sqIdx(r, f);
        defUnion.add(idx);
        if (idx !== aIdx) defFixed.add(idx);
      }
    }
  }

  // Validate mover step sqA <-> sqB and compute `between`
  const between = new Set();
  const mt = moverChar.toUpperCase();
  const dr = br - ar, df = bf - af;
  if (mt === "K") {
    if (Math.max(Math.abs(dr), Math.abs(df)) !== 1) throw new Error("v4A REJECT: illegal King cycle step");
  } else if (mt === "N") {
    if (!((Math.abs(dr) === 2 && Math.abs(df) === 1) || (Math.abs(dr) === 1 && Math.abs(df) === 2)))
      throw new Error("v4A REJECT: illegal Knight cycle step");
  } else {
    const isOrtho = dr === 0 || df === 0;
    const isDiag = Math.abs(dr) === Math.abs(df);
    if ((mt === "R" && !isOrtho) || (mt === "B" && !isDiag) || (mt === "Q" && !isOrtho && !isDiag))
      throw new Error("v4A REJECT: illegal slider cycle step");
    const sr = Math.sign(dr), sf = Math.sign(df);
    let cr = ar + sr, cf = af + sf;
    while (cr !== br || cf !== bf) {
      const idx = sqIdx(cr, cf);
      if (pos.grid[cr][cf] !== null) throw new Error("v4A REJECT: obstructed waiting cycle");
      between.add(idx);
      cr += sr; cf += sf;
    }
  }

  // Compute unblockable permanent Defender attacks (zero intermediate squares:
  // fixed Pawns, Knights, King, 1-step diagonal Bishops, 1-step ortho Rooks, 1-step Queens!)
  const unblockableDef = new Set();
  for (const idx of defFixed) {
    const r = idx >> 3, f = idx & 7;
    const t = pos.grid[r][f].toUpperCase();
    if (t === "P") {
      const pdr = defender === "w" ? 1 : -1;
      for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) unblockableDef.add(sqIdx(r + pdr, f + pdf));
    } else if (t === "N") {
      for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
        if (inBounds(r + ndr, f + ndf)) unblockableDef.add(sqIdx(r + ndr, f + ndf));
    } else if (t === "B") {
      for (const [bdr, bdf] of [[1,1],[1,-1],[-1,1],[-1,-1]])
        if (inBounds(r + bdr, f + bdf)) unblockableDef.add(sqIdx(r + bdr, f + bdf));
    } else if (t === "R") {
      for (const [rdr, rdf] of [[1,0],[-1,0],[0,1],[0,-1]])
        if (inBounds(r + rdr, f + rdf)) unblockableDef.add(sqIdx(r + rdr, f + rdf));
    } else if (t === "K" || t === "Q") {
      for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]])
        if (inBounds(r + kdr, f + kdf)) unblockableDef.add(sqIdx(r + kdr, f + kdf));
    }
  }

  // Step 1 (v4A): Simultaneous Greatest Fixpoint of permanently immobilized Attacker pieces across ALL 6 types!
  let attImmob = new Map(); // idx -> uppercase piece type
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = pos.grid[r][f];
      if (colorOf(ch) === attacker) {
        const idx = sqIdx(r, f);
        if (defUnion.has(idx) || between.has(idx)) throw new Error("v4A REJECT: attacker on cycle");
        attImmob.set(idx, ch.toUpperCase());
      }
    }
  }

  while (true) {
    let changed = false;
    const next = new Map();
    for (const [idx, t] of attImmob.entries()) {
      const r = idx >> 3, f = idx & 7;
      let frozen = true;
      if (t === "P") {
        const pdr = attacker === "w" ? 1 : -1;
        const nr = r + pdr;
        if (!inBounds(nr, f) || (!defFixed.has(sqIdx(nr, f)) && !attImmob.has(sqIdx(nr, f)))) frozen = false;
        for (const pdf of [-1, 1]) {
          if (inBounds(nr, f + pdf) && defUnion.has(sqIdx(nr, f + pdf))) frozen = false;
        }
      } else if (t === "N") {
        for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]]) {
          if (inBounds(r + ndr, f + ndf) && !attImmob.has(sqIdx(r + ndr, f + ndf))) frozen = false;
        }
      } else if (t === "B" || t === "R" || t === "Q") {
        const dirs = [];
        if (t === "R" || t === "Q") dirs.push([1,0],[-1,0],[0,1],[0,-1]);
        if (t === "B" || t === "Q") dirs.push([1,1],[1,-1],[-1,1],[-1,-1]);
        for (const [ddr, ddf] of dirs) {
          if (inBounds(r + ddr, f + ddf) && !attImmob.has(sqIdx(r + ddr, f + ddf))) frozen = false;
        }
      } else if (t === "K") {
        for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
          if (inBounds(r + kdr, f + kdf)) {
            const ni = sqIdx(r + kdr, f + kdf);
            if (!attImmob.has(ni) && !unblockableDef.has(ni)) frozen = false;
          }
        }
      }
      if (frozen) next.set(idx, t);
      else changed = true;
    }
    attImmob = next;
    if (!changed) break;
  }

  const permWall = new Set([...defFixed, ...attImmob.keys()]);
  const kingForbidden = new Set([...permWall, ...unblockableDef]);

  // Step 2: Least fixpoint of mobile Attacker reachability over permWall
  const zones = { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() };
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = pos.grid[r][f];
      if (colorOf(ch) === attacker) {
        const idx = sqIdx(r, f);
        if (!attImmob.has(idx)) zones[ch.toUpperCase()].add(idx);
      }
    }
  }
  if (extraMobileZones) {
    for (const t of ["P", "N", "B", "R", "Q", "K"]) {
      if (!extraMobileZones[t]) continue;
      for (const idx of extraMobileZones[t]) {
        if (!defFixed.has(idx) && idx !== aIdx) zones[t].add(idx);
      }
    }
  }

  const rayReach = (idx, dirs, stopSet) => {
    const r = idx >> 3, f = idx & 7;
    const out = [];
    for (const [ddr, ddf] of dirs) {
      let nr = r + ddr, nf = f + ddf;
      while (inBounds(nr, nf)) {
        const ni = sqIdx(nr, nf);
        out.push(ni);
        if (stopSet.has(ni)) break;
        nr += ddr; nf += ddf;
      }
    }
    return out;
  };

  while (true) {
    let changed = false;
    const add = (t, ni) => { if (!zones[t].has(ni)) { zones[t].add(ni); changed = true; } };
    for (const idx of [...zones.N]) {
      const r = idx >> 3, f = idx & 7;
      for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]]) {
        if (inBounds(r + ndr, f + ndf) && !permWall.has(sqIdx(r + ndr, f + ndf))) add("N", sqIdx(r + ndr, f + ndf));
      }
    }
    for (const idx of [...zones.K]) {
      const r = idx >> 3, f = idx & 7;
      for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
        if (inBounds(r + kdr, f + kdf) && !kingForbidden.has(sqIdx(r + kdr, f + kdf))) add("K", sqIdx(r + kdr, f + kdf));
      }
    }
    for (const idx of [...zones.B])
      for (const ni of rayReach(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall)) if (!permWall.has(ni)) add("B", ni);
    for (const idx of [...zones.R])
      for (const ni of rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall)) if (!permWall.has(ni)) add("R", ni);
    for (const idx of [...zones.Q])
      for (const ni of rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall)) if (!permWall.has(ni)) add("Q", ni);
    for (const idx of [...zones.P]) {
      const r = idx >> 3, f = idx & 7;
      const pdr = attacker === "w" ? 1 : -1;
      const promoRank = attacker === "w" ? 7 : 0;
      const startRank = attacker === "w" ? 1 : 6;
      const nr = r + pdr;
      if (inBounds(nr, f)) {
        for (const pdf of [-1, 1]) {
          if (inBounds(nr, f + pdf) && defUnion.has(sqIdx(nr, f + pdf))) add("P", sqIdx(nr, f + pdf));
        }
        const pushIdx = sqIdx(nr, f);
        if (!permWall.has(pushIdx)) {
          if (nr === promoRank) {
            for (const pp of ["Q", "R", "B", "N"]) add(pp, pushIdx);
          } else {
            add("P", pushIdx);
            const nr2 = r + 2 * pdr;
            if (r === startRank && inBounds(nr2, f) && !permWall.has(sqIdx(nr2, f))) add("P", sqIdx(nr2, f));
          }
        }
      }
    }
    if (!changed) break;
  }

  // Step 3: Verify C2 (disjoint reachability) and C4 (zero attacks on defUnion)
  const zoneUnion = new Set([...attImmob.keys(), ...zones.P, ...zones.N, ...zones.B, ...zones.R, ...zones.Q, ...zones.K]);
  for (const idx of zoneUnion) {
    if (defUnion.has(idx) || between.has(idx)) {
      throw new Error(`v4A REJECT: C2 violated (Attacker reaches ${sqName(idx >> 3, idx & 7)})`);
    }
  }

  const allAttacks = new Set();
  const addAtt = (ni) => allAttacks.add(ni);
  for (const [idx, t] of attImmob.entries()) {
    const r = idx >> 3, f = idx & 7;
    if (t === "P") {
      const pdr = attacker === "w" ? 1 : -1;
      for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) addAtt(sqIdx(r + pdr, f + pdf));
    } else if (t === "N") {
      for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
        if (inBounds(r + ndr, f + ndf)) addAtt(sqIdx(r + ndr, f + ndf));
    } else if (t === "K") {
      for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
        if (inBounds(r + kdr, f + kdf)) {
          const ni = sqIdx(r + kdr, f + kdf);
          if (!(defFixed.has(ni) && unblockableDef.has(ni))) addAtt(ni);
        }
      }
    } else if (t === "B") rayReach(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach(addAtt);
    else if (t === "R") rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall).forEach(addAtt);
    else if (t === "Q") rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach(addAtt);
  }
  for (const idx of zones.P) {
    const r = idx >> 3, f = idx & 7;
    const pdr = attacker === "w" ? 1 : -1;
    for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) addAtt(sqIdx(r + pdr, f + pdf));
  }
  for (const idx of zones.N) {
    const r = idx >> 3, f = idx & 7;
    for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
      if (inBounds(r + ndr, f + ndf)) addAtt(sqIdx(r + ndr, f + ndf));
  }
  for (const idx of zones.K) {
    const r = idx >> 3, f = idx & 7;
    for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
      if (inBounds(r + kdr, f + kdf)) {
        const ni = sqIdx(r + kdr, f + kdf);
        if (!(defFixed.has(ni) && unblockableDef.has(ni))) addAtt(ni);
      }
    }
  }
  for (const idx of zones.B) rayReach(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach(addAtt);
  for (const idx of zones.R) rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall).forEach(addAtt);
  for (const idx of zones.Q) rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach(addAtt);

  for (const idx of defUnion) {
    if (allAttacks.has(idx)) {
      throw new Error(`v4A REJECT: C4 violated (Defender square ${sqName(idx >> 3, idx & 7)} attacked!)`);
    }
  }
  return { frozenCount: attImmob.size, wallCount: permWall.size, zoneCount: zoneUnion.size };
}

// ============================================================================
// INDEPENDENT VERIFIER 1B: Theorem v2 Active Self-Healing Breach Fortress!
//   Verifies EVERY (Attacker piece type, breach wall target) sacrifice pair,
//   unobstructed Defender recapture, and recursive D0 + D1 sub-fortresses
//   with ZERO shared code and full conservative Attacker mobile over-approx!
// ============================================================================
function analyzeAbstractStateJS(st, moverChar, sqAStr, sqBStr) {
  const defender = st.defender;
  const attacker = opp(defender);
  const [ar, af] = parseSq(sqAStr);
  const [br, bf] = parseSq(sqBStr);
  const aIdx = sqIdx(ar, af), bIdx = sqIdx(br, bf);
  const mt = moverChar.toUpperCase();
  if (st.defPieces[mt] === undefined || !st.defPieces[mt].has(aIdx)) {
    throw new Error(`v2/v4A REJECT: mover ${moverChar} not found on ${sqAStr}`);
  }
  const defOcc = new Set();
  for (const t of ["P", "N", "B", "R", "Q", "K"]) for (const idx of st.defPieces[t]) defOcc.add(idx);
  if (defOcc.has(bIdx)) throw new Error(`v2/v4A REJECT: cycle target ${sqBStr} occupied by defender`);

  const defFixed = new Set([...defOcc].filter((x) => x !== aIdx));
  const defUnion = new Set([...defOcc, bIdx]);

  const between = new Set();
  const dr = br - ar, df = bf - af;
  if (mt === "K") {
    if (Math.max(Math.abs(dr), Math.abs(df)) !== 1) throw new Error("v2/v4A REJECT: illegal King cycle step");
  } else if (mt === "N") {
    if (!((Math.abs(dr) === 2 && Math.abs(df) === 1) || (Math.abs(dr) === 1 && Math.abs(df) === 2)))
      throw new Error("v2/v4A REJECT: illegal Knight cycle step");
  } else {
    const isOrtho = dr === 0 || df === 0;
    const isDiag = Math.abs(dr) === Math.abs(df);
    if ((mt === "R" && !isOrtho) || (mt === "B" && !isDiag) || (mt === "Q" && !isOrtho && !isDiag))
      throw new Error("v2/v4A REJECT: illegal slider cycle step");
    const sr = Math.sign(dr), sf = Math.sign(df);
    let cr = ar + sr, cf = af + sf;
    while (cr !== br || cf !== bf) {
      const idx = sqIdx(cr, cf);
      if (defFixed.has(idx)) throw new Error("v2/v4A REJECT: defender obstructs cycle");
      between.add(idx);
      cr += sr; cf += sf;
    }
  }

  for (const t of ["P", "N", "B", "R", "Q", "K"]) {
    if (st.attCounts[t] > 0) {
      for (const idx of st.attExact[t]) {
        if (defUnion.has(idx) || between.has(idx)) throw new Error("v2/v4A REJECT: attExact overlaps cycle");
      }
      for (const idx of st.attMobileSeeds[t]) {
        if (defUnion.has(idx) || between.has(idx)) throw new Error("v2/v4A REJECT: attMobileSeeds overlaps cycle");
      }
    }
  }

  const unblockableDef = new Set();
  for (const idx of st.defPieces.P) if (defFixed.has(idx)) {
    const r = idx >> 3, f = idx & 7, pdr = defender === "w" ? 1 : -1;
    for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) unblockableDef.add(sqIdx(r + pdr, f + pdf));
  }
  for (const idx of st.defPieces.N) if (defFixed.has(idx)) {
    const r = idx >> 3, f = idx & 7;
    for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
      if (inBounds(r + ndr, f + ndf)) unblockableDef.add(sqIdx(r + ndr, f + ndf));
  }
  for (const idx of st.defPieces.B) if (defFixed.has(idx)) {
    const r = idx >> 3, f = idx & 7;
    for (const [bdr, bdf] of [[1,1],[1,-1],[-1,1],[-1,-1]])
      if (inBounds(r + bdr, f + bdf)) unblockableDef.add(sqIdx(r + bdr, f + bdf));
  }
  for (const idx of st.defPieces.R) if (defFixed.has(idx)) {
    const r = idx >> 3, f = idx & 7;
    for (const [rdr, rdf] of [[1,0],[-1,0],[0,1],[0,-1]])
      if (inBounds(r + rdr, f + rdf)) unblockableDef.add(sqIdx(r + rdr, f + rdf));
  }
  for (const idx of [...st.defPieces.K, ...st.defPieces.Q]) if (defFixed.has(idx)) {
    const r = idx >> 3, f = idx & 7;
    for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]])
      if (inBounds(r + kdr, f + kdf)) unblockableDef.add(sqIdx(r + kdr, f + kdf));
  }

  // Step 1: Simultaneous greatest fixpoint of immobilized Attacker pieces from attExact
  let attImmob = new Map();
  for (const t of ["P", "N", "B", "R", "Q", "K"]) {
    for (const idx of st.attExact[t]) attImmob.set(idx, t);
  }
  while (true) {
    let changed = false;
    const next = new Map();
    for (const [idx, t] of attImmob.entries()) {
      const r = idx >> 3, f = idx & 7;
      let frozen = true;
      if (t === "P") {
        const pdr = attacker === "w" ? 1 : -1, nr = r + pdr;
        if (!inBounds(nr, f) || (!defFixed.has(sqIdx(nr, f)) && !attImmob.has(sqIdx(nr, f)))) frozen = false;
        for (const pdf of [-1, 1]) if (inBounds(nr, f + pdf) && defUnion.has(sqIdx(nr, f + pdf))) frozen = false;
      } else if (t === "N") {
        for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
          if (inBounds(r + ndr, f + ndf) && !attImmob.has(sqIdx(r + ndr, f + ndf))) frozen = false;
      } else if (t === "B" || t === "R" || t === "Q") {
        const dirs = [];
        if (t === "R" || t === "Q") dirs.push([1,0],[-1,0],[0,1],[0,-1]);
        if (t === "B" || t === "Q") dirs.push([1,1],[1,-1],[-1,1],[-1,-1]);
        for (const [ddr, ddf] of dirs)
          if (inBounds(r + ddr, f + ddf) && !attImmob.has(sqIdx(r + ddr, f + ddf))) frozen = false;
      } else if (t === "K") {
        for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]])
          if (inBounds(r + kdr, f + kdf)) {
            const ni = sqIdx(r + kdr, f + kdf);
            if (!attImmob.has(ni) && !unblockableDef.has(ni)) frozen = false;
          }
      }
      if (frozen) next.set(idx, t);
      else changed = true;
    }
    attImmob = next;
    if (!changed) break;
  }

  const attImmobByType = { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() };
  for (const [idx, t] of attImmob.entries()) attImmobByType[t].add(idx);

  const permWall = new Set([...defFixed, ...attImmob.keys()]);
  const kingForbidden = new Set([...permWall, ...unblockableDef]);

  const zones = { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() };
  for (const t of ["P", "N", "B", "R", "Q", "K"]) {
    if (st.attCounts[t] === 0) continue;
    for (const idx of st.attExact[t]) if (!attImmob.has(idx)) zones[t].add(idx);
    for (const idx of st.attMobileSeeds[t]) if (!permWall.has(idx)) zones[t].add(idx);
  }

  const rayReach = (idx, dirs, stopSet) => {
    const r = idx >> 3, f = idx & 7, out = [];
    for (const [ddr, ddf] of dirs) {
      let nr = r + ddr, nf = f + ddf;
      while (inBounds(nr, nf)) {
        const ni = sqIdx(nr, nf);
        out.push(ni);
        if (stopSet.has(ni)) break;
        nr += ddr; nf += ddf;
      }
    }
    return out;
  };

  while (true) {
    let changed = false;
    const add = (t, ni) => { if (!zones[t].has(ni)) { zones[t].add(ni); changed = true; } };
    for (const idx of [...zones.N]) {
      const r = idx >> 3, f = idx & 7;
      for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
        if (inBounds(r + ndr, f + ndf) && !permWall.has(sqIdx(r + ndr, f + ndf))) add("N", sqIdx(r + ndr, f + ndf));
    }
    for (const idx of [...zones.K]) {
      const r = idx >> 3, f = idx & 7;
      for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]])
        if (inBounds(r + kdr, f + kdf) && !kingForbidden.has(sqIdx(r + kdr, f + kdf))) add("K", sqIdx(r + kdr, f + kdf));
    }
    for (const idx of [...zones.B])
      for (const ni of rayReach(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall)) if (!permWall.has(ni)) add("B", ni);
    for (const idx of [...zones.R])
      for (const ni of rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall)) if (!permWall.has(ni)) add("R", ni);
    for (const idx of [...zones.Q])
      for (const ni of rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall)) if (!permWall.has(ni)) add("Q", ni);
    for (const idx of [...zones.P]) {
      const r = idx >> 3, f = idx & 7, pdr = attacker === "w" ? 1 : -1;
      const promoRank = attacker === "w" ? 7 : 0, startRank = attacker === "w" ? 1 : 6, nr = r + pdr;
      if (inBounds(nr, f)) {
        for (const pdf of [-1, 1]) if (inBounds(nr, f + pdf) && defUnion.has(sqIdx(nr, f + pdf))) add("P", sqIdx(nr, f + pdf));
        const pushIdx = sqIdx(nr, f);
        if (!permWall.has(pushIdx)) {
          if (nr === promoRank) { for (const pp of ["Q", "R", "B", "N"]) add(pp, pushIdx); }
          else {
            add("P", pushIdx);
            const nr2 = r + 2 * pdr;
            if (r === startRank && inBounds(nr2, f) && !permWall.has(sqIdx(nr2, f))) add("P", sqIdx(nr2, f));
          }
        }
      }
    }
    if (!changed) break;
  }

  const zoneUnion = new Set([...attImmob.keys(), ...zones.P, ...zones.N, ...zones.B, ...zones.R, ...zones.Q, ...zones.K]);
  const attacksByType = { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() };
  const addA = (t, ni) => attacksByType[t].add(ni);

  for (const [idx, t] of attImmob.entries()) {
    const r = idx >> 3, f = idx & 7;
    if (t === "P") {
      const pdr = attacker === "w" ? 1 : -1;
      for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) addA("P", sqIdx(r + pdr, f + pdf));
    } else if (t === "N") {
      for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
        if (inBounds(r + ndr, f + ndf)) addA("N", sqIdx(r + ndr, f + ndf));
    } else if (t === "K") {
      for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]])
        if (inBounds(r + kdr, f + kdf)) {
          const ni = sqIdx(r + kdr, f + kdf);
          if (!(defFixed.has(ni) && unblockableDef.has(ni))) addA("K", ni);
        }
    } else if (t === "B") rayReach(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach((x) => addA("B", x));
    else if (t === "R") rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall).forEach((x) => addA("R", x));
    else if (t === "Q") rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach((x) => addA("Q", x));
  }
  for (const idx of zones.P) {
    const r = idx >> 3, f = idx & 7, pdr = attacker === "w" ? 1 : -1;
    for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) addA("P", sqIdx(r + pdr, f + pdf));
  }
  for (const idx of zones.N) {
    const r = idx >> 3, f = idx & 7;
    for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
      if (inBounds(r + ndr, f + ndf)) addA("N", sqIdx(r + ndr, f + ndf));
  }
  for (const idx of zones.K) {
    const r = idx >> 3, f = idx & 7;
    for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]])
      if (inBounds(r + kdr, f + kdf)) {
        const ni = sqIdx(r + kdr, f + kdf);
        if (!(defFixed.has(ni) && unblockableDef.has(ni))) addA("K", ni);
      }
  }
  for (const idx of zones.B) rayReach(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach((x) => addA("B", x));
  for (const idx of zones.R) rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall).forEach((x) => addA("R", x));
  for (const idx of zones.Q) rayReach(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach((x) => addA("Q", x));

  const allAttacks = new Set();
  for (const t of ["P", "N", "B", "R", "Q", "K"]) for (const ni of attacksByType[t]) allAttacks.add(ni);

  return { aIdx, bIdx, mt, defFixed, defUnion, between, attImmob, attImmobByType, permWall, zones, zoneUnion, attacksByType, allAttacks };
}

function abstractStateFromPosJS(pos, defender) {
  assertLegalPosition(pos);
  if (pos.ep !== "-" || pos.castling !== "-") {
    throw new Error(`v2/v4A REJECT: castling/ep must be clear (${toFenNoClocks(pos)})`);
  }
  const attacker = opp(defender);
  const st = {
    defender,
    defPieces: { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() },
    attExact: { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() },
    attMobileSeeds: { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() },
    attCounts: { P: 0, N: 0, B: 0, R: 0, Q: 0, K: 0 },
  };
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = pos.grid[r][f];
      if (!ch) continue;
      const t = ch.toUpperCase(), idx = sqIdx(r, f);
      if (colorOf(ch) === defender) st.defPieces[t].add(idx);
      else { st.attExact[t].add(idx); st.attCounts[t]++; }
    }
  }
  return st;
}

function verifyAbstractCertRecJS(st, node, stats = { nodes: 0, breaches: 0 }) {
  stats.nodes++;
  if (!node || !node.mover_piece || !node.cycle_sq_a || !node.cycle_sq_b) {
    throw new Error("v2/v4A REJECT: missing mover/cycle fields");
  }
  const ra = analyzeAbstractStateJS(st, node.mover_piece, node.cycle_sq_a, node.cycle_sq_b);
  const breaches = node.breaches || [];

  for (const idx of ra.zoneUnion) {
    if (ra.defUnion.has(idx) || ra.between.has(idx)) {
      throw new Error(`v2/v4A REJECT: C2 violated (Attacker reaches ${sqName(idx >> 3, idx & 7)})`);
    }
  }

  if (breaches.length === 0) {
    for (const idx of ra.defUnion) {
      if (ra.allAttacks.has(idx)) {
        throw new Error(`v2/v4A REJECT: passive C4 violated (Defender square ${sqName(idx >> 3, idx & 7)} attacked!)`);
      }
    }
    return { frozenCount: ra.attImmob.size, wallCount: ra.permWall.size, zoneCount: ra.zoneUnion.size, stats };
  }

  // Active Self-Healing Breach Verification!
  if (ra.zones.P.size > 0) throw new Error("v2 REJECT: mobile attacker pawns in active fortress");
  for (const idx of [ra.aIdx, ra.bIdx, ...st.defPieces.K]) {
    if (ra.allAttacks.has(idx)) throw new Error(`v2 REJECT: cycle/king square ${sqName(idx >> 3, idx & 7)} attacked!`);
  }
  const breachTargets = new Set([...ra.allAttacks].filter((idx) => ra.defFixed.has(idx)));
  for (const idx of breachTargets) {
    if (ra.attacksByType.K.has(idx)) throw new Error(`v2 REJECT: attacker king attacks breach square ${sqName(idx >> 3, idx & 7)}`);
  }

  const defPieceTypeAt = (idx) => {
    for (const t of ["P", "N", "B", "R", "Q", "K"]) if (st.defPieces[t].has(idx)) return t;
    return null;
  };
  const canRecaptureUnobstructed = (rType, rIdx, tIdx, obs) => {
    const r0 = rIdx >> 3, f0 = rIdx & 7, r1 = tIdx >> 3, f1 = tIdx & 7;
    if (rType === "P") {
      const pdr = st.defender === "w" ? 1 : -1;
      const promoR = st.defender === "w" ? 7 : 0;
      return r1 !== promoR && r0 + pdr === r1 && Math.abs(f1 - f0) === 1;
    }
    const dr = r1 - r0, df = f1 - f0;
    if (rType === "N") return (Math.abs(dr) === 2 && Math.abs(df) === 1) || (Math.abs(dr) === 1 && Math.abs(df) === 2);
    if (rType === "K") return Math.max(Math.abs(dr), Math.abs(df)) === 1;
    const isOrtho = dr === 0 || df === 0, isDiag = Math.abs(dr) === Math.abs(df);
    if ((rType === "R" && !isOrtho) || (rType === "B" && !isDiag) || (rType === "Q" && !isOrtho && !isDiag)) return false;
    const sr = Math.sign(dr), sf = Math.sign(df);
    let cr = r0 + sr, cf = f0 + sf;
    while (cr !== r1 || cf !== f1) {
      if (obs.has(sqIdx(cr, cf))) return false;
      cr += sr; cf += sf;
    }
    return true;
  };
  const obsUnion = new Set([...ra.defUnion, ...ra.zoneUnion]);

  for (const pAtt of ["N", "B", "R", "Q"]) {
    const mobileCnt = st.attCounts[pAtt] - ra.attImmobByType[pAtt].size;
    if (mobileCnt <= 0) continue;
    for (const tIdx of breachTargets) {
      if (!ra.attacksByType[pAtt].has(tIdx)) continue;
      const tName = sqName(tIdx >> 3, tIdx & 7);
      const hit = breaches.find((b) => b.attacker_piece.toUpperCase() === pAtt && b.target_sq === tName);
      if (!hit) throw new Error(`v2 REJECT: uncovered breach (${pAtt} on ${tName})`);
      stats.breaches++;
      const rType = hit.recap_piece.toUpperCase();
      const [rr, rf] = parseSq(hit.recap_from_sq);
      const rIdx = sqIdx(rr, rf);
      if (!st.defPieces[rType].has(rIdx) || !ra.defFixed.has(rIdx) || rIdx === tIdx) {
        throw new Error(`v2 REJECT: invalid recapturing piece ${hit.recap_piece}@${hit.recap_from_sq}`);
      }
      if (!canRecaptureUnobstructed(rType, rIdx, tIdx, obsUnion)) {
        throw new Error(`v2 REJECT: obstructed/illegal recapture ${hit.recap_piece}(${hit.recap_from_sq}->${tName})`);
      }
      const victim = defPieceTypeAt(tIdx);
      const cloneSub = (moveCycleToB) => {
        const sub = {
          defender: st.defender,
          defPieces: {},
          attExact: {},
          attMobileSeeds: {},
          attCounts: { ...st.attCounts },
        };
        for (const t of ["P", "N", "B", "R", "Q", "K"]) sub.defPieces[t] = new Set(st.defPieces[t]);
        sub.defPieces[victim].delete(tIdx);
        sub.defPieces[rType].delete(rIdx);
        sub.defPieces[rType].add(tIdx);
        if (moveCycleToB) {
          sub.defPieces[ra.mt].delete(ra.aIdx);
          sub.defPieces[ra.mt].add(ra.bIdx);
        }
        sub.attCounts[pAtt]--;
        const subDefOcc = new Set();
        for (const t of ["P", "N", "B", "R", "Q", "K"]) for (const x of sub.defPieces[t]) subDefOcc.add(x);
        for (const t of ["P", "N", "B", "R", "Q", "K"]) {
          sub.attExact[t] = new Set(ra.attImmobByType[t]);
          const remMob = sub.attCounts[t] - sub.attExact[t].size;
          sub.attMobileSeeds[t] = remMob > 0 ? new Set([...ra.zones[t]].filter((x) => !subDefOcc.has(x))) : new Set();
        }
        return sub;
      };
      if (!hit.sub_cert || !hit.sub_cert_d1) {
        throw new Error(`v2 REJECT: missing sub_cert / sub_cert_d1 on breach ${pAtt}x${tName}`);
      }
      const subD0 = cloneSub(false);
      verifyAbstractCertRecJS(subD0, hit.sub_cert, stats);
      // Verify Defender King is not attacked in subD0!
      const ra0 = analyzeAbstractStateJS(subD0, hit.sub_cert.mover_piece, hit.sub_cert.cycle_sq_a, hit.sub_cert.cycle_sq_b);
      for (const kSq of subD0.defPieces.K) if (ra0.allAttacks.has(kSq)) throw new Error("v2 REJECT: king exposed after D0 recapture");

      const subD1 = cloneSub(true);
      verifyAbstractCertRecJS(subD1, hit.sub_cert_d1, stats);
      const ra1 = analyzeAbstractStateJS(subD1, hit.sub_cert_d1.mover_piece, hit.sub_cert_d1.cycle_sq_a, hit.sub_cert_d1.cycle_sq_b);
      for (const kSq of subD1.defPieces.K) if (ra1.allAttacks.has(kSq)) throw new Error("v2 REJECT: king exposed after D1 recapture");
    }
  }
  return { frozenCount: ra.attImmob.size, wallCount: ra.permWall.size, zoneCount: ra.zoneUnion.size, stats };
}

// ============================================================================
// INDEPENDENT VERIFIER 2: Theorem v4B/v6D Co-Inductive Reactive Fortress Graph!
//   Supports both legacy inline `sub_reactive` and Proof-DAG `shared_sub_certs`
//   with strict per-transition well-founded measure descent (zero circularity)!
// ============================================================================
function verifyReactiveCert(
  rc,
  stats = { defStates: 0, attStates: 0, attMovesChecked: 0, exitsVerified: 0, subCerts: 0, tbLeaves: new Set() },
  entryPos = null,
  sharedPool = null,
  visitedByCert = new Map(),
  parentMeas = null,
) {
  if (!rc || rc.version !== "REACTIVE_FORTRESS_V4B_1") {
    throw new Error(`v4B REJECT: bad version ${rc && rc.version}`);
  }
  const defender = rc.defender;
  const startPos = entryPos || parseFen(rc.root_fen);
  assertLegalPosition(startPos);
  const startFen = toFenNoClocks(startPos);
  const startMeas = irrevMeasure(startPos.grid);
  const strat = rc.defender_strategy || {};
  const exits = rc.exit_witnesses || {};

  if (!parentMeas) {
    if (startFen !== rc.root_fen) {
      throw new Error(`v4B REJECT: root FEN mismatch (${startFen} vs ${rc.root_fen})`);
    }
    sharedPool = rc.shared_sub_certs || null;
  } else {
    if (!measureLess(startMeas, parentMeas)) {
      throw new Error(`v4B REJECT: non-decreasing measure entering sub-certificate at ${startFen}`);
    }
    if (Object.prototype.hasOwnProperty.call(exits, startFen)) {
      throw new Error(`v4B REJECT: shared sub-cert entry ${startFen} cannot be an immediate exit`);
    }
  }

  let visited = visitedByCert.get(rc);
  if (!visited) {
    visited = new Set();
    visitedByCert.set(rc, visited);
  }
  if (visited.has(startFen)) {
    return stats;
  }

  const verifySubTarget = (pos, fromMeas, w) => {
    const tMeas = irrevMeasure(pos.grid);
    if (!measureLess(tMeas, fromMeas)) {
      throw new Error(`v4B REJECT: non-decreasing measure on REACTIVE_SUB at ${toFenNoClocks(pos)}`);
    }
    if (w.sub_cert_ref) {
      if (!sharedPool || !Object.prototype.hasOwnProperty.call(sharedPool, w.sub_cert_ref)) {
        throw new Error(`v4B REJECT: unknown shared sub_cert_ref ${w.sub_cert_ref} at ${toFenNoClocks(pos)}`);
      }
      const sub = sharedPool[w.sub_cert_ref];
      if (!sub || sub.defender !== defender) {
        throw new Error(`v4B REJECT: shared sub-cert ${w.sub_cert_ref} defender mismatch`);
      }
      stats.subCerts++;
      verifyReactiveCert(sub, stats, pos, sharedPool, visitedByCert, fromMeas);
      return;
    }
    if (!w.sub_reactive || w.sub_reactive.root_fen !== toFenNoClocks(pos)) {
      throw new Error(`v4B REJECT: sub_reactive root mismatch at ${toFenNoClocks(pos)}`);
    }
    if (w.sub_reactive.defender !== defender) {
      throw new Error(`v4B REJECT: inline sub_reactive defender mismatch`);
    }
    stats.subCerts++;
    const nextPool = w.sub_reactive.shared_sub_certs || sharedPool;
    verifyReactiveCert(w.sub_reactive, stats, pos, nextPool, visitedByCert, fromMeas);
  };

  const verifyExit = (pos, fromMeas, w) => {
    stats.exitsVerified++;
    switch (w.kind) {
      case "INSUFFICIENT":
        if (!isInsufficientMaterial(pos.grid)) throw new Error(`v4B REJECT: false INSUFFICIENT at ${toFenNoClocks(pos)}`);
        return;
      case "ATTACKER_BARE_KING":
        if (!isAttackerBareKing(pos.grid, defender)) throw new Error(`v4B REJECT: false ATTACKER_BARE_KING at ${toFenNoClocks(pos)}`);
        return;
      case "STALEMATE": {
        const ms = generateLegalMoves(pos);
        if (ms.length !== 0) throw new Error(`v4B REJECT: STALEMATE has legal moves at ${toFenNoClocks(pos)}`);
        if (inCheck(pos.grid, pos.side) && pos.side === defender) {
          throw new Error(`v4B REJECT: defender checkmated at ${toFenNoClocks(pos)}`);
        }
        return;
      }
      case "REACTIVE_SUB": {
        verifySubTarget(pos, fromMeas, w);
        return;
      }
      case "FORTRESS_V4A": {
        if (!w.fortress_mover || !w.fortress_sq_a || !w.fortress_sq_b) {
          throw new Error(`v4B REJECT: missing v4A cycle witness at ${toFenNoClocks(pos)}`);
        }
        verifyPassiveOrV4AOnBoard(pos, defender, w.fortress_mover, w.fortress_sq_a, w.fortress_sq_b);
        return;
      }
      case "TB8": {
        if (!tb8Bin || !tb8Dir) {
          throw new Error(`v4B REJECT: TB8 exit at ${toFenNoClocks(pos)} requires --tb8-bin and --tb8-dir to independently verify`);
        }
        const fen = toFenNoClocks(pos);
        let pc = 0;
        for (let r = 0; r < 8; r++) for (let f = 0; f < 8; f++) if (pos.grid[r][f]) pc++;
        if (pc > 6) throw new Error(`v4B REJECT: TB8 exit has ${pc} > 6 pieces at ${fen}`);
        stats.tbLeaves.add(`${fen}|${defender}`);
        return;
      }
      case "DEFENDER_REPLY": {
        if (pos.side !== defender) throw new Error(`v4B REJECT: DEFENDER_REPLY on attacker turn at ${toFenNoClocks(pos)}`);
        if (!measureLess(irrevMeasure(pos.grid), fromMeas)) {
          throw new Error(`v4B REJECT: non-decreasing measure on DEFENDER_REPLY at ${toFenNoClocks(pos)}`);
        }
        const ms = generateLegalMoves(pos);
        const hit = ms.find((m) => m.uci === w.reply_uci);
        if (!hit) throw new Error(`v4B REJECT: illegal reply ${w.reply_uci} at ${toFenNoClocks(pos)}`);
        const child = hit.next;
        verifyExit(child, fromMeas, {
          kind: w.sub_kind,
          sub_reactive: w.sub_reactive,
          sub_cert_ref: w.sub_cert_ref,
          fortress_mover: w.fortress_mover,
          fortress_sq_a: w.fortress_sq_a,
          fortress_sq_b: w.fortress_sq_b,
        });
        return;
      }
      default:
        throw new Error(`v4B REJECT: unsupported/unverified exit kind ${w.kind} at ${toFenNoClocks(pos)}`);
    }
  };

  visited.add(startFen);
  const queue = [{ pos: startPos, fromMeas: startMeas }];

  for (let head = 0; head < queue.length; head++) {
    const { pos: cur, fromMeas } = queue[head];
    const fen = toFenNoClocks(cur);

    if (Object.prototype.hasOwnProperty.call(exits, fen)) {
      verifyExit(cur, fromMeas, exits[fen]);
      continue;
    }
    if (isInsufficientMaterial(cur.grid) || isAttackerBareKing(cur.grid, defender)) {
      continue;
    }
    const moves = generateLegalMoves(cur);
    if (moves.length === 0) {
      if (inCheck(cur.grid, cur.side) && cur.side === defender) {
        throw new Error(`v4B REJECT: defender checkmated at ${fen}`);
      }
      continue;
    }

    const curMeas = irrevMeasure(cur.grid);
    if (cur.side === defender) {
      stats.defStates++;
      const uci = strat[fen];
      if (!uci) throw new Error(`v4B REJECT: missing defender witness move at ${fen}`);
      const hit = moves.find((m) => m.uci === uci);
      if (!hit) throw new Error(`v4B REJECT: illegal defender witness move ${uci} at ${fen}`);
      const cfen = toFenNoClocks(hit.next);
      if (!visited.has(cfen)) {
        visited.add(cfen);
        queue.push({ pos: hit.next, fromMeas: curMeas });
      }
    } else {
      stats.attStates++;
      for (const m of moves) {
        stats.attMovesChecked++;
        const cfen = toFenNoClocks(m.next);
        if (!visited.has(cfen)) {
          visited.add(cfen);
          queue.push({ pos: m.next, fromMeas: curMeas });
        }
      }
    }
  }
  return stats;
}

// ============================================================================
// INDEPENDENT VERIFIER 3: Theorem v5 Hybrid Abstract BG + Exact Co-Inductive!
// ============================================================================
function maskStringToSet(str) {
  const bi = BigInt(str || "0");
  const s = new Set();
  for (let i = 0; i < 64; i++) {
    if ((bi >> BigInt(i)) & 1n) s.add(i);
  }
  return s;
}

function setToBigIntMask(s) {
  let bi = 0n;
  for (const idx of s) bi |= 1n << BigInt(idx);
  return bi;
}

function setsOverlap(a, b) {
  for (const x of a) if (b.has(x)) return true;
  return false;
}

function rayReachJS(idx, dirs, stopSet) {
  const r = idx >> 3, f = idx & 7;
  const out = [];
  for (const [ddr, ddf] of dirs) {
    let nr = r + ddr, nf = f + ddf;
    while (inBounds(nr, nf)) {
      const ni = sqIdx(nr, nf);
      out.push(ni);
      if (stopSet.has(ni)) break;
      nr += ddr; nf += ddf;
    }
  }
  return out;
}

function computeHybridAbstractGeometryJS(fullRoot, defender, bgSquaresList, defBoxSet) {
  const attacker = opp(defender);
  const bgSeeds = { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() };
  const bgMaskSet = new Set();

  for (const s of bgSquaresList || []) {
    const [r, f] = parseSq(s);
    if (!inBounds(r, f)) throw new Error(`v5 REJECT: bad BG square ${s}`);
    const ch = fullRoot.grid[r][f];
    if (colorOf(ch) !== attacker || ch.toUpperCase() === "K") {
      throw new Error(`v5 REJECT: BG square ${s} does not hold non-King Attacker piece`);
    }
    const idx = sqIdx(r, f);
    if (bgMaskSet.has(idx)) throw new Error(`v5 REJECT: duplicate BG square ${s}`);
    bgMaskSet.add(idx);
    bgSeeds[ch.toUpperCase()].add(idx);
  }

  // DefStatic = Defender pawns
  const defStatic = new Set();
  const unblockableDef = new Set();
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = fullRoot.grid[r][f];
      if (colorOf(ch) === defender && ch.toUpperCase() === "P") {
        const idx = sqIdx(r, f);
        defStatic.add(idx);
        const pdr = defender === "w" ? 1 : -1;
        for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) unblockableDef.add(sqIdx(r + pdr, f + pdf));
      }
    }
  }
  const defAllSet = new Set([...defStatic, ...defBoxSet]);

  // Step 1: Simultaneous all-piece frozen Attacker greatest fixpoint against `defStatic | defBoxSet`
  let attFrozen = new Map();
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = fullRoot.grid[r][f];
      if (colorOf(ch) === attacker) {
        const idx = sqIdx(r, f);
        if (!defAllSet.has(idx)) attFrozen.set(idx, ch.toUpperCase());
      }
    }
  }
  while (true) {
    let changed = false;
    const next = new Map();
    for (const [idx, t] of attFrozen.entries()) {
      const r = idx >> 3, f = idx & 7;
      let frozen = true;
      if (t === "P") {
        const pdr = attacker === "w" ? 1 : -1;
        const nr = r + pdr;
        if (!inBounds(nr, f) || (!defStatic.has(sqIdx(nr, f)) && !attFrozen.has(sqIdx(nr, f)))) frozen = false;
        for (const pdf of [-1, 1]) if (inBounds(nr, f + pdf) && defAllSet.has(sqIdx(nr, f + pdf))) frozen = false;
      } else if (t === "N") {
        for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]]) {
          if (inBounds(r + ndr, f + ndf) && !attFrozen.has(sqIdx(r + ndr, f + ndf))) frozen = false;
        }
      } else if (t === "B" || t === "R" || t === "Q") {
        const dirs = [];
        if (t === "R" || t === "Q") dirs.push([1,0],[-1,0],[0,1],[0,-1]);
        if (t === "B" || t === "Q") dirs.push([1,1],[1,-1],[-1,1],[-1,-1]);
        for (const [ddr, ddf] of dirs) {
          if (inBounds(r + ddr, f + ddf) && !attFrozen.has(sqIdx(r + ddr, f + ddf))) frozen = false;
        }
      } else if (t === "K") {
        for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
          if (inBounds(r + kdr, f + kdf)) {
            const ni = sqIdx(r + kdr, f + kdf);
            if (!attFrozen.has(ni) && !unblockableDef.has(ni)) frozen = false;
          }
        }
      }
      if (frozen) next.set(idx, t);
      else changed = true;
    }
    attFrozen = next;
    if (!changed) break;
  }

  const attFrozenSet = new Set(attFrozen.keys());
  if (setsOverlap(attFrozenSet, bgMaskSet)) throw new Error("v5 REJECT: BG overlaps AttFrozen");
  const permWall = new Set([...defStatic, ...attFrozenSet]);
  if (setsOverlap(defBoxSet, permWall)) throw new Error("v5 REJECT: DefBox overlaps PermWall");

  // Step 2: Least fixpoint of `BG_zone[P..K]` & `BG_attacks` over `permWall`
  const bgZones = { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() };
  for (const t of ["P", "N", "B", "R", "Q", "K"]) {
    for (const idx of bgSeeds[t]) if (!permWall.has(idx)) bgZones[t].add(idx);
  }
  const kingForbidden = new Set([...permWall, ...unblockableDef]);
  while (true) {
    let changed = false;
    const add = (t, ni) => { if (!bgZones[t].has(ni)) { bgZones[t].add(ni); changed = true; } };
    for (const idx of [...bgZones.N]) {
      const r = idx >> 3, f = idx & 7;
      for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]]) {
        if (inBounds(r + ndr, f + ndf) && !permWall.has(sqIdx(r + ndr, f + ndf))) add("N", sqIdx(r + ndr, f + ndf));
      }
    }
    for (const idx of [...bgZones.K]) {
      const r = idx >> 3, f = idx & 7;
      for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
        if (inBounds(r + kdr, f + kdf) && !kingForbidden.has(sqIdx(r + kdr, f + kdf))) add("K", sqIdx(r + kdr, f + kdf));
      }
    }
    for (const idx of [...bgZones.B])
      for (const ni of rayReachJS(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall)) if (!permWall.has(ni)) add("B", ni);
    for (const idx of [...bgZones.R])
      for (const ni of rayReachJS(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall)) if (!permWall.has(ni)) add("R", ni);
    for (const idx of [...bgZones.Q])
      for (const ni of rayReachJS(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall)) if (!permWall.has(ni)) add("Q", ni);
    for (const idx of [...bgZones.P]) {
      const r = idx >> 3, f = idx & 7;
      const pdr = attacker === "w" ? 1 : -1;
      const promoRank = attacker === "w" ? 7 : 0;
      const startRank = attacker === "w" ? 1 : 6;
      const nr = r + pdr;
      if (inBounds(nr, f)) {
        for (const pdf of [-1, 1]) if (inBounds(nr, f + pdf) && defAllSet.has(sqIdx(nr, f + pdf))) add("P", sqIdx(nr, f + pdf));
        const pushIdx = sqIdx(nr, f);
        if (!permWall.has(pushIdx)) {
          if (nr === promoRank) {
            for (const pp of ["Q", "R", "B", "N"]) add(pp, pushIdx);
          } else {
            add("P", pushIdx);
            const nr2 = r + 2 * pdr;
            if (r === startRank && inBounds(nr2, f) && !permWall.has(sqIdx(nr2, f))) add("P", sqIdx(nr2, f));
          }
        }
      }
    }
    if (!changed) break;
  }

  const bgZoneUnion = new Set();
  for (const t of ["P", "N", "B", "R", "Q", "K"]) for (const idx of bgZones[t]) bgZoneUnion.add(idx);

  const bgAttacks = new Set();
  const addA = (ni) => bgAttacks.add(ni);
  for (const idx of bgZones.P) {
    const r = idx >> 3, f = idx & 7;
    const pdr = attacker === "w" ? 1 : -1;
    for (const pdf of [-1, 1]) if (inBounds(r + pdr, f + pdf)) addA(sqIdx(r + pdr, f + pdf));
  }
  for (const idx of bgZones.N) {
    const r = idx >> 3, f = idx & 7;
    for (const [ndr, ndf] of [[-2,-1],[-2,1],[-1,-2],[-1,2],[1,-2],[1,2],[2,-1],[2,1]])
      if (inBounds(r + ndr, f + ndf)) addA(sqIdx(r + ndr, f + ndf));
  }
  for (const idx of bgZones.K) {
    const r = idx >> 3, f = idx & 7;
    for (const [kdr, kdf] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]])
      if (inBounds(r + kdr, f + kdf)) addA(sqIdx(r + kdr, f + kdf));
  }
  for (const idx of bgZones.B) rayReachJS(idx, [[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach(addA);
  for (const idx of bgZones.R) rayReachJS(idx, [[1,0],[-1,0],[0,1],[0,-1]], permWall).forEach(addA);
  for (const idx of bgZones.Q) rayReachJS(idx, [[1,0],[-1,0],[0,1],[0,-1],[1,1],[1,-1],[-1,1],[-1,-1]], permWall).forEach(addA);

  // Step 3: Rule (H1b) ShieldableMask — squares strictly behind BG_zone along any Defender slider ray
  const shieldable = new Set();
  if (bgZoneUnion.size > 0) {
    let hasLightB = false, hasDarkB = false, hasR = false, hasQ = false;
    for (let r = 0; r < 8; r++) {
      for (let f = 0; f < 8; f++) {
        const ch = fullRoot.grid[r][f];
        if (colorOf(ch) !== defender) continue;
        const t = ch.toUpperCase();
        if (t === "B") { if (((r + f) & 1) === 0) hasDarkB = true; else hasLightB = true; }
        else if (t === "R") hasR = true;
        else if (t === "Q") hasQ = true;
      }
    }
    const trace = (idx, dr, df) => {
      let r = (idx >> 3) + dr, f = (idx & 7) + df;
      let passedBG = false;
      while (inBounds(r, f)) {
        const s = sqIdx(r, f);
        if (permWall.has(s)) break;
        if (passedBG) shieldable.add(s);
        if (bgZoneUnion.has(s)) passedBG = true;
        r += dr; f += df;
      }
    };
    if (hasR || hasQ) {
      for (const idx of defBoxSet) for (const [dr, df] of [[1,0],[-1,0],[0,1],[0,-1]]) trace(idx, dr, df);
    }
    if (hasLightB || hasDarkB || hasQ) {
      for (const idx of defBoxSet) {
        const col = ((idx >> 3) + (idx & 7)) & 1;
        if (!hasQ && ((col === 0 && !hasDarkB) || (col === 1 && !hasLightB))) continue;
        for (const [dr, df] of [[1,1],[1,-1],[-1,1],[-1,-1]]) trace(idx, dr, df);
      }
    }
  }

  return { bgSeeds, bgMaskSet, defStatic, defAllSet, attFrozenSet, permWall, bgZones, bgZoneUnion, bgAttacks, shieldable };
}

function isDefenderMoveBGSafeJS(pos, uci, bgZoneUnion, bgAttacks) {
  const [r0, f0] = parseSq(uci.slice(0, 2));
  const [r1, f1] = parseSq(uci.slice(2, 4));
  const toIdx = sqIdx(r1, f1);
  if (bgZoneUnion.has(toIdx) || bgAttacks.has(toIdx)) return false;
  const ch = pos.grid[r0][f0];
  const t = ch ? ch.toUpperCase() : "";
  if (t === "B" || t === "R" || t === "Q") {
    const sr = Math.sign(r1 - r0), sf = Math.sign(f1 - f0);
    let cr = r0 + sr, cf = f0 + sf;
    while (cr !== r1 || cf !== f1) {
      if (bgZoneUnion.has(sqIdx(cr, cf))) return false;
      cr += sr; cf += sf;
    }
  }
  return true;
}

function canBGInterposeAttCheckJS(grid, attacker, bgZoneUnion) {
  if (bgZoneUnion.size === 0) return false;
  const defender = opp(attacker);
  const kCh = attacker === "w" ? "K" : "k";
  let kr = -1, kf = -1;
  for (let r = 0; r < 8; r++) for (let f = 0; f < 8; f++) if (grid[r][f] === kCh) { kr = r; kf = f; }
  if (kr < 0) throw new Error("Missing attacker king");

  const checkers = [];
  for (let r = 0; r < 8; r++) {
    for (let f = 0; f < 8; f++) {
      const ch = grid[r][f];
      if (colorOf(ch) !== defender) continue;
      const t = ch.toUpperCase();
      if (t === "P") {
        const dr = defender === "w" ? 1 : -1;
        if (r + dr === kr && Math.abs(f - kf) === 1) checkers.push({ r, f, slider: false });
      } else if (t === "N") {
        const dr = Math.abs(r - kr), df = Math.abs(f - kf);
        if ((dr === 2 && df === 1) || (dr === 1 && df === 2)) checkers.push({ r, f, slider: false });
      } else if (t === "B" || t === "R" || t === "Q") {
        const dirs = [];
        if (t === "R" || t === "Q") dirs.push([1,0],[-1,0],[0,1],[0,-1]);
        if (t === "B" || t === "Q") dirs.push([1,1],[1,-1],[-1,1],[-1,-1]);
        for (const [dr, df] of dirs) {
          let nr = r + dr, nf = f + df;
          while (inBounds(nr, nf)) {
            if (nr === kr && nf === kf) { checkers.push({ r, f, slider: true }); break; }
            if (grid[nr][nf]) break;
            nr += dr; nf += df;
          }
        }
      }
    }
  }
  if (checkers.length !== 1 || !checkers[0].slider) return false;
  const c = checkers[0];
  const sr = Math.sign(kr - c.r), sf = Math.sign(kf - c.f);
  let cr = c.r + sr, cf = c.f + sf;
  while (cr !== kr || cf !== kf) {
    if (bgZoneUnion.has(sqIdx(cr, cf))) return true;
    cr += sr; cf += sf;
  }
  return false;
}

function verifyHybridCert(hc, stats = { defStates: 0, attStates: 0, attMovesChecked: 0, tempoPasses: 0, exitsVerified: 0, subCerts: 0 }) {
  if (!hc || hc.version !== "HYBRID_FORTRESS_V5_1") {
    throw new Error(`v5 REJECT: bad version ${hc && hc.version}`);
  }
  const defender = hc.defender;
  const attacker = opp(defender);
  const fullRoot = parseFen(hc.root_fen);
  assertLegalPosition(fullRoot);
  if (fullRoot.castling !== "-" || fullRoot.ep !== "-") {
    throw new Error(`v5 REJECT: castling/ep must be clear at ${hc.root_fen}`);
  }

  const defBoxSet = maskStringToSet(hc.def_box_mask);
  const geom = computeHybridAbstractGeometryJS(fullRoot, defender, hc.bg_piece_squares, defBoxSet);

  // Rule (H1): Isolation & Exact 64-bit Mask Verification!
  if (setsOverlap(geom.bgZoneUnion, geom.defAllSet) || setsOverlap(geom.bgAttacks, geom.defAllSet)) {
    throw new Error("v5 REJECT: H1 isolation violated (BG touches DefStatic or DefBox)");
  }
  if (
    setToBigIntMask(geom.bgZoneUnion) !== BigInt(hc.bg_zone_mask) ||
    setToBigIntMask(geom.bgAttacks) !== BigInt(hc.bg_attacks_mask) ||
    setToBigIntMask(geom.attFrozenSet) !== BigInt(hc.frozen_att_mask)
  ) {
    throw new Error("v5 REJECT: recomputed BG/Frozen bitmasks do not match certificate (tampered?)");
  }
  const hasBG = geom.bgMaskSet.size > 0;

  // Strip BG pieces from fullRoot to obtain reducedRoot
  const redGrid = cloneGrid(fullRoot.grid);
  for (const idx of geom.bgMaskSet) redGrid[idx >> 3][idx & 7] = null;
  const reducedRoot = { grid: redGrid, side: fullRoot.side, castling: "-", ep: "-" };
  const rootMeas = irrevMeasure(reducedRoot.grid);

  const strat = hc.defender_strategy || {};
  const exits = hc.exit_witnesses || {};

  const verifyExit = (pos, w) => {
    stats.exitsVerified++;
    const fen = toFenNoClocks(pos);
    switch (w.kind) {
      case "INSUFFICIENT":
        if (hasBG || !isInsufficientMaterial(pos.grid)) throw new Error(`v5 REJECT: invalid INSUFFICIENT at ${fen}`);
        return;
      case "ATTACKER_BARE_KING":
        if (hasBG || !isAttackerBareKing(pos.grid, defender)) throw new Error(`v5 REJECT: invalid BARE_KING at ${fen}`);
        return;
      case "STALEMATE": {
        const ms = generateLegalMoves(pos);
        if (ms.length !== 0) throw new Error(`v5 REJECT: STALEMATE has moves at ${fen}`);
        if (inCheck(pos.grid, pos.side)) {
          if (pos.side === defender) throw new Error(`v5 REJECT: defender checkmated at ${fen}`);
          if (hasBG && canBGInterposeAttCheckJS(pos.grid, attacker, geom.bgZoneUnion)) {
            throw new Error(`v5 REJECT: BG can interpose checkmate at ${fen}`);
          }
          return;
        }
        if (hasBG) throw new Error(`v5 REJECT: stalemate forbidden while BG non-empty at ${fen}`);
        return;
      }
      case "FORTRESS_V4A": {
        if (!w.fortress_mover || !w.fortress_sq_a || !w.fortress_sq_b) {
          throw new Error(`v5 REJECT: missing v4A cycle witness at ${fen}`);
        }
        for (let r = 0; r < 8; r++) {
          for (let f = 0; f < 8; f++) {
            if (colorOf(pos.grid[r][f]) === defender && geom.bgZoneUnion.has(sqIdx(r, f))) {
              throw new Error(`v5 REJECT: defender occupies BG_zone on v4A exit at ${fen}`);
            }
          }
        }
        verifyPassiveOrV4AOnBoard(pos, defender, w.fortress_mover, w.fortress_sq_a, w.fortress_sq_b, geom.bgZones);
        return;
      }
      case "HYBRID_SUB": {
        if (!measureLess(irrevMeasure(pos.grid), rootMeas)) {
          throw new Error(`v5 REJECT: non-decreasing measure on HYBRID_SUB at ${fen}`);
        }
        if (!w.sub_hybrid || !w.sub_hybrid.root_fen) {
          throw new Error(`v5 REJECT: missing sub_hybrid at ${fen}`);
        }
        const fullSub = parseFen(w.sub_hybrid.root_fen);
        assertLegalPosition(fullSub);
        if (fullSub.side !== pos.side || fullSub.castling !== pos.castling || fullSub.ep !== pos.ep) {
          throw new Error(`v5 REJECT: sub_hybrid side/ep/castling mismatch at ${fen}`);
        }
        // Verify fullSub equals pos PLUS exact parent BG piece counts placed on unoccupied squares inside parent BG_zone!
        const addedByType = { P: new Set(), N: new Set(), B: new Set(), R: new Set(), Q: new Set(), K: new Set() };
        const addedMask = new Set();
        for (let r = 0; r < 8; r++) {
          for (let f = 0; f < 8; f++) {
            const c0 = pos.grid[r][f], c1 = fullSub.grid[r][f];
            if (c0 === c1) continue;
            if (c0 !== null) throw new Error(`v5 REJECT: sub_hybrid altered existing piece at ${sqName(r, f)}`);
            if (colorOf(c1) !== attacker || c1.toUpperCase() === "K") {
              throw new Error(`v5 REJECT: sub_hybrid injected non-BG piece ${c1} at ${sqName(r, f)}`);
            }
            const t = c1.toUpperCase(), idx = sqIdx(r, f);
            if (!geom.bgZones[t].has(idx)) {
              throw new Error(`v5 REJECT: sub_hybrid placed BG piece ${c1} outside parent BG_zone at ${sqName(r, f)}`);
            }
            addedByType[t].add(idx);
            addedMask.add(idx);
          }
        }
        for (const t of ["P", "N", "B", "R", "Q", "K"]) {
          if (addedByType[t].size !== geom.bgSeeds[t].size) {
            throw new Error(`v5 REJECT: sub_hybrid BG count mismatch for ${t} (${addedByType[t].size} vs ${geom.bgSeeds[t].size})`);
          }
        }
        if (hasBG) {
          const subBox = maskStringToSet(w.sub_hybrid.def_box_mask);
          const subGeom = computeHybridAbstractGeometryJS(fullSub, defender, w.sub_hybrid.bg_piece_squares, subBox);
          for (const idx of addedMask) {
            if (!subGeom.bgMaskSet.has(idx)) throw new Error(`v5 REJECT: H4b sub_hybrid failed to abstract inherited BG piece at ${fen}`);
          }
          if (setsOverlap(geom.bgZoneUnion, subGeom.defAllSet)) {
            throw new Error(`v5 REJECT: H4b sub_hybrid DefBox overlaps parent BG_zone at ${fen}`);
          }
          for (const t of ["P", "N", "B", "R", "Q", "K"]) {
            for (const idx of geom.bgZones[t]) {
              if (!subGeom.bgZones[t].has(idx)) {
                throw new Error(`v5 REJECT: H4b sub_hybrid BG_zone failed to subsume parent BG_zone[${t}] at ${fen}`);
              }
            }
          }
        }
        stats.subCerts++;
        verifyHybridCert(w.sub_hybrid, stats);
        return;
      }
      case "TB8": {
        if (!tb8Bin || !tb8Dir) {
          throw new Error(`v4B REJECT: TB8 exit at ${toFenNoClocks(pos)} requires --tb8-bin and --tb8-dir to independently verify`);
        }
        const fen = toFenNoClocks(pos);
        // Count pieces: must be <= 6 (valid verified 3..6-piece tablebase domain!)
        let pc = 0;
        for (let r = 0; r < 8; r++) for (let f = 0; f < 8; f++) if (pos.grid[r][f]) pc++;
        if (pc > 6) throw new Error(`v4B REJECT: TB8 exit has ${pc} > 6 pieces at ${fen}`);
        stats.tbLeaves.add(`${fen}|${defender}`);
        return;
      }
      case "DEFENDER_REPLY": {
        if (pos.side !== defender) throw new Error(`v5 REJECT: DEFENDER_REPLY on attacker turn at ${fen}`);
        if (!measureLess(irrevMeasure(pos.grid), rootMeas)) {
          throw new Error(`v5 REJECT: non-decreasing measure on DEFENDER_REPLY at ${fen}`);
        }
        const ms = generateLegalMoves(pos);
        const hit = ms.find((m) => m.uci === w.reply_uci);
        if (!hit) throw new Error(`v5 REJECT: illegal reply ${w.reply_uci} at ${fen}`);
        if (!isDefenderMoveBGSafeJS(pos, w.reply_uci, geom.bgZoneUnion, geom.bgAttacks)) {
          throw new Error(`v5 REJECT: reply ${w.reply_uci} violates H2 BG safety at ${fen}`);
        }
        if (hasBG && inCheck(hit.next.grid, attacker) && canBGInterposeAttCheckJS(hit.next.grid, attacker, geom.bgZoneUnion)) {
          throw new Error(`v5 REJECT: reply ${w.reply_uci} gives BG-interposable check at ${fen}`);
        }
        verifyExit(hit.next, {
          kind: w.sub_kind,
          sub_hybrid: w.sub_hybrid,
          fortress_mover: w.fortress_mover,
          fortress_sq_a: w.fortress_sq_a,
          fortress_sq_b: w.fortress_sq_b,
        });
        return;
      }
      default:
        throw new Error(`v5 REJECT: unknown exit kind ${w.kind} at ${fen}`);
    }
  };

  const redRootFen = toFenNoClocks(reducedRoot);
  const visited = new Set([redRootFen]);
  const queue = [reducedRoot];

  for (let head = 0; head < queue.length; head++) {
    const cur = queue[head];
    const fen = toFenNoClocks(cur);

    if (Object.prototype.hasOwnProperty.call(exits, fen)) {
      verifyExit(cur, exits[fen]);
      continue;
    }

    // Verify DefStatic intact, ActiveDef inside DefBox, and H1b Ray-Shielding Freedom!
    let attKR = -1, attKF = -1;
    const attKCh = attacker === "w" ? "K" : "k";
    for (const idx of geom.defStatic) {
      const ch = cur.grid[idx >> 3][idx & 7];
      if (colorOf(ch) !== defender) throw new Error(`v5 REJECT: DefStatic breached inside invariant at ${fen}`);
    }
    for (let r = 0; r < 8; r++) {
      for (let f = 0; f < 8; f++) {
        const ch = cur.grid[r][f];
        if (!ch) continue;
        const idx = sqIdx(r, f);
        if (colorOf(ch) === defender && !geom.defStatic.has(idx) && !defBoxSet.has(idx)) {
          throw new Error(`v5 REJECT: ActiveDef stepped outside DefBox at ${fen}`);
        }
        if (colorOf(ch) === attacker) {
          if (geom.shieldable.has(idx)) throw new Error(`v5 REJECT: H1b ray-shielding violated at ${fen}`);
          if (ch === attKCh) { attKR = r; attKF = f; }
        }
      }
    }
    if (geom.shieldable.size > 0 && attKR >= 0) {
      for (const [dr, df] of [[-1,-1],[-1,0],[-1,1],[0,-1],[0,1],[1,-1],[1,0],[1,1]]) {
        if (inBounds(attKR + dr, attKF + df) && geom.shieldable.has(sqIdx(attKR + dr, attKF + df))) {
          throw new Error(`v5 REJECT: H1b AttKing-adjacent ray-shielding violated at ${fen}`);
        }
      }
    }

    if (!hasBG && isInsufficientMaterial(cur.grid)) continue;

    const moves = generateLegalMoves(cur);
    if (moves.length === 0) {
      if (inCheck(cur.grid, cur.side)) {
        if (cur.side === defender) throw new Error(`v5 REJECT: defender checkmated at ${fen}`);
        if (hasBG && canBGInterposeAttCheckJS(cur.grid, attacker, geom.bgZoneUnion)) {
          throw new Error(`v5 REJECT: BG can interpose checkmate at ${fen}`);
        }
        continue;
      }
      if (!hasBG) continue;
      if (cur.side === defender) throw new Error(`v5 REJECT: H3b defender stalemate forbidden while BG non-empty at ${fen}`);
      // Attacker has 0 concrete moves but BG exists -> enqueue Tempo-Pass!
      const tp = { grid: cloneGrid(cur.grid), side: defender, castling: "-", ep: "-" };
      const tpfen = toFenNoClocks(tp);
      stats.tempoPasses++;
      if (!visited.has(tpfen)) { visited.add(tpfen); queue.push(tp); }
      continue;
    }

    if (cur.side === defender) {
      stats.defStates++;
      const uci = strat[fen];
      if (!uci) throw new Error(`v5 REJECT: missing defender witness move at ${fen}`);
      const hit = moves.find((m) => m.uci === uci);
      if (!hit) throw new Error(`v5 REJECT: illegal defender witness move ${uci} at ${fen}`);
      if (!isDefenderMoveBGSafeJS(cur, uci, geom.bgZoneUnion, geom.bgAttacks)) {
        throw new Error(`v5 REJECT: defender witness move ${uci} violates H2 BG safety at ${fen}`);
      }
      if (hasBG && inCheck(hit.next.grid, attacker) && canBGInterposeAttCheckJS(hit.next.grid, attacker, geom.bgZoneUnion)) {
        throw new Error(`v5 REJECT: defender witness move ${uci} gives BG-interposable check at ${fen}`);
      }
      const cfen = toFenNoClocks(hit.next);
      if (!visited.has(cfen)) { visited.add(cfen); queue.push(hit.next); }
    } else {
      stats.attStates++;
      if (hasBG) {
        if (!inCheck(cur.grid, attacker)) {
          const tp = { grid: cloneGrid(cur.grid), side: defender, castling: "-", ep: "-" };
          const tpfen = toFenNoClocks(tp);
          stats.tempoPasses++;
          if (!visited.has(tpfen)) { visited.add(tpfen); queue.push(tp); }
        } else if (canBGInterposeAttCheckJS(cur.grid, attacker, geom.bgZoneUnion)) {
          throw new Error(`v5 REJECT: BG-interposable check on attacker at ${fen}`);
        }
      }
      for (const m of moves) {
        stats.attMovesChecked++;
        const cfen = toFenNoClocks(m.next);
        if (!visited.has(cfen)) { visited.add(cfen); queue.push(m.next); }
      }
    }
  }
  return stats;
}

// ============================================================================
// INDEPENDENT VERIFIER 4: Dual-Layer df-pn + Theorem v5 Hybrid Proof Tree!
//   Verifies EVERY tactical OR-move, EVERY legal opponent AND-move, cycles,
//   and EVERY embedded v4A / v5 Hybrid leaf certificate with ZERO re-solving!
// ============================================================================
function verifyHybridDfpnCert(dc) {
  if (!dc || dc.version !== "HYBRID_DFPN_PROOF_V1") {
    throw new Error(`df-pn+v5 REJECT: bad version ${dc && dc.version}`);
  }
  const defender = dc.defender;
  const wantClaim = defender === "w" ? "WHITE_AT_LEAST_DRAW" : "BLACK_AT_LEAST_DRAW";
  if (dc.claim !== wantClaim) {
    throw new Error(`df-pn+v5 REJECT: claim/defender mismatch (${dc.claim} vs ${defender})`);
  }
  const rootPos = parseFen(dc.root_fen);
  assertLegalPosition(rootPos);
  const strat = dc.strategy || {};
  const v4aLeaves = dc.v4a_leaves || {};
  const v5Leaves = dc.v5_leaves || {};

  const visited = new Set([toFenNoClocks(rootPos)]);
  const queue = [rootPos];
  const stats = {
    orNodes: 0,
    andNodes: 0,
    andMoves: 0,
    v4aLeaves: 0,
    v5Leaves: 0,
    v5DefStates: 0,
    v5AttStates: 0,
    v5TempoPasses: 0,
    cycles: 0,
  };

  for (let head = 0; head < queue.length; head++) {
    const cur = queue[head];
    const fen = toFenNoClocks(cur);

    if (Object.prototype.hasOwnProperty.call(v5Leaves, fen)) {
      const leaf = v5Leaves[fen];
      if (!leaf || leaf.root_fen !== fen || leaf.defender !== defender) {
        throw new Error(`df-pn+v5 REJECT: v5 leaf root/defender mismatch at ${fen}`);
      }
      const s = verifyHybridCert(leaf);
      stats.v5Leaves++;
      stats.v5DefStates += s.defStates;
      stats.v5AttStates += s.attStates;
      stats.v5TempoPasses += s.tempoPasses;
      continue;
    }

    if (Object.prototype.hasOwnProperty.call(v4aLeaves, fen)) {
      const w = v4aLeaves[fen];
      verifyPassiveOrV4AOnBoard(cur, defender, w.mover_piece, w.cycle_sq_a, w.cycle_sq_b);
      stats.v4aLeaves++;
      continue;
    }

    const moves = generateLegalMoves(cur);
    if (moves.length === 0) {
      if (inCheck(cur.grid, cur.side) && cur.side === defender) {
        throw new Error(`df-pn+v5 REJECT: defender checkmated at ${fen}`);
      }
      continue;
    }
    if (isInsufficientMaterial(cur.grid)) continue;

    if (cur.side === defender) {
      stats.orNodes++;
      const uci = strat[fen];
      if (!uci) throw new Error(`df-pn+v5 REJECT: missing tactical OR strategy move at ${fen}`);
      const hit = moves.find((m) => m.uci === uci);
      if (!hit) throw new Error(`df-pn+v5 REJECT: illegal tactical OR move ${uci} at ${fen}`);
      const cfen = toFenNoClocks(hit.next);
      if (!visited.has(cfen)) { visited.add(cfen); queue.push(hit.next); }
      else stats.cycles++;
    } else {
      stats.andNodes++;
      for (const m of moves) {
        stats.andMoves++;
        const cfen = toFenNoClocks(m.next);
        if (!visited.has(cfen)) { visited.add(cfen); queue.push(m.next); }
        else stats.cycles++;
      }
    }
  }
  return stats;
}

const t0 = performance.now();
if (cert.version === "ABSTRACT_FORTRESS_V4A_1") {
  if (cert.kind !== "V4A_ENTOMBED_PRISON" && cert.kind !== "V1_PASSIVE" && cert.kind !== "V2_ACTIVE_BREACH") {
    throw new Error(`Unsupported v4A certificate kind in standalone JS verifier: ${cert.kind}`);
  }
  const pos = parseFen(cert.root_fen);
  let res;
  if (cert.kind === "V2_ACTIVE_BREACH") {
    const st = abstractStateFromPosJS(pos, cert.defender);
    res = verifyAbstractCertRecJS(st, cert);
  } else {
    res = verifyPassiveOrV4AOnBoard(pos, cert.defender, cert.mover_piece, cert.cycle_sq_a, cert.cycle_sq_b);
  }
  const secs = ((performance.now() - t0) / 1000).toFixed(4);
  const extra = res.stats ? `, breach_refutations=${res.stats.breaches}, sub_nodes=${res.stats.nodes}` : "";
  console.log(
    `INDEPENDENT JS FORTRESS VERIFIER: PASS! [${cert.kind}] in ${secs}s ` +
    `(root="${cert.root_fen}", defender=${cert.defender}, cycle=${cert.mover_piece}:${cert.cycle_sq_a}<->${cert.cycle_sq_b}, ` +
    `frozen_att=${res.frozenCount}, wall=${res.wallCount}, att_zone=${res.zoneCount}/64${extra})`
  );
} else if (cert.version === "REACTIVE_FORTRESS_V4B_1") {
  const stats = verifyReactiveCert(cert);
  if (stats.tbLeaves.size > 0) {
    // Batch-verify EVERY unique TB8 leaf in one single verified tablebase pass!
    const items = [...stats.tbLeaves];
    const stdinData = items.map((item) => `${item.split("|")[0]} 0 1`).join("\n") + "\n";
    const lines = execFileSync(tb8Bin, ["probe8", "--batch", "--dir", tb8Dir], {
      input: stdinData,
      encoding: "utf8",
      maxBuffer: 32 * 1024 * 1024,
    }).trim().split("\n");
    if (lines.length !== items.length) {
      throw new Error(`v4B REJECT: batch TB8 count mismatch (${lines.length} vs ${items.length})`);
    }
    for (let i = 0; i < items.length; i++) {
      const [fen, def] = items[i].split("|");
      const side = fen.split(" ")[1];
      const wdl = lines[i].trim().split(/\s+/)[0];
      const ok = wdl === "DRAW" || (wdl === "WIN" && side === def) || (wdl === "LOSS" && side !== def);
      if (!ok) {
        throw new Error(`v4B REJECT: TB8 oracle FAILED on ${fen} (defender=${def}): ${lines[i]}`);
      }
    }
  }
  const secs = ((performance.now() - t0) / 1000).toFixed(4);
  console.log(
    `INDEPENDENT JS FORTRESS VERIFIER: PASS! [V4B REACTIVE CLOSED INVARIANT] in ${secs}s ` +
    `(root="${cert.root_fen}", defender=${cert.defender}, def_states=${stats.defStates}, ` +
    `att_states=${stats.attStates}, all_att_moves_checked=${stats.attMovesChecked}, ` +
    `exits_verified=${stats.exitsVerified}, tb8_leaves_verified=${stats.tbLeaves.size}, nested_sub_certs=${stats.subCerts})`
  );
} else if (cert.version === "HYBRID_FORTRESS_V5_1") {
  const stats = verifyHybridCert(cert);
  const secs = ((performance.now() - t0) / 1000).toFixed(4);
  console.log(
    `INDEPENDENT JS FORTRESS VERIFIER: PASS! [V5 HYBRID ABSTRACT-EXACT] in ${secs}s ` +
    `(root="${cert.root_fen}", defender=${cert.defender}, bg_pieces=${(cert.bg_piece_squares || []).length}, ` +
    `def_states=${stats.defStates}, att_states=${stats.attStates}, att_moves=${stats.attMovesChecked}, ` +
    `tempo_passes=${stats.tempoPasses}, exits=${stats.exitsVerified}, sub_hybrids=${stats.subCerts})`
  );
} else if (cert.version === "HYBRID_DFPN_PROOF_V1") {
  const stats = verifyHybridDfpnCert(cert);
  const secs = ((performance.now() - t0) / 1000).toFixed(4);
  console.log(
    `INDEPENDENT JS FORTRESS VERIFIER: PASS! [DUAL-LAYER DF-PN + V5 HYBRID PROOF] in ${secs}s ` +
    `(root="${cert.root_fen}", root_move=${(cert.strategy || {})[cert.root_fen] || "(leaf)"}, ` +
    `OR=${stats.orNodes}, AND=${stats.andNodes}, AND_moves=${stats.andMoves}, ` +
    `v4a_leaves=${stats.v4aLeaves}, v5_leaves=${stats.v5Leaves}, v5_def=${stats.v5DefStates}, ` +
    `v5_att=${stats.v5AttStates}, v5_tempo=${stats.v5TempoPasses}, cycles=${stats.cycles})`
  );
} else {
  throw new Error(`Unknown certificate version: ${cert.version}`);
}
