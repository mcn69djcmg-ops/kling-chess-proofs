package main

import (
	"fmt"
	"math/bits"
	"sort"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	INF        uint32 = 1_000_000_000
	MAX_FINITE uint32 = INF - 1
	noCycle    uint16 = 0xFFFF
)

type SolveOutcome uint8

const (
	OutcomeProven SolveOutcome = iota
	OutcomeDisproven
	OutcomeUnknown
)

func (o SolveOutcome) String() string {
	switch o {
	case OutcomeProven:
		return "PROVEN"
	case OutcomeDisproven:
		return "DISPROVEN"
	default:
		return "UNKNOWN"
	}
}

type SolveStats struct {
	Outcome      SolveOutcome
	Claim        ProofClaim
	RootPn       uint32
	RootDn       uint32
	Nodes        uint64
	TbHits       uint64
	FortressHits uint64
	TtHits       uint64
	ElapsedSecs  float64
	BestMove     Move
}

type ttEntry struct {
	hash     uint64
	pn       uint32
	dn       uint32
	work     uint32
	bestMove Move
}

type transpositionTable struct {
	entries []ttEntry
	mask    uint64
}

func newTranspositionTable(mb int) *transpositionTable {
	if mb < 1 {
		mb = 1
	}
	entrySize := int(unsafe.Sizeof(ttEntry{}))
	raw := (mb * 1024 * 1024) / entrySize
	if raw < 1024 {
		raw = 1024
	}
	count := 1
	for count < raw {
		count <<= 1
	}
	return &transpositionTable{
		entries: make([]ttEntry, count),
		mask:    uint64(count - 1),
	}
}

func (tt *transpositionTable) probe(hash uint64) (ttEntry, bool) {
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
	return ttEntry{}, false
}

func (tt *transpositionTable) store(hash uint64, pn, dn, work uint32, best Move) {
	if hash == 0 {
		hash = 1
	}
	idx0 := hash & tt.mask
	idx1 := idx0 ^ 1
	isSolved := pn == 0 || dn == 0
	ne := ttEntry{hash: hash, pn: pn, dn: dn, work: work, bestMove: best}

	if tt.entries[idx0].hash == hash {
		tt.entries[idx0] = ne
		return
	}
	if tt.entries[idx1].hash == hash {
		e0 := tt.entries[idx0]
		if isSolved && !(e0.pn == 0 || e0.dn == 0) {
			tt.entries[idx1] = e0
			tt.entries[idx0] = ne
		} else {
			tt.entries[idx1] = ne
		}
		return
	}

	e0 := tt.entries[idx0]
	e0Solved := e0.hash != 0 && (e0.pn == 0 || e0.dn == 0)
	if e0.hash == 0 || (isSolved && !e0Solved) || (!e0Solved && work >= e0.work) {
		if e0.hash != 0 {
			tt.entries[idx1] = e0
		}
		tt.entries[idx0] = ne
	} else {
		tt.entries[idx1] = ne
	}
}

// Pre-allocated zero-allocation frame arena for df-pn recursion (eliminates GC & heap churn!)
type dfpnFrame struct {
	moves       MoveList
	childBoards [256]Board
	childPn     [256]uint32
	childDn     [256]uint32
	childCyc    [256]uint16
	scores      [256]int32
}

const maxDfpnDepth = 256

type DfpnSolver struct {
	Var            Variant
	Geo            *Geometry
	TB             *Tablebase
	TB8               *Tablebase8x8
	UseFortress       bool
	UseHybridFortress bool
	HybridCache       *HybridOracleCache
	UseAbGuide        bool
	ExternalCancel *atomic.Bool
	RootCancel     *atomic.Bool
	Claim          ProofClaim
	Protagonist    Color
	TT             *transpositionTable
	Nodes          uint64
	MaxNodes       uint64
	TbHits         uint64
	FortressHits   uint64
	TtHits         uint64
	path           []PositionKey
	frames         []dfpnFrame
	aborted        bool
}

type midResult struct {
	pn            uint32
	dn            uint32
	minCycleDepth uint16
	bestMove      Move
}

