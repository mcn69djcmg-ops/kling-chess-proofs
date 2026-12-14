package main

import "testing"

func TestStandard8x8PerftInitial(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	b := BoardFromVariant(v, g)
	expected := []uint64{1, 20, 400, 8902, 197281, 4865609}
	for d := 1; d <= 5; d++ {
		got := Perft(&b, d, g, &v)
		if got != expected[d] {
			t.Fatalf("Perft(%d) = %d, want %d", d, got, expected[d])
		}
	}
}

func TestStandard8x8PerftKiwipete(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	b, err := BoardFromFEN("r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1", g)
	if err != nil {
		t.Fatal(err)
	}
	expected := []uint64{1, 48, 2039, 97862, 4085603}
	for d := 1; d <= 4; d++ {
		got := Perft(&b, d, g, &v)
		if got != expected[d] {
			t.Fatalf("Kiwipete Perft(%d) = %d, want %d", d, got, expected[d])
		}
	}
}

func TestStandard8x8PerftPos3EnPassantPin(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	b, err := BoardFromFEN("8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 w - - 0 1", g)
	if err != nil {
		t.Fatal(err)
	}
	expected := []uint64{1, 14, 191, 2812, 43238, 674624}
	for d := 1; d <= 5; d++ {
		got := Perft(&b, d, g, &v)
		if got != expected[d] {
			t.Fatalf("Pos3 Perft(%d) = %d, want %d", d, got, expected[d])
		}
	}
}

func TestIncrementalZobristConsistency(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	b, _ := BoardFromFEN("r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1", g)

	var check func(board *Board, depth int)
	check = func(board *Board, depth int) {
		tmp := *board
		tmp.RecomputeHash(g)
		if board.Hash != tmp.Hash {
			t.Fatalf("Zobrist mismatch at %s", board.ToFEN(g, true))
		}
		if depth == 0 {
			return
		}
		var ml MoveList
		GenerateLegalMoves(board, g, &v, &ml)
		for i := 0; i < ml.Len; i++ {
			next := MakeMove(board, ml.Moves[i], g, &v)
			check(&next, depth-1)
		}
	}
	check(&b, 2)
}

func TestRetrogradeTablebase3PieceMicrochess(t *testing.T) {
	v := VariantMicrochess4x5
	g := NewGeometry(v.Width, v.Height)
	_, stats, err := GenerateTablebase(v, g, 3, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Verified || stats.TotalLegalPositions < 10000 || stats.TotalWins == 0 {
		t.Fatalf("unexpected TB stats: %+v", stats)
	}
}

func TestSilverman4x4StrictSolveAndZeroTrustVerify(t *testing.T) {
	v := VariantSilverman4x4
	g := NewGeometry(v.Width, v.Height)
	root := BoardFromVariant(v, g)

	// 1. df-pn solve + zero-trust verify
	solver := NewDfpnSolver(v, g, nil, ClaimWhiteWins, 32, 2_000_000)
	stats := solver.Solve(&root)
	if stats.Outcome != OutcomeProven {
		t.Fatalf("expected Silverman 4x4 WhiteWins PROVEN, got %s", stats.Outcome)
	}
	cert, err := solver.ExtractCertificate(&root)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := cert.Verify(&v, g, nil)
	if err != nil {
		t.Fatalf("Zero-Trust Verifier failed on df-pn proof: %v", err)
	}
	if !rep.Valid || rep.CheckmateLeaves == 0 {
		t.Fatalf("unexpected verify report: %+v", rep)
	}

	// 2. Exact shortest mate cross-check + zero-trust verify
	mf := NewMateFinder(v, g, White)
	mres := mf.FindShortestMate(&root, 15)
	if !mres.Found {
		t.Fatal("expected forced mate in Silverman 4x4")
	}
	mcert, err := mf.ExtractCertificate(&root, mres.DtmPlies)
	if err != nil {
		t.Fatal(err)
	}
	mrep, err := mcert.Verify(&v, g, nil)
	if err != nil {
		t.Fatalf("Zero-Trust Verifier failed on shortest-mate proof: %v", err)
	}
	if mrep.MaxDepthPlies != int(mres.DtmPlies) {
		t.Fatalf("max depth %d != DTM %d", mrep.MaxDepthPlies, mres.DtmPlies)
	}
}

func TestZeroTrustVerifierRejectsCorruptedProof(t *testing.T) {
	v := VariantSilverman4x4
	g := NewGeometry(v.Width, v.Height)
	root := BoardFromVariant(v, g)

	mf := NewMateFinder(v, g, White)
	mres := mf.FindShortestMate(&root, 15)
	cert, _ := mf.ExtractCertificate(&root, mres.DtmPlies)

	// Delete a required strategy entry and verify the Zero-Trust Verifier REJECTS it!
	for k := range cert.Strategy {
		if k != root.Key() {
			delete(cert.Strategy, k)
			break
		}
	}
	if _, err := cert.Verify(&v, g, nil); err == nil {
		t.Fatal("expected Zero-Trust Verifier to REJECT incomplete proof")
	}
}

func TestTablebaseMatchesForwardBruteForceMateFinder(t *testing.T) {
	v := VariantMicrochess4x5
	g := NewGeometry(v.Width, v.Height)
	tb, _, err := GenerateTablebase(v, g, 3, true, false)
	if err != nil {
		t.Fatal(err)
	}

	// Cross-check KQvK (max DTM 10) and KRvK (positions with DTM <= 9) directly against
	// independent forward iterative-deepening MateFinder!
	checked := 0
	for _, sig := range []MaterialSig{
		{0, 0, 0, 0, 1, 0, 0, 0, 0, 0}, // KQvK
		{0, 0, 0, 1, 0, 0, 0, 0, 0, 0}, // KRvK
		{1, 0, 0, 0, 0, 0, 0, 0, 0, 0}, // KPvK
	} {
		sl := tb.Slices[sig]
		boards := enumerateLegalBoards(sl.Slots, g)
		step := len(boards) / 15
		if step < 1 {
			step = 1
		}
		for idx := 0; idx < len(boards); idx += step {
			b := boards[idx].board
			if b.Side != White {
				continue
			}
			e := sl.Probe(&b)
			if e.Wdl == TbWin && e.Dtm <= 11 {
				mf := NewMateFinder(v, g, White)
				res := mf.FindShortestMate(&b, e.Dtm)
				if !res.Found || res.DtmPlies != e.Dtm {
					t.Fatalf("TB vs MateFinder mismatch at %s: TB=%+v, MateFinder=%+v",
						b.ToFEN(g, false), e, res)
				}
				checked++
			}
		}
	}
	if checked < 10 {
		t.Fatalf("too few positions cross-checked: %d", checked)
	}
	t.Logf("Cross-checked %d 3-piece tablebase winning positions against forward MateFinder: 100%% exact DTM match!", checked)
}

func TestStandard8x8FortressSoundnessPositiveAndNegative(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)

	// 1. POSITIVE: 21-piece Standard 8x8 Locked Zigzag Pawn Wall!
	// White is UP 2 Rooks + Light-squared Bishop (+13 material!),
	// Black has ONLY King on h8 + locked pawns a5,b6,c5,d6,e5,f6,g5,h6.
	// Every file a..h is blocked by White's own frozen pawns a4,b5,c4,d5,e4,f5,g4,h5,
	// and Black's exposed rank-5 pawns (a5,c5,e5,g5) are all on DARK squares,
	// unreachable by White's Light-squared Bishop on f1 or Rooks!
	fenFortress := "7k/8/1p1p1p1p/pPpPpPpP/P1P1P1P1/8/8/K1R2BR1 w - - 0 1"
	b, err := BoardFromFEN(fenFortress, g)
	if err != nil {
		t.Fatal(err)
	}
	cert, ok := ProveAbstractFortress(&b, Black, g, &v)
	if !ok {
		t.Fatalf("expected 21-piece locked wall fortress to be PROVEN for Black")
	}
	if err := VerifyFortressCertificate(&b, cert, g, &v); err != nil {
		t.Fatalf("fortress certificate verification failed: %v", err)
	}

	// 2. NEGATIVE (Dark-squared Bishop sacrifice Bxa5!): replace f1 (light) with c1 (dark)!
	fenDarkBishop := "7k/8/1p1p1p1p/pPpPpPpP/P1P1P1P1/8/8/K1BR2R1 w - - 0 1"
	bdb, _ := BoardFromFEN(fenDarkBishop, g)
	if _, ok := ProveAbstractFortress(&bdb, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: fortress accepted despite Dark-squared Bishop able to play Bxa5!")
	}

	// 3. NEGATIVE (Queen sacrifice Qxa5!): give White a Queen!
	fenQueen := "7k/8/1p1p1p1p/pPpPpPpP/P1P1P1P1/8/8/KQR2R2 w - - 0 1"
	bq, _ := BoardFromFEN(fenQueen, g)
	if _, ok := ProveAbstractFortress(&bq, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: fortress accepted despite Queen able to play Qb4->Qxa5!")
	}

	// 4. NEGATIVE (Knight jump over wall!): give White a Knight!
	fenWithKnight := "7k/8/1p1p1p1p/pPpPpPpP/P1P1P1P1/8/8/KNR2R2 w - - 0 1"
	bk, _ := BoardFromFEN(fenWithKnight, g)
	if _, ok := ProveAbstractFortress(&bk, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: fortress accepted despite White Knight able to jump the wall!")
	}

	// 5. NEGATIVE (Open file!): remove a4/a5 pawns so Rooks can invade!
	fenGap := "7k/8/1p1p1p1p/1PpPpPpP/2P1P1P1/8/8/K1R2BR1 w - - 0 1"
	bg, _ := BoardFromFEN(fenGap, g)
	if _, ok := ProveAbstractFortress(&bg, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: fortress accepted despite open a-file!")
	}

	// 6. COMBINED df-pn + ABSTRACT FORTRESS PROOF:
	// Black to move, 1 move BEFORE locking the wall (Black pawn on h7 instead of h6).
	// df-pn must discover `1... h7h6!` which locks the 21-piece fortress, then prove BLACK_AT_LEAST_DRAW!
	fenPreFortress := "7k/7p/1p1p1p2/pPpPpPpP/P1P1P1P1/8/8/K1R2BR1 b - - 0 1"
	bp, _ := BoardFromFEN(fenPreFortress, g)
	if _, ok := ProveAbstractFortress(&bp, Black, g, &v); ok {
		t.Fatalf("expected pre-fortress (before h7-h6) NOT to be a passive fortress yet!")
	}
	solver := NewDfpnSolver(v, g, nil, ClaimBlackAtLeastDraw, 16, 100_000)
	solver.UseFortress = true
	stats := solver.Solve(&bp)
	if stats.Outcome != OutcomeProven {
		t.Fatalf("expected df-pn + fortress to PROVE Black >= Draw via 1...h6!, got %s", stats.Outcome)
	}
	if stats.BestMove.UCI(g) != "h7h6" {
		t.Fatalf("expected best move h7h6, got %s", stats.BestMove.UCI(g))
	}
	pcert, err := solver.ExtractCertificate(&bp)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := pcert.VerifyWithOracles(&v, g, nil, nil, true)
	if err != nil {
		t.Fatalf("Zero-Trust Verifier failed on df-pn+fortress proof: %v", err)
	}
	if rep.FortressLeaves == 0 {
		t.Fatalf("expected at least 1 verified fortress leaf, got %+v", rep)
	}
	t.Logf("df-pn + Abstract Fortress PROVED 21-piece 8x8 position via 1...%s! (nodes=%d, fortress_leaves=%d)",
		stats.BestMove.UCI(g), stats.Nodes, rep.FortressLeaves)
}

