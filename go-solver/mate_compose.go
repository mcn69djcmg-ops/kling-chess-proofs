package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Compositional Lemma-Backed Exact Forced-Win Prover (`compose-win`):
//
// Combines:
//   1. Pre-verified `CHESS_SOLVER_PROOF_V1` lemma certificates (strictly verified on load!)
//   2. 10-core zero-pruning `SolveMateParallel` leaf prover (`mate_turbo.go`)
//   3. Forcing-check / AND-branch decomposition with exact acyclic shortest-depth DAG merging!
//
// Produces ONE single, self-contained `CHESS_SOLVER_PROOF_V1` certificate verified end-to-end
// by Go's Zero-Trust Verifier (`VerifyProofCertificate`) and independently verifiable in pure JS.

type composeNodeProof struct {
	strat    map[PositionKey]StrategyEntry
	maxPlies map[PositionKey]int // worst-case plies to checkmate from each OR node
	rootDtm  int
}

type composeCtx struct {
	v          Variant
	g          *Geometry
	attacker   Color
	threads    int
	ttMB       int
	leafPlies  uint8
	lemmaStrat map[PositionKey]StrategyEntry
	lemmaDtm   map[PositionKey]int
	memo       map[PositionKey]*composeNodeProof
	failed     map[PositionKey]int // max splitDepth already failed at this OR node
	verbose    bool
}

func computeCertNodeDepths(root *Board, cert *ProofCertificate, g *Geometry, v *Variant) (map[PositionKey]int, error) {
	pro := cert.Claim.Protagonist()
	depths := make(map[PositionKey]int, len(cert.Strategy))
	var dfs func(b *Board, stack map[PositionKey]bool) (int, error)
	dfs = func(b *Board, stack map[PositionKey]bool) (int, error) {
		k := b.Key()
		if d, ok := depths[k]; ok {
			return d, nil
		}
		if stack[k] {
			return 0, fmt.Errorf("cycle detected computing lemma depths at %s", b.ToFEN(g, false))
		}
		var ml MoveList
		GenerateLegalMoves(b, g, v, &ml)
		if ml.Len == 0 {
			if b.InCheck(b.Side, g) && b.Side != pro {
				depths[k] = 0
				return 0, nil
			}
			return 0, fmt.Errorf("non-winning terminal at %s", b.ToFEN(g, false))
		}
		stack[k] = true
		defer delete(stack, k)
		if b.Side == pro {
			se, ok := cert.Strategy[k]
			if !ok {
				return 0, fmt.Errorf("missing OR strategy at %s", b.ToFEN(g, false))
			}
			child := MakeMove(b, se.Move, g, v)
			cd, err := dfs(&child, stack)
			if err != nil {
				return 0, err
			}
			depths[k] = cd + 1
			return cd + 1, nil
		}
		worst := 0
		for i := 0; i < ml.Len; i++ {
			child := MakeMove(b, ml.Moves[i], g, v)
			cd, err := dfs(&child, stack)
			if err != nil {
				return 0, err
			}
			if cd+1 > worst {
				worst = cd + 1
			}
		}
		depths[k] = worst
		return worst, nil
	}
	if _, err := dfs(root, make(map[PositionKey]bool)); err != nil {
		return nil, err
	}
	return depths, nil
}

func mergeProofMaps(dstStrat map[PositionKey]StrategyEntry, dstDtm map[PositionKey]int, srcStrat map[PositionKey]StrategyEntry, srcDtm map[PositionKey]int) {
	for k, se := range srcStrat {
		sd := srcDtm[k]
		if curD, ok := dstDtm[k]; !ok || sd < curD {
			dstStrat[k] = se
			dstDtm[k] = sd
		}
	}
}

func pruneReachableProof(root *Board, strat map[PositionKey]StrategyEntry, pro Color, g *Geometry, v *Variant) map[PositionKey]StrategyEntry {
	out := make(map[PositionKey]StrategyEntry, len(strat))
	seen := make(map[PositionKey]bool, len(strat)*2)
	queue := []Board{*root}
	seen[root.Key()] = true
	var ml MoveList
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		k := cur.Key()
		GenerateLegalMoves(&cur, g, v, &ml)
		if ml.Len == 0 {
			continue
		}
		if cur.Side == pro {
			se, ok := strat[k]
			if !ok {
				continue
			}
			out[k] = se
			ch := MakeMove(&cur, se.Move, g, v)
			ck := ch.Key()
			if !seen[ck] {
				seen[ck] = true
				queue = append(queue, ch)
			}
		} else {
			for i := 0; i < ml.Len; i++ {
				ch := MakeMove(&cur, ml.Moves[i], g, v)
				ck := ch.Key()
				if !seen[ck] {
					seen[ck] = true
					queue = append(queue, ch)
				}
			}
		}
	}
	return out
}