func NewDfpnSolver(v Variant, g *Geometry, tb *Tablebase, claim ProofClaim, ttMB int, maxNodes uint64) *DfpnSolver {
	return &DfpnSolver{
		Var:         v,
		Geo:         g,
		TB:          tb,
		Claim:       claim,
		Protagonist: claim.Protagonist(),
		TT:          newTranspositionTable(ttMB),
		MaxNodes:    maxNodes,
		path:        make([]PositionKey, 0, maxDfpnDepth),
		frames:      make([]dfpnFrame, maxDfpnDepth),
	}
}

func (s *DfpnSolver) Solve(root *Board) SolveStats {
	return s.SolveWithPrefix(root, nil)
}

func (s *DfpnSolver) SolveWithPrefix(root *Board, prefix []PositionKey) SolveStats {
	t0 := time.Now()
	s.Nodes = 0
	s.TbHits = 0
	s.FortressHits = 0
	s.TtHits = 0
	s.aborted = false
	s.path = append(s.path[:0], prefix...)

	res := s.mid(root, INF, INF, uint16(len(prefix)))
	outcome := OutcomeUnknown
	if res.pn == 0 {
		outcome = OutcomeProven
	} else if res.dn == 0 {
		outcome = OutcomeDisproven
	}
	return SolveStats{
		Outcome:      outcome,
		Claim:        s.Claim,
		RootPn:       res.pn,
		RootDn:       res.dn,
		Nodes:        s.Nodes,
		TbHits:       s.TbHits,
		FortressHits: s.FortressHits,
		TtHits:       s.TtHits,
		ElapsedSecs:  time.Since(t0).Seconds(),
		BestMove:     res.bestMove,
	}
}

func (s *DfpnSolver) evalTerminalOrTB(b *Board, legal *MoveList) (uint32, uint32, bool) {
	switch ClassifyTerminal(b, legal, s.Geo, &s.Var) {
	case TermCheckmateWhiteWins:
		if s.Protagonist == White {
			return 0, INF, true
		}
		return INF, 0, true
	case TermCheckmateBlackWins:
		if s.Protagonist == Black {
			return 0, INF, true
		}
		return INF, 0, true
	case TermStalemate, TermInsufficientMaterial, TermFiftyMoveDraw:
		if s.Claim.IsWinClaim() {
			return INF, 0, true
		}
		return 0, INF, true
	}

	if entry, ok := probeAnyTB(b, s.TB, s.TB8); ok {
		s.TbHits++
		proTurn := b.Side == s.Protagonist
		if s.Claim.IsWinClaim() {
			proWins := (proTurn && entry.Wdl == TbWin) || (!proTurn && entry.Wdl == TbLoss)
			if proWins {
				if b.Halfmove+uint16(entry.Dtm) < s.Var.FiftyMoveLimit {
					return 0, INF, true
				}
			} else {
				return INF, 0, true
			}
		} else {
			proSafe := (proTurn && (entry.Wdl == TbWin || entry.Wdl == TbDraw)) ||
				(!proTurn && (entry.Wdl == TbLoss || entry.Wdl == TbDraw))
			if proSafe {
				return 0, INF, true
			} else if b.Halfmove+uint16(entry.Dtm) < s.Var.FiftyMoveLimit {
				return INF, 0, true
			}
		}
	}

	if !s.Claim.IsWinClaim() && s.UseFortress {
		if _, ok := ProveAbstractFortress(b, s.Protagonist, s.Geo, &s.Var); ok {
			s.FortressHits++
			return 0, INF, true
		}
	}
	if !s.Claim.IsWinClaim() && s.UseHybridFortress {
		if s.HybridCache == nil {
			s.HybridCache = NewHybridOracleCache()
		}
		if _, ok := s.HybridCache.Check(b, s.Protagonist, s.Geo, &s.Var); ok {
			s.FortressHits++
			return 0, INF, true
		}
	}
	return 0, 0, false
}

func pieceVal(p Piece) int32 {
	switch p {
	case PiecePawn:
		return 100
	case PieceKnight:
		return 300
	case PieceBishop:
		return 320
	case PieceRook:
		return 500
	case PieceQueen:
		return 900
	case PieceKing:
		return 10000
	default:
		return 0
	}
}

