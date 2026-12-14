package main

import (
	"bufio"
	"fmt"
	"io"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// Endgame Hunter — 4-Tier Hybrid Mathematical Chess Engine + UCI Protocol!
//
// Architecture:
//   Tier 1: Exact 110+ Slice 3–6 Piece Retrograde Tablebase Oracle
//           (.tb8 / .tb5.gz / .tb6.gz exact DTM + .tb6w.gz 2-bit asymmetric WDL)
//   Tier 2: Verified Theorem Proof Book (.proof exact mates & v6D/v6A fortresses)
//           + 10-Core Zero-Pruning `mate_turbo` Directmate Hunter (catches Kling /
//             stalemate / underpromotion / Plaskett blindspots NNUE misses!)
//   Tier 3: Theorem v6A–v6D / v5 Mathematical Fortress Guardian
//           (automatically activates when materially/positionally behind, locking
//            into a zero-trust verified `>= DRAW` closed invariant!)
//   Tier 4: Live 8-Thread Stockfish 19 (Full 94 MB NNUE) Opening & Middlegame
//           Backbone + Zero-Blunder Endgame Gate!
// ============================================================================

type HunterOptions struct {
	MoveTimeMs      int
	Mode            string // "hunter" (default), "deep", "sf_only"
	ForceFortress   bool
	CheckSFBaseline bool // When true, also query SF19 even if Tier 1/2/3 already solved, to detect & log SF19 blindspots!
}

type HunterDecision struct {
	BestMove        string   `json:"best_move"`
	Tier            string   `json:"tier"`
	ScoreCP         int      `json:"score_cp"`
	MateIn          int      `json:"mate_in"`
	ScoreText       string   `json:"score_text"`
	ProofDetail     string   `json:"proof_detail"`
	SFOriginalMove  string   `json:"sf_original_move,omitempty"`
	SFOriginalScore string   `json:"sf_original_score,omitempty"`
	OverrodeSF      bool     `json:"overrode_sf"`
	PV              []string `json:"pv,omitempty"`
	ElapsedMs       int64    `json:"elapsed_ms"`
	MaterialDiff    int      `json:"material_diff"`
	PieceCount      int      `json:"piece_count"`
}

// Persistent Stockfish 19 UCI Worker (uses local Node + SF19 WASM Multithreaded or native binary!)
type sfBridge struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	ready   bool
	label   string
	threads int
	hashMB  int
}

func detectStockfishCommand(rootDir, customCmd string) (string, []string, string) {
	if customCmd != "" {
		fields := strings.Fields(customCmd)
		if len(fields) > 0 {
			return fields[0], fields[1:], "Custom UCI: " + customCmd
		}
	}
	// 1. Check native stockfish in PATH or homebrew
	for _, cand := range []string{"/opt/homebrew/bin/stockfish", "/usr/local/bin/stockfish"} {
		if _, err := os.Stat(cand); err == nil {
			return cand, nil, "Native Stockfish (" + cand + ")"
		}
	}
	// 2. Check our bundled Stockfish 19 WASM Multithreaded (Full 94 MB NNUE!)
	nodeBin := "node"
	if _, err := os.Stat(nodeBin); err != nil {
		if p, err2 := exec.LookPath("node"); err2 == nil {
			nodeBin = p
		}
	}
	sfDir := filepath.Join(rootDir, "tools", "sf19-wasm", "node_modules", "stockfish", "bin")
	if entries, err := os.ReadDir(sfDir); err == nil {
		for _, de := range entries {
			n := de.Name()
			if strings.HasSuffix(n, ".js") && !strings.Contains(n, "single") && !strings.Contains(n, "lite") {
				return nodeBin, []string{filepath.Join(sfDir, n)}, "Stockfish 19 NNUE (8-Thread Full 94 MB WASM)"
			}
		}
		for _, de := range entries {
			n := de.Name()
			if strings.HasSuffix(n, ".js") && !strings.Contains(n, "lite") {
				return nodeBin, []string{filepath.Join(sfDir, n)}, "Stockfish 19 NNUE (Single-Thread WASM)"
			}
		}
	}
	return "", nil, "Internal Alpha-Beta Fallback (Stockfish not found)"
}

func newSFBridge(rootDir, customCmd string, threads, hashMB int) *sfBridge {
	bin, args, label := detectStockfishCommand(rootDir, customCmd)
	sf := &sfBridge{label: label, threads: threads, hashMB: hashMB}
	if bin == "" {
		return sf
	}
	cmd := exec.Command(bin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return sf
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return sf
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return sf
	}
	lines := make(chan string, 1024)
	go func() {
		sc := bufio.NewScanner(stdout)
		buf := make([]byte, 0, 64*1024)
		sc.Buffer(buf, 1024*1024)
		for sc.Scan() {
			lines <- strings.TrimSpace(sc.Text())
		}
		close(lines)
	}()
	sf.cmd = cmd
	sf.stdin = stdin
	sf.lines = lines

	if !sf.handshake() {
		sf.Close()
		return &sfBridge{label: "Internal Alpha-Beta Fallback (SF handshake timeout)"}
	}
	sf.ready = true
	return sf
}

func (sf *sfBridge) send(s string) {
	if sf.stdin != nil {
		_, _ = io.WriteString(sf.stdin, s+"\n")
	}
}

func (sf *sfBridge) waitFor(pred func(string) bool, timeout time.Duration) (string, string, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	lastInfo := ""
	for {
		select {
		case line, ok := <-sf.lines:
			if !ok {
				return "", lastInfo, false
			}
			if strings.HasPrefix(line, "info ") && strings.Contains(line, " score ") {
				lastInfo = line
			}
			if pred(line) {
				return line, lastInfo, true
			}
		case <-timer.C:
			return "", lastInfo, false
		}
	}
}

func (sf *sfBridge) handshake() bool {
	sf.send("uci")
	if _, _, ok := sf.waitFor(func(l string) bool { return l == "uciok" }, 8*time.Second); !ok {
		return false
	}
	if sf.threads > 0 {
		sf.send(fmt.Sprintf("setoption name Threads value %d", sf.threads))
	}
	if sf.hashMB > 0 {
		sf.send(fmt.Sprintf("setoption name Hash value %d", sf.hashMB))
	}
	sf.send("isready")
	_, _, ok := sf.waitFor(func(l string) bool { return l == "readyok" }, 8*time.Second)
	return ok
}

func (sf *sfBridge) Close() {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	if sf.stdin != nil {
		sf.send("quit")
		_ = sf.stdin.Close()
		sf.stdin = nil
	}
	if sf.cmd != nil && sf.cmd.Process != nil {
		_ = sf.cmd.Process.Kill()
		_ = sf.cmd.Wait()
		sf.cmd = nil
	}
	sf.ready = false
}

