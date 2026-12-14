# Kling Self-Block & Anti-Computer Chess Proofs (Zero-Trust Verifiable Certificates)

A specialized **zero-evaluation, zero-pruning, 10-core parallel exact directmate & uniqueness prover** (`go-solver/mate_turbo.go`) paired with a **zero-shared-code pure-JavaScript independent proof verifier** (`scripts/independent_verify.mjs`, 5/5 CPW Perft exact, zero npm dependencies).

Every result in this repository ships as a **self-contained, independently checkable mathematical proof certificate** (`proofs/*.proof` and `proofs/std8x8_penrose2017_v4a.json`). You do **not** need to trust our Go solver: anyone with Node.js can independently verify every legal move, checkmate, stalemate trap, 50-move clock, repetition check, en passant rule, and promotion in **< 2 seconds**.

---

## 3-Second Independent Verification (Zero Dependencies)

```bash
chmod +x verify_all.sh
./verify_all.sh
```

Or verify any single certificate directly:

```bash
node scripts/independent_verify.mjs proofs/std8x8_neef2017_kling_m7.proof
node scripts/independent_verify.mjs proofs/std8x8_kohnlein1904_kling_m5.proof
node scripts/independent_verify.mjs proofs/std8x8_nikitin1984_m7.proof
node scripts/independent_verify.mjs proofs/std8x8_siers1935_m9.proof
node scripts/independent_verify.mjs proofs/std8x8_lommer1965_5x_knight_underpromo.proof
node scripts/independent_verify.mjs proofs/plaskett_1970_move5_5Ke6_m11.proof
node scripts/independent_fortress_verify.mjs proofs/std8x8_penrose2017_v4a.json
```

---

## Why Kling Self-Block & Anti-Computer Problems?

Modern general-purpose engines (such as Stockfish 19 NNUE) are extraordinarily strong practical players, precisely because of aggressive alpha-beta reductions (LMR/LMP/NMP) and NNUE material/positional evaluation. However, **Kling Combination self-block directmates** and **anti-computer studies** deliberately exploit those exact heuristics:
- White must block its own pieces, underpromote repeatedly (`=N`), or execute quiet waiting moves solely to **avoid stalemating Black** several plies later.
- Aggressive pruning/reductions prune quiet non-checking key moves, while NNUE clings to `+10` to `+17` material evaluations that actually lead to forced stalemate (`0.00`).

Rather than claiming to "beat Stockfish at practical chess" (Stockfish is a ~3600+ Elo general game-playing engine, whereas `mate_turbo` is a **specialized exact directmate prover**), this project demonstrates how a **zero-evaluation, zero-pruning, FIDE-exact state-machine prover + verifiable proof certificates** cleanly resolves these classical blindspots on a single consumer laptop (Apple Silicon M4, 10-core, 16 GB RAM).

---

## Verified Benchmark Summary (All Certificates Pure-JS Verified)

*External reference run: Stockfish 19 WASM Multithreaded (`nn-1a298aa575a0.nnue`, 94 MB NNUE, 8 threads, 256 MB Hash, 5–14M nps on Apple M4).*