// Fast static evaluation from `protagonist`'s perspective (centipawns) to guide df-pn (pn, dn) initialization!
// Soundness note: heuristics ONLY affect initial finite (pn, dn) >= 1 and NEVER affect exact 0/INF proofs!
func (s *DfpnSolver) evalProtagonist(b *Board) int32 {
	pro := s.Protagonist
	opp := pro.Flip()
	var score int32
	score += int32(bits.OnesCount64(b.PieceBB(pro, PiecePawn))-bits.OnesCount64(b.PieceBB(opp, PiecePawn))) * 100
	score += int32(bits.OnesCount64(b.PieceBB(pro, PieceKnight))-bits.OnesCount64(b.PieceBB(opp, PieceKnight))) * 300
	score += int32(bits.OnesCount64(b.PieceBB(pro, PieceBishop))-bits.OnesCount64(b.PieceBB(opp, PieceBishop))) * 320
	score += int32(bits.OnesCount64(b.PieceBB(pro, PieceRook))-bits.OnesCount64(b.PieceBB(opp, PieceRook))) * 500
	score += int32(bits.OnesCount64(b.PieceBB(pro, PieceQueen))-bits.OnesCount64(b.PieceBB(opp, PieceQueen))) * 900

	// Pawn advancement bonus (huge signal in endgames toward promotion / tablebase entry!)
	h := int32(s.Geo.Height)
	for bb := b.PieceBB(pro, PiecePawn); bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		r := int32(s.Geo.RankOf(sq))
		adv := r
		if pro == Black {
			adv = h - 1 - r
		}
		score += adv * adv * 6
	}
	for bb := b.PieceBB(opp, PiecePawn); bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		r := int32(s.Geo.RankOf(sq))
		adv := r
		if opp == Black {
			adv = h - 1 - r
		}
		score -= adv * adv * 6
	}
	return score
}

// satAdd sums finite proof/disproof numbers, preserving INF exclusively for proven/disproven states!
func satAdd(a, b uint32) uint32 {
	if a >= INF || b >= INF {
		return INF
	}
	if a >= MAX_FINITE || b >= MAX_FINITE-a {
		return MAX_FINITE
	}
	return a + b
}

// satAddThresh computes child thresholds, allowing up to INF so MAX_FINITE + 1 = INF > MAX_FINITE!
func satAddThresh(a, b uint32) uint32 {
	if a >= INF || b >= INF-a {
		return INF
	}
	return a + b
}

func (s *DfpnSolver) pathIndex(key PositionKey) int {
	for i := len(s.path) - 1; i >= 0; i-- {
		if s.path[i] == key {
			return i
		}
	}
	return -1
}