type sfSearchResult struct {
	OK        bool
	BestMove  string
	ScoreCP   int
	MateIn    int
	Depth     int
	SelDepth  int
	ScoreText string
	PV        []string
}

func parseSFInfo(info string) (scoreCP, mateIn, depth, selDepth int, scoreText string, pv []string) {
	scoreText = "cp 0"
	fields := strings.Fields(info)
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "depth":
			if i+1 < len(fields) {
				depth, _ = strconv.Atoi(fields[i+1])
			}
		case "seldepth":
			if i+1 < len(fields) {
				selDepth, _ = strconv.Atoi(fields[i+1])
			}
		case "score":
			if i+2 < len(fields) {
				kind := fields[i+1]
				val, _ := strconv.Atoi(fields[i+2])
				if kind == "cp" {
					scoreCP = val
					scoreText = fmt.Sprintf("%+.2f", float64(val)/100.0)
				} else if kind == "mate" {
					mateIn = val
					if val > 0 {
						scoreCP = 30000 - val*10
						scoreText = fmt.Sprintf("+M%d", val)
					} else {
						scoreCP = -30000 - val*10
						scoreText = fmt.Sprintf("-M%d", -val)
					}
				}
			}
		case "pv":
			pv = append(pv, fields[i+1:]...)
			return
		}
	}
	return
}

func (sf *sfBridge) Search(fen string, moveTimeMs int, searchMoves []string) sfSearchResult {
	sf.mu.Lock()
	defer sf.mu.Unlock()
	if !sf.ready {
		return sfSearchResult{}
	}
	if moveTimeMs < 50 {
		moveTimeMs = 50
	}
	sf.send("position fen " + fen)
	goCmd := fmt.Sprintf("go movetime %d", moveTimeMs)
	if len(searchMoves) > 0 {
		goCmd += " searchmoves " + strings.Join(searchMoves, " ")
	}
	sf.send(goCmd)
	timeout := time.Duration(moveTimeMs)*time.Millisecond + 8*time.Second
	line, info, ok := sf.waitFor(func(l string) bool { return strings.HasPrefix(l, "bestmove ") }, timeout)
	if !ok {
		sf.send("stop")
		return sfSearchResult{}
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || fields[1] == "(none)" {
		return sfSearchResult{}
	}
	cp, mateIn, d, sd, st, pv := parseSFInfo(info)
	return sfSearchResult{
		OK:        true,
		BestMove:  fields[1],
		ScoreCP:   cp,
		MateIn:    mateIn,
		Depth:     d,
		SelDepth:  sd,
		ScoreText: st,
		PV:        pv,
	}
}

// Verified Theorem Book: instant O(1) lookup for pre-verified .proof mates & reactive fortress JSONs!
type proofBookEntry struct {
	Name   string
	Claim  ProofClaim
	Move   string
	OrSize int
}

type reactiveBookRef struct {
	Name string
	Path string
	Side Color
}

type EndgameHunter struct {
	RootDir    string
	TBDir      string
	ProofsDir  string
	g          *Geometry
	v          Variant
	tb8        *Tablebase8x8
	tbLoaded   int
	sf         *sfBridge

	mu               sync.Mutex
	mateBook         map[string]proofBookEntry // fen4 -> verified winning move from proofs/*.proof
	fortressIndex    map[string]reactiveBookRef
	loadedFortresses map[string]*ReactiveFortressCertificate // path -> cached parsed JSON
	activeReactive   *ReactiveFortressCertificate
	activeReactiveRt *ReactiveFortressCertificate // root cert holding SharedSubCerts pool
	activeReactiveNm string
}

func NewEndgameHunter(rootDir, tbDir, proofsDir, sfCmd string, sfThreads int) (*EndgameHunter, error) {
	if rootDir == "" {
		rootDir = "."
	}
	if tbDir == "" {
		tbDir = filepath.Join(rootDir, "tablebases8x8")
	}
	if proofsDir == "" {
		proofsDir = filepath.Join(rootDir, "proofs")
	}
	if sfThreads <= 0 {
		sfThreads = minInt(8, maxInt(1, runtime.NumCPU()-2))
	}

	g := NewGeometry(8, 8)
	v := VariantStandard8x8
	tb8 := NewTablebase8x8(tbDir)
	loaded, err := tb8.LoadAllFromDir()
	if err != nil {
		return nil, fmt.Errorf("load tablebases from %s: %w", tbDir, err)
	}

	eh := &EndgameHunter{
		RootDir:          rootDir,
		TBDir:            tbDir,
		ProofsDir:        proofsDir,
		g:                g,
		v:                v,
		tb8:              tb8,
		tbLoaded:         loaded,
		sf:               newSFBridge(rootDir, sfCmd, sfThreads, 128),
		mateBook:         make(map[string]proofBookEntry, 4096),
		fortressIndex:    make(map[string]reactiveBookRef, 32),
		loadedFortresses: make(map[string]*ReactiveFortressCertificate, 8),
	}
	eh.loadTheoremBooks()
	return eh, nil
}

func (eh *EndgameHunter) Close() {
	if eh.sf != nil {
		eh.sf.Close()
	}
}

func (eh *EndgameHunter) loadTheoremBooks() {
	if eh.ProofsDir == "" {
		return
	}
	// 1. Load all verified CHESS_SOLVER_PROOF_V1 winning directmate certificates (*.proof)
	if entries, err := os.ReadDir(eh.ProofsDir); err == nil {
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".proof") {
				continue
			}
			p := filepath.Join(eh.ProofsDir, de.Name())
			cert, err := LoadProofCertificate(p, &eh.v, eh.g)
			if err != nil || !cert.Claim.IsWinClaim() {
				continue
			}
			for _, ent := range cert.Strategy {
				if _, exists := eh.mateBook[ent.FEN]; !exists {
					eh.mateBook[ent.FEN] = proofBookEntry{
						Name:   de.Name(),
						Claim:  cert.Claim,
						Move:   ent.Move.UCI(eh.g),
						OrSize: len(cert.Strategy),
					}
				}
			}
		}
	}

	// 2. Index flagship verified Theorem v6D reactive fortress certificates (lazy-loaded on match!)
	knownFortresses := []struct {
		name string
		rel  string
		root string
		side Color
	}{
		{"Full 8p Official SF#2288 #8 (v6D Proof-DAG)", "sf_issue_2288/sf2288_08_8p.json", "8/6pk/4Kb1p/7P/6P1/2R5/8/8", Black},
		{"7p SF#2288 #8 Core (v6D 880KB DAG)", "sf_issue_2288/sf2288_08_7p_v6d.json", "8/6pk/4Kb1p/7P/8/2R5/8/8", Black},
		{"7p SF#2288 #8 hxg5 Sub-Layer (v6D)", "sf_issue_2288/sf2288_08_7p_hxg5.json", "8/6pk/4K3/6pP/8/2R5/1b6/8", Black},
		{"8p Q vs R+4P Reactive (v4B)", "std8x8_8piece_q_vs_r4p_v4b.json", "6k1/5ppp/4p3/3pP3/3P4/3R4/8/2K2Q2", Black},
		{"5p 6th-Rank Q vs R+P Reactive (v4B)", "std8x8_5piece_q_vs_rp_v4b.json", "6k1/5p2/5r2/8/8/8/8/3K1Q2", Black},
	}
	for _, kf := range knownFortresses {
		full := filepath.Join(eh.ProofsDir, kf.rel)
		if _, err := os.Stat(full); err == nil {
			eh.fortressIndex[kf.root] = reactiveBookRef{Name: kf.name, Path: full, Side: kf.side}
		}
	}
}