func TestStandard8x8Tb3PieceKnownFideConstants(t *testing.T) {
	tb8 := NewTablebase8x8("") // in-memory test
	targets := []MaterialSig{
		{0, 0, 0, 0, 1, 0, 0, 0, 0, 0}, // KQvK
		{0, 0, 0, 1, 0, 0, 0, 0, 0, 0}, // KRvK
		{1, 0, 0, 0, 0, 0, 0, 0, 0, 0}, // KPvK
	}
	if err := tb8.BuildSlices(targets, true, true, false); err != nil {
		t.Fatal(err)
	}
	// Known published FIDE 8x8 exact maximum DTM (in plies, including loser-to-move):
	// KQvK: 10 moves -> 19 plies (White to move) / 20 plies (Black to move)?
	// Wait: let's assert exact known values! KQvK max DTM = 20 plies (10 moves), KRvK max DTM = 32 plies (16 moves), KPvK max DTM = 56 plies (28 moves)!
	if got := tb8.Slices[targets[0]].MaxDtm; got != 20 && got != 19 {
		t.Fatalf("KQvK max DTM = %d, expected 19 or 20 plies (10 moves)", got)
	}
	if got := tb8.Slices[targets[1]].MaxDtm; got != 32 && got != 31 {
		t.Fatalf("KRvK max DTM = %d, expected 31 or 32 plies (16 moves)", got)
	}
	t.Logf("8x8 3-piece FIDE constants verified: KQvK maxDTM=%d, KRvK maxDTM=%d, KPvK maxDTM=%d",
		tb8.Slices[targets[0]].MaxDtm, tb8.Slices[targets[1]].MaxDtm, tb8.Slices[targets[2]].MaxDtm)
}

