package main

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"
)

type ProofClaim uint8

const (
	ClaimWhiteWins ProofClaim = iota
	ClaimBlackWins
	ClaimWhiteAtLeastDraw
	ClaimBlackAtLeastDraw
)

func (c ProofClaim) Protagonist() Color {
	if c == ClaimWhiteWins || c == ClaimWhiteAtLeastDraw {
		return White
	}
	return Black
}

func (c ProofClaim) IsWinClaim() bool {
	return c == ClaimWhiteWins || c == ClaimBlackWins
}

func (c ProofClaim) String() string {
	switch c {
	case ClaimWhiteWins:
		return "WHITE_WINS"
	case ClaimBlackWins:
		return "BLACK_WINS"
	case ClaimWhiteAtLeastDraw:
		return "WHITE_AT_LEAST_DRAW"
	case ClaimBlackAtLeastDraw:
		return "BLACK_AT_LEAST_DRAW"
	default:
		return "UNKNOWN"
	}
}

func ParseProofClaim(s string) (ProofClaim, bool) {
	switch strings.TrimSpace(s) {
	case "WHITE_WINS", "white-wins":
		return ClaimWhiteWins, true
	case "BLACK_WINS", "black-wins":
		return ClaimBlackWins, true
	case "WHITE_AT_LEAST_DRAW", "white-draw":
		return ClaimWhiteAtLeastDraw, true
	case "BLACK_AT_LEAST_DRAW", "black-draw":
		return ClaimBlackAtLeastDraw, true
	default:
		return 0, false
	}
}

type StrategyEntry struct {
	FEN  string
	Move Move
}

type ProofCertificate struct {
	VariantName string
	RootFEN     string
	Claim       ProofClaim
	Strategy    map[PositionKey]StrategyEntry
}

type VerifyReport struct {
	Valid            bool
	Claim            ProofClaim
	OrNodesVerified  int
	AndNodesVerified int
	CheckmateLeaves  int
	DrawLeaves       int
	TbLeaves         int
	FortressLeaves   int
	CycleClosures    int
	MaxDepthPlies    int
	MaxHalfmoveClock uint16
}

func (cert *ProofCertificate) SaveToFile(path string, g *Geometry) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "CHESS_SOLVER_PROOF_V1")
	fmt.Fprintf(w, "VARIANT %s\n", cert.VariantName)
	fmt.Fprintf(w, "ROOT %s\n", cert.RootFEN)
	fmt.Fprintf(w, "CLAIM %s\n", cert.Claim.String())
	fmt.Fprintf(w, "OR_NODES %d\n", len(cert.Strategy))

	type row struct{ fen, uci string }
	rows := make([]row, 0, len(cert.Strategy))
	for _, e := range cert.Strategy {
		rows = append(rows, row{fen: e.FEN, uci: e.Move.UCI(g)})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].fen < rows[j].fen })
	for _, r := range rows {
		fmt.Fprintf(w, "%s | %s\n", r.fen, r.uci)
	}
	return w.Flush()
}

func LoadProofCertificate(path string, v *Variant, g *Geometry) (*ProofCertificate, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	nextLine := func() (string, error) {
		if !sc.Scan() {
			if sc.Err() != nil {
				return "", sc.Err()
			}
			return "", fmt.Errorf("unexpected EOF in proof file")
		}
		return strings.TrimSpace(sc.Text()), nil
	}

	hdr, err := nextLine()
	if err != nil || hdr != "CHESS_SOLVER_PROOF_V1" {
		return nil, fmt.Errorf("invalid proof header: %q", hdr)
	}
	vLine, err := nextLine()
	if err != nil || !strings.HasPrefix(vLine, "VARIANT ") {
		return nil, fmt.Errorf("malformed VARIANT line")
	}
	varName := strings.TrimSpace(strings.TrimPrefix(vLine, "VARIANT "))
	if varName != v.Name {
		return nil, fmt.Errorf("proof variant %q != %q", varName, v.Name)
	}
	rLine, err := nextLine()
	if err != nil || !strings.HasPrefix(rLine, "ROOT ") {
		return nil, fmt.Errorf("malformed ROOT line")
	}
	rootFEN := strings.TrimSpace(strings.TrimPrefix(rLine, "ROOT "))
	cLine, err := nextLine()
	if err != nil || !strings.HasPrefix(cLine, "CLAIM ") {
		return nil, fmt.Errorf("malformed CLAIM line")
	}
	claim, ok := ParseProofClaim(strings.TrimPrefix(cLine, "CLAIM "))
	if !ok {
		return nil, fmt.Errorf("unknown claim in %q", cLine)
	}
	if _, err := nextLine(); err != nil {
		return nil, fmt.Errorf("missing OR_NODES header")
	}

	strategy := make(map[PositionKey]StrategyEntry)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " | ", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("malformed proof entry: %q", line)
		}
		b, err := BoardFromFEN(parts[0], g)
		if err != nil {
			return nil, err
		}
		mv, ok := ParseUCI(parts[1], &b, g, v)
		if !ok {
			return nil, fmt.Errorf("illegal move %q at %q", parts[1], parts[0])
		}
		strategy[b.Key()] = StrategyEntry{FEN: parts[0], Move: mv}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	return &ProofCertificate{
		VariantName: varName,
		RootFEN:     rootFEN,
		Claim:       claim,
		Strategy:    strategy,
	}, nil
}