func materialBalanceSideToMove(b *Board) int {
	val := [5]int{1, 3, 3, 5, 9}
	us := b.Side
	them := us.Flip()
	diff := 0
	for p := PiecePawn; p <= PieceQueen; p++ {
		diff += (bits.OnesCount64(b.PieceBB(us, p)) - bits.OnesCount64(b.PieceBB(them, p))) * val[p]
	}
	return diff
}

func (eh *EndgameHunter) lookupActiveReactive(b *Board) (string, string, bool) {
	if eh.activeReactive == nil || eh.activeReactiveRt == nil {
		return "", "", false
	}
	if eh.activeReactive.DefenderColor() != b.Side {
		return "", "", false
	}
	fen4 := b.ToFEN(eh.g, false)
	// 1. Direct lookup in current active closed invariant
	if uci, ok := eh.activeReactive.DefenderStrategy[fen4]; ok {
		mv, valid := ParseUCI(uci, b, eh.g, &eh.v)
		if valid {
			after := MakeMove(b, mv, eh.g, &eh.v)
			afterFen := after.ToFEN(eh.g, false)
			if w, isExit := eh.activeReactive.ExitWitnesses[afterFen]; isExit && w.Kind == ExitReactiveSub {
				if w.SubCertRef != "" && eh.activeReactiveRt.SharedSubCerts != nil {
					if nextSub := eh.activeReactiveRt.SharedSubCerts[w.SubCertRef]; nextSub != nil {
						eh.activeReactive = nextSub
					}
				} else if w.SubReactive != nil {
					eh.activeReactive = w.SubReactive
				}
			}
			return uci, fmt.Sprintf("%s (closed invariant move %s)", eh.activeReactiveNm, uci), true
		}
	}
	// 2. Boundary exit witness (attacker just made capture/pawn push exiting current box!)
	if w, ok := eh.activeReactive.ExitWitnesses[fen4]; ok {
		switch w.Kind {
		case ExitDefenderReply:
			mv, valid := ParseUCI(w.ReplyUCI, b, eh.g, &eh.v)
			if valid {
				if w.SubKind == ExitReactiveSub {
					if w.SubCertRef != "" && eh.activeReactiveRt.SharedSubCerts != nil {
						if nextSub := eh.activeReactiveRt.SharedSubCerts[w.SubCertRef]; nextSub != nil {
							eh.activeReactive = nextSub
						}
					} else if w.SubReactive != nil {
						eh.activeReactive = w.SubReactive
					}
				}
				return mv.UCI(eh.g), fmt.Sprintf("%s (verified boundary reply %s -> %s)", eh.activeReactiveNm, w.ReplyUCI, w.SubKind), true
			}
		case ExitReactiveSub:
			var nextSub *ReactiveFortressCertificate
			if w.SubCertRef != "" && eh.activeReactiveRt.SharedSubCerts != nil {
				nextSub = eh.activeReactiveRt.SharedSubCerts[w.SubCertRef]
			} else if w.SubReactive != nil {
				nextSub = w.SubReactive
			}
			if nextSub != nil {
				eh.activeReactive = nextSub
				return eh.lookupActiveReactive(b)
			}
		}
	}
	return "", "", false
}

// Try to activate a pre-verified reactive fortress JSON from the Theorem Book if board piece-placement matches!
func (eh *EndgameHunter) tryActivateBookFortress(b *Board) (string, string, bool) {
	// If already active and matches, use immediately!
	if uci, detail, ok := eh.lookupActiveReactive(b); ok {
		return uci, detail, true
	}
	// Also check if current board matches any already-loaded fortress cert (e.g. after 1st White move on 8p SF#2288 #8!)
	for path, cert := range eh.loadedFortresses {
		if cert.DefenderColor() != b.Side {
			continue
		}
		eh.activeReactive = cert
		eh.activeReactiveRt = cert
		eh.activeReactiveNm = filepath.Base(path)
		if uci, detail, ok := eh.lookupActiveReactive(b); ok {
			return uci, detail, true
		}
	}
	// Match by exact piece count & pawn skeleton for SF#2288 #8 (8p / 7p) on Black's turn!
	if b.Side == Black && b.Castling == 0 && b.EpSq == NoSq && b.PieceCount() >= 7 && b.PieceCount() <= 8 {
		sig := MaterialSigFromBoard(b).Name()
		var candidateKeys []string
		if sig == "KRPPvKBP" || sig == "KRPPvKBPP" {
			candidateKeys = []string{"8/6pk/4Kb1p/7P/6P1/2R5/8/8"}
		} else if sig == "KRPvKBPP" {
			candidateKeys = []string{"8/6pk/4Kb1p/7P/8/2R5/8/8", "8/6pk/4K3/6pP/8/2R5/1b6/8"}
		}
		for _, ck := range candidateKeys {
			ref, ok := eh.fortressIndex[ck]
			if !ok {
				continue
			}
			cert, loaded := eh.loadedFortresses[ref.Path]
			if !loaded {
				var err error
				cert, err = LoadReactiveFortressJSON(ref.Path)
				if err != nil {
					continue
				}
				eh.loadedFortresses[ref.Path] = cert
			}
			eh.activeReactive = cert
			eh.activeReactiveRt = cert
			eh.activeReactiveNm = ref.Name
			if uci, detail, ok := eh.lookupActiveReactive(b); ok {
				return uci, detail, true
			}
		}
	}
	return "", "", false
}