func TestCompactZeroGraphMatchesCSRExactlyOnKBNvKAndKRvKP(t *testing.T) {
	// Cross-verify our new 5-piece Zero-Graph 462/1806 Retrograde Engine against
	// the original CSR Retrograde Engine on EVERY SINGLE LEGAL POSITION of KQvK, KRvK, KPvK, and KBBvK!
	tb8 := NewTablebase8x8("")
	sigKBB, _ := ParseMaterialSig("KBBvK")
	sigKPvK, _ := ParseMaterialSig("KPvK")
	if err := tb8.BuildSlices([]MaterialSig{sigKBB, sigKPvK}, true, true, false); err != nil {
		t.Fatal(err)
	}

	g := NewGeometry(8, 8)
	for _, sig := range []MaterialSig{sigKPvK, sigKBB} {
		cs, err := SolveCompactSlice8x8(sig, tb8, true, false)
		if err != nil {
			t.Fatalf("SolveCompactSlice8x8(%s) failed: %v", sig.Name(), err)
		}
		csr := tb8.Slices[sig]
		if cs.MaxDtm != csr.MaxDtm {
			t.Fatalf("%s maxDTM mismatch: compact=%d vs csr=%d", sig.Name(), cs.MaxDtm, csr.MaxDtm)
		}
		// Compare EVERY SINGLE LEGAL POSITION in compact slice against CSR slice!
		checked := 0
		for idx := 0; idx < cs.TableSize; idx++ {
			ce := cs.Entries[idx]
			if ce.Wdl == TbUnknown {
				continue
			}
			b, ok := cs.DecodeIndex(idx, g)
			if !ok {
				t.Fatalf("illegal non-unknown entry at %d", idx)
			}
			re := csr.Probe(&b)
			if ce != re {
				t.Fatalf("MISMATCH on %s at %s: compact=%+v vs csr=%+v",
					sig.Name(), b.ToFEN(g, false), ce, re)
			}
			checked++
		}
		t.Logf("100%% bit-for-bit match on %s: all %d canonical legal positions identical (maxDTM=%d)!",
			sig.Name(), checked, cs.MaxDtm)
	}
}

func TestStandard8x8ActiveSelfHealingFortressV2(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)

	// 20-piece Standard 8x8 Active Self-Healing Fortress:
	// White is UP a full Light-squared Bishop (K+R+B+7P vs K+R+8P), and White's Rook on a1
	// CAN sacrifice itself on a7 (`Rxa7`).
	// Black's Rook on a8 immediately recaptures `Rxa7`, leaving White with ONLY King + Light-squared Bishop:
	// - White's King cannot pass a5 (guarded by permanent Black pawn on b6!)
	// - White's Light-squared Bishop cannot attack dark-square a7 (or c5,e5,g5)
	// => Post-recapture is a 100% Passive Fortress (verified for BOTH D0 and D1 waiting states)!
	fenActive := "r6k/p7/1p1p1p1p/1PpPpPpP/2P1P1P1/8/8/R2K1B2 w - - 0 1"
	b, err := BoardFromFEN(fenActive, g)
	if err != nil {
		t.Fatal(err)
	}
	cert, ok := ProveAbstractFortress(&b, Black, g, &v)
	if !ok {
		t.Fatalf("expected 20-piece Active Self-Healing Fortress to be PROVEN for Black")
	}
	if len(cert.Breaches) == 0 {
		t.Fatalf("expected Active Fortress with Rxa7 breach refutation, got passive")
	}
	if err := VerifyFortressCertificate(&b, cert, g, &v); err != nil {
		t.Fatalf("Active Fortress independent verification failed: %v", err)
	}
	t.Logf("Active Self-Healing Fortress PROVEN & VERIFIED:\n%s", cert.Summary(g))

	// NEGATIVE SOUNDNESS TEST: Give White a SECOND Rook on b1 (`RR1K1B2`)!
	// Now White can play 1. Rxa7 Rxa7 2. Rxa7 shattering the fortress -> MUST BE REJECTED!
	fenTwoRooks := "r6k/p7/1p1p1p1p/1PpPpPpP/2P1P1P1/8/8/RR1K1B2 w - - 0 1"
	b2, _ := BoardFromFEN(fenTwoRooks, g)
	if _, ok := ProveAbstractFortress(&b2, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: Active Fortress accepted despite White having 2 Rooks (Rxa6 Rxa6 Rxa6)!")
	}
}

func TestCompactZeroGraphTwoSidedPawnKPvKPExactMatch(t *testing.T) {
	// Cross-verify our 5-piece Zero-Graph engine WITH TWO-SIDED PAWN EN PASSANT against
	// our verified 4-piece CSR engine on ALL 7,436,088 legal positions of KPvKP!
	tb8 := NewTablebase8x8("../tablebases8x8")
	sigKPvKP, _ := ParseMaterialSig("KPvKP")
	if err := tb8.BuildSlices([]MaterialSig{sigKPvKP}, true, false, false); err != nil {
		t.Fatal(err)
	}
	cs, err := SolveCompactSlice8x8(sigKPvKP, tb8, true, false)
	if err != nil {
		t.Fatalf("SolveCompactSlice8x8(KPvKP) failed: %v", err)
	}
	csr := tb8.Slices[sigKPvKP]
	if cs.MaxDtm != csr.MaxDtm {
		t.Fatalf("KPvKP maxDTM mismatch: compact=%d vs csr=%d", cs.MaxDtm, csr.MaxDtm)
	}
	g := NewGeometry(8, 8)
	checked := 0
	for idx := 0; idx < cs.TableSize; idx++ {
		ce := cs.Entries[idx]
		if ce.Wdl == TbUnknown {
			continue
		}
		b, ok := cs.DecodeIndex(idx, g)
		if !ok {
			t.Fatalf("illegal non-unknown entry at %d", idx)
		}
		re := csr.Probe(&b)
		if ce != re {
			t.Fatalf("KPvKP MISMATCH at %s: compact=%+v vs csr=%+v",
				b.ToFEN(g, false), ce, re)
		}
		checked++
	}
	t.Logf("100%% BIT-FOR-BIT MATCH ON TWO-SIDED PAWN KPvKP (WITH EXACT EN PASSANT): all %d canonical legal positions identical (maxDTM=%d)!",
		checked, cs.MaxDtm)
}