// Verify independently checks the mathematical validity of the ProofCertificate from scratch.
func (cert *ProofCertificate) Verify(v *Variant, g *Geometry, tb *Tablebase) (VerifyReport, error) {
	return cert.VerifyWithOracles(v, g, tb, nil, false)
}

func (cert *ProofCertificate) VerifyWithOracles(
	v *Variant,
	g *Geometry,
	tb *Tablebase,
	tb8 *Tablebase8x8,
	allowFortress bool,
) (VerifyReport, error) {
	root, err := BoardFromFEN(cert.RootFEN, g)
	if err != nil {
		return VerifyReport{}, err
	}
	if !root.IsLegalBoardPosition(g) {
		return VerifyReport{}, fmt.Errorf("REJECT: illegal root chess position %s", cert.RootFEN)
	}
	pro := cert.Claim.Protagonist()
	if cert.Claim.IsWinClaim() {
		return verifyWinDAG(cert, root, pro, v, g, tb, tb8)
	}
	return verifyDrawClosure(cert, root, pro, v, g, tb, tb8, allowFortress)
}

func probeAnyTB(b *Board, tb *Tablebase, tb8 *Tablebase8x8) (TbEntry, bool) {
	if tb != nil {
		if e, ok := tb.Probe(b); ok {
			return e, true
		}
	}
	if tb8 != nil {
		if e, ok := tb8.Probe(b); ok {
			return e, true
		}
	}
	return tbEntryUnknown, false
}

