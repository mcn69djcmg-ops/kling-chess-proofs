package main

import (
	"bufio"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func printUsage() {
	fmt.Println("chess-solver — Strict Mathematical Chess Variant Solver (Native Apple M4 ARM64)")
	fmt.Println()
	fmt.Println("USAGE:")
	fmt.Println("  chess-solver variants")
	fmt.Println("  chess-solver perft <variant> <depth> [--fen <FEN>] [--divide]")
	fmt.Println("  chess-solver tablebase <variant> <max_pieces> [--no-verify] [--verbose]")
	fmt.Println("  chess-solver tb8 <3piece|classic4|all4|SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
	fmt.Println("  chess-solver tb5 <all5pawnless|SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
	fmt.Println("  chess-solver tb6 <SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
	fmt.Println("  chess-solver tb6 <SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
	fmt.Println("  chess-solver tb6w <SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
	fmt.Println("  chess-solver hunter-uci [--root <dir>] [--tb-dir <dir>] [--sf-cmd <cmd>] [--threads <N>]")
	fmt.Println("  chess-solver hunter-server [--listen 0.0.0.0:8788] [--root <dir>] [--tb-dir <dir>] [--threads <N>]")
	fmt.Println("  chess-solver probe8 <FEN> [--dir <dir>] [--pv <plies>]")
	fmt.Println("  chess-solver fortress <FEN> [--defender w|b]")
	fmt.Println("  chess-solver mate <variant> <max_plies> [--fen <FEN>] [--attacker w|b] [--parallel] [--threads <N>] [--tt <MB>] [--unique] [--out <file>]")
	fmt.Println("  chess-solver solve <variant> <claim> [--fen <FEN>] [--tb <N>] [--tb8 <dir>] [--fortress] [--parallel] [--threads <N>] [--guide <depth>] [--tt <MB>] [--nodes <N>] [--out <file>]")
	fmt.Println("  chess-solver verify <variant> <proof_file> [--tb <N>] [--tb8 <dir>] [--fortress]")
	fmt.Println()
	fmt.Println("CLAIMS: white-wins | black-wins | white-draw | black-draw")
}

func getOpt(args []string, flag string) (string, bool) {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1], true
		}
	}
	return "", false
}

func getOptInt(args []string, flag string, def int) int {
	if s, ok := getOpt(args, flag); ok {
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
	}
	return def
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		return
	}
	switch os.Args[1] {
	case "variants":
		fmt.Println("Available variants:")
		for _, v := range AllVariants {
			fmt.Printf("  %-20s (%dx%d)  %s\n", v.Name, v.Width, v.Height, v.Description)
		}
	case "perft":
		cmdPerft(os.Args[2:])
	case "tablebase":
		cmdTablebase(os.Args[2:])
	case "tb8":
		cmdTb8(os.Args[2:])
	case "tb5":
		cmdTb5(os.Args[2:])
	case "tb6":
		cmdTb6(os.Args[2:])
	case "tb6w":
		cmdTb6w(os.Args[2:])
	case "probe8":
		cmdProbe8(os.Args[2:])
	case "fortress":
		cmdFortress(os.Args[2:])
	case "bench-fortress":
		cmdBenchFortress(os.Args[2:])
	case "mate":
		cmdMate(os.Args[2:])
	case "compose-win":
		cmdComposeWin(os.Args[2:])
	case "hunter-uci":
		cmdHunterUCI(os.Args[2:])
	case "hunter-server":
		cmdHunterServer(os.Args[2:])
	case "solve":
		cmdSolve(os.Args[2:])
	case "verify":
		cmdVerify(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func mustVariant(name string) Variant {
	v, ok := FindVariant(name)
	if !ok {
		fmt.Fprintf(os.Stderr, "Unknown variant: %s\n", name)
		os.Exit(1)
	}
	return v
}

func cmdPerft(args []string) {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver perft <variant> <depth> [--fen <FEN>] [--divide]")
		os.Exit(1)
	}
	v := mustVariant(args[0])
	depth, err := strconv.Atoi(args[1])
	if err != nil {
		panic(err)
	}
	g := NewGeometry(v.Width, v.Height)
	var b Board
	if fen, ok := getOpt(args, "--fen"); ok {
		b, err = BoardFromFEN(fen, g)
		if err != nil {
			panic(err)
		}
	} else {
		b = BoardFromVariant(v, g)
	}
	if !b.IsLegalBoardPosition(g) {
		fmt.Fprintf(os.Stderr, "Error: illegal board position (opponent king in check or missing king): %s\n", b.ToFEN(g, true))
		os.Exit(1)
	}

	t0 := time.Now()
	if hasFlag(args, "--divide") {
		total, rows := PerftDivide(&b, depth, g, &v)
		secs := time.Since(t0).Seconds()
		for _, r := range rows {
			fmt.Printf("  %s: %d\n", r.Move, r.Nodes)
		}
		fmt.Printf("Perft(%d) on %s = %d in %.4fs (%.2fM nodes/sec)\n",
			depth, v.Name, total, secs, (float64(total)/1e6)/maxF(secs, 1e-9))
	} else {
		total := Perft(&b, depth, g, &v)
		secs := time.Since(t0).Seconds()
		fmt.Printf("Perft(%d) on %s = %d in %.4fs (%.2fM nodes/sec)\n",
			depth, v.Name, total, secs, (float64(total)/1e6)/maxF(secs, 1e-9))
	}
}

func cmdTablebase(args []string) {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver tablebase <variant> <max_pieces> [--no-verify] [--verbose]")
		os.Exit(1)
	}
	v := mustVariant(args[0])
	maxPieces, err := strconv.Atoi(args[1])
	if err != nil {
		panic(err)
	}
	verify := !hasFlag(args, "--no-verify")
	verbose := hasFlag(args, "--verbose")
	g := NewGeometry(v.Width, v.Height)

	fmt.Printf("Generating %d-piece exact DTM retrograde tablebase for %s (%dx%d)...\n",
		maxPieces, v.Name, v.Width, v.Height)
	_, stats, err := GenerateTablebase(v, g, maxPieces, verify, verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Tablebase generation failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Done in %.3fs!\n", stats.ElapsedSecs)
	fmt.Printf("  Slices: %d | Legal positions: %d | W=%d L=%d D=%d | Max DTM=%d plies | Verified: %v\n",
		stats.SliceCount, stats.TotalLegalPositions, stats.TotalWins, stats.TotalLosses, stats.TotalDraws,
		stats.MaxDtm, stats.Verified)
}

func cmdMate(args []string) {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver mate <variant> <max_plies> [--fen <FEN>] [--attacker w|b] [--parallel] [--threads <N>] [--tt <MB>] [--unique] [--out <file>]")
		os.Exit(1)
	}
	v := mustVariant(args[0])
	maxPliesInt, err := strconv.Atoi(args[1])
	if err != nil {
		panic(err)
	}
	g := NewGeometry(v.Width, v.Height)
	var b Board
	if fen, ok := getOpt(args, "--fen"); ok {
		b, err = BoardFromFEN(fen, g)
		if err != nil {
			panic(err)
		}
	} else {
		b = BoardFromVariant(v, g)
	}
	if !b.IsLegalBoardPosition(g) {
		fmt.Fprintf(os.Stderr, "Error: illegal board position (opponent king in check or missing king): %s\n", b.ToFEN(g, true))
		os.Exit(1)
	}
	attacker := White
	if att, ok := getOpt(args, "--attacker"); ok && strings.HasPrefix(strings.ToLower(att), "b") {
		attacker = Black
	}

	useParallel := hasFlag(args, "--parallel") || hasFlag(args, "--unique")
	checkUnique := hasFlag(args, "--unique")
	threads := getOptInt(args, "--threads", runtime.NumCPU())
	ttMB := getOptInt(args, "--tt", 32)

	fmt.Print(b.Pretty(g))
	if useParallel {
		fmt.Printf("Searching exact shortest forced mate for %s up to %d plies [Turbo Parallel: %d threads, %dMB TT/worker, unique=%v]...\n",
			attacker, maxPliesInt, threads, ttMB, checkUnique)
		res, err := FindShortestMateParallel(&b, v, g, attacker, uint8(maxPliesInt), threads, ttMB, checkUnique)
		if err != nil {
			fmt.Fprintf(os.Stderr, "TURBO MATE PROVER ERROR: %v\n", err)
			os.Exit(1)
		}
		if res.Found {
			var pv []string
			for _, m := range res.PV {
				pv = append(pv, m.UCI(g))
			}
			var wins []string
			for _, m := range res.WinningMoves {
				wins = append(wins, m.UCI(g))
			}
			fmt.Printf("PROVEN: %s forces mate in %d plies (%d moves)! (%d nodes, %.4fs)\n",
				attacker, res.DtmPlies, (res.DtmPlies+1)/2, res.Nodes, res.ElapsedSecs)
			fmt.Printf("Principal Variation: %s\n", strings.Join(pv, " "))
			if res.UniqueChecked {
				fmt.Printf("UNIQUENESS PROOF: %d winning key(s) [%s], %d refuted root move(s) (NO mate in <=%d plies)!\n",
					len(res.WinningMoves), strings.Join(wins, ", "), len(res.RefutedMoves), res.DtmPlies)
			}
			rep, err := res.Certificate.Verify(&v, g, nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "ZERO-TRUST VERIFIER FAILED: %v\n", err)
				os.Exit(2)
			}
			fmt.Printf("ZERO-TRUST VERIFIER: PASS! (OR=%d, AND=%d, Checkmate leaves=%d, max_depth=%d plies, max_halfmove=%d)\n",
				rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves, rep.MaxDepthPlies, rep.MaxHalfmoveClock)
			if outPath, ok := getOpt(args, "--out"); ok {
				if err := res.Certificate.SaveToFile(outPath, g); err != nil {
					panic(err)
				}
				fmt.Printf("Saved proof certificate to %s\n", outPath)
			}
		} else {
			fmt.Printf("No forced mate for %s within %d plies (%d nodes, %.4fs)\n",
				attacker, maxPliesInt, res.Nodes, res.ElapsedSecs)
		}
		return
	}

	fmt.Printf("Searching exact shortest forced mate for %s up to %d plies...\n", attacker, maxPliesInt)
	mf := NewMateFinder(v, g, attacker)
	res := mf.FindShortestMate(&b, uint8(maxPliesInt))
	if res.Found {
		var pv []string
		for _, m := range res.PV {
			pv = append(pv, m.UCI(g))
		}
		fmt.Printf("PROVEN: %s forces mate in %d plies (%d moves)! (%d nodes, %.4fs)\n",
			attacker, res.DtmPlies, (res.DtmPlies+1)/2, res.Nodes, res.ElapsedSecs)
		fmt.Printf("Principal Variation: %s\n", strings.Join(pv, " "))

		cert, err := mf.ExtractCertificate(&b, res.DtmPlies)
		if err != nil {
			panic(err)
		}
		rep, err := cert.Verify(&v, g, nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ZERO-TRUST VERIFIER FAILED: %v\n", err)
			os.Exit(2)
		}
		fmt.Printf("ZERO-TRUST VERIFIER: PASS! (OR=%d, AND=%d, Checkmate leaves=%d, max_depth=%d plies, max_halfmove=%d)\n",
			rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves, rep.MaxDepthPlies, rep.MaxHalfmoveClock)
		if outPath, ok := getOpt(args, "--out"); ok {
			if err := cert.SaveToFile(outPath, g); err != nil {
				panic(err)
			}
			fmt.Printf("Saved proof certificate to %s\n", outPath)
		}
	} else {
		fmt.Printf("No forced mate for %s within %d plies (%d nodes, %.4fs)\n",
			attacker, maxPliesInt, res.Nodes, res.ElapsedSecs)
	}
}

func cmdSolve(args []string) {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver solve <variant> <claim> [--fen <FEN>] [--tb <max_pieces>] [--tt <MB>] [--nodes <N>] [--out <file>]")
		os.Exit(1)
	}
	v := mustVariant(args[0])
	claim, ok := ParseProofClaim(args[1])
	if !ok {
		fmt.Fprintf(os.Stderr, "Unknown claim: %s\n", args[1])
		os.Exit(1)
	}
	g := NewGeometry(v.Width, v.Height)
	var b Board
	var err error
	if fen, ok := getOpt(args, "--fen"); ok {
		b, err = BoardFromFEN(fen, g)
		if err != nil {
			panic(err)
		}
	} else {
		b = BoardFromVariant(v, g)
	}
	if !b.IsLegalBoardPosition(g) {
		fmt.Fprintf(os.Stderr, "Error: illegal board position (opponent king in check or missing king): %s\n", b.ToFEN(g, true))
		os.Exit(1)
	}
	ttMB := 128
	if s, ok := getOpt(args, "--tt"); ok {
		ttMB, _ = strconv.Atoi(s)
	}
	var maxNodes uint64 = 50_000_000
	if s, ok := getOpt(args, "--nodes"); ok {
		maxNodes, _ = strconv.ParseUint(s, 10, 64)
	}
	tbPieces := 0
	if s, ok := getOpt(args, "--tb"); ok {
		tbPieces, _ = strconv.Atoi(s)
	}

	var tb *Tablebase
	if tbPieces >= 2 {
		fmt.Printf("Building %d-piece exact retrograde tablebase...\n", tbPieces)
		var stats TablebaseStats
		tb, stats, err = GenerateTablebase(v, g, tbPieces, true, false)
		if err != nil {
			panic(err)
		}
		fmt.Printf("  Tablebase ready: %d legal positions in %.3fs (verified=%v)\n",
			stats.TotalLegalPositions, stats.ElapsedSecs, stats.Verified)
	}

	var tb8 *Tablebase8x8
	if tb8Dir, ok := getOpt(args, "--tb8"); ok {
		tb8 = NewTablebase8x8(tb8Dir)
		nLoaded, err := tb8.LoadAllFromDir()
		if err != nil {
			panic(err)
		}
		fmt.Printf("Loaded %d verified 8x8 tablebase slices from %s\n", nLoaded, tb8Dir)
	}
	useFortress := hasFlag(args, "--fortress")
	useHybrid := hasFlag(args, "--hybrid")
	if useHybrid {
		useFortress = true
	}
	useParallel := hasFlag(args, "--parallel")
	threads := 0
	if s, ok := getOpt(args, "--threads"); ok {
		threads, _ = strconv.Atoi(s)
	}
	guideDepth := 4
	if s, ok := getOpt(args, "--guide"); ok {
		guideDepth, _ = strconv.Atoi(s)
	}

	fmt.Print(b.Pretty(g))
	if useParallel {
		fmt.Printf("Running 10-core PARALLEL df-pn + Alpha-Beta(d=%d) for %s (per-worker TT=%d MB, max_nodes=%d, fortress=%v, hybrid_v5=%v)...\n",
			guideDepth, claim, ttMB, maxNodes, useFortress, useHybrid)
		pres, err := SolveParallelDfpn(&b, ParallelSolveConfig{
			Var:               v,
			Geo:               g,
			TB:                tb,
			TB8:               tb8,
			UseFortress:       useFortress,
			UseHybridFortress: useHybrid,
			Claim:             claim,
			Threads:           threads,
			PerWorkerTT:       ttMB,
			MaxNodes:          maxNodes,
			GuideDepth:        guideDepth,
			Verbose:           true,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Parallel solve failed: %v\n", err)
			os.Exit(2)
		}
		nps := float64(pres.TotalNodes) / maxF(pres.ElapsedSecs, 1e-9)
		fmt.Printf("Parallel df-pn finished: %s | nodes=%d (%.2fM/s) | tb_hits=%d | fortress_hits=%d | %.4fs\n",
			pres.Outcome, pres.TotalNodes, nps/1e6, pres.TotalTbHits, pres.TotalFortHit, pres.ElapsedSecs)
		if pres.BestMove != MoveNone {
			fmt.Printf("Root best move: %s\n", pres.BestMove.UCI(g))
		}
		if pres.Outcome == OutcomeProven && pres.HybridCert != nil {
			rep, err := VerifyHybridDfpnCertificate(pres.HybridCert, tb, tb8, g, &v)
			if err != nil {
				fmt.Fprintf(os.Stderr, "ZERO-TRUST HYBRID DFPN VERIFIER FAILED: %v\n", err)
				os.Exit(2)
			}
			fmt.Print(pres.HybridCert.Summary())
			fmt.Printf("ZERO-TRUST DUAL-LAYER VERIFIER: PASS! (claim=%s, OR=%d, AND=%d, mates=%d, draws=%d, tb_leaves=%d, v4a+v5_leaves=%d, cycles=%d, max_depth=%d)\n",
				rep.Claim, rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves,
				rep.DrawLeaves, rep.TbLeaves, rep.FortressLeaves, rep.CycleClosures, rep.MaxDepthPlies)
			if outPath, ok := getOpt(args, "--out"); ok {
				if err := pres.HybridCert.SaveJSON(outPath); err != nil {
					panic(err)
				}
				fmt.Printf("Saved dual-layer hybrid proof JSON to %s\n", outPath)
			}
			return
		}
		if pres.Outcome == OutcomeProven && pres.Certificate != nil {
			rep, err := pres.Certificate.VerifyWithOracles(&v, g, tb, tb8, useFortress)
			if err != nil {
				fmt.Fprintf(os.Stderr, "ZERO-TRUST VERIFIER REJECTED PARALLEL PROOF: %v\n", err)
				os.Exit(2)
			}
			fmt.Printf("ZERO-TRUST VERIFIER: PASS! (claim=%s, OR=%d, AND=%d, mates=%d, draws=%d, tb_leaves=%d, fortress_leaves=%d, cycles=%d, max_depth=%d, max_hm=%d)\n",
				rep.Claim, rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves,
				rep.DrawLeaves, rep.TbLeaves, rep.FortressLeaves, rep.CycleClosures, rep.MaxDepthPlies, rep.MaxHalfmoveClock)
			if outPath, ok := getOpt(args, "--out"); ok {
				if err := pres.Certificate.SaveToFile(outPath, g); err != nil {
					panic(err)
				}
				fmt.Printf("Saved proof certificate to %s\n", outPath)
			}
		}
		return
	}

	fmt.Printf("Running df-pn for %s (TT=%d MB, max_nodes=%d, fortress=%v, hybrid_v5=%v)...\n", claim, ttMB, maxNodes, useFortress, useHybrid)
	solver := NewDfpnSolver(v, g, tb, claim, ttMB, maxNodes)
	solver.TB8 = tb8
	solver.UseFortress = useFortress
	solver.UseHybridFortress = useHybrid
	if useHybrid {
		solver.HybridCache = NewHybridOracleCache()
	}
	solver.UseAbGuide = true
	stats := solver.Solve(&b)
	nps := float64(stats.Nodes) / maxF(stats.ElapsedSecs, 1e-9)
	fmt.Printf("df-pn finished: %s | pn=%d dn=%d | nodes=%d (%.2fM/s) | tb_hits=%d | fortress_hits=%d | tt_hits=%d | %.4fs\n",
		stats.Outcome, stats.RootPn, stats.RootDn, stats.Nodes, nps/1e6, stats.TbHits, stats.FortressHits, stats.TtHits, stats.ElapsedSecs)
	if stats.BestMove != MoveNone {
		fmt.Printf("Root best move: %s\n", stats.BestMove.UCI(g))
	}

	if stats.Outcome == OutcomeProven {
		cert, err := solver.ExtractCertificate(&b)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Certificate extraction failed: %v\n", err)
			os.Exit(2)
		}
		if useHybrid {
			hcert, err := BuildHybridDfpnCertificate(&b, cert, solver.HybridCache, tb, tb8, g, &v)
			if err != nil {
				fmt.Fprintf(os.Stderr, "HYBRID DUAL-LAYER PROOF BUILD/VERIFY FAILED: %v\n", err)
				os.Exit(2)
			}
			rep, err := VerifyHybridDfpnCertificate(hcert, tb, tb8, g, &v)
			if err != nil {
				fmt.Fprintf(os.Stderr, "ZERO-TRUST HYBRID DFPN VERIFIER FAILED: %v\n", err)
				os.Exit(2)
			}
			fmt.Print(hcert.Summary())
			fmt.Printf("ZERO-TRUST DUAL-LAYER VERIFIER: PASS! (claim=%s, OR=%d, AND=%d, mates=%d, draws=%d, tb_leaves=%d, v4a+v5_leaves=%d, cycles=%d, max_depth=%d)\n",
				rep.Claim, rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves,
				rep.DrawLeaves, rep.TbLeaves, rep.FortressLeaves, rep.CycleClosures, rep.MaxDepthPlies)
			if outPath, ok := getOpt(args, "--out"); ok {
				if err := hcert.SaveJSON(outPath); err != nil {
					panic(err)
				}
				fmt.Printf("Saved dual-layer hybrid proof JSON to %s\n", outPath)
			}
			return
		}
		rep, err := cert.VerifyWithOracles(&v, g, tb, tb8, useFortress)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ZERO-TRUST VERIFIER REJECTED PROOF: %v\n", err)
			os.Exit(2)
		}
		fmt.Printf("ZERO-TRUST VERIFIER: PASS! (claim=%s, OR=%d, AND=%d, mates=%d, draws=%d, tb_leaves=%d, fortress_leaves=%d, cycles=%d, max_depth=%d, max_hm=%d)\n",
			rep.Claim, rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves,
			rep.DrawLeaves, rep.TbLeaves, rep.FortressLeaves, rep.CycleClosures, rep.MaxDepthPlies, rep.MaxHalfmoveClock)
		if outPath, ok := getOpt(args, "--out"); ok {
			if err := cert.SaveToFile(outPath, g); err != nil {
				panic(err)
			}
			fmt.Printf("Saved proof certificate to %s\n", outPath)
		}
	}
}