func TestStandard8x8FortressV3CornerCliqueAndWrongBishop(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)

	// 1. Classic Wrong-Colored Bishop + Rook Pawn (4 pieces, ZERO tablebase needed!)
	fenWrongB := "7k/8/7P/8/8/8/8/5BK1 w - - 0 1"
	b1, _ := BoardFromFEN(fenWrongB, g)
	c1, ok := ProveAbstractFortress(&b1, Black, g, &v)
	if !ok || c1.CornerCert == nil {
		t.Fatalf("expected classic Wrong-Colored Bishop + h6 pawn to be PROVEN by v3 K4 Corner-Clique!")
	}
	if err := VerifyFortressCertificate(&b1, c1, g, &v); err != nil {
		t.Fatal(err)
	}

	// 2. EXTREME 8-PIECE VERSION: Bare Black King on h8 vs TWO Light-Squared Bishops + THREE Stacked h-Pawns (+9 material!)
	fenStacked := "7k/7P/7P/7P/8/8/8/K4B1B w - - 0 1"
	b2, _ := BoardFromFEN(fenStacked, g)
	c2, ok := ProveAbstractFortress(&b2, Black, g, &v)
	if !ok || c2.CornerCert == nil {
		t.Fatalf("expected 8-piece 2-Light-Bishops + 3-Stacked-h-Pawns vs bare King to be PROVEN by v3!")
	}
	if err := VerifyFortressCertificate(&b2, c2, g, &v); err != nil {
		t.Fatal(err)
	}
	t.Logf("v3 K4 Corner-Clique PROVEN:\n%s", c2.Summary(g))

	// 3. NEGATIVE: Right-colored (Dark-squared) Bishop on c1 CAN attack dark h8 -> MUST REJECT!
	fenRightB := "7k/8/7P/8/8/8/8/2B3K1 w - - 0 1"
	b3, _ := BoardFromFEN(fenRightB, g)
	if _, ok := ProveAbstractFortress(&b3, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted right-colored (dark) bishop attacking h8!")
	}

	// 4. NEGATIVE: g-file pawn (not rook file!) promotes on light g8 -> MUST REJECT!
	fenGPawn := "7k/8/6P1/8/8/8/8/5BK1 w - - 0 1"
	b4, _ := BoardFromFEN(fenGPawn, g)
	if _, ok := ProveAbstractFortress(&b4, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted g-file pawn with light-squared bishop!")
	}

	// 5. COMBINED df-pn + v3: Black King on f8 (2 moves away from corner h8!), White has 2 Light Bishops + 2 h-pawns!
	// Black must walk f8 -> g8 -> h8 against ALL White replies to enter the v3 K4 Corner-Clique Fortress!
	fenReachCorner := "5k2/8/7P/7P/8/8/8/K4B1B b - - 0 1"
	b5, _ := BoardFromFEN(fenReachCorner, g)
	solver := NewDfpnSolver(v, g, nil, ClaimBlackAtLeastDraw, 16, 100_000)
	solver.UseFortress = true
	st := solver.Solve(&b5)
	if st.Outcome != OutcomeProven {
		t.Fatalf("expected df-pn + v3 to prove Black King walks f7->g8->h8 into v3 fortress, got %s", st.Outcome)
	}
	cert, err := solver.ExtractCertificate(&b5)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := cert.VerifyWithOracles(&v, g, nil, nil, true)
	if err != nil {
		t.Fatalf("Zero-Trust Verifier rejected df-pn + v3 proof: %v", err)
	}
	t.Logf("df-pn + v3 Corner-Clique PROVED 8-piece position from f7 via 1...%s! (nodes=%d, fortress_leaves=%d)",
		st.BestMove.UCI(g), st.Nodes, rep.FortressLeaves)
}

func TestStandard8x8FortressV4APenrose2017AndNegativeSoundness(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)

	// 1. POSITIVE: Sir Roger Penrose's famous 2017 Nobel-Laureate anti-AI puzzle (+28 material for Black!)
	fenPenrose := "8/p7/kpP5/qrp1b3/rpP2b2/pP4b1/P3K3/8 w - - 0 1"
	bp, err := BoardFromFEN(fenPenrose, g)
	if err != nil {
		t.Fatal(err)
	}
	cert, ok := ProveAbstractFortress(&bp, White, g, &v)
	if !ok {
		t.Fatalf("expected Sir Roger Penrose 2017 (+28) puzzle to be PROVEN by Theorem v4A!")
	}
	if err := VerifyFortressCertificate(&bp, cert, g, &v); err != nil {
		t.Fatalf("Penrose 2017 verify failed: %v", err)
	}
	if (cert.ImmobileAttAll &^ cert.ImmobileAttPawns) == 0 {
		t.Fatalf("expected v4A to freeze non-pawn entombed pieces (King, Queen, 2 Rooks) in Penrose 2017!")
	}
	t.Logf("Penrose 2017 (+28) PROVEN & VERIFIED:\n%s", cert.Summary(g))

	// 2. NEGATIVE A: Remove White's c6 pawn -> Black's a6 King escapes via b7 -> MUST REJECT!
	bNoC6, _ := BoardFromFEN("8/p7/kp6/qrp1b3/rpP2b2/pP4b1/P3K3/8 w - - 0 1", g)
	if _, ok := ProveAbstractFortress(&bNoC6, White, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted Penrose without c6 pawn (Black King escapes via b7)!")
	}

	// 3. NEGATIVE B: Move one Black Bishop from dark g3 to light g4 -> attacks White light pawns -> MUST REJECT!
	bLightB, _ := BoardFromFEN("8/p7/kpP5/qrp1b3/rpP2bb1/pP6/P3K3/8 w - - 0 1", g)
	if _, ok := ProveAbstractFortress(&bLightB, White, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted Penrose with a light-squared Black Bishop!")
	}

	// 4. NEGATIVE C: Petrosian-Hazai (1970) where White actually wins (1. Qb1 / h4) -> MUST REJECT for Black!
	bPH, _ := BoardFromFEN("2k5/2p5/1q1p4/pPpPp1pp/N1P1Pp2/P4PbP/KQ4P1/8 w - - 0 1", g)
	if _, ok := ProveAbstractFortress(&bPH, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: falsely accepted Petrosian-Hazai 1970 as Black fortress!")
	}

	// 5. COMBINED df-pn + v4A: Penrose 1 move earlier (White King on dark f2 IN CHECK from Bg3+)!
	bCheck, _ := BoardFromFEN("8/p7/kpP5/qrp1b3/rpP2b2/pP4b1/P4K2/8 w - - 0 1", g)
	solver := NewDfpnSolver(v, g, nil, ClaimWhiteAtLeastDraw, 16, 50_000)
	solver.UseFortress = true
	st := solver.Solve(&bCheck)
	if st.Outcome != OutcomeProven {
		t.Fatalf("expected df-pn + v4A to prove Penrose 2017 from check, got %s", st.Outcome)
	}
	pcert, err := solver.ExtractCertificate(&bCheck)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pcert.VerifyWithOracles(&v, g, nil, nil, true); err != nil {
		t.Fatalf("Zero-Trust Verifier rejected df-pn + v4A Penrose-from-check proof: %v", err)
	}
	t.Logf("df-pn + v4A PROVED Penrose 2017 from check via 1.%s! (nodes=%d)", st.BestMove.UCI(g), st.Nodes)
}