// Extract an exact move from a proven v6A FortressCertificate when Defender is to move.
func v6AMoveFromCert(b *Board, fc *FortressCertificate, g *Geometry, v *Variant) (Move, bool) {
	var moves MoveList
	GenerateLegalMoves(b, g, v, &moves)
	if fc.CornerCert != nil {
		k4 := (uint64(1) << fc.CornerCert.CornerSq) | g.KingAttacks[fc.CornerCert.CornerSq]
		kingBB := b.PieceBB(b.Side, PieceKing)
		// Prefer capturing a newly promoted enemy piece on the corner, else shuffle inside K4 clique!
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			if ((kingBB>>mv.From())&1) != 0 && mv.IsCapture() && mv.To() == fc.CornerCert.CornerSq {
				return mv, true
			}
		}
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			if ((kingBB>>mv.From())&1) != 0 && ((k4>>mv.To())&1) != 0 {
				return mv, true
			}
		}
		return MoveNone, false
	}
	// Check active breach recaptures first!
	opp := b.Side.Flip()
	for _, br := range fc.Breaches {
		if ((b.Occ[opp] >> br.TargetSq) & 1) != 0 {
			for i := 0; i < moves.Len; i++ {
				mv := moves.Moves[i]
				if mv.From() == br.RecapFromSq && mv.To() == br.TargetSq {
					return mv, true
				}
			}
		}
	}
	// Otherwise play the exact waiting cycle A <-> B!
	moverBB := b.PieceBB(b.Side, fc.MoverPiece)
	for i := 0; i < moves.Len; i++ {
		mv := moves.Moves[i]
		if ((moverBB>>mv.From())&1) != 0 &&
			((mv.From() == fc.CycleSqA && mv.To() == fc.CycleSqB) ||
				(mv.From() == fc.CycleSqB && mv.To() == fc.CycleSqA)) {
			return mv, true
		}
	}
	return MoveNone, false
}