func (s *DfpnSolver) mid(b *Board, thPn, thDn uint32, depth uint16) midResult {
	if s.aborted || s.Nodes >= s.MaxNodes {
		s.aborted = true
		return midResult{pn: 1, dn: 1, minCycleDepth: noCycle}
	}
	if int(depth) >= maxDfpnDepth-1 {
		s.Nodes++
		return midResult{pn: thPn, dn: thDn, minCycleDepth: noCycle}
	}
	if (s.Nodes&2047) == 0 && ((s.ExternalCancel != nil && s.ExternalCancel.Load()) || (s.RootCancel != nil && s.RootCancel.Load())) {
		s.aborted = true
		return midResult{pn: 1, dn: 1, minCycleDepth: noCycle}
	}

	key := b.Key()
	if anc := s.pathIndex(key); anc >= 0 {
		if s.Claim.IsWinClaim() {
			return midResult{pn: INF, dn: 0, minCycleDepth: uint16(anc)}
		}
		return midResult{pn: 0, dn: INF, minCycleDepth: uint16(anc)}
	}

	ttBest := MoveNone
	if e, ok := s.TT.probe(b.Hash); ok {
		s.TtHits++
		ttBest = e.bestMove
		if e.pn >= thPn || e.dn >= thDn || e.pn == 0 || e.dn == 0 {
			return midResult{pn: e.pn, dn: e.dn, minCycleDepth: noCycle, bestMove: e.bestMove}
		}
	}

	s.Nodes++
	nodesBefore := s.Nodes

	fr := &s.frames[depth]
	GenerateLegalMoves(b, s.Geo, &s.Var, &fr.moves)
	if pn, dn, done := s.evalTerminalOrTB(b, &fr.moves); done {
		if b.Halfmove < s.Var.FiftyMoveLimit {
			s.TT.store(b.Hash, pn, dn, 1, MoveNone)
			return midResult{pn: pn, dn: dn, minCycleDepth: noCycle}
		}
		// Never allow a 50-move-clock-dependent terminal result to pollute TT at ancestor nodes!
		return midResult{pn: pn, dn: dn, minCycleDepth: 0}
	}

	nMoves := fr.moves.Len
	isOr := b.Side == s.Protagonist

	// Single MakeMove per legal move + tactical/TT ordering (zero redundant MakeMove!)
	for i := 0; i < nMoves; i++ {
		mv := fr.moves.Moves[i]
		next := MakeMove(b, mv, s.Geo, &s.Var)
		fr.childBoards[i] = next
		var sc int32
		if mv == ttBest {
			sc += 10000
		}
		if mv.IsPromotion() {
			sc += 2500 + pieceVal(mv.PromoPiece())
		}
		if mv.IsCapture() {
			victim := pieceVal(b.PieceTypeAt(mv.To()))
			if victim == 0 {
				victim = 100
			}
			attacker := pieceVal(b.PieceTypeAt(mv.From()))
			sc += 1200 + victim*4 - attacker
		}
		if next.InCheck(next.Side, s.Geo) {
			sc += 700
		}
		fr.scores[i] = sc
	}
	// Insertion sort moves + childBoards together
	for i := 1; i < nMoves; i++ {
		mv := fr.moves.Moves[i]
		cb := fr.childBoards[i]
		sc := fr.scores[i]
		j := i
		for j > 0 && fr.scores[j-1] < sc {
			fr.moves.Moves[j] = fr.moves.Moves[j-1]
			fr.childBoards[j] = fr.childBoards[j-1]
			fr.scores[j] = fr.scores[j-1]
			j--
		}
		fr.moves.Moves[j] = mv
		fr.childBoards[j] = cb
		fr.scores[j] = sc
	}

	s.path = append(s.path, key)

	parentEval := s.evalProtagonist(b)
	for i := 0; i < nMoves; i++ {
		next := &fr.childBoards[i]
		nkey := next.Key()

		if anc := s.pathIndex(nkey); anc >= 0 {
			if s.Claim.IsWinClaim() {
				fr.childPn[i], fr.childDn[i], fr.childCyc[i] = INF, 0, uint16(anc)
			} else {
				fr.childPn[i], fr.childDn[i], fr.childCyc[i] = 0, INF, uint16(anc)
			}
		} else if e, ok := s.TT.probe(next.Hash); ok {
			s.TtHits++
			fr.childPn[i], fr.childDn[i], fr.childCyc[i] = e.pn, e.dn, noCycle
		} else if entry, ok := probeAnyTB(next, s.TB, s.TB8); ok {
			// Fast O(1) TB hit WITHOUT generating child's legal moves!
			s.TbHits++
			proTurn := next.Side == s.Protagonist
			if s.Claim.IsWinClaim() {
				proWins := (proTurn && entry.Wdl == TbWin) || (!proTurn && entry.Wdl == TbLoss)
				if proWins && next.Halfmove+uint16(entry.Dtm) < s.Var.FiftyMoveLimit {
					fr.childPn[i], fr.childDn[i], fr.childCyc[i] = 0, INF, noCycle
				} else if !proWins {
					fr.childPn[i], fr.childDn[i], fr.childCyc[i] = INF, 0, noCycle
				} else {
					fr.childPn[i], fr.childDn[i], fr.childCyc[i] = 1, 1, noCycle
				}
			} else {
				proSafe := (proTurn && (entry.Wdl == TbWin || entry.Wdl == TbDraw)) ||
					(!proTurn && (entry.Wdl == TbLoss || entry.Wdl == TbDraw))
				if proSafe {
					fr.childPn[i], fr.childDn[i], fr.childCyc[i] = 0, INF, noCycle
				} else if next.Halfmove+uint16(entry.Dtm) < s.Var.FiftyMoveLimit {
					fr.childPn[i], fr.childDn[i], fr.childCyc[i] = INF, 0, noCycle
				} else {
					fr.childPn[i], fr.childDn[i], fr.childCyc[i] = 1, 1, noCycle
				}
			}
		} else if !s.Claim.IsWinClaim() && s.UseFortress {
			if _, ok := ProveAbstractFortress(next, s.Protagonist, s.Geo, &s.Var); ok {
				s.FortressHits++
				fr.childPn[i], fr.childDn[i], fr.childCyc[i] = 0, INF, noCycle
			} else {
				fr.childPn[i], fr.childDn[i], fr.childCyc[i] = s.heuristicInit(next, isOr, parentEval, fr.scores[i], depth)
			}
		} else {
			// Fast heuristic (pn, dn) initialization (with shallow Alpha-Beta+TB guide when enabled!)
			fr.childPn[i], fr.childDn[i], fr.childCyc[i] = s.heuristicInit(next, isOr, parentEval, fr.scores[i], depth)
		}
	}

	var bestMove Move
	var finalPn, finalDn uint32
	minCycleDepth := noCycle

	for {
		if isOr {
			bestI := 0
			pn1, pn2 := INF, INF
			var sumDn uint32
			for i := 0; i < nMoves; i++ {
				p, d := fr.childPn[i], fr.childDn[i]
				sumDn = satAdd(sumDn, d)
				if p < pn1 {
					pn2 = pn1
					pn1 = p
					bestI = i
				} else if p < pn2 {
					pn2 = p
				}
			}
			bestMove = fr.moves.Moves[bestI]
			if pn1 == 0 {
				finalPn, finalDn = 0, INF
				minCycleDepth = fr.childCyc[bestI]
				break
			}
			if sumDn == 0 || pn1 >= thPn || sumDn >= thDn || s.aborted || s.Nodes >= s.MaxNodes {
				finalPn, finalDn = pn1, sumDn
				if sumDn == 0 {
					for i := 0; i < nMoves; i++ {
						if fr.childCyc[i] < minCycleDepth {
							minCycleDepth = fr.childCyc[i]
						}
					}
				}
				break
			}
			eps := pn2 / 8
			if eps < 1 {
				eps = 1
			}
			nextThPn := thPn
			if cand := satAddThresh(pn2, eps); cand < nextThPn {
				nextThPn = cand
			}
			remDn := uint32(0)
			if thDn > sumDn {
				remDn = thDn - sumDn
			}
			nextThDn := satAddThresh(remDn, fr.childDn[bestI])

			prevNodes := s.Nodes
			prevPn, prevDn := fr.childPn[bestI], fr.childDn[bestI]
			childBoard := fr.childBoards[bestI]
			res := s.mid(&childBoard, nextThPn, nextThDn, depth+1)
			fr = &s.frames[depth]
			fr.childPn[bestI], fr.childDn[bestI], fr.childCyc[bestI] = res.pn, res.dn, res.minCycleDepth
			if s.Nodes == prevNodes && res.pn == prevPn && res.dn == prevDn {
				// Safeguard against rare TT-hash collision spin
				s.Nodes++
				finalPn, finalDn = pn1, sumDn
				break
			}
		} else {
			bestI := 0
			dn1, dn2 := INF, INF
			var sumPn uint32
			for i := 0; i < nMoves; i++ {
				p, d := fr.childPn[i], fr.childDn[i]
				sumPn = satAdd(sumPn, p)
				if d < dn1 {
					dn2 = dn1
					dn1 = d
					bestI = i
				} else if d < dn2 {
					dn2 = d
				}
			}
			bestMove = fr.moves.Moves[bestI]
			if dn1 == 0 {
				finalPn, finalDn = INF, 0
				minCycleDepth = fr.childCyc[bestI]
				break
			}
			if sumPn == 0 || sumPn >= thPn || dn1 >= thDn || s.aborted || s.Nodes >= s.MaxNodes {
				finalPn, finalDn = sumPn, dn1
				if sumPn == 0 {
					for i := 0; i < nMoves; i++ {
						if fr.childCyc[i] < minCycleDepth {
							minCycleDepth = fr.childCyc[i]
						}
					}
				}
				break
			}
			eps := dn2 / 8
			if eps < 1 {
				eps = 1
			}
			remPn := uint32(0)
			if thPn > sumPn {
				remPn = thPn - sumPn
			}
			nextThPn := satAddThresh(remPn, fr.childPn[bestI])
			nextThDn := thDn
			if cand := satAddThresh(dn2, eps); cand < nextThDn {
				nextThDn = cand
			}

			prevNodes := s.Nodes
			prevPn, prevDn := fr.childPn[bestI], fr.childDn[bestI]
			childBoard := fr.childBoards[bestI]
			res := s.mid(&childBoard, nextThPn, nextThDn, depth+1)
			fr = &s.frames[depth]
			fr.childPn[bestI], fr.childDn[bestI], fr.childCyc[bestI] = res.pn, res.dn, res.minCycleDepth
			if s.Nodes == prevNodes && res.pn == prevPn && res.dn == prevDn {
				s.Nodes++
				finalPn, finalDn = sumPn, dn1
				break
			}
		}
	}

	s.path = s.path[:len(s.path)-1]

	closedCycle := minCycleDepth
	if closedCycle >= depth {
		closedCycle = noCycle
	}
	work := s.Nodes - nodesBefore
	if work > 0xFFFFFFFF {
		work = 0xFFFFFFFF
	}
	if !s.aborted && closedCycle == noCycle && b.Halfmove < s.Var.FiftyMoveLimit {
		s.TT.store(b.Hash, finalPn, finalDn, uint32(work), bestMove)
	}
	return midResult{pn: finalPn, dn: finalDn, minCycleDepth: closedCycle, bestMove: bestMove}
}