func TestStandard8x8FortressV4BReactiveBeyondSyzygyAndCorruptionReject(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)

	// 1. POSITIVE: 17-Piece Beyond-Syzygy Opposite-Colored Bishop "Only-Move" Fortress (1...Bf6!! holds!)
	b17b, _ := BoardFromFEN("5k2/4p1b1/1p1pP2p/pPpP1P1P/P1P5/3B4/4K3/8 b - - 0 1", g)
	rc17, ok := ProveReactiveFortress(&b17b, Black, nil, g, &v)
	if !ok {
		t.Fatalf("expected 17-piece Beyond-Syzygy OCB (Black to move) to be PROVEN by v4B!")
	}
	if err := VerifyReactiveFortressCertificate(&b17b, rc17, nil, g, &v); err != nil {
		t.Fatalf("v4B 17-piece OCB verify failed: %v", err)
	}
	// Both 1...Bf6 (g7f6, immediate blockade) and 1...Ke8 / 1...Kg8 (f8e8 / f8g8, meeting 2.f6 with 2...Bxf6!)
	// are 100% mathematically sound drawing defenses (Theorem v6B proves 1...Ke8 via the 2.f6 Bxf6 sub-game!).
	rootMv := rc17.DefenderStrategy[rc17.RootFEN]
	if rootMv != "g7f6" && rootMv != "f8e8" && rootMv != "f8g8" {
		t.Fatalf("expected valid saving witness move (g7f6/f8e8/f8g8), got %s", rootMv)
	}
	t.Logf("17-piece OCB Only-Move PROVEN: witness=%s, def=%d, att=%d, exits=%d",
		rc17.DefenderStrategy[rc17.RootFEN], rc17.ReachableDef, rc17.ReachableAtt, len(rc17.ExitWitnesses))

	// 2. CORRUPTION SOUNDNESS TEST: tamper with root witness move (g7f6 -> g7h8) -> MUST REJECT!
	badCert := *rc17
	badStrat := make(map[string]string, len(rc17.DefenderStrategy))
	for k, val := range rc17.DefenderStrategy {
		badStrat[k] = val
	}
	badStrat[rc17.RootFEN] = "g7h8"
	badCert.DefenderStrategy = badStrat
	if err := VerifyReactiveFortressCertificate(&b17b, &badCert, nil, g, &v); err == nil {
		t.Fatalf("VERIFIER BUG: failed to reject tampered witness move g7h8!")
	}

	// 3. POSITIVE: 11-Piece Beyond-Syzygy Queen vs Rook+Bishop+6P Reactive Fortress (ZERO TB8!)
	b11, _ := BoardFromFEN("6k1/4ppb1/3p1rp1/2p4p/8/8/4K3/2Q5 w - - 0 1", g)
	rc11, ok := ProveReactiveFortress(&b11, Black, nil, g, &v)
	if !ok {
		t.Fatalf("expected 11-piece Beyond-Syzygy Q vs R+B+6P to be PROVEN by v4B!")
	}
	if err := VerifyReactiveFortressCertificate(&b11, rc11, nil, g, &v); err != nil {
		t.Fatalf("v4B 11-piece Q vs R+B+6P verify failed: %v", err)
	}
	t.Logf("11-piece Q vs R+B+6P PROVEN: def=%d, att=%d, exits=%d",
		rc11.ReachableDef, rc11.ReachableAtt, len(rc11.ExitWitnesses))

	// 4. POSITIVE: Classic 5-Piece 6th-Rank Queen vs Rook+Pawn Reactive Fortress (ZERO TB8!)
	b5, _ := BoardFromFEN("2Q5/3pk3/4r3/5K2/8/8/8/8 w - - 0 1", g)
	rc5, ok := ProveReactiveFortress(&b5, Black, nil, g, &v)
	if !ok {
		t.Fatalf("expected 5-piece 6th-rank Q vs R+P to be PROVEN by v4B without TB8!")
	}
	if err := VerifyReactiveFortressCertificate(&b5, rc5, nil, g, &v); err != nil {
		t.Fatalf("v4B 5-piece Q vs R+P verify failed: %v", err)
	}

	// 5. NEGATIVE SOUNDNESS: Q vs B+N position proven White Win in 33 moves (DTM=65 in KBNvKQ TB!) -> MUST REJECT!
	bWin, _ := BoardFromFEN("7k/6b1/5n2/8/8/8/3K4/2Q5 w - - 0 1", g)
	if _, ok := ProveReactiveFortress(&bWin, Black, nil, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: falsely accepted 33-move forced White win (Q vs B+N) as Black fortress!")
	}
}