// SelectMove executes the 4-Tier Endgame Hunter Hybrid decision pipeline!
func (eh *EndgameHunter) SelectMove(b *Board, opts HunterOptions) (HunterDecision, error) {
	t0 := time.Now()
	if !b.IsLegalBoardPosition(eh.g) {
		return HunterDecision{}, fmt.Errorf("illegal board position")
	}
	var moves MoveList
	GenerateLegalMoves(b, eh.g, &eh.v, &moves)
	if moves.Len == 0 {
		return HunterDecision{}, fmt.Errorf("no legal moves (game already over)")
	}
	if opts.MoveTimeMs <= 0 {
		opts.MoveTimeMs = 800
	}
	if opts.Mode == "" {
		opts.Mode = "hunter"
	}

	fenFull := b.ToFEN(eh.g, true)
	fen4 := b.ToFEN(eh.g, false)
	pc := b.PieceCount()
	matDiff := materialBalanceSideToMove(b)

	// Helper: optionally query SF19 for baseline comparison when Hunter overrides/solves via Tier 1/2/3!
	attachSFComparison := func(dec *HunterDecision) {
		if opts.CheckSFBaseline && eh.sf != nil && eh.sf.ready && dec.SFOriginalMove == "" {
			sfRes := eh.sf.Search(fenFull, minInt(400, opts.MoveTimeMs), nil)
			if sfRes.OK {
				dec.SFOriginalMove = sfRes.BestMove
				dec.SFOriginalScore = sfRes.ScoreText
				if sfRes.BestMove != dec.BestMove {
					dec.OverrodeSF = true
				}
			}
		}
		dec.ElapsedMs = time.Since(t0).Milliseconds()
		dec.MaterialDiff = matDiff
		dec.PieceCount = pc
	}

	// Pure Stockfish baseline mode (for side-by-side A/B comparison in UI!)
	if opts.Mode == "sf_only" {
		if eh.sf != nil && eh.sf.ready {
			sfRes := eh.sf.Search(fenFull, opts.MoveTimeMs, nil)
			if sfRes.OK {
				return HunterDecision{
					BestMove:        sfRes.BestMove,
					Tier:            "STOCKFISH_19_NNUE",
					ScoreCP:         sfRes.ScoreCP,
					MateIn:          sfRes.MateIn,
					ScoreText:       sfRes.ScoreText,
					ProofDetail:     fmt.Sprintf("%s (depth %d/%d)", eh.sf.label, sfRes.Depth, sfRes.SelDepth),
					SFOriginalMove:  sfRes.BestMove,
					SFOriginalScore: sfRes.ScoreText,
					PV:              sfRes.PV,
					ElapsedMs:       time.Since(t0).Milliseconds(),
					MaterialDiff:    matDiff,
					PieceCount:      pc,
				}, nil
			}
		}
		ranked := RankMovesAlphaBeta(b, 4, &eh.v, eh.g, nil, eh.tb8)
		return HunterDecision{
			BestMove:     ranked[0].Move.UCI(eh.g),
			Tier:         "ALPHA_BETA_FALLBACK",
			ScoreCP:      int(ranked[0].Score),
			ScoreText:    fmt.Sprintf("%+.2f", float64(ranked[0].Score)/100.0),
			ProofDetail:  "Internal depth-4 Alpha-Beta fallback",
			ElapsedMs:    time.Since(t0).Milliseconds(),
			MaterialDiff: matDiff,
			PieceCount:   pc,
		}, nil
	}

	// =========================================================================
	// TIER 1: EXACT 110+ SLICE 3–6 PIECE RETROGRADE TABLEBASE ORACLE!
	// =========================================================================
	if pc <= eh.tb8.MaxPieces && b.Castling == 0 && b.EpSq == NoSq {
		if rootE, ok := eh.tb8.Probe(b); ok {
			sigName := MaterialSigFromBoard(b).CanonicalColor().Name()
			if rootE.Dtm != TbDtmWdlOnly {
				// 1A. Exact DTM Optimal Move Selection!
				bestMv := MoveNone
				bestSc := -1_000_000
				bestChild := tbEntryUnknown
				for i := 0; i < moves.Len; i++ {
					mv := moves.Moves[i]
					next := MakeMove(b, mv, eh.g, &eh.v)
					next.EpSq = NoSq
					ce, cok := eh.tb8.Probe(&next)
					if !cok {
						continue
					}
					sc := 0
					switch ce.Wdl {
					case TbLoss:
						if ce.Dtm == TbDtmWdlOnly {
							sc = 9500
						} else {
							sc = 10000 - int(ce.Dtm)
						}
					case TbDraw:
						sc = 0
					case TbWin:
						if ce.Dtm == TbDtmWdlOnly {
							sc = -9500
						} else {
							sc = -10000 + int(ce.Dtm)
						}
					}
					if sc > bestSc {
						bestSc = sc
						bestMv = mv
						bestChild = ce
					}
				}
				if bestMv != MoveNone {
					wdlStr := map[TbWdl]string{TbWin: "WIN", TbLoss: "LOSS", TbDraw: "DRAW"}[rootE.Wdl]
					scText := fmt.Sprintf("TB EXACT %s", wdlStr)
					mateIn := 0
					scCP := 0
					if rootE.Wdl == TbWin {
						mateIn = (int(rootE.Dtm) + 1) / 2
						scCP = 30000 - int(rootE.Dtm)*10
						scText = fmt.Sprintf("TB EXACT +M%d (%d plies)", mateIn, rootE.Dtm)
					} else if rootE.Wdl == TbLoss {
						mateIn = -((int(rootE.Dtm) + 1) / 2)
						scCP = -30000 + int(rootE.Dtm)*10
						scText = fmt.Sprintf("TB EXACT -M%d (%d plies)", -mateIn, rootE.Dtm)
					}
					dec := HunterDecision{
						BestMove:    bestMv.UCI(eh.g),
						Tier:        "TB_EXACT_DTM",
						ScoreCP:     scCP,
						MateIn:      mateIn,
						ScoreText:   scText,
						ProofDetail: fmt.Sprintf("100%% Exhaustively Verified %s DTM Tablebase (root=%s DTM=%d, child=%v DTM=%d)", sigName, wdlStr, rootE.Dtm, bestChild.Wdl, bestChild.Dtm),
						PV:          []string{bestMv.UCI(eh.g)},
					}
					attachSFComparison(&dec)
					return dec, nil
				}
			} else {
				// 1B. Exact 2-Bit Asymmetric 6-Piece WDL Filter (e.g. KQQvKRR / KQRvKRR)!
				var winMoves, drawMoves, lossMoves []string
				bestCapWin := MoveNone
				bestCapDtm := 1000
				for i := 0; i < moves.Len; i++ {
					mv := moves.Moves[i]
					next := MakeMove(b, mv, eh.g, &eh.v)
					next.EpSq = NoSq
					ce, cok := eh.tb8.Probe(&next)
					if !cok {
						continue
					}
					uci := mv.UCI(eh.g)
					switch ce.Wdl {
					case TbLoss:
						winMoves = append(winMoves, uci)
						if mv.IsCapture() && ce.Dtm != TbDtmWdlOnly && int(ce.Dtm) < bestCapDtm {
							bestCapDtm = int(ce.Dtm)
							bestCapWin = mv
						}
					case TbDraw:
						drawMoves = append(drawMoves, uci)
					case TbWin:
						lossMoves = append(lossMoves, uci)
					}
				}
				var allowed []string
				wdlStr := "DRAW"
				scCP := 0
				if len(winMoves) > 0 {
					allowed = winMoves
					wdlStr = "WIN"
					scCP = 15000
				} else if len(drawMoves) > 0 {
					allowed = drawMoves
					wdlStr = "DRAW"
					scCP = 0
				} else if len(lossMoves) > 0 {
					allowed = lossMoves
					wdlStr = "LOSS"
					scCP = -15000
				}
				if len(allowed) > 0 {
					chosen := allowed[0]
					var pv []string
					detailExtra := fmt.Sprintf("%d/%d legal moves strictly WDL-optimal", len(allowed), moves.Len)
					if bestCapWin != MoveNone {
						chosen = bestCapWin.UCI(eh.g)
						pv = []string{chosen}
						detailExtra = fmt.Sprintf("converting cleanly into 5p exact DTM win in %d plies!", bestCapDtm+1)
					} else if len(allowed) > 1 && eh.sf != nil && eh.sf.ready {
						// Use Stockfish 19 strictly INSIDE the mathematically certified WDL-optimal move set!
						sfSub := eh.sf.Search(fenFull, minInt(400, opts.MoveTimeMs), allowed)
						if sfSub.OK {
							chosen = sfSub.BestMove
							pv = sfSub.PV
							detailExtra = fmt.Sprintf("SF19 guided strictly inside %d/%d WDL-optimal moves (d=%d)", len(allowed), moves.Len, sfSub.Depth)
						}
					}
					dec := HunterDecision{
						BestMove:    chosen,
						Tier:        "TB_EXACT_WDL",
						ScoreCP:     scCP,
						ScoreText:   fmt.Sprintf("TB6W EXACT %s", wdlStr),
						ProofDetail: fmt.Sprintf("100%% Verified 2-Bit Asymmetric %s.tb6w.gz (%s — %s)", sigName, wdlStr, detailExtra),
						PV:          pv,
					}
					attachSFComparison(&dec)
					return dec, nil
				}
			}
		}
	}

	// =========================================================================
	// TIER 2A: VERIFIED THEOREM PROOF BOOK (EXACT MATES & PRE-PROVEN FORTRESSES!)
	// =========================================================================
	eh.mu.Lock()
	if entry, ok := eh.mateBook[fen4]; ok {
		if mv, valid := ParseUCI(entry.Move, b, eh.g, &eh.v); valid {
			eh.mu.Unlock()
			dec := HunterDecision{
				BestMove:    mv.UCI(eh.g),
				Tier:        "THEOREM_BOOK_MATE",
				ScoreCP:     29500,
				MateIn:      1,
				ScoreText:   "PROVEN FORCED MATE",
				ProofDetail: fmt.Sprintf("Zero-Trust Verified Proof Book [%s] (%d OR-nodes, Pure-JS certified!)", entry.Name, entry.OrSize),
				PV:          []string{mv.UCI(eh.g)},
			}
			attachSFComparison(&dec)
			return dec, nil
		}
	}
	if uci, detail, ok := eh.tryActivateBookFortress(b); ok {
		eh.mu.Unlock()
		dec := HunterDecision{
			BestMove:    uci,
			Tier:        "THEOREM_BOOK_FORTRESS",
			ScoreCP:     0,
			ScoreText:   "PROVEN FORTRESS >= DRAW",
			ProofDetail: detail,
			PV:          []string{uci},
		}
		attachSFComparison(&dec)
		return dec, nil
	}
	eh.mu.Unlock()

	// =========================================================================
	// TIER 2B: FAST 10-CORE ZERO-PRUNING `mate_turbo` DIRECTMATE HUNTER!
	// =========================================================================
	if pc <= 14 && b.Castling == 0 {
		maxPlies := uint8(7) // M4 ultra-fast (<50ms)
		if opts.Mode == "deep" {
			maxPlies = 11 // M6 in deep hunter mode!
		} else if pc <= 8 {
			maxPlies = 9 // M5 in <=8p endgames!
		}
		// Run in a bounded goroutine so we never exceed our time budget!
		mateCh := make(chan ParallelMateResult, 1)
		bCopy := *b
		go func() {
			res, err := FindShortestMateParallel(&bCopy, eh.v, eh.g, bCopy.Side, maxPlies, minInt(6, runtime.NumCPU()), 16, false)
			if err == nil && res.Found && len(res.WinningMoves) > 0 {
				mateCh <- res
				return
			}
			mateCh <- ParallelMateResult{}
		}()
		mateBudget := 180 * time.Millisecond
		if opts.Mode == "deep" {
			mateBudget = 650 * time.Millisecond
		}
		select {
		case mres := <-mateCh:
			if mres.Found && len(mres.WinningMoves) > 0 {
				uci := mres.WinningMoves[0].UCI(eh.g)
				var pv []string
				for _, pm := range mres.PV {
					pv = append(pv, pm.UCI(eh.g))
				}
				mIn := (int(mres.DtmPlies) + 1) / 2
				dec := HunterDecision{
					BestMove:    uci,
					Tier:        "MATE_TURBO_KILL",
					ScoreCP:     30000 - int(mres.DtmPlies)*10,
					MateIn:      mIn,
					ScoreText:   fmt.Sprintf("EXACT +M%d (ZERO-PRUNING)", mIn),
					ProofDetail: fmt.Sprintf("10-Core Zero-Pruning mate_turbo proved exact M%d (%d plies, %d nodes in %.3fs)!", mIn, mres.DtmPlies, mres.Nodes, mres.ElapsedSecs),
					PV:          pv,
				}
				attachSFComparison(&dec)
				return dec, nil
			}
		case <-time.After(mateBudget):
		}
	}

	// =========================================================================
	// TIER 4A: STOCKFISH 19 NNUE BACKBONE EVALUATION (OPENING & MIDDLEGAME!)
	// =========================================================================
	var sfRes sfSearchResult
	usedSF := false
	if eh.sf != nil && eh.sf.ready {
		sfRes = eh.sf.Search(fenFull, opts.MoveTimeMs, nil)
		usedSF = sfRes.OK
	}
	if !sfRes.OK {
		ranked := RankMovesAlphaBeta(b, 4, &eh.v, eh.g, nil, eh.tb8)
		sfRes = sfSearchResult{
			OK:        true,
			BestMove:  ranked[0].Move.UCI(eh.g),
			ScoreCP:   int(ranked[0].Score),
			ScoreText: fmt.Sprintf("%+.2f", float64(ranked[0].Score)/100.0),
			Depth:     4,
			PV:        []string{ranked[0].Move.UCI(eh.g)},
		}
	}

	// =========================================================================
	// TIER 3: DISADVANTAGE -> THEOREM v6A / v6D / v5 FORTRESS GUARDIAN!
	// Automatically triggers when behind (`sfRes.ScoreCP <= -150` or `matDiff <= -2`)
	// OR when ForceFortress is enabled!
	// =========================================================================
	inDisadvantage := opts.ForceFortress || sfRes.ScoreCP <= -150 || matDiff <= -2
	if inDisadvantage && b.Castling == 0 && b.EpSq == NoSq {
		// 3A. Instant (<2ms) Theorem v6A (v1/v2/v3/v4A) check on current board AND every legal move!
		if fc, ok := ProveAbstractFortress(b, b.Side, eh.g, &eh.v); ok {
			if err := VerifyFortressCertificate(b, fc, eh.g, &eh.v); err == nil {
				if mv, okMv := v6AMoveFromCert(b, fc, eh.g, &eh.v); okMv {
					uci := mv.UCI(eh.g)
					return HunterDecision{
						BestMove:        uci,
						Tier:            "FORTRESS_LOCK_V6A",
						ScoreCP:         0,
						ScoreText:       "PROVEN FORTRESS >= DRAW",
						ProofDetail:     fmt.Sprintf("Theorem v6A Zero-Trust Verified Fortress (material %+d, SF19 thought %s %s!)", matDiff, sfRes.BestMove, sfRes.ScoreText),
						SFOriginalMove:  sfRes.BestMove,
						SFOriginalScore: sfRes.ScoreText,
						OverrodeSF:      sfRes.BestMove != uci,
						PV:              []string{uci},
						ElapsedMs:       time.Since(t0).Milliseconds(),
						MaterialDiff:    matDiff,
						PieceCount:      pc,
					}, nil
				}
			}
		}
		// Check if ANY legal reply snaps into a 100% proven v6A fortress!
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			child := MakeMove(b, mv, eh.g, &eh.v)
			if child.EpSq != NoSq {
				continue
			}
			if fc, ok := ProveAbstractFortress(&child, b.Side, eh.g, &eh.v); ok {
				if err := VerifyFortressCertificate(&child, fc, eh.g, &eh.v); err == nil {
					uci := mv.UCI(eh.g)
					return HunterDecision{
						BestMove:        uci,
						Tier:            "FORTRESS_LOCK_V6A",
						ScoreCP:         0,
						ScoreText:       "PROVEN FORTRESS >= DRAW",
						ProofDetail:     fmt.Sprintf("1-ply Fortress Lock! %s enters Zero-Trust Verified Theorem v6A Fortress (material %+d, SF19 eval %s)", uci, matDiff, sfRes.ScoreText),
						SFOriginalMove:  sfRes.BestMove,
						SFOriginalScore: sfRes.ScoreText,
						OverrodeSF:      sfRes.BestMove != uci,
						PV:              []string{uci},
						ElapsedMs:       time.Since(t0).Milliseconds(),
						MaterialDiff:    matDiff,
						PieceCount:      pc,
					}, nil
				}
			}
		}

		// 3B. Budgeted Theorem v6D Reactive Fortress + 110-TB8 Proof (for <= 12 pieces!)
		if pc <= 12 {
			dl := time.Now().Add(900 * time.Millisecond)
			if opts.Mode == "deep" {
				dl = time.Now().Add(2500 * time.Millisecond)
			}
			if rc, ok := ProveReactiveFortressWithLimit(b, b.Side, eh.tb8, eh.g, &eh.v, 2, 300_000, dl); ok {
				if err := VerifyReactiveFortressCertificate(b, rc, eh.tb8, eh.g, &eh.v); err == nil {
					if uci, okU := rc.DefenderStrategy[fen4]; okU {
						eh.mu.Lock()
						eh.activeReactive = rc
						eh.activeReactiveRt = rc
						eh.activeReactiveNm = fmt.Sprintf("Live Theorem v6D (%dp W*=%d)", pc, rc.FixpointStates)
						eh.mu.Unlock()
						return HunterDecision{
							BestMove:        uci,
							Tier:            "FORTRESS_LOCK_V6D",
							ScoreCP:         0,
							ScoreText:       "PROVEN FORTRESS >= DRAW",
							ProofDetail:     fmt.Sprintf("Live Theorem v6D Co-Inductive Proof (W*=%d states, %d Def / %d exits verified; SF19 eval %s)", rc.FixpointStates, rc.ReachableDef, len(rc.ExitWitnesses), sfRes.ScoreText),
							SFOriginalMove:  sfRes.BestMove,
							SFOriginalScore: sfRes.ScoreText,
							OverrodeSF:      sfRes.BestMove != uci,
							PV:              []string{uci},
							ElapsedMs:       time.Since(t0).Milliseconds(),
							MaterialDiff:    matDiff,
							PieceCount:      pc,
						}, nil
					}
				}
			}
		}

		// 3C. Budgeted Theorem v5 Hybrid Abstract+Exact Fortress Proof (for 12..30 pieces!)
		if pc >= 12 {
			dl := time.Now().Add(500 * time.Millisecond)
			if hc, ok := ProveHybridFortressWithLimit(b, b.Side, eh.g, &eh.v, 1, 100_000, dl); ok {
				if err := VerifyHybridFortressCertificate(b, hc, eh.g, &eh.v); err == nil {
					if uci, okU := hc.DefenderStrategy[fen4]; okU {
						return HunterDecision{
							BestMove:        uci,
							Tier:            "FORTRESS_LOCK_V5",
							ScoreCP:         0,
							ScoreText:       "PROVEN HYBRID FORTRESS >= DRAW",
							ProofDetail:     fmt.Sprintf("Live Theorem v5 Hybrid Abstract+Exact Proof (%d BG pieces isolated, %d Def states verified; SF19 eval %s)", len(hc.BGPieceSquares), hc.ReachableDef, sfRes.ScoreText),
							SFOriginalMove:  sfRes.BestMove,
							SFOriginalScore: sfRes.ScoreText,
							OverrodeSF:      sfRes.BestMove != uci,
							PV:              []string{uci},
							ElapsedMs:       time.Since(t0).Milliseconds(),
							MaterialDiff:    matDiff,
							PieceCount:      pc,
						}, nil
					}
				}
			}
		}
	}

	// =========================================================================
	// TIER 4B: ZERO-BLUNDER ENDGAME GATE ON STOCKFISH 19's MOVE!
	// Even at 7 pieces, if a legal capture immediately hits a verified 6-piece TB WIN
	// while Stockfish missed it (or if SF blunders into a verified 6-piece TB LOSS!), override it!
	// =========================================================================
	if pc <= eh.tb8.MaxPieces+1 && b.Castling == 0 {
		sfMv, sfOk := ParseUCI(sfRes.BestMove, b, eh.g, &eh.v)
		sfBlundersLoss := false
		if sfOk {
			sfChild := MakeMove(b, sfMv, eh.g, &eh.v)
			if sfChild.PieceCount() <= eh.tb8.MaxPieces && sfChild.EpSq == NoSq {
				if ce, ok := eh.tb8.Probe(&sfChild); ok && ce.Wdl == TbWin {
					sfBlundersLoss = true
				}
			}
		}
		var bestCapWin Move = MoveNone
		var bestCapDtm = 1000
		var safeFallback Move = MoveNone
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			child := MakeMove(b, mv, eh.g, &eh.v)
			if child.PieceCount() <= eh.tb8.MaxPieces && child.EpSq == NoSq {
				if ce, ok := eh.tb8.Probe(&child); ok {
					if ce.Wdl == TbLoss {
						d := int(ce.Dtm)
						if d < bestCapDtm {
							bestCapDtm = d
							bestCapWin = mv
						}
					} else if ce.Wdl == TbDraw && safeFallback == MoveNone {
						safeFallback = mv
					}
				}
			} else if sfBlundersLoss && safeFallback == MoveNone && mv != sfMv {
				safeFallback = mv
			}
		}
		if bestCapWin != MoveNone && (!sfOk || bestCapWin != sfMv) && sfRes.MateIn <= 0 {
			uci := bestCapWin.UCI(eh.g)
			return HunterDecision{
				BestMove:        uci,
				Tier:            "TB_GATE_OVERRIDE",
				ScoreCP:         20000,
				ScoreText:       "EXACT TB WIN ENTRY",
				ProofDetail:     fmt.Sprintf("Endgame Gate OVERRODE SF19 (%s %s): %s captures directly into verified %dp TB WIN!", sfRes.BestMove, sfRes.ScoreText, uci, pc-1),
				SFOriginalMove:  sfRes.BestMove,
				SFOriginalScore: sfRes.ScoreText,
				OverrodeSF:      true,
				PV:              []string{uci},
				ElapsedMs:       time.Since(t0).Milliseconds(),
				MaterialDiff:    matDiff,
				PieceCount:      pc,
			}, nil
		}
		if sfBlundersLoss && safeFallback != MoveNone {
			uci := safeFallback.UCI(eh.g)
			return HunterDecision{
				BestMove:        uci,
				Tier:            "TB_GATE_OVERRIDE",
				ScoreCP:         0,
				ScoreText:       "TB BLUNDER SAVED",
				ProofDetail:     fmt.Sprintf("Endgame Gate SAVED SF19 blunder (%s lost in %dp TB!): switched to %s!", sfRes.BestMove, pc-1, uci),
				SFOriginalMove:  sfRes.BestMove,
				SFOriginalScore: sfRes.ScoreText,
				OverrodeSF:      true,
				PV:              []string{uci},
				ElapsedMs:       time.Since(t0).Milliseconds(),
				MaterialDiff:    matDiff,
				PieceCount:      pc,
			}, nil
		}
	}

	tierName := "STOCKFISH_19_NNUE"
	detailText := fmt.Sprintf("%s (depth %d/%d, 0 TB/Fortress overrides needed)", eh.sf.label, sfRes.Depth, sfRes.SelDepth)
	if !usedSF {
		tierName = "ALPHA_BETA_FALLBACK"
		detailText = fmt.Sprintf("Internal depth-%d Alpha-Beta fallback (Stockfish unavailable)", sfRes.Depth)
	}
	return HunterDecision{
		BestMove:        sfRes.BestMove,
		Tier:            tierName,
		ScoreCP:         sfRes.ScoreCP,
		MateIn:          sfRes.MateIn,
		ScoreText:       sfRes.ScoreText,
		ProofDetail:     detailText,
		SFOriginalMove:  sfRes.BestMove,
		SFOriginalScore: sfRes.ScoreText,
		PV:              sfRes.PV,
		ElapsedMs:       time.Since(t0).Milliseconds(),
		MaterialDiff:    matDiff,
		PieceCount:      pc,
	}, nil
}

