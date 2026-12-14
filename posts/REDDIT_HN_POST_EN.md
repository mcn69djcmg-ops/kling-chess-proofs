# Reddit (`r/computerchess` / `r/chess`) & Hacker News (`Show HN`) Draft

- **Title (Reddit `r/computerchess`)**:
  `I built a zero-pruning directmate prover + independent pure-JS proof verifier and cracked classic Kling self-block & anti-computer puzzles (Neef 2017 M7 in 5.6s, Nikitin 1984 M7 in 11.6s, Lommer 5x =N M19 in 0.4s)`
- **Title (Hacker News)**:
  `Show HN: Zero-trust verifiable proof certificates for classic anti-AI chess problems (Go prover + pure-JS verifier)`

---

Modern chess engines like Stockfish 19 NNUE play at ~3600 Elo, yet classic **Kling Combination self-block problems** and **anti-computer studies** can still trip them up — not because Stockfish is weak, but because aggressive pruning (LMR/LMP/NMP) and NNUE material evaluation naturally cling to `+12` to `+17` material advantages that secretly hide a forced stalemate (`0.00`) several moves later.

I built a specialized **zero-evaluation, zero-pruning 10-core exact directmate & uniqueness prover** in Go (`mate_turbo.go`) that outputs **self-contained mathematical proof certificates (`.proof`)** — plus a **zero-shared-code pure-JavaScript verifier** (`scripts/independent_verify.mjs`, 5/5 CPW Perft exact, zero npm packages) so anyone can independently verify every single claim in ~2 seconds without trusting my solver:

```bash
git clone https://github.com/<YOUR_USERNAME>/<YOUR_REPO>
cd <YOUR_REPO>
./verify_all.sh
```

### Highlights (Apple M4, 10-core, 16 GB RAM)
- **Wilfried Neef (2017, Kling M7)**: Proved `1.Re4!!` (**1/25 globally unique**) in **5.6s** (`12.0s` full uniqueness); 8-thread Stockfish 19 WASM NNUE searched 30s (`d=34`, 158.6M nodes) and played `1.Rc4? (+17.02)`.
- **Friedrich Köhnlein (1904, Kling M5)**: Proved `1.Kc1!!` (**1/21 unique**) in **0.0776s**; SF19 searched 20s (`d=36`, 105.9M nodes) and played `1.fxe5? (+12.82)`.
- **Vladimir Nikitin (1984, 4-Shield M7)**: Proved `1.Rc1!!` (**1/54 unique**) in **11.6s** (`25.4s` full uniqueness; Popeye reportedly takes ~50 min); SF19 searched 25s (`d=84`, 130.3M nodes) and missed M7.
- **Harold Lommer (1965, 5× Knight Underpromotion M19)**: Proved `1.fxe8=N!!` in **0.40s** AND formally proved `=Q`, `=R`, `=B` are all `BLACK_AT_LEAST_DRAW` in `0.42s`; SF19 searched to `d=175` (76.4M nodes) and blundered `1.fxe8=Q?? (0.00)`.
- **Plaskett's Puzzle (1970, Move 5 `5.Ke6!!`, 11 pieces, exact M11)**: Proved `5.Ke6!!` (**1/4 unique**, 957 OR-nodes) in **5.91s**; after `5.Ke6!!`, 8-thread SF19 at `d=25/27` still evaluates Black as winning `+7.88`!
- **Sir Roger Penrose (2017, +28 Fortress)**: Proved `WHITE_AT_LEAST_DRAW` in **0.17 ms** via static abstract reachability (Theorem v4A); SF19 at `d=51/56` still says `-8.09` Black winning.

### Red-Team Verification (Trying to Break My Own Verifier)
- **15/15 malicious forged `.proof` attacks** (illegal roots, win cycles, stalemate-as-win fraud, `halfmove=100` 50-move fraud, missing promotions) rejected by **both** Go and Pure-JS verifiers.
- **75,000 full-game adversarial simulations (`714,449` plies)** → **0 refutations**.
- **Lichess Study PGN** included in `docs/lichess_study_kling_anti_ai.pgn` so you can step through every stalemate trap interactively.

GitHub: `https://github.com/<YOUR_USERNAME>/<YOUR_REPO>`
Lichess Study: `https://lichess.org/study/<YOUR_STUDY_ID>`

Curious to hear what other classic anti-computer directmates or stalemate traps people would like to see verified next!