func (c *composeCtx) loadLemmaFile(path string) error {
	cert, err := LoadProofCertificate(path, &c.v, c.g)
	if err != nil {
		return fmt.Errorf("load lemma %s: %w", path, err)
	}
	if !cert.Claim.IsWinClaim() || cert.Claim.Protagonist() != c.attacker {
		return fmt.Errorf("lemma %s has incompatible claim %s", path, cert.Claim)
	}
	root, err := BoardFromFEN(cert.RootFEN, c.g)
	if err != nil {
		return err
	}
	if _, err := cert.Verify(&c.v, c.g, nil); err != nil {
		return fmt.Errorf("lemma %s FAILED zero-trust verification: %w", path, err)
	}
	depths, err := computeCertNodeDepths(&root, cert, c.g, &c.v)
	if err != nil {
		return fmt.Errorf("lemma %s depth DP failed: %w", path, err)
	}
	mergeProofMaps(c.lemmaStrat, c.lemmaDtm, cert.Strategy, depths)
	if c.verbose {
		fmt.Printf("  [LEMMA OK] %s (OR=%d, rootDTM=%d plies)\n", path, len(cert.Strategy), depths[root.Key()])
	}
	return nil
}

// solveOR attempts to prove an exact forced checkmate from OR board `b` (`b.Side == c.attacker`).
// `forcedFirstMove` (if != MoveNone) restricts ONLY the immediate root choice to that move.
func (c *composeCtx) solveOR(b *Board, splitDepth int, forcedFirstMove Move, indent string) (*composeNodeProof, bool) {
	k := b.Key()
	// 1. Instant O(1) lemma cache hit!
	if forcedFirstMove == MoveNone {
		if _, ok := c.lemmaStrat[k]; ok {
			sub := pruneReachableProof(b, c.lemmaStrat, c.attacker, c.g, &c.v)
			subDtm := make(map[PositionKey]int, len(sub))
			for sk := range sub {
				subDtm[sk] = c.lemmaDtm[sk]
			}
			return &composeNodeProof{strat: sub, maxPlies: subDtm, rootDtm: c.lemmaDtm[k]}, true
		}
		if p, ok := c.memo[k]; ok {
			return p, true
		}
		if fDepth, ok := c.failed[k]; ok && fDepth >= splitDepth {
			return nil, false
		}
	}

	// 2. Fast exact mate_turbo leaf oracle (if not forced to a specific move)
	if forcedFirstMove == MoveNone && c.leafPlies > 0 {
		res, err := FindShortestMateParallel(b, c.v, c.g, c.attacker, c.leafPlies, c.threads, c.ttMB, false)
		if err == nil && res.Found && res.Certificate != nil {
			depths, errD := computeCertNodeDepths(b, res.Certificate, c.g, &c.v)
			if errD == nil {
				p := &composeNodeProof{
					strat:    res.Certificate.Strategy,
					maxPlies: depths,
					rootDtm:  depths[k],
				}
				c.memo[k] = p
				return p, true
			}
		}
	}

	if splitDepth <= 0 {
		if forcedFirstMove == MoveNone {
			c.failed[k] = splitDepth
		}
		return nil, false
	}

	var ml MoveList
	GenerateLegalMoves(b, c.g, &c.v, &ml)
	if ml.Len == 0 {
		return nil, false
	}

	type candMove struct {
		mv      Move
		isCheck bool
		nRep    int
		isPromo bool
		isCap   bool
	}
	var cands []candMove
	var rml MoveList
	for i := 0; i < ml.Len; i++ {
		mv := ml.Moves[i]
		if forcedFirstMove != MoveNone && mv != forcedFirstMove {
			continue
		}
		ch := MakeMove(b, mv, c.g, &c.v)
		chk := ch.InCheck(ch.Side, c.g)
		GenerateLegalMoves(&ch, c.g, &c.v, &rml)
		if rml.Len == 0 {
			if chk {
				// Immediate checkmate in 1!
				st := map[PositionKey]StrategyEntry{k: {FEN: b.ToFEN(c.g, false), Move: mv}}
				dm := map[PositionKey]int{k: 1}
				p := &composeNodeProof{strat: st, maxPlies: dm, rootDtm: 1}
				c.memo[k] = p
				return p, true
			}
			continue // stalemate -> cannot win!
		}
		cands = append(cands, candMove{
			mv:      mv,
			isCheck: chk,
			nRep:    rml.Len,
			isPromo: mv.IsPromotion(),
			isCap:   mv.IsCapture(),
		})
	}
	// Order candidate White moves: forcing checks with fewest replies first, then promotions/captures!
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].isCheck != cands[j].isCheck {
			return cands[i].isCheck
		}
		if cands[i].isCheck && cands[i].nRep != cands[j].nRep {
			return cands[i].nRep < cands[j].nRep
		}
		if cands[i].isPromo != cands[j].isPromo {
			return cands[i].isPromo
		}
		if cands[i].nRep != cands[j].nRep {
			return cands[i].nRep < cands[j].nRep
		}
		return cands[i].isCap && !cands[j].isCap
	})

	// At deeper split levels (not forced root), restrict fan-out strictly to forcing checks with <= 4 replies!
	if forcedFirstMove == MoveNone && splitDepth < 3 {
		var filt []candMove
		for _, cm := range cands {
			if cm.isCheck && cm.nRep <= 4 {
				filt = append(filt, cm)
			}
		}
		cands = filt
	}

	for _, cm := range cands {
		andB := MakeMove(b, cm.mv, c.g, &c.v)
		GenerateLegalMoves(&andB, c.g, &c.v, &rml)
		if c.verbose {
			fmt.Printf("%s[TRY OR] %s (%d Black replies, check=%v, split=%d)\n",
				indent, cm.mv.UCI(c.g), rml.Len, cm.isCheck, splitDepth)
		}

		// Solve ALL Black replies!
		mergedStrat := make(map[PositionKey]StrategyEntry, 128)
		mergedDtm := make(map[PositionKey]int, 128)
		allWon := true
		worstReplyDtm := 0

		// Try replies: put checks/captures/king moves first to fail fast on bad candidate moves!
		type repItem struct {
			mv   Move
			next Board
			pri  int
		}
		reps := make([]repItem, 0, rml.Len)
		for i := 0; i < rml.Len; i++ {
			rm := rml.Moves[i]
			nb := MakeMove(&andB, rm, c.g, &c.v)
			pri := 0
			if nb.InCheck(nb.Side, c.g) {
				pri += 100
			}
			if rm.IsCapture() {
				pri += 50
			}
			if rm.From() == andB.KingSq(andB.Side) {
				pri += 30
			}
			reps = append(reps, repItem{mv: rm, next: nb, pri: pri})
		}
		sort.Slice(reps, func(i, j int) bool { return reps[i].pri > reps[j].pri })

		for idx, rep := range reps {
			subP, ok := c.solveOR(&rep.next, splitDepth-1, MoveNone, indent+"  ")
			if !ok {
				if c.verbose {
					fmt.Printf("%s  [FAIL REPLY %d/%d] %s -> unsolved\n", indent, idx+1, len(reps), rep.mv.UCI(c.g))
				}
				allWon = false
				break
			}
			if c.verbose {
				fmt.Printf("%s  [OK   REPLY %d/%d] %s -> M%d (%d plies)\n",
					indent, idx+1, len(reps), rep.mv.UCI(c.g), (subP.rootDtm+1)/2, subP.rootDtm)
			}
			mergeProofMaps(mergedStrat, mergedDtm, subP.strat, subP.maxPlies)
			if subP.rootDtm+1 > worstReplyDtm {
				worstReplyDtm = subP.rootDtm + 1
			}
		}

		if allWon {
			rootDtm := worstReplyDtm + 1
			mergedStrat[k] = StrategyEntry{FEN: b.ToFEN(c.g, false), Move: cm.mv}
			mergedDtm[k] = rootDtm
			pruned := pruneReachableProof(b, mergedStrat, c.attacker, c.g, &c.v)
			prunedDtm := make(map[PositionKey]int, len(pruned))
			for pk := range pruned {
				prunedDtm[pk] = mergedDtm[pk]
			}
			p := &composeNodeProof{strat: pruned, maxPlies: prunedDtm, rootDtm: rootDtm}
			c.memo[k] = p
			return p, true
		}
	}

	if forcedFirstMove == MoveNone {
		c.failed[k] = splitDepth
	}
	return nil, false
}