func verifyWinDAG(cert *ProofCertificate, root Board, pro Color, v *Variant, g *Geometry, tb *Tablebase, tb8 *Tablebase8x8) (VerifyReport, error) {
	type edge struct {
		to     int
		resets bool
	}
	nodeToID := make(map[PositionKey]int)
	var nodes []Board
	var adj [][]edge
	tbWinDtm := make(map[int]uint16)

	orNodes, andNodes, mateLeaves, tbLeaves := 0, 0, 0, 0

	nodeToID[root.Key()] = 0
	nodes = append(nodes, root)
	adj = append(adj, nil)
	queue := []int{0}

	var legal MoveList
	for qHead := 0; qHead < len(queue); qHead++ {
		u := queue[qHead]
		b := nodes[u]
		GenerateLegalMoves(&b, g, v, &legal)

		if legal.Len == 0 {
			if b.InCheck(b.Side, g) {
				if b.Side != pro {
					mateLeaves++
					continue
				}
				return VerifyReport{}, fmt.Errorf("REJECT: protagonist checkmated at %s", b.ToFEN(g, false))
			}
			return VerifyReport{}, fmt.Errorf("REJECT: stalemate leaf in WIN proof at %s", b.ToFEN(g, false))
		}
		if b.IsInsufficientMaterial() {
			return VerifyReport{}, fmt.Errorf("REJECT: insufficient material in WIN proof at %s", b.ToFEN(g, false))
		}

		if _, hasExplicit := cert.Strategy[b.Key()]; !hasExplicit {
			if entry, ok := probeAnyTB(&b, tb, tb8); ok {
				isProWin := (b.Side == pro && entry.Wdl == TbWin) || (b.Side != pro && entry.Wdl == TbLoss)
				if isProWin {
					tbLeaves++
					tbWinDtm[u] = uint16(entry.Dtm)
					continue
				}
			}
		}

		addEdge := func(mv Move) {
			mp := b.PieceTypeAt(mv.From())
			resets := mp == PiecePawn || mv.IsCapture()
			next := MakeMove(&b, mv, g, v)
			next.Halfmove = 0
			nk := next.Key()
			vid, exists := nodeToID[nk]
			if !exists {
				vid = len(nodes)
				nodeToID[nk] = vid
				nodes = append(nodes, next)
				adj = append(adj, nil)
				queue = append(queue, vid)
			}
			adj[u] = append(adj[u], edge{to: vid, resets: resets})
		}

		if b.Side == pro {
			orNodes++
			se, ok := cert.Strategy[b.Key()]
			if !ok {
				return VerifyReport{}, fmt.Errorf("REJECT: missing strategy move at %s", b.ToFEN(g, false))
			}
			if !legal.Contains(se.Move) {
				return VerifyReport{}, fmt.Errorf("REJECT: ILLEGAL strategy move %s at %s", se.Move.UCI(g), b.ToFEN(g, false))
			}
			addEdge(se.Move)
		} else {
			andNodes++
			for i := 0; i < legal.Len; i++ {
				addEdge(legal.Moves[i])
			}
		}
	}

	// Kahn's algorithm: proves strict ACYCLICITY (no repetition possible!)
	n := len(nodes)
	indeg := make([]int, n)
	for _, edges := range adj {
		for _, e := range edges {
			indeg[e.to]++
		}
	}
	topoQ := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if indeg[i] == 0 {
			topoQ = append(topoQ, i)
		}
	}
	topo := make([]int, 0, n)
	for head := 0; head < len(topoQ); head++ {
		u := topoQ[head]
		topo = append(topo, u)
		for _, e := range adj[u] {
			indeg[e.to]--
			if indeg[e.to] == 0 {
				topoQ = append(topoQ, e.to)
			}
		}
	}
	if len(topo) != n {
		return VerifyReport{}, fmt.Errorf("REJECT: WIN proof graph contains a CYCLE (%d/%d nodes in cycle)", n-len(topo), n)
	}

	// Longest-path DP for exact max depth and exact worst-case 50-move clock
	maxDepth := make([]int, n)
	maxHM := make([]uint16, n)
	maxHM[0] = root.Halfmove

	globalMaxDepth := 0
	globalMaxHM := root.Halfmove

	for _, u := range topo {
		if dtm, isTB := tbWinDtm[u]; isTB {
			worstHM := maxHM[u] + dtm
			if worstHM >= v.FiftyMoveLimit {
				return VerifyReport{}, fmt.Errorf("REJECT: TB leaf at %s could hit 50-move limit (%d + %d >= %d)",
					nodes[u].ToFEN(g, false), maxHM[u], dtm, v.FiftyMoveLimit)
			}
			if worstHM > globalMaxHM {
				globalMaxHM = worstHM
			}
			if maxDepth[u]+int(dtm) > globalMaxDepth {
				globalMaxDepth = maxDepth[u] + int(dtm)
			}
		} else {
			if maxHM[u] > globalMaxHM {
				globalMaxHM = maxHM[u]
			}
			if maxDepth[u] > globalMaxDepth {
				globalMaxDepth = maxDepth[u]
			}
		}
		// FIDE Law 9.3: checkmate leaf (`len(adj[u]) == 0 && !isTB`) delivered on halfmove 100 supersedes 50-move draw;
		// any non-terminal position at halfmove >= 100 is an immediate 50-move draw!
		if len(adj[u]) > 0 && maxHM[u] >= v.FiftyMoveLimit {
			return VerifyReport{}, fmt.Errorf("REJECT: 50-move limit reached (%d) at non-terminal %s", maxHM[u], nodes[u].ToFEN(g, false))
		}
		for _, e := range adj[u] {
			if maxDepth[u]+1 > maxDepth[e.to] {
				maxDepth[e.to] = maxDepth[u] + 1
			}
			nextHM := uint16(0)
			if !e.resets {
				nextHM = maxHM[u] + 1
			}
			if nextHM > maxHM[e.to] {
				maxHM[e.to] = nextHM
			}
		}
	}

	return VerifyReport{
		Valid:            true,
		Claim:            cert.Claim,
		OrNodesVerified:  orNodes,
		AndNodesVerified: andNodes,
		CheckmateLeaves:  mateLeaves,
		TbLeaves:         tbLeaves,
		MaxDepthPlies:    globalMaxDepth,
		MaxHalfmoveClock: globalMaxHM,
	}, nil
}