func cmdTb8(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver tb8 <3piece|classic4|SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
		os.Exit(1)
	}
	dir, ok := getOpt(args, "--dir")
	if !ok {
		dir = "tablebases8x8"
	}
	rebuild := hasFlag(args, "--rebuild")
	verify := !hasFlag(args, "--no-verify")

	var targets []MaterialSig
	switch strings.ToLower(args[0]) {
	case "3piece":
		for _, sn := range []string{"KQvK", "KRvK", "KBvK", "KNvK", "KPvK"} {
			sig, _ := ParseMaterialSig(sn)
			targets = append(targets, sig)
		}
	case "classic4":
		for _, sn := range []string{"KBNvK", "KBBvK", "KQvKR", "KRvKP", "KQvKP"} {
			sig, _ := ParseMaterialSig(sn)
			targets = append(targets, sig)
		}
	case "all4":
		targets = AllCanonical4PieceSigs()
	default:
		for _, sn := range strings.Split(args[0], ",") {
			sig, err := ParseMaterialSig(sn)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
			targets = append(targets, sig)
		}
	}

	t0 := time.Now()
	fmt.Printf("Building Standard 8x8 symmetry-compressed exact DTM tablebase (verify=%v, dir=%s)...\n", verify, dir)
	tb8 := NewTablebase8x8(dir)
	if err := tb8.BuildSlices(targets, verify, rebuild, true); err != nil {
		fmt.Fprintf(os.Stderr, "tb8 failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("All requested 8x8 slices completed & verified in %.3fs!\n", time.Since(t0).Seconds())
}

func cmdTb5(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver tb5 <SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
		os.Exit(1)
	}
	dir, ok := getOpt(args, "--dir")
	if !ok {
		dir = "tablebases8x8"
	}
	rebuild := hasFlag(args, "--rebuild")
	verify := !hasFlag(args, "--no-verify")

	var targets []MaterialSig
	if strings.EqualFold(args[0], "all5pawnless") {
		pcs := []string{"Q", "R", "B", "N"}
		for i := 0; i < 4; i++ {
			for j := i; j < 4; j++ {
				for k := 0; k < 4; k++ {
					sig, _ := ParseMaterialSig("K" + pcs[i] + pcs[j] + "vK" + pcs[k])
					targets = append(targets, sig.CanonicalColor())
				}
			}
		}
		for i := 0; i < 4; i++ {
			for j := i; j < 4; j++ {
				for k := j; k < 4; k++ {
					sig, _ := ParseMaterialSig("K" + pcs[i] + pcs[j] + pcs[k] + "vK")
					targets = append(targets, sig.CanonicalColor())
				}
			}
		}
	} else {
		for _, sn := range strings.Split(args[0], ",") {
			sig, err := ParseMaterialSig(sn)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
			targets = append(targets, sig.CanonicalColor())
		}
	}

	t0 := time.Now()
	tb8 := NewTablebase8x8(dir)
	// Ensure all <=4-piece dependencies are loaded or built first!
	var deps4 []MaterialSig
	for _, s := range DependencyClosure(targets) {
		if s.NonKingCount() <= 2 {
			deps4 = append(deps4, s)
		}
	}
	if err := tb8.BuildSlices(deps4, true, false, false); err != nil {
		fmt.Fprintf(os.Stderr, "failed loading <=4-piece deps: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Loaded %d verified <=4-piece dependency slices from %s.\n", len(tb8.Slices), dir)

	// Sort 5-piece targets in pawn-count order (0 pawns first, so pawn promotions in 5-piece -> already solved 5-piece pawnless!)
	// Also include any 5-piece pawnless promotion dependencies automatically!
	allNeeded := DependencyClosure(targets)
	var slices5 []MaterialSig
	anyPawnTarget := false
	for _, s := range allNeeded {
		if s.NonKingCount() == 3 {
			slices5 = append(slices5, s)
			if s.PawnCount() > 0 {
				anyPawnTarget = true
			}
		}
	}

	for _, sig := range slices5 {
		if !rebuild {
			if !anyPawnTarget {
				// Fast existence check without loading 500MB into RAM when no later pawn slice needs promotion lookups!
				if _, err := os.Stat(tb8.compactSlicePath(sig)); err == nil {
					fmt.Printf("  [TB5 SKIP ] %-8s already on disk (%s)\n", sig.Name(), tb8.compactSlicePath(sig))
					continue
				}
			} else if cs, ok := tb8.LoadCompactSlice(sig); ok {
				tb8.CompactSlices[sig] = cs
				if p := sig.NonKingCount() + 2; p > tb8.MaxPieces {
					tb8.MaxPieces = p
				}
				fmt.Printf("  [TB5 CACHE] %-8s legal=%-10d W=%-9d L=%-9d D=%-9d maxDTM=%-3d plies (%d moves)\n",
					sig.Name(), cs.LegalCount, cs.WinCount, cs.LossCount, cs.DrawCount, cs.MaxDtm, (int(cs.MaxDtm)+1)/2)
				continue
			}
		}
		cs, err := SolveCompactSlice8x8(sig, tb8, verify, true)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tb5 %s failed: %v\n", sig.Name(), err)
			os.Exit(1)
		}
		if err := tb8.SaveCompactSlice(cs); err != nil {
			fmt.Fprintf(os.Stderr, "failed saving %s: %v\n", sig.Name(), err)
			os.Exit(1)
		}
		if anyPawnTarget {
			tb8.CompactSlices[sig] = cs
		} else {
			cs.Entries = nil
			runtime.GC()
		}
		if p := sig.NonKingCount() + 2; p > tb8.MaxPieces {
			tb8.MaxPieces = p
		}
		fmt.Printf("  [TB5 SAVED] %s\n", tb8.compactSlicePath(sig))
	}
	fmt.Printf("All requested 5-piece 8x8 slices completed in %.2fs!\n", time.Since(t0).Seconds())
}