// heuristicInit computes fast O(1) bitboard-popcount finite (pn, dn) >= 1 so df-pn prioritizes
// forcing checks/captures/winning trades at full speed without quiescence overhead!
func (s *DfpnSolver) heuristicInit(child *Board, parentIsOr bool, parentEval, moveScore int32, _ uint16) (uint32, uint32, uint16) {
	ce := s.evalProtagonist(child)
	if parentIsOr {
		pn := uint32(2)
		if moveScore >= 700 || ce > parentEval+50 {
			pn = 1
		} else if ce < parentEval-250 {
			pn = 8
		}
		return pn, 1, noCycle
	}
	dn := uint32(2)
	if moveScore >= 700 || ce < parentEval-50 {
		dn = 1
	} else if ce > parentEval+250 {
		dn = 8
	}
	return 1, dn, noCycle
}

func (s *DfpnSolver) ExtractCertificate(root *Board) (*ProofCertificate, error) {
	strategy := make(map[PositionKey]StrategyEntry)
	visited := make(map[PositionKey]struct{})
	active := make([]PositionKey, 0, 128)

	if err := s.extractRec(root, strategy, visited, &active); err != nil {
		return nil, err
	}
	return &ProofCertificate{
		VariantName: s.Var.Name,
		RootFEN:     root.ToFEN(s.Geo, true),
		Claim:       s.Claim,
		Strategy:    strategy,
	}, nil
}