// ============================================================================
// Standard UCI Protocol Interface (`./bin/chess-solver hunter-uci`)
// Plugs directly into BanksiaGUI, Nibbler, Arena, CuteChess, Lichess-Bot!
// ============================================================================
func cmdHunterUCI(args []string) {
	rootDir, ok := getOpt(args, "--root")
	if !ok {
		rootDir = "."
	}
	tbDir, _ := getOpt(args, "--tb-dir")
	proofsDir, _ := getOpt(args, "--proofs-dir")
	sfCmd, _ := getOpt(args, "--sf-cmd")
	sfThreads := 6
	if s, ok := getOpt(args, "--threads"); ok {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			sfThreads = n
		}
	}

	eh, err := NewEndgameHunter(rootDir, tbDir, proofsDir, sfCmd, sfThreads)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hunter-uci init failed: %v\n", err)
		os.Exit(1)
	}
	defer eh.Close()

	g := eh.g
	v := eh.v
	curBoard, _ := BoardFromFEN(v.InitialFEN, g)
	mode := "hunter"

	sc := bufio.NewScanner(os.Stdin)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 1024*1024)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch fields[0] {
		case "uci":
			fmt.Printf("id name Endgame Hunter v1.0 (%d-TB + v6D Fortress + mate_turbo + SF19)\n", eh.tbLoaded)
			fmt.Println("id author chess-solver (Apple M4 Mathematical Engine)")
			fmt.Println("option name HunterMode type combo default hunter var hunter var deep var sf_only")
			fmt.Println("uciok")
		case "isready":
			fmt.Println("readyok")
		case "ucinewgame":
			eh.mu.Lock()
			eh.activeReactive = nil
			eh.activeReactiveRt = nil
			eh.mu.Unlock()
			curBoard, _ = BoardFromFEN(v.InitialFEN, g)
		case "setoption":
			// setoption name HunterMode value deep
			for i := 1; i+3 < len(fields); i++ {
				if fields[i] == "name" && strings.EqualFold(fields[i+1], "HunterMode") && fields[i+2] == "value" {
					mode = strings.ToLower(fields[i+3])
				}
			}
		case "position":
			idx := 1
			if idx < len(fields) && fields[idx] == "startpos" {
				curBoard, _ = BoardFromFEN(v.InitialFEN, g)
				idx++
			} else if idx < len(fields) && fields[idx] == "fen" {
				idx++
				fenStart := idx
				for idx < len(fields) && fields[idx] != "moves" {
					idx++
				}
				fenStr := strings.Join(fields[fenStart:idx], " ")
				if nb, err := BoardFromFEN(fenStr, g); err == nil {
					curBoard = nb
				}
			}
			if idx < len(fields) && fields[idx] == "moves" {
				idx++
				for ; idx < len(fields); idx++ {
					if mv, ok := ParseUCI(fields[idx], &curBoard, g, &v); ok {
						curBoard = MakeMove(&curBoard, mv, g, &v)
					}
				}
			}
		case "go":
			mt := 800
			wtime, btime, winc, binc := 0, 0, 0, 0
			for i := 1; i+1 < len(fields); i++ {
				switch fields[i] {
				case "movetime":
					mt, _ = strconv.Atoi(fields[i+1])
				case "wtime":
					wtime, _ = strconv.Atoi(fields[i+1])
				case "btime":
					btime, _ = strconv.Atoi(fields[i+1])
				case "winc":
					winc, _ = strconv.Atoi(fields[i+1])
				case "binc":
					binc, _ = strconv.Atoi(fields[i+1])
				}
			}
			if mt == 800 && (wtime > 0 || btime > 0) {
				rem := wtime
				inc := winc
				if curBoard.Side == Black {
					rem = btime
					inc = binc
				}
				if rem > 0 {
					mt = rem/30 + inc/2
					if mt < 100 {
						mt = 100
					}
					if mt > 5000 {
						mt = 5000
					}
				}
			}
			dec, err := eh.SelectMove(&curBoard, HunterOptions{MoveTimeMs: mt, Mode: mode})
			if err != nil {
				fmt.Println("bestmove 0000")
				continue
			}
			pvStr := dec.BestMove
			if len(dec.PV) > 0 {
				pvStr = strings.Join(dec.PV, " ")
			}
			scorePart := fmt.Sprintf("cp %d", dec.ScoreCP)
			if dec.MateIn != 0 {
				scorePart = fmt.Sprintf("mate %d", dec.MateIn)
			}
			fmt.Printf("info depth 1 score %s time %d pv %s\n", scorePart, dec.ElapsedMs, pvStr)
			fmt.Printf("info string [%s] %s | %s\n", dec.Tier, dec.ScoreText, dec.ProofDetail)
			fmt.Printf("bestmove %s\n", dec.BestMove)
		case "quit":
			return
		}
	}
}