| # | Composition | Proven Key (`!!`) & Strict Uniqueness | 10-Core Prove Time | Stockfish 19 (8T WASM NNUE) | Proof Certificate |
| :-: | :--- | :--- | :---: | :--- | :--- |
| 1 | **Wilfried Neef (2017)** — Kling M7 | **`1.Re4!!`** (**1/25 unique**); `5.Nd5!!` (1/18), `5.Ke3??` stalemate | **5.6s** (first) / **12.0s** (unique) | Missed M7 (`d=34`, 158.6M nodes, 30s → `1.Rc4? +17.02`) | [`std8x8_neef2017_kling_m7.proof`](proofs/std8x8_neef2017_kling_m7.proof) |
| 2 | **Friedrich Köhnlein (1904)** — Kling M5 | **`1.Kc1!!`** (**1/21 unique**); Novotny `3.b5!!`, `3.Ke1??` stalemate | **0.0776s** (full 21-move unique) | Missed M5 (`d=36`, 105.9M nodes, 20s → `1.fxe5? +12.82`) | [`std8x8_kohnlein1904_kling_m5.proof`](proofs/std8x8_kohnlein1904_kling_m5.proof) |
| 3 | **Vladimir Nikitin (1984)** — 4-Shield M7 | **`1.Rc1!!`** (**1/54 unique**; Popeye ~50 min) | **11.61s** (first) / **25.43s** (unique) | Missed M7 (`d=84`, 130.3M nodes, 25s → `1.Qd5? +9.52`) | [`std8x8_nikitin1984_m7.proof`](proofs/std8x8_nikitin1984_m7.proof) |
| 4 | **Theodor Siers (1935)** — King-Walk M9 | **`1.Kb1!!`** (**1/13 unique**; `Ka1→h1` march) | **28.37s** (first) / **42.40s** (unique) | Missed M9 (`d=81`, 164.4M nodes, 25s → only `mate 12`) | [`std8x8_siers1935_m9.proof`](proofs/std8x8_siers1935_m9.proof) |
| 5 | **Harold Lommer (1965)** — 5× `=N` M19 | **`1.fxe8=N!!`** (37 plies); `=Q/=R/=B` all proven `BLACK_AT_LEAST_DRAW` | **0.40s** (win) + **0.42s** (refutations) | Blundered (`d=175`, 76.4M nodes → `cp 0`, plays `1.fxe8=Q??`) | [`std8x8_lommer1965_5x_knight_underpromo.proof`](proofs/std8x8_lommer1965_5x_knight_underpromo.proof) |
| 6 | **Plaskett's Puzzle (1970)** — Move 5 `5.Ke6!!` | **`5.Ke6!!`** (**1/4 unique**, exact M11 = 21 plies; cracks `5...Kg4` M8 + `6.Kf5!!` M10) | **5.91s** (`compose-win`) | Evaluates Black `+7.88` at `d=25/27` (`+3.88` at `d=26/34`) after `5.Ke6!!` | [`plaskett_1970_move5_5Ke6_m11.proof`](proofs/plaskett_1970_move5_5Ke6_m11.proof) |
| 7 | **Ottó Bláthy (1922)** — `-38` Material M16 | **`1.Kxe1!!...7.h8=N!!`** (**1/6 unique**; all 5 alts proven draw) | **0.59s** (M16) + **0.53s** (unique) | Agreed (`mate 16`, 1.55s) | [`std8x8_blathy1922_exact_m16.proof`](proofs/std8x8_blathy1922_exact_m16.proof) |
| 8 | **Kohtz & Kockelkorn (1866)** — Kling M5 | **`1.Be5!!`** (**1/14 unique**) | **0.0445s** (full unique) | Agreed (`mate 5`) | [`std8x8_kohtz1866_kling_m5.proof`](proofs/std8x8_kohtz1866_kling_m5.proof) |
| 9 | **Ado Kraemer (1929)** — Kling+Indian M4 | **`1.Rh7!!`** (**1/16 unique**) | **0.0256s** (full unique) | Agreed (`mate 4`) | [`std8x8_kraemer1929_kling_m4.proof`](proofs/std8x8_kraemer1929_kling_m4.proof) |
| 10 | **Camillo Gamnitzer (1976)** — Kling M4 | **`1.Ba2!!`** (**1/27 unique**) | **0.0275s** (full unique) | Agreed (`mate 4`) | [`std8x8_kling_intro_m4.proof`](proofs/std8x8_kling_intro_m4.proof) |
| 11 | **Sir Roger Penrose (2017)** — +28 Fortress | `WHITE_AT_LEAST_DRAW` (`K:e2↔d1` cycle + 9 frozen Attacker pieces) | **0.17 ms** (Theorem v4A) | Hallucinates `-8.09` Black winning at `d=51/56` | [`std8x8_penrose2017_v4a.json`](proofs/std8x8_penrose2017_v4a.json) |

---

## Red-Team Falsification Suite (Trying to Break Our Own Verifier)

```bash
cd go-solver
go test -v -run "TestRedTeam|TestStandard8x8Perft|TestStandard8x8Kling" .
```

1. **15/15 Malicious Forged Proof Attacks Rejected by BOTH Go and Pure-JS Verifiers** (`redteam_kling_test.go`): illegal roots (non-mover in check, adjacent kings, rank-8 pawn), win-cycle loops, stalemate-as-win fraud, 50-move clock (`halfmove >= 100`) fraud, castling/en-passant fraud, missing promotion suffix, insufficient-material fraud.
2. **75,000 Adversarial Full-Game Simulations (`714,449` real plies)** across 15 exported certificates → **0 refutations**.
3. **Go `-race` Data Race Detector**: 10-core parallel prover passed with **0 race warnings**.
4. **Zero-TT Naive Minimax Differential Checks**: 14 FIDE edge cases (`halfmove 97..100`, EP, castling, underpromotions) + all 27 Gamnitzer root moves + all 21 Köhnlein root moves matched **100%**.

## Reproduce From Source (Go 1.22+)

```bash
cd go-solver
go build -o ../chess-solver .
cd ..
./chess-solver mate standard8x8 14 \
  --fen "8/2Kp4/2bPp3/4P1p1/3R2P1/1pNPpPp1/prp3P1/Qnk1B3 w - - 0 1" \
  --parallel --threads 10 --tt 64 --unique --out my_neef_m7.proof
node scripts/independent_verify.mjs my_neef_m7.proof
```

## Detailed Reports & Lichess Study
- Full technical benchmark & falsification report: [`docs/ANTI_AI_BENCHMARK_REPORT.md`](docs/ANTI_AI_BENCHMARK_REPORT.md)
- Ready-to-import Lichess Study PGN (all compositions + stalemate traps): [`docs/lichess_study_kling_anti_ai.pgn`](docs/lichess_study_kling_anti_ai.pgn)
