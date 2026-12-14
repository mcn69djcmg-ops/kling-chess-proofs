package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// TurboMateFinder: 10-Core Zero-Evaluation, Zero-Allocation, Exact Forced-Mate Prover!
//
// Designed specifically for anti-computer chess problems (Kling combinations, self-block
// stalemate traps, quiet waiting keys, deep sacrifice mates #4..#16) where heuristic engines
// like Stockfish NNUE suffer from evaluation/pruning blind spots.
//
// Zero approximation, zero heuristics that prune moves:
//   - Fixed-size 2-way TT per worker storing exact `(maxFail, minWin, bestMove, refMove)`
//   - Mate-in-1 check-only fast path with early-exit `hasAnyLegalMove`
//   - Pre-allocated frame arena (0 heap allocations per node)
//   - Refutation-move + killer-move ordering for fast AND-node cutoffs
//   - 10-core parallel root decomposition with optional strict uniqueness proof (`--unique`)!

type turboTTEntry struct {
	hash     uint64
	bestMove Move
	refMove  Move
	maxFail  uint8 // proven NO mate in <= maxFail plies (0 = none)
	minWin   uint8 // proven mate in <= minWin plies (255 = unknown)
}

const mateWinUnknown uint8 = 255

type turboTT struct {
	entries []turboTTEntry
	mask    uint64
}

func newTurboTT(mb int) *turboTT {
	if mb < 4 {
		mb = 4
	}
	bytes := uint64(mb) * 1024 * 1024
	const entrySize = 16
	n := uint64(1)
	for (n<<1)*entrySize <= bytes {
		n <<= 1
	}
	entries := make([]turboTTEntry, n)
	for i := range entries {
		entries[i].minWin = mateWinUnknown
	}
	return &turboTT{entries: entries, mask: n - 1}
}

func (tt *turboTT) clearAll() {
	for i := range tt.entries {
		tt.entries[i] = turboTTEntry{minWin: mateWinUnknown}
	}
}

func (tt *turboTT) probe(hash uint64) (turboTTEntry, bool) {
	if hash == 0 {
		hash = 1
	}
	idx := hash & tt.mask
	if e := tt.entries[idx]; e.hash == hash {
		return e, true
	}
	if e := tt.entries[idx^1]; e.hash == hash {
		return e, true
	}
	return turboTTEntry{minWin: mateWinUnknown}, false
}

func (tt *turboTT) store(hash uint64, plies uint8, won bool, best Move, ref Move) {
	if hash == 0 {
		hash = 1
	}
	idx0 := hash & tt.mask
	idx1 := idx0 ^ 1

	update := func(e *turboTTEntry) {
		if won {
			if plies < e.minWin {
				e.minWin = plies
				if best != MoveNone {
					e.bestMove = best
				}
			} else if plies == e.minWin && e.bestMove == MoveNone && best != MoveNone {
				e.bestMove = best
			}
		} else {
			if plies > e.maxFail {
				e.maxFail = plies
				if ref != MoveNone {
					e.refMove = ref
				}
			} else if plies == e.maxFail && e.refMove == MoveNone && ref != MoveNone {
				e.refMove = ref
			}
		}
	}

	if tt.entries[idx0].hash == hash {
		update(&tt.entries[idx0])
		return
	}
	if tt.entries[idx1].hash == hash {
		update(&tt.entries[idx1])
		return
	}

	ne := turboTTEntry{hash: hash, minWin: mateWinUnknown}
	update(&ne)

	// Prefer keeping deeper entries in slot 0
	e0 := tt.entries[idx0]
	if e0.hash == 0 {
		tt.entries[idx0] = ne
		return
	}
	if plies >= e0.maxFail && (e0.minWin == mateWinUnknown || plies <= e0.minWin) {
		tt.entries[idx1] = e0
		tt.entries[idx0] = ne
	} else {
		tt.entries[idx1] = ne
	}
}

type turboFrame struct {
	moves  MoveList
	scores [256]int16
}

type turboWorker struct {
	v        Variant
	g        *Geometry
	attacker Color
	tt       *turboTT
	frames   [64]turboFrame
	killers  [64][2]Move
	nodes    uint64
	cancel   *atomic.Bool
}

// Fast check if `b` has AT LEAST ONE legal move (early exit on first legal move!).
func hasAnyLegalMoveFast(b *Board, g *Geometry, v *Variant, ml *MoveList) bool {
	GeneratePseudoLegalMoves(b, g, v, ml)
	us := b.Side
	for i := 0; i < ml.Len; i++ {
		next := MakeMove(b, ml.Moves[i], g, v)
		if !next.InCheck(us, g) {
			return true
		}
	}
	return false
}