func (s *DfpnSolver) extractRec(
	b *Board,
	strategy map[PositionKey]StrategyEntry,
	visited map[PositionKey]struct{},
	active *[]PositionKey,
) error {
	key := b.Key()
	if _, ok := visited[key]; ok {
		return nil
	}
	for _, k := range *active {
		if k == key {
			if s.Claim.IsWinClaim() {
				return fmt.Errorf("cycle encountered during WIN extraction at %s", b.ToFEN(s.Geo, false))
			}
			return nil
		}
	}

	var legal MoveList
	GenerateLegalMoves(b, s.Geo, &s.Var, &legal)
	if pn, _, done := s.evalTerminalOrTB(b, &legal); done {
		if pn == 0 {
			visited[key] = struct{}{}
			return nil
		}
		return fmt.Errorf("disproven leaf during extraction at %s", b.ToFEN(s.Geo, false))
	}

	*active = append(*active, key)

	if b.Side == s.Protagonist {
		chosen := MoveNone
		inActive := func(k PositionKey) bool {
			for _, ak := range *active {
				if ak == k {
					return true
				}
			}
			return false
		}

		if e, ok := s.TT.probe(b.Hash); ok && e.pn == 0 && e.bestMove != MoveNone && legal.Contains(e.bestMove) {
			next := MakeMove(b, e.bestMove, s.Geo, &s.Var)
			if !s.Claim.IsWinClaim() || !inActive(next.Key()) {
				chosen = e.bestMove
			}
		}

		if chosen == MoveNone {
			var cl MoveList
			for i := 0; i < legal.Len; i++ {
				mv := legal.Moves[i]
				next := MakeMove(b, mv, s.Geo, &s.Var)
				if s.Claim.IsWinClaim() && inActive(next.Key()) {
					continue
				}
				GenerateLegalMoves(&next, s.Geo, &s.Var, &cl)
				if tpn, _, done := s.evalTerminalOrTB(&next, &cl); done && tpn == 0 {
					chosen = mv
					break
				}
				if e, ok := s.TT.probe(next.Hash); ok && e.pn == 0 {
					chosen = mv
					break
				}
			}
		}

		if chosen == MoveNone {
			s.aborted = false
			s.path = append(s.path[:0], (*active)[:len(*active)-1]...)
			res := s.mid(b, INF, INF, uint16(len(*active)-1))
			if res.pn == 0 && res.bestMove != MoveNone && legal.Contains(res.bestMove) {
				chosen = res.bestMove
			}
		}

		if chosen == MoveNone {
			return fmt.Errorf("failed to recover proven move at %s", b.ToFEN(s.Geo, false))
		}
		strategy[key] = StrategyEntry{FEN: b.ToFEN(s.Geo, false), Move: chosen}
		next := MakeMove(b, chosen, s.Geo, &s.Var)
		if err := s.extractRec(&next, strategy, visited, active); err != nil {
			return err
		}
	} else {
		for i := 0; i < legal.Len; i++ {
			next := MakeMove(b, legal.Moves[i], s.Geo, &s.Var)
			if err := s.extractRec(&next, strategy, visited, active); err != nil {
				return err
			}
		}
	}

	*active = (*active)[:len(*active)-1]
	visited[key] = struct{}{}
	return nil
}