func cmdTb6(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver tb6 <SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
		os.Exit(1)
	}
	dir, ok := getOpt(args, "--dir")
	if !ok {
		dir = "tablebases8x8"
	}
	rebuild := hasFlag(args, "--rebuild")
	verify := !hasFlag(args, "--no-verify")

	var targets []MaterialSig
	for _, sn := range strings.Split(args[0], ",") {
		sig, err := ParseMaterialSig(sn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		if sig.NonKingCount() != 4 {
			fmt.Fprintf(os.Stderr, "tb6 requires 6-piece material signatures (got %s with %d pieces)\n", sig.Name(), sig.NonKingCount()+2)
			os.Exit(1)
		}
		targets = append(targets, sig.CanonicalColor())
	}

	t0 := time.Now()
	for _, sig := range targets {
		tb := NewTablebase8x8(dir)
		if !rebuild {
			if _, err := os.Stat(tb.compactSlice6Path(sig)); err == nil {
				fmt.Printf("  [TB6 SKIP ] %-8s already on disk (%s)\n", sig.Name(), tb.compactSlice6Path(sig))
				continue
			}
		}
		// Load ONLY the 1..2 immediate 5-piece capture dependencies needed by this 6-piece slice!
		deps5 := Immediate5PieceCaptureDeps(sig)
		for _, d5 := range deps5 {
			cs5, ok := tb.LoadCompactSlice(d5)
			if !ok {
				fmt.Fprintf(os.Stderr, "tb6 %s requires verified 5-piece slice %s (%s) — run tb5 first!\n",
					sig.Name(), d5.Name(), tb.compactSlicePath(d5))
				os.Exit(1)
			}
			tb.CompactSlices[d5] = cs5
			if tb.MaxPieces < 5 {
				tb.MaxPieces = 5
			}
			fmt.Printf("  [TB6 DEP  ] Loaded 5-piece dep %-8s (legal=%d, maxDTM=%d)\n", d5.Name(), cs5.LegalCount, cs5.MaxDtm)
		}

		cs6, err := SolveCompactSlice6(sig, tb, verify, true)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tb6 %s failed: %v\n", sig.Name(), err)
			os.Exit(1)
		}
		if err := tb.SaveCompactSlice6(cs6); err != nil {
			fmt.Fprintf(os.Stderr, "failed saving %s: %v\n", sig.Name(), err)
			os.Exit(1)
		}
		fmt.Printf("  [TB6 SAVED] %s\n", tb.compactSlice6Path(sig))
		cs6.Entries = nil
		tb = nil
		runtime.GC()
	}
	fmt.Printf("All requested 6-piece 8x8 slices completed in %.2fs!\n", time.Since(t0).Seconds())
}