// Exact Mate-in-1 fast check: returns `(winningMove, true)` iff `attacker` can checkmate in 1 move!
// Checks `next.InCheck(def)` BEFORE `next.InCheck(us)` because ~90% of pseudo-legal moves don't give check.
// Castling-through-check is already validated inside `GeneratePseudoLegalMoves`.
func (w *turboWorker) findMateIn1(b *Board, depth int) (Move, bool) {
	w.nodes++
	fr := &w.frames[depth]
	GeneratePseudoLegalMoves(b, w.g, &w.v, &fr.moves)
	if fr.moves.Len == 0 {
		return MoveNone, false
	}
	us := b.Side
	def := us.Flip()
	nextFr := &w.frames[depth+1]
	for i := 0; i < fr.moves.Len; i++ {
		mv := fr.moves.Moves[i]
		next := MakeMove(b, mv, w.g, &w.v)
		if !next.InCheck(def, w.g) {
			continue
		}
		if next.InCheck(us, w.g) {
			continue
		}
		w.nodes++
		if !hasAnyLegalMoveFast(&next, w.g, &w.v, &nextFr.moves) {
			return mv, true
		}
	}
	return MoveNone, false
}

func (w *turboWorker) canMate(b *Board, pliesLeft uint8, depth int) (bool, Move) {
	if (w.nodes&4095) == 0 && w.cancel != nil && w.cancel.Load() {
		return false, MoveNone
	}
	w.nodes++

	isAtt := b.Side == w.attacker

	// Fast Mate-in-1 leaf!
	if pliesLeft == 1 && isAtt {
		if b.Halfmove >= w.v.FiftyMoveLimit {
			return false, MoveNone
		}
		if mv, ok := w.findMateIn1(b, depth); ok {
			return true, mv
		}
		return false, MoveNone
	}

	// Soundness guard: TT key omits Halfmove; skip TT only if 50-move boundary is reachable within pliesLeft.
	useTT := int(b.Halfmove)+int(pliesLeft) < int(w.v.FiftyMoveLimit)
	var ttBest, ttRef Move
	if useTT {
		if e, ok := w.tt.probe(b.Hash); ok {
			if pliesLeft >= e.minWin {
				return true, e.bestMove
			}
			if pliesLeft <= e.maxFail {
				return false, e.refMove
			}
			ttBest = e.bestMove
			ttRef = e.refMove
		}
	}

	fr := &w.frames[depth]
	GenerateLegalMoves(b, w.g, &w.v, &fr.moves)
	n := fr.moves.Len
	if n == 0 {
		won := b.InCheck(b.Side, w.g) && !isAtt
		if useTT {
			w.tt.store(b.Hash, pliesLeft, won, MoveNone, MoveNone)
		}
		return won, MoveNone
	}
	if pliesLeft == 0 || b.IsInsufficientMaterial() || b.Halfmove >= w.v.FiftyMoveLimit {
		if useTT {
			w.tt.store(b.Hash, pliesLeft, false, MoveNone, MoveNone)
		}
		return false, MoveNone
	}

	// Fast move ordering (zero heap allocations!)
	if n > 1 {
		k0, k1 := w.killers[depth][0], w.killers[depth][1]
		priMove := ttRef
		if isAtt {
			priMove = ttBest
		}
		for i := 0; i < n; i++ {
			mv := fr.moves.Moves[i]
			var sc int16
			if mv == priMove && priMove != MoveNone {
				sc = 30000
			} else if mv == k0 && k0 != MoveNone {
				sc = 15000
			} else if mv == k1 && k1 != MoveNone {
				sc = 14000
			} else {
				if mv.IsCapture() {
					sc += 4000
				}
				if mv.IsPromotion() {
					sc += 5000
				}
				// Check bonus on shallower plies where checks dominate
				if pliesLeft <= 5 {
					next := MakeMove(b, mv, w.g, &w.v)
					if next.InCheck(next.Side, w.g) {
						sc += 8000
					}
				}
			}
			fr.scores[i] = sc
		}
		// Insertion sort moves + scores in place
		for i := 1; i < n; i++ {
			mv := fr.moves.Moves[i]
			sc := fr.scores[i]
			j := i
			for j > 0 && fr.scores[j-1] < sc {
				fr.moves.Moves[j] = fr.moves.Moves[j-1]
				fr.scores[j] = fr.scores[j-1]
				j--
			}
			fr.moves.Moves[j] = mv
			fr.scores[j] = sc
		}
	}

	if isAtt {
		for i := 0; i < n; i++ {
			mv := fr.moves.Moves[i]
			next := MakeMove(b, mv, w.g, &w.v)
			if won, _ := w.canMate(&next, pliesLeft-1, depth+1); won {
				if w.cancel != nil && w.cancel.Load() {
					return false, MoveNone
				}
				if mv != w.killers[depth][0] {
					w.killers[depth][1] = w.killers[depth][0]
					w.killers[depth][0] = mv
				}
				if useTT {
					w.tt.store(b.Hash, pliesLeft, true, mv, MoveNone)
				}
				return true, mv
			}
		}
		if w.cancel != nil && w.cancel.Load() {
			return false, MoveNone
		}
		if useTT {
			w.tt.store(b.Hash, pliesLeft, false, MoveNone, MoveNone)
		}
		return false, MoveNone
	}

	// Defender AND-node: fail-fast on ANY surviving move!
	for i := 0; i < n; i++ {
		mv := fr.moves.Moves[i]
		next := MakeMove(b, mv, w.g, &w.v)
		if won, _ := w.canMate(&next, pliesLeft-1, depth+1); !won {
			if w.cancel != nil && w.cancel.Load() {
				return false, MoveNone
			}
			if mv != w.killers[depth][0] {
				w.killers[depth][1] = w.killers[depth][0]
				w.killers[depth][0] = mv
			}
			if useTT {
				w.tt.store(b.Hash, pliesLeft, false, MoveNone, mv)
			}
			return false, mv
		}
	}
	if w.cancel != nil && w.cancel.Load() {
		return false, MoveNone
	}
	if useTT {
		w.tt.store(b.Hash, pliesLeft, true, MoveNone, MoveNone)
	}
	return true, MoveNone
}