// MateFinder finds the exact shortest forced checkmate (minimal DTM in plies).
type mateTTKey struct {
	key   PositionKey
	plies uint8
}

type mateTTVal struct {
	won  bool
	move Move
}

type MateFinder struct {
	Var      Variant
	Geo      *Geometry
	Attacker Color
	Nodes    uint64
	tt       map[mateTTKey]mateTTVal
}

type MateResult struct {
	Found       bool
	DtmPlies    uint8
	Nodes       uint64
	ElapsedSecs float64
	PV          []Move
}

func NewMateFinder(v Variant, g *Geometry, attacker Color) *MateFinder {
	return &MateFinder{
		Var:      v,
		Geo:      g,
		Attacker: attacker,
		tt:       make(map[mateTTKey]mateTTVal),
	}
}

func (mf *MateFinder) FindShortestMate(root *Board, maxPlies uint8) MateResult {
	t0 := time.Now()
	mf.Nodes = 0
	clear(mf.tt)

	startPly := uint8(1)
	if root.Side != mf.Attacker {
		startPly = 2
	}
	for ply := startPly; ply <= maxPlies; ply += 2 {
		if mf.canMateWithin(root, ply) {
			pv := mf.extractPV(root, ply)
			return MateResult{
				Found:       true,
				DtmPlies:    ply,
				Nodes:       mf.Nodes,
				ElapsedSecs: time.Since(t0).Seconds(),
				PV:          pv,
			}
		}
	}
	return MateResult{Found: false, Nodes: mf.Nodes, ElapsedSecs: time.Since(t0).Seconds()}
}

func (mf *MateFinder) canMateWithin(b *Board, pliesLeft uint8) bool {
	mf.Nodes++
	tk := mateTTKey{key: b.Key(), plies: pliesLeft}
	if v, ok := mf.tt[tk]; ok {
		return v.won
	}

	var moves MoveList
	GenerateLegalMoves(b, mf.Geo, &mf.Var, &moves)
	if moves.Len == 0 {
		won := b.InCheck(b.Side, mf.Geo) && b.Side != mf.Attacker
		mf.tt[tk] = mateTTVal{won: won}
		return won
	}
	if pliesLeft == 0 || b.IsInsufficientMaterial() || b.Halfmove >= mf.Var.FiftyMoveLimit {
		mf.tt[tk] = mateTTVal{won: false}
		return false
	}

	isAtt := b.Side == mf.Attacker
	if isAtt && moves.Len > 1 {
		slice := moves.Moves[:moves.Len]
		type scored struct {
			mv  Move
			pri int
		}
		arr := make([]scored, moves.Len)
		for i, mv := range slice {
			next := MakeMove(b, mv, mf.Geo, &mf.Var)
			pri := 0
			if !next.InCheck(next.Side, mf.Geo) {
				pri += 2
			}
			if !mv.IsCapture() && !mv.IsPromotion() {
				pri += 1
			}
			arr[i] = scored{mv: mv, pri: pri}
		}
		sort.Slice(arr, func(i, j int) bool { return arr[i].pri < arr[j].pri })
		for i, a := range arr {
			slice[i] = a.mv
		}
	}

	if isAtt {
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			next := MakeMove(b, mv, mf.Geo, &mf.Var)
			if mf.canMateWithin(&next, pliesLeft-1) {
				mf.tt[tk] = mateTTVal{won: true, move: mv}
				return true
			}
		}
		mf.tt[tk] = mateTTVal{won: false}
		return false
	}

	for i := 0; i < moves.Len; i++ {
		mv := moves.Moves[i]
		next := MakeMove(b, mv, mf.Geo, &mf.Var)
		if !mf.canMateWithin(&next, pliesLeft-1) {
			mf.tt[tk] = mateTTVal{won: false, move: mv}
			return false
		}
	}
	mf.tt[tk] = mateTTVal{won: true}
	return true
}