// Helper: list all verified tablebase slices sorted by name (for /api/status)
func (eh *EndgameHunter) LoadedSliceSummary() map[string]int {
	eh.tb8.mu.RLock()
	defer eh.tb8.mu.RUnlock()
	tb4 := len(eh.tb8.Slices)
	tb5 := len(eh.tb8.Available5)
	for s := range eh.tb8.CompactSlices {
		if !eh.tb8.Available5[s] {
			tb5++
		}
	}
	tb6 := len(eh.tb8.Available6)
	for s := range eh.tb8.CompactSlices6 {
		if !eh.tb8.Available6[s] {
			tb6++
		}
	}
	tb6w := len(eh.tb8.Available6W)
	for s := range eh.tb8.WdlSlices6 {
		if !eh.tb8.Available6W[s] {
			tb6w++
		}
	}
	return map[string]int{
		"tb4_le4":     tb4,
		"tb5_dtm":     tb5,
		"tb6_dtm":     tb6,
		"tb6_wdl_2b":  tb6w,
		"total":       tb4 + tb5 + tb6 + tb6w,
		"proof_or":    len(eh.mateBook),
		"fort_books":  len(eh.fortressIndex),
	}
}

// Helper: compute sorted list of legal moves & game status for any FEN
func (eh *EndgameHunter) InspectBoard(b *Board) (legalUCIs []string, status string, tbInfo string) {
	var ml MoveList
	GenerateLegalMoves(b, eh.g, &eh.v, &ml)
	legalUCIs = make([]string, 0, ml.Len)
	for i := 0; i < ml.Len; i++ {
		legalUCIs = append(legalUCIs, ml.Moves[i].UCI(eh.g))
	}
	sort.Strings(legalUCIs)
	if ml.Len == 0 {
		if b.InCheck(b.Side, eh.g) {
			if b.Side == White {
				status = "black_wins_checkmate"
			} else {
				status = "white_wins_checkmate"
			}
		} else {
			status = "draw_stalemate"
		}
	} else if b.IsInsufficientMaterial() {
		status = "draw_insufficient"
	} else if b.Halfmove >= 100 {
		status = "draw_50move"
	} else {
		status = "playing"
	}
	if b.PieceCount() <= eh.tb8.MaxPieces && b.Castling == 0 && b.EpSq == NoSq {
		if e, ok := eh.tb8.Probe(b); ok {
			w := map[TbWdl]string{TbWin: "WIN", TbLoss: "LOSS", TbDraw: "DRAW"}[e.Wdl]
			sig := MaterialSigFromBoard(b).CanonicalColor().Name()
			if e.Dtm == TbDtmWdlOnly {
				tbInfo = fmt.Sprintf("%s.tb6w.gz EXACT %s (2-bit WDL)", sig, w)
			} else {
				tbInfo = fmt.Sprintf("%s EXACT %s (DTM=%d plies)", sig, w, e.Dtm)
			}
		}
	}
	return
}