// Extract a complete Zero-Trust ProofCertificate from a proven winning root move!
func (w *turboWorker) extractCertRec(b *Board, pliesLeft uint8, depth int, strategy map[PositionKey]StrategyEntry, bestRem map[PositionKey]uint8) error {
	key := b.Key()
	if prev, ok := bestRem[key]; ok && prev <= pliesLeft {
		return nil
	}
	var legal MoveList
	GenerateLegalMoves(b, w.g, &w.v, &legal)
	if legal.Len == 0 {
		if b.InCheck(b.Side, w.g) && b.Side != w.attacker {
			bestRem[key] = 0
			return nil
		}
		return fmt.Errorf("unexpected non-mate leaf in turbo mate certificate at %s", b.ToFEN(w.g, false))
	}

	if b.Side == w.attacker {
		var chosen Move = MoveNone
		var tight uint8
		for t := uint8(1); t <= pliesLeft; t += 2 {
			if won, mv := w.canMate(b, t, depth); won {
				if mv != MoveNone && legal.Contains(mv) {
					candNext := MakeMove(b, mv, w.g, &w.v)
					okCand := false
					if t == 1 {
						okCand = candNext.InCheck(w.attacker.Flip(), w.g) && !hasAnyLegalMoveFast(&candNext, w.g, &w.v, &w.frames[depth+1].moves)
					} else {
						okCand, _ = w.canMate(&candNext, t-1, depth+1)
					}
					if okCand {
						chosen = mv
						tight = t
						break
					}
				}
				// Fallback if TT hit had no valid bestMove for tight ply `t` (e.g. slower move or eviction)
				for i := 0; i < legal.Len; i++ {
					cand := legal.Moves[i]
					next := MakeMove(b, cand, w.g, &w.v)
					if t == 1 {
						if next.InCheck(w.attacker.Flip(), w.g) && !hasAnyLegalMoveFast(&next, w.g, &w.v, &w.frames[depth+1].moves) {
							chosen = cand
							tight = 1
							break
						}
					} else if w2, _ := w.canMate(&next, t-1, depth+1); w2 {
						chosen = cand
						tight = t
						break
					}
				}
				if chosen != MoveNone {
					break
				}
			}
		}
		if chosen == MoveNone {
			return fmt.Errorf("failed to recover winning move at %s (pliesLeft=%d, depth=%d)", b.ToFEN(w.g, false), pliesLeft, depth)
		}
		bestRem[key] = tight
		strategy[key] = StrategyEntry{FEN: b.ToFEN(w.g, false), Move: chosen}
		next := MakeMove(b, chosen, w.g, &w.v)
		if err := w.extractCertRec(&next, tight-1, depth+1, strategy, bestRem); err != nil {
			return fmt.Errorf("%s -> %w", chosen.UCI(w.g), err)
		}
		return nil
	}

	bestRem[key] = pliesLeft
	for i := 0; i < legal.Len; i++ {
		next := MakeMove(b, legal.Moves[i], w.g, &w.v)
		if err := w.extractCertRec(&next, pliesLeft-1, depth+1, strategy, bestRem); err != nil {
			return fmt.Errorf("%s -> %w", legal.Moves[i].UCI(w.g), err)
		}
	}
	return nil
}