func cmdTb6w(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver tb6w <SIG1,SIG2,...> [--dir <dir>] [--rebuild] [--no-verify]")
		os.Exit(1)
	}
	dir, ok := getOpt(args, "--dir")
	if !ok {
		dir = "tablebases8x8"
	}
	rebuild := hasFlag(args, "--rebuild")
	verify := !hasFlag(args, "--no-verify")

	var targets []MaterialSig
	for _, sn := range strings.Split(args[0], ",") {
		sig, err := ParseMaterialSig(sn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		if sig.NonKingCount() != 4 {
			fmt.Fprintf(os.Stderr, "tb6w requires 6-piece material signatures (got %s with %d pieces)\n", sig.Name(), sig.NonKingCount()+2)
			os.Exit(1)
		}
		targets = append(targets, sig.CanonicalColor())
	}

	t0 := time.Now()
	for _, sig := range targets {
		tb := NewTablebase8x8(dir)
		if !rebuild {
			if _, err := os.Stat(tb.wdlSlice6Path(sig)); err == nil {
				fmt.Printf("  [TB6W SKIP ] %-8s already on disk (%s)\n", sig.Name(), tb.wdlSlice6Path(sig))
				continue
			}
		}
		deps5 := Immediate5PieceCaptureDeps(sig)
		for _, d5 := range deps5 {
			cs5, ok := tb.LoadCompactSlice(d5)
			if !ok {
				fmt.Fprintf(os.Stderr, "tb6w %s requires verified 5-piece slice %s (%s) — run tb5 first!\n",
					sig.Name(), d5.Name(), tb.compactSlicePath(d5))
				os.Exit(1)
			}
			tb.CompactSlices[d5] = cs5
			if tb.MaxPieces < 5 {
				tb.MaxPieces = 5
			}
			fmt.Printf("  [TB6W DEP  ] Loaded 5-piece dep %-8s (legal=%d, maxDTM=%d)\n", d5.Name(), cs5.LegalCount, cs5.MaxDtm)
		}

		ws6, err := SolveWdlSlice6(sig, tb, verify, true)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tb6w %s failed: %v\n", sig.Name(), err)
			os.Exit(1)
		}
		if err := tb.SaveWdlSlice6(ws6); err != nil {
			fmt.Fprintf(os.Stderr, "failed saving %s: %v\n", sig.Name(), err)
			os.Exit(1)
		}
		fmt.Printf("  [TB6W SAVED] %s\n", tb.wdlSlice6Path(sig))
		ws6.Words = nil
		tb = nil
		runtime.GC()
	}
	fmt.Printf("All requested 6-piece 2-bit WDL slices completed in %.2fs!\n", time.Since(t0).Seconds())
}