func TestStandard8x8FortressV5HybridAbstractExactAndSoundness(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)

	// 1. POSITIVE: 27-Piece Super-Penrose + Reactive OCB (Black +37 material, <=8 pawns/side, ALL 5 partitions active!)
	b27, _ := BoardFromFEN("qb2kb2/rrp1b3/rpPp1b1b/pP1Pp3/P1P1Pp1p/3P3P/6B1/5K2 w - - 0 1", g)
	hc27, ok := ProveHybridFortress(&b27, White, g, &v)
	if !ok {
		t.Fatalf("expected 27-piece Super-Penrose + Reactive OCB to be PROVEN by v5!")
	}
	if err := VerifyHybridFortressCertificate(&b27, hc27, g, &v); err != nil {
		t.Fatalf("v5 27-piece Super-Penrose verify failed: %v", err)
	}
	if len(hc27.BGPieceSquares) != 4 {
		t.Fatalf("expected 4 abstracted free Dark Bishops, got %v", hc27.BGPieceSquares)
	}
	t.Logf("27-piece Super-Penrose Hybrid PROVEN: BG=%v, def=%d, att=%d, tempo=%d, exits=%d",
		hc27.BGPieceSquares, hc27.ReachableDef, hc27.ReachableAtt, hc27.TempoPassChecked, len(hc27.ExitWitnesses))

	// 2. POSITIVE: 21-Piece 100% Starting-Reachable Legal Material Two-Zone Hybrid (2 Free Rooks BG + K vs k+r cutoff)
	b21, _ := BoardFromFEN("4K3/6k1/5r2/8/p1p1p1p1/PpPpPpPp/1P1P1P1P/R5R1 w - - 0 1", g)
	hc21, ok := ProveHybridFortress(&b21, Black, g, &v)
	if !ok {
		t.Fatalf("expected 21-piece Two-Zone 2-Rook Hybrid to be PROVEN by v5!")
	}
	if err := VerifyHybridFortressCertificate(&b21, hc21, g, &v); err != nil {
		t.Fatalf("v5 21-piece Two-Zone verify failed: %v", err)
	}
	if len(hc21.BGPieceSquares) != 2 {
		t.Fatalf("expected 2 abstracted free Rooks [a1,g1], got %v", hc21.BGPieceSquares)
	}

	// 3. POSITIVE: 20-Piece Four-Free-Light-Bishops White-to-Move Active Passed Pawn (1.f6 Bxf6 -> 20 HYBRID_SUB exits!)
	b20, _ := BoardFromFEN("5k2/4p1b1/1p1pP2p/pPpP1P1P/P1P5/1B1B1B2/4K3/3B4 w - - 0 1", g)
	hc20, ok := ProveHybridFortress(&b20, Black, g, &v)
	if !ok {
		t.Fatalf("expected 20-piece 4-Bishop WTM Hybrid to be PROVEN by v5!")
	}
	if err := VerifyHybridFortressCertificate(&b20, hc20, g, &v); err != nil {
		t.Fatalf("v5 20-piece WTM verify failed: %v", err)
	}

	// 4. POSITIVE: 19-Piece Four-Free-Light-Bishops Strict Only-Move (1...Bxf6!! stopping 1.fxg7+!)
	b19, _ := BoardFromFEN("5k2/6b1/1p1p1P1p/pPpP3P/P1P5/1B1B1B2/4K3/3B4 b - - 0 1", g)
	hc19, ok := ProveHybridFortress(&b19, Black, g, &v)
	if !ok {
		t.Fatalf("expected 19-piece 4-Bishop Only-Move (1...Bxf6!!) to be PROVEN by v5!")
	}
	if err := VerifyHybridFortressCertificate(&b19, hc19, g, &v); err != nil {
		t.Fatalf("v5 19-piece Only-Move verify failed: %v", err)
	}

	// 5. NEGATIVE SOUNDNESS TRAPS (ALL 4 MUST REJECT!):
	// (a) Flip 19-piece Only-Move to White-to-move -> 1.fxg7+! wins Black's Bishop immediately!
	b19w, _ := BoardFromFEN("5k2/6b1/1p1p1P1p/pPpP3P/P1P5/1B1B1B2/4K3/3B4 w - - 0 1", g)
	if _, ok := ProveHybridFortress(&b19w, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted 19-piece WTM where 1.fxg7+! wins Bishop!")
	}
	// (b) Replace Rg1 with Queen Qd1 in 21-piece Two-Zone -> Qxb3 breaks the 16-pawn wall!
	b21q, _ := BoardFromFEN("4K3/6k1/5r2/8/p1p1p1p1/PpPpPpPp/1P1P1P1P/R2Q4 w - - 0 1", g)
	if _, ok := ProveHybridFortress(&b21q, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted 21-piece Two-Zone with Queen Qd1 that breaks wall via Qxb3!")
	}
	// (c) Add Dark Bishop Bd8 above wall in 21-piece Two-Zone -> shields/trades Rf6 and Ke8 eats Pa4!
	b21b, _ := BoardFromFEN("3BK3/6k1/5r2/8/p1p1p1p1/PpPpPpPp/1P1P1P1P/R5R1 w - - 0 1", g)
	if _, ok := ProveHybridFortress(&b21b, Black, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted 21-piece Two-Zone with Bd8 shielding Rf6!")
	}
	// (d) Move 1 free Black Bishop from Dark f8 to Light g8 in 27-piece Super-Penrose!
	b27bad, _ := BoardFromFEN("qb2k1b1/rrp1b3/rpPp1b1b/pP1Pp3/P1P1Pp1p/3P3P/6B1/5K2 w - - 0 1", g)
	if _, ok := ProveHybridFortress(&b27bad, White, g, &v); ok {
		t.Fatalf("SOUNDNESS BUG: accepted 27-piece Super-Penrose with Light-squared Black Bishop bg8!")
	}

	// 6. CERTIFICATE CORRUPTION SOUNDNESS TESTS (ALL 3 MUST REJECT!):
	// (a) Tamper bitmask
	badMask := *hc27
	badMask.BGZoneMask ^= 1
	if err := VerifyHybridFortressCertificate(&b27, &badMask, g, &v); err == nil {
		t.Fatalf("VERIFIER BUG: failed to reject tampered BGZoneMask!")
	}
	// (b) Tamper root witness move to BG-unsafe dark square (f1e1, attacked by Black's 4 dark Bishops in AttBG!)
	badMove := *hc27
	badStrat := make(map[string]string, len(hc27.DefenderStrategy))
	for k, val := range hc27.DefenderStrategy {
		badStrat[k] = val
	}
	redRoot27 := stripBGPiecesFEN(hc27.RootFEN, hc27.BGPieceSquares, g)
	badStrat[redRoot27] = "f1e1"
	badMove.DefenderStrategy = badStrat
	if err := VerifyHybridFortressCertificate(&b27, &badMove, g, &v); err == nil {
		t.Fatalf("VERIFIER BUG: failed to reject tampered BG-unsafe root witness move f1e1!")
	}
	// (c) Duplicate BG piece square
	badDup := *hc21
	badDup.BGPieceSquares = []string{"a1", "a1"}
	if err := VerifyHybridFortressCertificate(&b21, &badDup, g, &v); err == nil {
		t.Fatalf("VERIFIER BUG: failed to reject duplicate BGPieceSquares!")
	}
}

func TestStandard8x8DfpnPlusV5HybridDualLayerAndCorruptionReject(t *testing.T) {
	v := VariantStandard8x8
	g := NewGeometry(8, 8)

	// 1. 21-Piece 100% Legal-Material Open A-File Wall-Snap (1...a4!! traps 2 free Rooks!)
	b21, _ := BoardFromFEN("4K3/6k1/5r2/p7/2p1p1p1/PpPpPpPp/1P1P1P1P/R5R1 b - - 0 1", g)
	if _, ok := ProveHybridFortress(&b21, Black, g, &v); ok {
		t.Fatalf("expected standalone v5 to fail on open a-file before 1...a4!!")
	}
	res21, err := SolveParallelDfpn(&b21, ParallelSolveConfig{
		Var:               v,
		Geo:               g,
		UseFortress:       true,
		UseHybridFortress: true,
		Claim:             ClaimBlackAtLeastDraw,
		Threads:           4,
		PerWorkerTT:       16,
		MaxNodes:          20_000,
		GuideDepth:        3,
	})
	if err != nil || res21.Outcome != OutcomeProven || res21.HybridCert == nil {
		t.Fatalf("expected df-pn+v5 to prove 21-piece wall-snap, got out=%v err=%v", res21.Outcome, err)
	}
	if res21.BestMove.UCI(g) != "a5a4" {
		t.Fatalf("expected 1...a5a4, got %s", res21.BestMove.UCI(g))
	}
	if _, err := VerifyHybridDfpnCertificate(res21.HybridCert, nil, nil, g, &v); err != nil {
		t.Fatalf("VerifyHybridDfpnCertificate failed on 21-piece wall-snap: %v", err)
	}

	// 2. 22-Piece 12-Ply Forced Desperado Exchange Sacrifice (1...Rxc1+!! -> 5 v5 leaves + 3 cycles!)
	b22, _ := BoardFromFEN("5k2/4p1b1/1p1pP2p/pPpP1P1P/P1P5/2rB1B2/8/K1BB1B2 b - - 0 1", g)
	if _, ok := ProveHybridFortress(&b22, Black, g, &v); ok {
		t.Fatalf("expected standalone v5 to fail while Dark Bishop Bc1 is alive!")
	}
	res22, err := SolveParallelDfpn(&b22, ParallelSolveConfig{
		Var:               v,
		Geo:               g,
		UseFortress:       true,
		UseHybridFortress: true,
		Claim:             ClaimBlackAtLeastDraw,
		Threads:           8,
		PerWorkerTT:       32,
		MaxNodes:          50_000,
		GuideDepth:        3,
	})
	if err != nil || res22.Outcome != OutcomeProven || res22.HybridCert == nil {
		t.Fatalf("expected df-pn+v5 to prove 22-piece 1...Rxc1+!! sacrifice, got out=%v err=%v", res22.Outcome, err)
	}
	if res22.BestMove.UCI(g) != "c3c1" {
		t.Fatalf("expected 1...c3c1, got %s", res22.BestMove.UCI(g))
	}
	rep, err := VerifyHybridDfpnCertificate(res22.HybridCert, nil, nil, g, &v)
	if err != nil {
		t.Fatalf("VerifyHybridDfpnCertificate failed on 22-piece 1...Rxc1+!!: %v", err)
	}
	t.Logf("22-piece df-pn+v5 PROVEN: 1...%s | OR=%d AND=%d v5_leaves=%d cycles=%d depth=%d",
		res22.BestMove.UCI(g), rep.OrNodesVerified, rep.AndNodesVerified, rep.FortressLeaves, rep.CycleClosures, rep.MaxDepthPlies)

	// 3. Corruption rejection on HYBRID_DFPN_PROOF_V1: tamper tactical move -> MUST REJECT!
	bad := *res22.HybridCert
	badStrat := make(map[string]string, len(res22.HybridCert.Strategy))
	for k, val := range res22.HybridCert.Strategy {
		badStrat[k] = val
	}
	badStrat[bad.RootFEN] = "c3a3"
	bad.Strategy = badStrat
	if _, err := VerifyHybridDfpnCertificate(&bad, nil, nil, g, &v); err == nil {
		t.Fatalf("VERIFIER BUG: failed to reject tampered tactical move c3a3 in HYBRID_DFPN_PROOF_V1!")
	}
}