type ParallelMateResult struct {
	Found         bool
	DtmPlies      uint8
	Nodes         uint64
	ElapsedSecs   float64
	WinningMoves  []Move
	RefutedMoves  []Move
	UniqueChecked bool
	PV            []Move
	Certificate   *ProofCertificate
}

// FindShortestMateParallel solves exact shortest forced mate across all CPU cores (e.g. 10 M4 cores).
// If `checkUnique` is true, it proves whether the shortest-mate key move is STRICTLY UNIQUE among all legal moves!
func FindShortestMateParallel(
	root *Board,
	v Variant,
	g *Geometry,
	attacker Color,
	maxPlies uint8,
	threads int,
	perWorkerMB int,
	checkUnique bool,
) (ParallelMateResult, error) {
	t0 := time.Now()
	if !root.IsLegalBoardPosition(g) {
		return ParallelMateResult{}, fmt.Errorf("illegal root board position")
	}
	if threads <= 0 {
		threads = runtime.NumCPU()
	}
	if perWorkerMB <= 0 {
		perWorkerMB = 32
	}

	var rootMoves MoveList
	GenerateLegalMoves(root, g, &v, &rootMoves)
	if rootMoves.Len == 0 {
		if root.InCheck(root.Side, g) && root.Side != attacker {
			claim := ClaimWhiteWins
			if attacker == Black {
				claim = ClaimBlackWins
			}
			return ParallelMateResult{
				Found:       true,
				DtmPlies:    0,
				ElapsedSecs: time.Since(t0).Seconds(),
				Certificate: &ProofCertificate{VariantName: v.Name, RootFEN: root.ToFEN(g, true), Claim: claim, Strategy: map[PositionKey]StrategyEntry{}},
			}, nil
		}
		return ParallelMateResult{Found: false, ElapsedSecs: time.Since(t0).Seconds()}, nil
	}
	if root.IsInsufficientMaterial() || root.Halfmove >= v.FiftyMoveLimit {
		return ParallelMateResult{Found: false, ElapsedSecs: time.Since(t0).Seconds()}, nil
	}

	// Pre-allocate reusable worker pool (one TT per worker, persists across iterative deepening depths!)
	nW := threads
	if root.Side == attacker && nW > rootMoves.Len {
		nW = rootMoves.Len
	}
	if root.Side != attacker {
		nW = 1
	}
	workers := make([]*turboWorker, nW)
	for i := 0; i < nW; i++ {
		workers[i] = &turboWorker{
			v:        v,
			g:        g,
			attacker: attacker,
			tt:       newTurboTT(perWorkerMB),
		}
	}

	startPly := uint8(1)
	if root.Side != attacker {
		startPly = 2
	}

	var totalNodes uint64

	for ply := startPly; ply <= maxPlies; ply += 2 {
		if root.Side != attacker {
			w := workers[0]
			w.cancel = nil
			nodesBefore := w.nodes
			won, _ := w.canMate(root, ply, 0)
			totalNodes += w.nodes - nodesBefore
			if won {
				strat := make(map[PositionKey]StrategyEntry)
				bestRem := make(map[PositionKey]uint8)
				if err := w.extractCertRec(root, ply, 0, strat, bestRem); err != nil {
					return ParallelMateResult{}, err
				}
				claim := ClaimWhiteWins
				if attacker == Black {
					claim = ClaimBlackWins
				}
				cert := &ProofCertificate{VariantName: v.Name, RootFEN: root.ToFEN(g, true), Claim: claim, Strategy: strat}
				return ParallelMateResult{
					Found:       true,
					DtmPlies:    ply,
					Nodes:       totalNodes,
					ElapsedSecs: time.Since(t0).Seconds(),
					Certificate: cert,
				}, nil
			}
			continue
		}

		// Root is Attacker OR-node: dispatch ALL root moves in parallel across `nW` cores!
		var nextJob atomic.Int32
		var cancelFlag atomic.Bool
		results := make([]bool, rootMoves.Len)
		winnerWorker := make([]int, rootMoves.Len)
		for i := range winnerWorker {
			winnerWorker[i] = -1
		}

		var wg sync.WaitGroup
		for wi := 0; wi < nW; wi++ {
			wg.Add(1)
			go func(wi int) {
				defer wg.Done()
				w := workers[wi]
				if checkUnique {
					w.cancel = nil
				} else {
					w.cancel = &cancelFlag
				}
				for {
					if !checkUnique && cancelFlag.Load() {
						return
					}
					idx := int(nextJob.Add(1) - 1)
					if idx >= rootMoves.Len {
						return
					}
					mv := rootMoves.Moves[idx]
					child := MakeMove(root, mv, g, &v)
					if ply == 1 {
						if child.InCheck(attacker.Flip(), g) && !hasAnyLegalMoveFast(&child, g, &v, &w.frames[0].moves) {
							results[idx] = true
							winnerWorker[idx] = wi
							if !checkUnique {
								cancelFlag.Store(true)
								return
							}
						}
						continue
					}
					if won, _ := w.canMate(&child, ply-1, 1); won {
						if !checkUnique && cancelFlag.Load() {
							// Still valid!
						}
						results[idx] = true
						winnerWorker[idx] = wi
						if !checkUnique {
							cancelFlag.Store(true)
							return
						}
					}
				}
			}(wi)
		}
		wg.Wait()

		totalNodes = 0
		for _, w := range workers {
			totalNodes += w.nodes
		}

		var winMoves, refMoves []Move
		firstWinIdx := -1
		for i := 0; i < rootMoves.Len; i++ {
			if results[i] {
				winMoves = append(winMoves, rootMoves.Moves[i])
				if firstWinIdx < 0 {
					firstWinIdx = i
				}
			} else {
				refMoves = append(refMoves, rootMoves.Moves[i])
			}
		}

		if firstWinIdx >= 0 {
			w := workers[winnerWorker[firstWinIdx]]
			w.cancel = nil
			bestMove := rootMoves.Moves[firstWinIdx]
			strat := make(map[PositionKey]StrategyEntry)
			bestRem := make(map[PositionKey]uint8)
			strat[root.Key()] = StrategyEntry{FEN: root.ToFEN(g, false), Move: bestMove}
			bestRem[root.Key()] = ply
			child := MakeMove(root, bestMove, g, &v)
			if err := w.extractCertRec(&child, ply-1, 1, strat, bestRem); err != nil {
				return ParallelMateResult{}, err
			}
			claim := ClaimWhiteWins
			if attacker == Black {
				claim = ClaimBlackWins
			}
			cert := &ProofCertificate{
				VariantName: v.Name,
				RootFEN:     root.ToFEN(g, true),
				Claim:       claim,
				Strategy:    strat,
			}
			// Extract a clean sample PV from the certificate
			pv := []Move{bestMove}
			cur := child
			rem := ply - 1
			var ml MoveList
			for rem > 0 {
				GenerateLegalMoves(&cur, g, &v, &ml)
				if ml.Len == 0 {
					break
				}
				if cur.Side == attacker {
					se, ok := strat[cur.Key()]
					if !ok {
						break
					}
					pv = append(pv, se.Move)
					cur = MakeMove(&cur, se.Move, g, &v)
					rem--
				} else {
					// Pick the longest-resisting defender move
					pick := ml.Moves[0]
					for i := 0; i < ml.Len; i++ {
						nc := MakeMove(&cur, ml.Moves[i], g, &v)
						if rem <= 2 {
							pick = ml.Moves[i]
							break
						}
						if wonFast, _ := w.canMate(&nc, rem-3, 1); !wonFast {
							pick = ml.Moves[i]
							break
						}
					}
					pv = append(pv, pick)
					cur = MakeMove(&cur, pick, g, &v)
					rem--
				}
			}
			return ParallelMateResult{
				Found:         true,
				DtmPlies:      ply,
				Nodes:         totalNodes,
				ElapsedSecs:   time.Since(t0).Seconds(),
				WinningMoves:  winMoves,
				RefutedMoves:  refMoves,
				UniqueChecked: checkUnique,
				PV:            pv,
				Certificate:   cert,
			}, nil
		}
	}

	totalNodes = 0
	for _, w := range workers {
		totalNodes += w.nodes
	}
	return ParallelMateResult{
		Found:       false,
		Nodes:       totalNodes,
		ElapsedSecs: time.Since(t0).Seconds(),
	}, nil
}
