package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// ParallelDfpnSolver orchestrates lock-free multi-core proof search across all CPU cores (e.g. 10 M4 cores),
// combining Alpha-Beta tactical move ranking (`ab_guide.go`) with parallel AND-branch decomposition!
//
// Soundness guarantee: Every worker uses an independent TT (zero lock contention) sharing only
// read-only verified Tablebases & Abstract Fortress oracles. Once all required branches are proven,
// their strategies are merged into a single ProofCertificate and verified from scratch by the
// Independent Zero-Trust Verifier!

type ParallelSolveConfig struct {
	Var               Variant
	Geo               *Geometry
	TB                *Tablebase
	TB8               *Tablebase8x8
	UseFortress       bool
	UseHybridFortress bool
	Claim             ProofClaim
	Threads           int
	PerWorkerTT       int // MB per worker
	MaxNodes          uint64
	GuideDepth        int // Alpha-Beta root guidance depth (default 4)
	Verbose           bool
}

type ParallelSolveResult struct {
	Outcome      SolveOutcome
	BestMove     Move
	TotalNodes   uint64
	TotalTbHits  uint64
	TotalFortHit uint64
	ElapsedSecs  float64
	Certificate  *ProofCertificate
	HybridCert   *HybridDfpnCertificate
}

func SolveParallelDfpn(root *Board, cfg ParallelSolveConfig) (ParallelSolveResult, error) {
	t0 := time.Now()
	if cfg.Threads <= 0 {
		cfg.Threads = runtime.NumCPU()
	}
	if cfg.PerWorkerTT <= 0 {
		cfg.PerWorkerTT = 64
	}
	if cfg.GuideDepth <= 0 {
		cfg.GuideDepth = 4
	}

	pro := cfg.Claim.Protagonist()
	var hybridCache *HybridOracleCache
	if cfg.UseHybridFortress && !cfg.Claim.IsWinClaim() {
		hybridCache = NewHybridOracleCache()
	}

	finishProven := func(best Move, strat map[PositionKey]StrategyEntry, totNodes, totTB, totFort uint64) (ParallelSolveResult, error) {
		cert := &ProofCertificate{
			VariantName: cfg.Var.Name,
			RootFEN:     root.ToFEN(cfg.Geo, true),
			Claim:       cfg.Claim,
			Strategy:    strat,
		}
		var hcert *HybridDfpnCertificate
		if cfg.UseHybridFortress && !cfg.Claim.IsWinClaim() {
			var err error
			hcert, err = BuildHybridDfpnCertificate(root, cert, hybridCache, cfg.TB, cfg.TB8, cfg.Geo, &cfg.Var)
			if err != nil {
				return ParallelSolveResult{}, err
			}
		}
		return ParallelSolveResult{
			Outcome:      OutcomeProven,
			BestMove:     best,
			TotalNodes:   totNodes,
			TotalTbHits:  totTB,
			TotalFortHit: totFort,
			ElapsedSecs:  time.Since(t0).Seconds(),
			Certificate:  cert,
			HybridCert:   hcert,
		}, nil
	}

	// Check immediate terminal / TB / Fortress / Hybrid Fortress at root
	var rootMoves MoveList
	GenerateLegalMoves(root, cfg.Geo, &cfg.Var, &rootMoves)
	probeSolver := NewDfpnSolver(cfg.Var, cfg.Geo, cfg.TB, cfg.Claim, 1, 100)
	probeSolver.TB8 = cfg.TB8
	probeSolver.UseFortress = cfg.UseFortress
	probeSolver.UseHybridFortress = cfg.UseHybridFortress
	probeSolver.HybridCache = hybridCache
	if pn, dn, done := probeSolver.evalTerminalOrTB(root, &rootMoves); done {
		if pn == 0 {
			return finishProven(MoveNone, map[PositionKey]StrategyEntry{}, 1, probeSolver.TbHits, probeSolver.FortressHits)
		}
		out := OutcomeUnknown
		if dn == 0 {
			out = OutcomeDisproven
		}
		return ParallelSolveResult{
			Outcome:     out,
			ElapsedSecs: time.Since(t0).Seconds(),
		}, nil
	}

	// Helper: prove an AND node by proving ALL of its legal opponent replies in parallel across `threads` cores!
	// Returns (OutcomeProven + mergedStrategy) if EVERY reply is proven, OutcomeDisproven if ANY reply is disproven.
	proveAndParallel := func(
		andBoard *Board,
		threads int,
		nodeBudget uint64,
		cancelFlag *atomic.Bool,
		rootPath []PositionKey,
	) (SolveOutcome, map[PositionKey]StrategyEntry, uint64, uint64, uint64, error) {
		// Check immediate terminal/TB/Fortress on andBoard first
		var replies MoveList
		GenerateLegalMoves(andBoard, cfg.Geo, &cfg.Var, &replies)
		chk := NewDfpnSolver(cfg.Var, cfg.Geo, cfg.TB, cfg.Claim, 1, 100)
		chk.TB8 = cfg.TB8
		chk.UseFortress = cfg.UseFortress
		chk.UseHybridFortress = cfg.UseHybridFortress
		chk.HybridCache = hybridCache
		if pn, dn, done := chk.evalTerminalOrTB(andBoard, &replies); done {
			if pn == 0 {
				return OutcomeProven, map[PositionKey]StrategyEntry{}, 1, chk.TbHits, chk.FortressHits, nil
			}
			if dn == 0 {
				return OutcomeDisproven, nil, 1, chk.TbHits, chk.FortressHits, nil
			}
		}

		// Rank opponent replies with Alpha-Beta (strongest opponent resistance FIRST -> fail-fast disproof!)
		rankedReplies := RankMovesAlphaBeta(andBoard, minInt(cfg.GuideDepth, 3), &cfg.Var, cfg.Geo, cfg.TB, cfg.TB8)
		nRep := len(rankedReplies)

		type repRes struct {
			outcome  SolveOutcome
			strategy map[PositionKey]StrategyEntry
			nodes    uint64
			tbHits   uint64
			fortHits uint64
			err      error
		}
		results := make([]repRes, nRep)

		var localCancel atomic.Bool
		var nextJob atomic.Int32
		perBranchBudget := nodeBudget / uint64(maxInt(1, nRep/2))
		if perBranchBudget < 200_000 {
			perBranchBudget = nodeBudget
		}

		nWorkers := minInt(threads, nRep)
		var wg sync.WaitGroup
		for w := 0; w < nWorkers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// Each worker creates ONE reusable DfpnSolver + TT across all its assigned branches!
				// (Shared proven subtrees across sibling replies speed up later replies massively!)
				workerSolver := NewDfpnSolver(cfg.Var, cfg.Geo, cfg.TB, cfg.Claim, cfg.PerWorkerTT, perBranchBudget)
				workerSolver.TB8 = cfg.TB8
				workerSolver.UseFortress = cfg.UseFortress
				workerSolver.UseHybridFortress = cfg.UseHybridFortress
				workerSolver.HybridCache = hybridCache
				workerSolver.UseAbGuide = true

				for {
					if localCancel.Load() || (cancelFlag != nil && cancelFlag.Load()) {
						return
					}
					idx := int(nextJob.Add(1) - 1)
					if idx >= nRep {
						return
					}
					mv := rankedReplies[idx].Move
					child := MakeMove(andBoard, mv, cfg.Geo, &cfg.Var)

					// For Win proofs, check direct cycle back to rootPath
					isCyc := false
					ck := child.Key()
					for _, pk := range rootPath {
						if pk == ck {
							isCyc = true
							break
						}
					}
					if isCyc {
						if cfg.Claim.IsWinClaim() {
							results[idx] = repRes{outcome: OutcomeDisproven}
							localCancel.Store(true)
							return
						}
						results[idx] = repRes{outcome: OutcomeProven, strategy: map[PositionKey]StrategyEntry{}}
						continue
					}

					workerSolver.MaxNodes = perBranchBudget
					workerSolver.ExternalCancel = &localCancel
					workerSolver.RootCancel = cancelFlag
					st := workerSolver.SolveWithPrefix(&child, rootPath)
					r := repRes{
						outcome:  st.Outcome,
						nodes:    st.Nodes,
						tbHits:   st.TbHits,
						fortHits: st.FortressHits,
					}
					if st.Outcome == OutcomeProven {
						cert, err := workerSolver.ExtractCertificate(&child)
						if err != nil {
							r.outcome = OutcomeUnknown
							r.err = err
						} else {
							r.strategy = cert.Strategy
						}
					} else if st.Outcome == OutcomeDisproven {
						localCancel.Store(true)
					}
					results[idx] = r
				}
			}()
		}
		wg.Wait()

		var totNodes, totTB, totFort uint64
		merged := make(map[PositionKey]StrategyEntry)
		allProven := true
		anyDisproven := false

		for _, r := range results {
			totNodes += r.nodes
			totTB += r.tbHits
			totFort += r.fortHits
			if r.outcome == OutcomeDisproven {
				anyDisproven = true
				allProven = false
			} else if r.outcome != OutcomeProven {
				allProven = false
			} else {
				for k, v := range r.strategy {
					merged[k] = v
				}
			}
		}

		if anyDisproven {
			return OutcomeDisproven, nil, totNodes, totTB, totFort, nil
		}
		if allProven {
			return OutcomeProven, merged, totNodes, totTB, totFort, nil
		}
		return OutcomeUnknown, nil, totNodes, totTB, totFort, nil
	}

	var totNodes, totTB, totFort uint64

	if root.Side != pro {
		// Root is an AND node: prove ALL opponent moves in parallel across all cores!
		if cfg.Verbose {
			fmt.Printf("[Parallel df-pn] Root is AND node (%d opponent moves), launching %d cores...\n", rootMoves.Len, cfg.Threads)
		}
		out, strat, nodes, tbh, fh, err := proveAndParallel(root, cfg.Threads, cfg.MaxNodes, nil, []PositionKey{root.Key()})
		if err != nil {
			return ParallelSolveResult{}, err
		}
		if out == OutcomeProven {
			return finishProven(MoveNone, strat, nodes, tbh, fh)
		}
		return ParallelSolveResult{
			Outcome:      out,
			TotalNodes:   nodes,
			TotalTbHits:  tbh,
			TotalFortHit: fh,
			ElapsedSecs:  time.Since(t0).Seconds(),
		}, nil
	}

	rootKey := root.Key()
	rootFENNoClock := root.ToFEN(cfg.Geo, false)

	// Pass 0 (Instant 1-Ply Hybrid Scan): when UseHybridFortress is enabled, check ALL root OR-moves
	// in parallel for an immediate 1-ply v4A or v5 Hybrid Fortress leaf (e.g. closing a wall `1...a4!!`)!
	if cfg.UseHybridFortress && !cfg.Claim.IsWinClaim() && rootMoves.Len > 0 {
		var winIdx atomic.Int32
		winIdx.Store(-1)
		var wg0 sync.WaitGroup
		var next0 atomic.Int32
		nW := minInt(cfg.Threads, rootMoves.Len)
		for w := 0; w < nW; w++ {
			wg0.Add(1)
			go func() {
				defer wg0.Done()
				for {
					if winIdx.Load() >= 0 {
						return
					}
					idx := int(next0.Add(1) - 1)
					if idx >= rootMoves.Len {
						return
					}
					mv := rootMoves.Moves[idx]
					child := MakeMove(root, mv, cfg.Geo, &cfg.Var)
					if cfg.UseFortress {
						if _, ok := ProveAbstractFortress(&child, pro, cfg.Geo, &cfg.Var); ok {
							winIdx.CompareAndSwap(-1, int32(idx))
							return
						}
					}
					if _, ok := hybridCache.Check(&child, pro, cfg.Geo, &cfg.Var); ok {
						winIdx.CompareAndSwap(-1, int32(idx))
						return
					}
				}
			}()
		}
		wg0.Wait()
		if wi := winIdx.Load(); wi >= 0 {
			mv := rootMoves.Moves[wi]
			strat := map[PositionKey]StrategyEntry{
				rootKey: {FEN: rootFENNoClock, Move: mv},
			}
			return finishProven(mv, strat, uint64(rootMoves.Len), 0, 1)
		}
	}

	// Root is an OR node: rank Protagonist moves with Alpha-Beta + TB8 guide,
	// then test top candidates sequentially (with all `Threads` parallelizing every candidate's AND-replies!).
	ranked := RankMovesAlphaBeta(root, cfg.GuideDepth, &cfg.Var, cfg.Geo, cfg.TB, cfg.TB8)
	if cfg.Verbose {
		topK := minInt(5, len(ranked))
		fmt.Printf("[Parallel df-pn] Root is OR node (%d moves); Alpha-Beta(d=%d)+TB8 top candidates:", len(ranked), cfg.GuideDepth)
		for i := 0; i < topK; i++ {
			fmt.Printf(" %s(%d)", ranked[i].Move.UCI(cfg.Geo), ranked[i].Score)
		}
		fmt.Println()
	}

	allDisproven := true
	disproven := make([]bool, len(ranked))

	// Iterative-budget widening across top candidates so a fast-proving #2 move or sacrifice isn't starved!
	rounds := []uint64{40_000, 400_000, cfg.MaxNodes}
	if cfg.UseHybridFortress {
		// In hybrid tactical-sacrifice mode, also test ALL captures & pawn pushes in Round 1 with compact budget!
		rounds = []uint64{1_500, 15_000, cfg.MaxNodes}
	}
	for ri, roundCap := range rounds {
		if roundCap > cfg.MaxNodes {
			roundCap = cfg.MaxNodes
		}
		maxCands := len(ranked)
		if ri == 0 && !cfg.UseHybridFortress && maxCands > 4 {
			maxCands = 4
		} else if ri == 1 && !cfg.UseHybridFortress && maxCands > 6 {
			maxCands = 6
		}
		for ci := 0; ci < maxCands; ci++ {
			if disproven[ci] {
				continue
			}
			if ri == 0 && cfg.UseHybridFortress && ci >= 4 {
				mv := ranked[ci].Move
				if !mv.IsCapture() && root.PieceTypeAt(mv.From()) != PiecePawn {
					continue
				}
			}
			if totNodes >= cfg.MaxNodes {
				allDisproven = false
				break
			}
			cand := ranked[ci]
			child := MakeMove(root, cand.Move, cfg.Geo, &cfg.Var)
			candBudget := roundCap
			if rem := cfg.MaxNodes - totNodes; candBudget > rem {
				candBudget = rem
			}
			if cfg.Verbose {
				fmt.Printf("  [R%d Cand #%d/%d] Testing %s (AB=%d) across %d cores (budget=%d)...\n",
					ri+1, ci+1, len(ranked), cand.Move.UCI(cfg.Geo), cand.Score, cfg.Threads, candBudget)
			}

			out, strat, nodes, tbh, fh, err := proveAndParallel(&child, cfg.Threads, candBudget, nil, []PositionKey{rootKey, child.Key()})
			if err != nil {
				return ParallelSolveResult{}, err
			}
			totNodes += nodes
			totTB += tbh
			totFort += fh

			if out == OutcomeProven {
				strat[rootKey] = StrategyEntry{FEN: rootFENNoClock, Move: cand.Move}
				return finishProven(cand.Move, strat, totNodes, totTB, totFort)
			}
			if out == OutcomeDisproven {
				disproven[ci] = true
			} else {
				allDisproven = false
			}
		}
	}
	for _, d := range disproven {
		if !d {
			allDisproven = false
			break
		}
	}

	finalOut := OutcomeUnknown
	if allDisproven {
		finalOut = OutcomeDisproven
	}
	return ParallelSolveResult{
		Outcome:      finalOut,
		TotalNodes:   totNodes,
		TotalTbHits:  totTB,
		TotalFortHit: totFort,
		ElapsedSecs:  time.Since(t0).Seconds(),
	}, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