func cmdProbe8(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver probe8 <FEN|--batch> [--dir <dir>] [--pv <plies>]")
		os.Exit(1)
	}
	dir, ok := getOpt(args, "--dir")
	if !ok {
		dir = "tablebases8x8"
	}
	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	if args[0] == "--batch" {
		tb8 := NewTablebase8x8(dir)
		if _, err := tb8.LoadAllFromDir(); err != nil {
			panic(err)
		}
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			fen := strings.TrimSpace(sc.Text())
			if fen == "" {
				continue
			}
			b, err := BoardFromFEN(fen, g)
			if err != nil || b.InCheck(b.Side.Flip(), g) {
				fmt.Println("ERR")
				continue
			}
			e, ok := tb8.Probe(&b)
			if !ok {
				fmt.Println("MISS")
				continue
			}
			wdlStr := map[TbWdl]string{TbWin: "WIN", TbLoss: "LOSS", TbDraw: "DRAW"}[e.Wdl]
			fmt.Printf("%s %d\n", wdlStr, e.Dtm)
		}
		return
	}
	pvPlies := 16
	if s, ok := getOpt(args, "--pv"); ok {
		pvPlies, _ = strconv.Atoi(s)
	}
	b, err := BoardFromFEN(args[0], g)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid FEN: %v\n", err)
		os.Exit(1)
	}
	if b.InCheck(b.Side.Flip(), g) {
		fmt.Fprintf(os.Stderr, "Illegal FEN: non-mover king is already in check!\n")
		os.Exit(1)
	}
	tb8 := NewTablebase8x8(dir)
	// Load ONLY needed slices for fast startup!
	sig := MaterialSigFromBoard(&b).CanonicalColor()
	for _, dep := range DependencyClosure([]MaterialSig{sig}) {
		if dep.NonKingCount() <= 2 {
			if sl, ok := tb8.tryLoadSlice(dep); ok {
				tb8.Slices[dep] = sl
				if p := dep.NonKingCount() + 2; p > tb8.MaxPieces {
					tb8.MaxPieces = p
				}
			}
		} else if dep.NonKingCount() == 3 {
			if cs, ok := tb8.LoadCompactSlice(dep); ok {
				tb8.CompactSlices[dep] = cs
				if p := dep.NonKingCount() + 2; p > tb8.MaxPieces {
					tb8.MaxPieces = p
				}
			}
		} else if dep.NonKingCount() == 4 {
			if cs6, ok := tb8.LoadCompactSlice6(dep); ok {
				tb8.CompactSlices6[dep] = cs6
				if p := dep.NonKingCount() + 2; p > tb8.MaxPieces {
					tb8.MaxPieces = p
				}
			} else if ws6, ok := tb8.LoadWdlSlice6(dep); ok {
				tb8.WdlSlices6[dep] = ws6
				if p := dep.NonKingCount() + 2; p > tb8.MaxPieces {
					tb8.MaxPieces = p
				}
			}
		}
	}

	fmt.Print(b.Pretty(g))
	e, ok := tb8.Probe(&b)
	if !ok {
		fmt.Printf("Position not covered by loaded slices in %s (sig=%s)\n", dir, sig.Name())
		os.Exit(1)
	}
	wdlStr := map[TbWdl]string{TbWin: "WIN", TbLoss: "LOSS", TbDraw: "DRAW"}[e.Wdl]
	if e.Dtm == TbDtmWdlOnly {
		fmt.Printf("EXACT TABLEBASE TRUTH (%s to move): %s | 2-bit WDL-ONLY (exact WDL, DTM=N/A)\n", b.Side, wdlStr)
	} else {
		fmt.Printf("EXACT TABLEBASE TRUTH (%s to move): %s | DTM = %d plies (%d moves)\n",
			b.Side, wdlStr, e.Dtm, (int(e.Dtm)+1)/2)
	}

	// Extract optimal PV using exact DTM transitions!
	cur := b
	var pv []string
	var moves MoveList
	for step := 0; step < pvPlies; step++ {
		GenerateLegalMoves(&cur, g, &v, &moves)
		if moves.Len == 0 {
			break
		}
		curE, ok := tb8.Probe(&cur)
		if !ok {
			break
		}
		bestMv := MoveNone
		bestScore := -1000000
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			next := MakeMove(&cur, mv, g, &v)
			next.EpSq = NoSq
			ce, ok := tb8.Probe(&next)
			if !ok {
				continue
			}
			var sc int
			switch ce.Wdl {
			case TbLoss:
				sc = 10000 - int(ce.Dtm) // shortest forced mate!
			case TbDraw:
				sc = 0
			case TbWin:
				sc = -10000 + int(ce.Dtm) // longest resistance!
			}
			if sc > bestScore {
				bestScore = sc
				bestMv = mv
			}
		}
		if bestMv == MoveNone {
			break
		}
		pv = append(pv, bestMv.UCI(g))
		cur = MakeMove(&cur, bestMv, g, &v)
		if curE.Wdl == TbWin && curE.Dtm == 1 {
			break
		}
	}
	if len(pv) > 0 {
		fmt.Printf("Optimal DTM PV: %s\n", strings.Join(pv, " "))
	}
}