func cmdComposeWin(args []string) {
	fen, ok := getOpt(args, "--fen")
	if !ok {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver compose-win --fen <FEN> [--move <uci>] [--lemmas <f1,f2>] [--leaf-plies 11] [--split 3] [--threads 10] [--tt 32] [--out <file>]")
		os.Exit(1)
	}
	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	root, err := BoardFromFEN(fen, g)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid FEN: %v\n", err)
		os.Exit(1)
	}
	threads := 10
	if s, ok := getOpt(args, "--threads"); ok {
		threads, _ = strconv.Atoi(s)
	}
	ttMB := 32
	if s, ok := getOpt(args, "--tt"); ok {
		ttMB, _ = strconv.Atoi(s)
	}
	leafPlies := uint8(11)
	if s, ok := getOpt(args, "--leaf-plies"); ok {
		lp, _ := strconv.Atoi(s)
		leafPlies = uint8(lp)
	}
	splitDepth := 3
	if s, ok := getOpt(args, "--split"); ok {
		splitDepth, _ = strconv.Atoi(s)
	}
	var forcedMove Move = MoveNone
	if mvStr, ok := getOpt(args, "--move"); ok {
		mv, okM := ParseUCI(mvStr, &root, g, &v)
		if !okM {
			fmt.Fprintf(os.Stderr, "Illegal --move %q at root\n", mvStr)
			os.Exit(1)
		}
		forcedMove = mv
	}

	ctx := &composeCtx{
		v:          v,
		g:          g,
		attacker:   root.Side,
		threads:    threads,
		ttMB:       ttMB,
		leafPlies:  leafPlies,
		lemmaStrat: make(map[PositionKey]StrategyEntry),
		lemmaDtm:   make(map[PositionKey]int),
		memo:       make(map[PositionKey]*composeNodeProof),
		failed:     make(map[PositionKey]int),
		verbose:    true,
	}

	if lemStr, ok := getOpt(args, "--lemmas"); ok && strings.TrimSpace(lemStr) != "" {
		for _, p := range strings.Split(lemStr, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if err := ctx.loadLemmaFile(p); err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
		}
	}

	t0 := time.Now()
	fmt.Print(root.Pretty(g))
	fmt.Printf("Compositional Exact Win Prover (leafPlies=%d, splitDepth=%d, threads=%d, lemmas=%d OR nodes)...\n",
		leafPlies, splitDepth, threads, len(ctx.lemmaStrat))

	proof, ok := ctx.solveOR(&root, splitDepth, forcedMove, "")
	if !ok {
		fmt.Printf("NOT PROVEN within budget (%.2fs)\n", time.Since(t0).Seconds())
		os.Exit(1)
	}

	claim := ClaimWhiteWins
	if root.Side == Black {
		claim = ClaimBlackWins
	}
	cert := &ProofCertificate{
		VariantName: v.Name,
		RootFEN:     root.ToFEN(g, true),
		Claim:       claim,
		Strategy:    proof.strat,
	}

	// Mandatory independent Zero-Trust Verification before reporting success!
	rep, err := cert.Verify(&v, g, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ZERO-TRUST VERIFIER REJECTED COMPOSED PROOF: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("PROVEN in %.3fs! Exact bound: %d plies (%d moves) | root move: %s\n",
		time.Since(t0).Seconds(), rep.MaxDepthPlies, (rep.MaxDepthPlies+1)/2, proof.strat[root.Key()].Move.UCI(g))
	fmt.Printf("ZERO-TRUST VERIFIER: PASS! (OR=%d, AND=%d, Checkmate leaves=%d, max_depth=%d plies, max_halfmove=%d)\n",
		rep.OrNodesVerified, rep.AndNodesVerified, rep.CheckmateLeaves, rep.MaxDepthPlies, rep.MaxHalfmoveClock)

	if outPath, ok := getOpt(args, "--out"); ok {
		if err := cert.SaveToFile(outPath, g); err != nil {
			fmt.Fprintf(os.Stderr, "Failed saving proof: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Saved self-contained proof certificate to %s\n", outPath)
	}
}