func (mf *MateFinder) extractPV(root *Board, dtm uint8) []Move {
	var pv []Move
	cur := *root
	rem := dtm
	var moves MoveList
	for rem > 0 {
		GenerateLegalMoves(&cur, mf.Geo, &mf.Var, &moves)
		if moves.Len == 0 {
			break
		}
		if cur.Side == mf.Attacker {
			v, ok := mf.tt[mateTTKey{key: cur.Key(), plies: rem}]
			if !ok || v.move == MoveNone {
				break
			}
			pv = append(pv, v.move)
			cur = MakeMove(&cur, v.move, mf.Geo, &mf.Var)
			rem--
		} else {
			bestDef := moves.Moves[0]
			for i := 0; i < moves.Len; i++ {
				mv := moves.Moves[i]
				next := MakeMove(&cur, mv, mf.Geo, &mf.Var)
				if rem <= 2 || !mf.canMateWithin(&next, rem-3) {
					bestDef = mv
					break
				}
			}
			pv = append(pv, bestDef)
			cur = MakeMove(&cur, bestDef, mf.Geo, &mf.Var)
			rem--
		}
	}
	return pv
}

func (mf *MateFinder) ExtractCertificate(root *Board, dtm uint8) (*ProofCertificate, error) {
	claim := ClaimWhiteWins
	if mf.Attacker == Black {
		claim = ClaimBlackWins
	}
	strategy := make(map[PositionKey]StrategyEntry)
	bestRem := make(map[PositionKey]uint8)
	if err := mf.extractCertRec(root, dtm, strategy, bestRem); err != nil {
		return nil, err
	}
	return &ProofCertificate{
		VariantName: mf.Var.Name,
		RootFEN:     root.ToFEN(mf.Geo, true),
		Claim:       claim,
		Strategy:    strategy,
	}, nil
}

func (mf *MateFinder) extractCertRec(b *Board, pliesLeft uint8, strategy map[PositionKey]StrategyEntry, bestRem map[PositionKey]uint8) error {
	key := b.Key()
	if prev, ok := bestRem[key]; ok && prev <= pliesLeft {
		return nil
	}
	var legal MoveList
	GenerateLegalMoves(b, mf.Geo, &mf.Var, &legal)
	if legal.Len == 0 {
		if b.InCheck(b.Side, mf.Geo) && b.Side != mf.Attacker {
			bestRem[key] = 0
			return nil
		}
		return fmt.Errorf("unexpected non-mate leaf in mate certificate")
	}

	if b.Side == mf.Attacker {
		chosen := MoveNone
		var tight uint8
		for t := uint8(1); t <= pliesLeft; t += 2 {
			if mf.canMateWithin(b, t) {
				if v, ok := mf.tt[mateTTKey{key: key, plies: t}]; ok && v.move != MoveNone {
					chosen = v.move
					tight = t
					break
				}
			}
		}
		if chosen == MoveNone {
			return fmt.Errorf("missing winning move at %s", b.ToFEN(mf.Geo, false))
		}
		bestRem[key] = tight
		strategy[key] = StrategyEntry{FEN: b.ToFEN(mf.Geo, false), Move: chosen}
		next := MakeMove(b, chosen, mf.Geo, &mf.Var)
		return mf.extractCertRec(&next, tight-1, strategy, bestRem)
	}

	bestRem[key] = pliesLeft
	for i := 0; i < legal.Len; i++ {
		next := MakeMove(b, legal.Moves[i], mf.Geo, &mf.Var)
		if err := mf.extractCertRec(&next, pliesLeft-1, strategy, bestRem); err != nil {
			return err
		}
	}
	return nil
}