func cmdFortress(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver fortress <FEN> [--defender w|b] [--reactive] [--tb8 <dir>] [--out <file.json>]")
		os.Exit(1)
	}
	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	b, err := BoardFromFEN(args[0], g)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid 8x8 FEN: %v\n", err)
		os.Exit(1)
	}
	def := b.Side
	if dStr, ok := getOpt(args, "--defender"); ok {
		if strings.HasPrefix(strings.ToLower(dStr), "w") {
			def = White
		} else {
			def = Black
		}
	}
	var tb8 *Tablebase8x8
	if tb8Dir, ok := getOpt(args, "--tb8"); ok {
		tb8 = NewTablebase8x8(tb8Dir)
		nLoaded, err := tb8.LoadAllFromDir()
		if err != nil {
			panic(err)
		}
		fmt.Printf("Loaded %d verified 8x8 tablebase slices from %s\n", nLoaded, tb8Dir)
	}
	tryReactive := hasFlag(args, "--reactive")
	tryHybrid := hasFlag(args, "--hybrid")
	debugReactive = hasFlag(args, "--debug")
	outPath, hasOut := getOpt(args, "--out")

	fmt.Print(b.Pretty(g))
	t0 := time.Now()
	if !tryReactive && !tryHybrid {
		cert, ok := ProveAbstractFortress(&b, def, g, &v)
		elapsed := time.Since(t0).Seconds()
		if ok {
			if err := VerifyFortressCertificate(&b, cert, g, &v); err != nil {
				fmt.Fprintf(os.Stderr, "INTERNAL VERIFY ERROR: %v\n", err)
				os.Exit(2)
			}
			fmt.Printf("PROVEN in %.5fs (INDEPENDENTLY VERIFIED!)\n", elapsed)
			fmt.Print(cert.Summary(g))
			if hasOut {
				if err := cert.SaveJSON(outPath, g); err != nil {
					panic(err)
				}
				fmt.Printf("Saved fortress certificate JSON to %s\n", outPath)
			}
			return
		}
	}

	// Theorem v5: Hybrid Abstract + Exact Quotient-Graph Co-Inductive Prover!
	if tryHybrid {
		hcert, ok := ProveHybridFortress(&b, def, g, &v)
		elapsed := time.Since(t0).Seconds()
		if ok {
			if err := VerifyHybridFortressCertificate(&b, hcert, g, &v); err != nil {
				fmt.Fprintf(os.Stderr, "INTERNAL HYBRID VERIFY ERROR: %v\n", err)
				os.Exit(2)
			}
			fmt.Printf("PROVEN in %.4fs (ZERO-TRUST HYBRID ABSTRACT-EXACT INVARIANT VERIFIED!)\n", elapsed)
			fmt.Print(hcert.Summary(g))
			if hasOut {
				if err := hcert.SaveJSON(outPath); err != nil {
					panic(err)
				}
				fmt.Printf("Saved hybrid fortress certificate JSON to %s\n", outPath)
			}
			return
		}
		fmt.Printf("No v5 hybrid fortress proven for %s (checked in %.4fs).\n", def, elapsed)
		return
	}

	// Theorem v4B/v6D: Quotient-Graph Co-Inductive Reactive Fortress!
	if tryReactive {
		recDepth := getOptInt(args, "--rec-depth", 2)
		maxStates := getOptInt(args, "--max-states", 1_500_000)
		rcert, ok := ProveReactiveFortressWithLimit(&b, def, tb8, g, &v, recDepth, maxStates, time.Time{})
		elapsed := time.Since(t0).Seconds()
		if ok {
			if err := VerifyReactiveFortressCertificate(&b, rcert, tb8, g, &v); err != nil {
				fmt.Fprintf(os.Stderr, "INTERNAL REACTIVE VERIFY ERROR: %v\n", err)
				os.Exit(2)
			}
			fmt.Printf("PROVEN in %.4fs (ZERO-TRUST CLOSED INVARIANT VERIFIED!)\n", elapsed)
			fmt.Print(rcert.Summary(g))
			if hasOut {
				if err := rcert.SaveJSON(outPath); err != nil {
					panic(err)
				}
				fmt.Printf("Saved reactive fortress certificate JSON to %s\n", outPath)
			}
			return
		}
		fmt.Printf("No v4B reactive fortress proven for %s (checked in %.4fs).\n", def, elapsed)
		return
	}

	fmt.Printf("No v1-v4A abstract fortress proven for %s (checked in %.5fs). Try --reactive (v4B) or --hybrid (v5).\n", def, time.Since(t0).Seconds())
}

