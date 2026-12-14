# TalkChess.com Post Draft (BBCode — Copy & Paste Directly!)

- **Recommended Subforum**: `Programming and Technical Discussions` (or `Tournaments and Matches` / `General Topics` -> `Programming and Technical Discussions` is the most respected technical forum on TalkChess!)
- **Suggested Thread Title**:
  `Zero-Trust Verifiable Directmate Proofs for Kling Self-Block & Anti-Computer Problems (Go Prover + Pure-JS Verifier)`

---

```bbcode
Hi everyone,

I have been working on a specialized [b]zero-evaluation, zero-pruning, multi-threaded exact directmate & uniqueness prover[/b] written in Go (`mate_turbo.go`), paired with a [b]zero-shared-code pure-JavaScript proof certificate verifier[/b] (`independent_verify.mjs`, 5/5 CPW Perft exact, zero npm dependencies).

To stress-test exactness on classic stalemate-avoidance and self-block positions, I ran it on a suite of [b]Kling Combination[/b] and well-known anti-computer compositions (Neef 2017 M7, Köhnlein 1904 M5, Nikitin 1984 M7, Siers 1935 M9, Lommer 1965 5x underpromotion M19, Bláthy 1922 M16, Kohtz & Kockelkorn 1866 M5, Kraemer 1929 M4, Gamnitzer 1976 M4, plus Plaskett 1970 Move 5 `5.Ke6!!` M11 and Penrose 2017 +28 fortress).

[b]Disclaimer up front:[/b] I am [i]not[/i] claiming to "beat Stockfish at practical chess" — Stockfish 19 is a general-purpose ~3600 Elo game-playing engine with aggressive reductions and NNUE evaluation, whereas this tool is a specialized exact directmate/problem prover. The goal was to produce [b]compact, self-contained, zero-trust verifiable proof certificates[/b] that anyone can audit in ~2 seconds with plain Node.js without trusting the solver at all.

[b]Repository & Proof Bundle (replace with your GitHub link):[/b]
[url]https://github.com/<YOUR_USERNAME>/<YOUR_REPO>[/url]

[b]Lichess Study (replace with your Lichess Study link):[/b]
[url]https://lichess.org/study/<YOUR_STUDY_ID>[/url]

[b]3-Second Independent Verification (No Go compiler, no npm packages required):[/b]
[code]
git clone https://github.com/<YOUR_USERNAME>/<YOUR_REPO>
cd <YOUR_REPO>
./verify_all.sh
[/code]
Each `.proof` file encodes an explicit AND/OR strategy DAG (`CHESS_SOLVER_PROOF_V1`: one verified winning move at every reachable OR-node, exhaustively checking [i]all[/i] legal opponent replies at every AND-node down to checkmate, enforcing FIDE 50-move clock, repetition/acyclicity, en passant, castling, and exact promotions).

[b]Results on Apple Silicon M4 (10-core, 16 GB RAM):[/b]
(Stockfish 19 reference numbers below are from Stockfish 19 WASM Multithreaded, 94 MB `nn-1a298aa575a0.nnue`, 8 threads, 256 MB Hash, ~5–14M nps — native AVX-512 builds on high-core desktop CPUs will of course reach deeper depths faster.)

[code]
Problem                          Key (Unique)       10-Core Prove Time        SF19 (8T WASM NNUE) Ref
-------------------------------------------------------------------------------------------------------------
Neef (2017) Kling M7             1.Re4!!  (1/25)    5.6s  / 12.0s unique      d=34 (158.6M, 30s): 1.Rc4? +17.02
Köhnlein (1904) Kling M5         1.Kc1!!  (1/21)    0.078s (full unique)      d=36 (105.9M, 20s): 1.fxe5? +12.82
Nikitin (1984) 4-Shield M7       1.Rc1!!  (1/54)    11.6s / 25.4s unique      d=84 (130.3M, 25s): 1.Qd5? +9.52
Siers (1935) King-Walk M9        1.Kb1!!  (1/13)    28.4s / 42.4s unique      d=81 (164.4M, 25s): mate 12 only
Lommer (1965) 5x =N M19          1.fxe8=N!!         0.40s + 0.42s (=Q/R/B D)  d=175 (76.4M): cp 0, 1.fxe8=Q??
Plaskett (1970) Move 5 M11       5.Ke6!!  (1/4)     5.91s (compose-win)       d=25/27 after 5.Ke6: +7.88 Black
Bláthy (1922) -38 Mat M16        1.Kxe1!! (1/6)     0.59s + 0.53s unique      Agreed (mate 16, 1.55s)
Kohtz & Kockelkorn (1866) M5     1.Be5!!  (1/14)    0.045s (full unique)      Agreed (mate 5)
Kraemer (1929) Kling M4          1.Rh7!!  (1/16)    0.026s (full unique)      Agreed (mate 4)
Gamnitzer (1976) Kling M4        1.Ba2!!  (1/27)    0.028s (full unique)      Agreed (mate 4)
Penrose (2017) +28 Fortress      W >= Draw (v4A)    0.17 ms                   d=51/56 (134.7M): -8.09 Black
[/code]

[b]Architecture highlights (`mate_turbo.go`):[/b]
- Zero-pruning iterative-deepening AND/OR search with per-worker lock-free transposition tables (`32–64 MB/worker`) and exact distance-to-mate bounds (strictly keyed on full Zobrist state + halfmove-clock safety near 50-move boundary).
- Stalemate (`0` legal moves, not in check) is immediately scored as non-win, naturally back-propagating avoidance of Kling self-block stalemate traps (e.g. Neef `5.Ke3??`, Köhnlein `3.Ke1?? b5! 4.Kf2`, Lommer `1.fxe8=Q??`).
- For uniqueness (`--unique`), every legal root move is exhaustively proven or refuted to the exact target ply limit.
- For `Plaskett Move 5 (5.Ke6!!, 11 pieces, M11)`, a compositional prover (`mate_compose.go`) stitches pre-verified `.proof` lemmas (`6.Kf5!!` M10) with parallel search on remaining branches (`5...Kg4` M8) and verifies the merged DAG end-to-end.

[b]Falsification / Red-Team Audit (`go-solver/redteam_kling_test.go`):[/b]
Before publishing, I tried hard to break both the prover and the verifiers:
1. [b]15 malicious forged `.proof` attacks[/b] (illegal roots with opponent in check / adjacent kings / rank-8 pawns, win cycles, stalemate-as-win fraud, `halfmove=100` 50-move fraud, missing promotion suffix, insufficient material) — [b]15/15 rejected by BOTH the Go verifier and the independent Pure-JS verifier[/b].
2. [b]Zero-TT naive minimax differential checks[/b] across 14 FIDE edge cases (`halfmove 97..100`, en passant, castling, underpromotions) plus all 27 root moves of Gamnitzer (1976) and all 21 root moves of Köhnlein (1904) — 100% match.
3. [b]75,000 randomized full-game simulations[/b] (`714,449` plies) playing strictly from the exported `.proof` certificates — 0 refutations.
4. Go `-race` detector on 10-core parallel search — 0 data races.

I would greatly appreciate any feedback, bug reports, edge-case FENs that might break the verifier, or tougher Kling / self-block / directmate benchmarks (M7–M12) to test next!
```