func verifyDrawClosure(cert *ProofCertificate, root Board, pro Color, v *Variant, g *Geometry, tb *Tablebase, tb8 *Tablebase8x8, allowFortress bool) (VerifyReport, error) {
	type qItem struct {
		board Board
		depth int
	}
	visited := map[PositionKey]struct{}{root.Key(): {}}
	queue := []qItem{{board: root, depth: 0}}

	orNodes, andNodes, mateLeaves, drawLeaves, tbLeaves, fortressLeaves, cycleClosures, maxDepth := 0, 0, 0, 0, 0, 0, 0, 0
	var legal MoveList

	for head := 0; head < len(queue); head++ {
		item := queue[head]
		b := item.board
		if item.depth > maxDepth {
			maxDepth = item.depth
		}
		GenerateLegalMoves(&b, g, v, &legal)

		if legal.Len == 0 {
			if b.InCheck(b.Side, g) {
				if b.Side == pro {
					return VerifyReport{}, fmt.Errorf("REJECT: protagonist checkmated in >=DRAW proof at %s", b.ToFEN(g, false))
				}
				mateLeaves++
				continue
			}
			drawLeaves++
			continue
		}
		if b.IsInsufficientMaterial() {
			drawLeaves++
			continue
		}

		if _, hasExplicit := cert.Strategy[b.Key()]; !hasExplicit {
			if entry, ok := probeAnyTB(&b, tb, tb8); ok {
				okDraw := (b.Side == pro && (entry.Wdl == TbWin || entry.Wdl == TbDraw)) ||
					(b.Side != pro && (entry.Wdl == TbLoss || entry.Wdl == TbDraw))
				if okDraw {
					tbLeaves++
					continue
				}
			}
			if allowFortress {
				if fc, ok := ProveAbstractFortress(&b, pro, g, v); ok {
					if err := VerifyFortressCertificate(&b, fc, g, v); err == nil {
						fortressLeaves++
						continue
					}
				}
			}
		}

		if b.Side == pro {
			orNodes++
			se, ok := cert.Strategy[b.Key()]
			if !ok {
				return VerifyReport{}, fmt.Errorf("REJECT: missing strategy move at %s", b.ToFEN(g, false))
			}
			if !legal.Contains(se.Move) {
				return VerifyReport{}, fmt.Errorf("REJECT: ILLEGAL strategy move %s at %s", se.Move.UCI(g), b.ToFEN(g, false))
			}
			next := MakeMove(&b, se.Move, g, v)
			nk := next.Key()
			if _, seen := visited[nk]; !seen {
				visited[nk] = struct{}{}
				queue = append(queue, qItem{board: next, depth: item.depth + 1})
			} else {
				cycleClosures++
			}
		} else {
			andNodes++
			for i := 0; i < legal.Len; i++ {
				next := MakeMove(&b, legal.Moves[i], g, v)
				nk := next.Key()
				if _, seen := visited[nk]; !seen {
					visited[nk] = struct{}{}
					queue = append(queue, qItem{board: next, depth: item.depth + 1})
				} else {
					cycleClosures++
				}
			}
		}
	}

	return VerifyReport{
		Valid:            true,
		Claim:            cert.Claim,
		OrNodesVerified:  orNodes,
		AndNodesVerified: andNodes,
		CheckmateLeaves:  mateLeaves,
		DrawLeaves:       drawLeaves,
		TbLeaves:         tbLeaves,
		FortressLeaves:   fortressLeaves,
		CycleClosures:    cycleClosures,
		MaxDepthPlies:    maxDepth,
	}, nil
}