func cmdVerify(args []string) {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver verify <variant> <proof_file> [--tb <max_pieces>]")
		os.Exit(1)
	}
	v := mustVariant(args[0])
	g := NewGeometry(v.Width, v.Height)
	var tb *Tablebase
	if s, ok := getOpt(args, "--tb"); ok {
		p, _ := strconv.Atoi(s)
		if p >= 2 {
			var err error
			tb, _, err = GenerateTablebase(v, g, p, true, false)
			if err != nil {
				panic(err)
			}
		}
	}
	var tb8 *Tablebase8x8
	if tb8Dir, ok := getOpt(args, "--tb8"); ok {
		tb8 = NewTablebase8x8(tb8Dir)
		_, _ = tb8.LoadAllFromDir()
	}
	useFortress := hasFlag(args, "--fortress")

	cert, err := LoadProofCertificate(args[1], &v, g)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load proof: %v\n", err)
		os.Exit(1)
	}
	t0 := time.Now()
	rep, err := cert.VerifyWithOracles(&v, g, tb, tb8, useFortress)
	if err != nil {
		fmt.Fprintf(os.Stderr, "INDEPENDENT VERIFICATION FAILED: %v\n", err)
		os.Exit(2)
	}
	fmt.Printf("INDEPENDENT VERIFICATION PASSED in %.4fs!\n", time.Since(t0).Seconds())
	fmt.Printf("  Claim: %s | Root: %s\n", rep.Claim, cert.RootFEN)
	fmt.Printf("  OR=%d | AND=%d | Mates=%d | Draws=%d | TB leaves=%d | Fortress leaves=%d | Cycles=%d | Max depth=%d plies | Max hm=%d\n",
		rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves, rep.DrawLeaves,
		rep.TbLeaves, rep.FortressLeaves, rep.CycleClosures, rep.MaxDepthPlies, rep.MaxHalfmoveClock)
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