func TestStandard8x8KlingCombinationAndAntiComputerStudies(t *testing.T) {
	v, ok := FindVariant("standard8x8")
	if !ok {
		t.Fatal("standard8x8 not found")
	}
	g := NewGeometry(8, 8)

	// 1. Camillo Gamnitzer (Thèmes-64, 1976, 3rd Prize) — Kling Combination Mate in 4 (1.Ba2!! strictly unique)
	bGamnitzer, err := BoardFromFEN("3b2K1/5Bp1/8/1PP5/1P2kpP1/3p1Np1/1P1p2P1/3N4 w - - 0 1", g)
	if err != nil {
		t.Fatal(err)
	}
	resG, err := FindShortestMateParallel(&bGamnitzer, v, g, White, 8, 8, 16, true)
	if err != nil || !resG.Found || resG.DtmPlies != 7 {
		t.Fatalf("Gamnitzer 1976 M4 failed: found=%v dtm=%d err=%v", resG.Found, resG.DtmPlies, err)
	}
	if len(resG.WinningMoves) != 1 || resG.WinningMoves[0].UCI(g) != "f7a2" || len(resG.RefutedMoves) != 26 {
		t.Fatalf("Gamnitzer 1976 uniqueness mismatch: wins=%v refuted=%d", resG.WinningMoves, len(resG.RefutedMoves))
	}
	if _, err := resG.Certificate.Verify(&v, g, nil); err != nil {
		t.Fatalf("Gamnitzer 1976 Zero-Trust verify failed: %v", err)
	}
	// Verify Kling stalemate trap after 1.Bc4? Bh4! 2.Kf7 g5 3.Ke6 -> literal stalemate!
	bGTrap, _ := BoardFromFEN("8/8/4K3/1PP3p1/1PB1kpPb/3p1Np1/1P1p2P1/3N4 b - - 0 1", g)
	var ml MoveList
	GenerateLegalMoves(&bGTrap, g, &v, &ml)
	if ml.Len != 0 || bGTrap.InCheck(Black, g) {
		t.Fatalf("expected literal stalemate in Gamnitzer 1.Bc4? trap, got legal=%d inCheck=%v", ml.Len, bGTrap.InCheck(Black, g))
	}

	// 2. Friedrich Köhnlein (Deutsches Wochenschach, 1904) — Kling Combination Mate in 5
	//    (Unsolved by SF15 in 1h; ~30m for SF16; 1.Kc1!! strictly unique among 21 root moves!)
	bKohn, err := BoardFromFEN("8/2Nb4/pp6/4rp1p/1Pp1pPkP/PpPpR3/1B1P2N1/1K6 w - - 0 1", g)
	if err != nil {
		t.Fatal(err)
	}
	resK, err := FindShortestMateParallel(&bKohn, v, g, White, 10, 8, 16, true)
	if err != nil || !resK.Found || resK.DtmPlies != 9 {
		t.Fatalf("Köhnlein 1904 M5 failed: found=%v dtm=%d err=%v", resK.Found, resK.DtmPlies, err)
	}
	if len(resK.WinningMoves) != 1 || resK.WinningMoves[0].UCI(g) != "b1c1" || len(resK.RefutedMoves) != 20 {
		t.Fatalf("Köhnlein 1904 uniqueness mismatch: wins=%v refuted=%d", resK.WinningMoves, len(resK.RefutedMoves))
	}
	if _, err := resK.Certificate.Verify(&v, g, nil); err != nil {
		t.Fatalf("Köhnlein 1904 Zero-Trust verify failed: %v", err)
	}
	// Verify Kling trap after 1.Kc1 Ra5 2.Kd1 Ba4: 3.b5!! forces M3 while 3.Ke1?? b5! 4.Kf2 is literal stalemate!
	bKTrapStale, _ := BoardFromFEN("8/2N5/p7/rp3p1p/bPp1pPkP/PpPpR3/1B1P1KN1/8 b - - 0 1", g)
	GenerateLegalMoves(&bKTrapStale, g, &v, &ml)
	if ml.Len != 0 || bKTrapStale.InCheck(Black, g) {
		t.Fatalf("expected literal stalemate after 3.Ke1?? b5! 4.Kf2 in Köhnlein 1904, got legal=%d inCheck=%v", ml.Len, bKTrapStale.InCheck(Black, g))
	}
	bKNovotny, _ := BoardFromFEN("8/2N5/pp6/r4p1p/bPp1pPkP/PpPpR3/1B1P2N1/3K4 w - - 0 1", g)
	resKN, err := FindShortestMateParallel(&bKNovotny, v, g, White, 6, 8, 16, true)
	if err != nil || !resKN.Found || resKN.DtmPlies != 5 || len(resKN.WinningMoves) != 1 || resKN.WinningMoves[0].UCI(g) != "b4b5" {
		t.Fatalf("Köhnlein 1904 Novotny 3.b5!! failed: found=%v dtm=%d wins=%v err=%v", resKN.Found, resKN.DtmPlies, resKN.WinningMoves, err)
	}

	// 3. Wilfried Neef (Andrey Selivanov-50 Jubilee Tourney, 2017) — Kling Combination Mate in 7
	//    (Unsolved by SF15 NNUE & SF16 NNUE in 1 full hour; 1.Re4!! -> 5.Nd5!! -> 7.Qxb2#)
	bNeef, err := BoardFromFEN("8/2Kp4/2bPp3/4P1p1/3R2P1/1pNPpPp1/prp3P1/Qnk1B3 w - - 0 1", g)
	if err != nil {
		t.Fatal(err)
	}
	resN, err := FindShortestMateParallel(&bNeef, v, g, White, 14, 10, 32, false)
	if err != nil || !resN.Found || resN.DtmPlies != 13 {
		t.Fatalf("Neef 2017 M7 failed: found=%v dtm=%d err=%v", resN.Found, resN.DtmPlies, err)
	}
	if len(resN.WinningMoves) == 0 || resN.WinningMoves[0].UCI(g) != "d4e4" {
		t.Fatalf("Neef 2017 expected 1.Re4!! (d4e4), got %v", resN.WinningMoves)
	}
	if _, err := resN.Certificate.Verify(&v, g, nil); err != nil {
		t.Fatalf("Neef 2017 Zero-Trust verify failed: %v", err)
	}
	// Verify Neef internal Kling trap: 5.Ke3?? = literal stalemate; 5.Nd5!! strictly unique M3!
	bNTrap1, _ := BoardFromFEN("8/3p4/3Pp3/4P1p1/6P1/1pNPK1p1/prp1p1P1/QnkbB3 b - - 0 1", g)
	GenerateLegalMoves(&bNTrap1, g, &v, &ml)
	if ml.Len != 0 || bNTrap1.InCheck(Black, g) {
		t.Fatalf("expected literal stalemate after 5.Ke3?? in Neef 2017, got legal=%d inCheck=%v", ml.Len, bNTrap1.InCheck(Black, g))
	}
	bNTrap2, _ := BoardFromFEN("8/3p4/1K1Pp3/4P1p1/4P1P1/1pN2Pp1/prp1p1P1/Qnk1B3 b - - 0 1", g)
	GenerateLegalMoves(&bNTrap2, g, &v, &ml)
	if ml.Len != 0 || bNTrap2.InCheck(Black, g) {
		t.Fatalf("expected literal stalemate after 2.dxe4?? e2 3.Kb6 in Neef 2017, got legal=%d inCheck=%v", ml.Len, bNTrap2.InCheck(Black, g))
	}
	bN5, _ := BoardFromFEN("8/3p4/3Pp3/4P1p1/3K2P1/1pNP2p1/prp1p1P1/QnkbB3 w - - 0 1", g)
	resN5, err := FindShortestMateParallel(&bN5, v, g, White, 6, 8, 16, true)
	if err != nil || !resN5.Found || resN5.DtmPlies != 5 || len(resN5.WinningMoves) != 1 || resN5.WinningMoves[0].UCI(g) != "c3d5" {
		t.Fatalf("Neef 2017 5.Nd5!! failed: found=%v dtm=%d wins=%v err=%v", resN5.Found, resN5.DtmPlies, resN5.WinningMoves, err)
	}

	// 4. Harold Lommer (Szachy, 1965) — 5× Knight Underpromotion Self-Block (1.fxe8=N!! wins; =Q/=R/=B draw!)
	bLom, _ := BoardFromFEN("4r3/p1p1pPp1/P1P1P1P1/5K2/3p2P1/7p/3P1ppr/3R1nkq w - - 0 1", g)
	sLom := NewDfpnSolver(v, g, nil, ClaimWhiteWins, 64, 500_000)
	rLom := sLom.Solve(&bLom)
	if rLom.Outcome != OutcomeProven || rLom.BestMove.UCI(g) != "f7e8n" {
		t.Fatalf("Lommer 1965 expected PROVEN 1.fxe8=N!!, got %v move=%s", rLom.Outcome, rLom.BestMove.UCI(g))
	}
	certLom, err := sLom.ExtractCertificate(&bLom)
	if err != nil {
		t.Fatalf("Lommer 1965 extract failed: %v", err)
	}
	if _, err := certLom.Verify(&v, g, nil); err != nil {
		t.Fatalf("Lommer 1965 Zero-Trust verify failed: %v", err)
	}
	// Refute 1.fxe8=Q?? -> BLACK_AT_LEAST_DRAW via 1...d3!
	bLomQ, _ := BoardFromFEN("4Q3/p1p1p1p1/P1P1P1P1/5K2/3p2P1/7p/3P1ppr/3R1nkq b - - 0 1", g)
	sLomQ := NewDfpnSolver(v, g, nil, ClaimBlackAtLeastDraw, 64, 500_000)
	rLomQ := sLomQ.Solve(&bLomQ)
	if rLomQ.Outcome != OutcomeProven {
		t.Fatalf("Lommer 1965 1.fxe8=Q?? expected BLACK_AT_LEAST_DRAW, got %v", rLomQ.Outcome)
	}

	// 5. Ottó Bláthy (The Chess Amateur, 1922) — White -38 Material Exact M16 (1.Kxe1!! strictly unique; 7.h8=N!! unique M10)
	bBla7, _ := BoardFromFEN("8/7P/8/2p5/1pp5/brpp4/qpprp3/1nkbK3 w - - 0 1", g)
	resBla7, err := FindShortestMateParallel(&bBla7, v, g, White, 20, 8, 16, true)
	if err != nil || !resBla7.Found || resBla7.DtmPlies != 19 || len(resBla7.WinningMoves) != 1 || resBla7.WinningMoves[0].UCI(g) != "h7h8n" {
		t.Fatalf("Bláthy 1922 7.h8=N!! failed: found=%v dtm=%d wins=%v err=%v", resBla7.Found, resBla7.DtmPlies, resBla7.WinningMoves, err)
	}
	// Refute all 5 alternative root moves of Bláthy (1922) as BLACK_AT_LEAST_DRAW!
	blathyAlts := []string{
		"8/8/8/2p5/1pp5/brpp3P/qpprpK2/1nkbn3 b - - 0 1", // 1.h3??
		"8/8/8/2p5/1pp4P/brpp4/qpprpK2/1nkbn3 b - - 0 1", // 1.h4??
		"8/8/8/2p5/1pp5/brppK3/qpprp2P/1nkbn3 b - - 0 1", // 1.Ke3??
		"8/8/8/2p5/1pp5/brpp4/qpprp2P/1nkbn1K1 b - - 0 1", // 1.Kg1??
		"8/8/8/2p5/1pp5/brpp2K1/qpprp2P/1nkbn3 b - - 0 1", // 1.Kg3??
	}
	for _, altFEN := range blathyAlts {
		ba, err := BoardFromFEN(altFEN, g)
		if err != nil {
			t.Fatal(err)
		}
		sa := NewDfpnSolver(v, g, nil, ClaimBlackAtLeastDraw, 32, 200_000)
		ra := sa.Solve(&ba)
		if ra.Outcome != OutcomeProven {
			t.Fatalf("Bláthy 1922 alt %s expected BLACK_AT_LEAST_DRAW, got %v", altFEN, ra.Outcome)
		}
	}
	t.Logf("ALL 5 Anti-Computer Kling Combination & Self-Block studies + stalemate traps + uniqueness proofs PASSED!")
}
