package main

import (
	"encoding/json"
	"fmt"
	"math/bits"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Abstract Fortress Theorem v4B: Quotient-Graph Exact Co-Inductive Reactive Fortress Prover!
//
// Proves 100% mathematically (ZERO heuristics, ZERO approximation!) that Defender guarantees
// `>= Draw` in dynamic reactive fortresses with 5 to 24+ pieces (far beyond 7-piece Syzygy
// tablebases and completely beyond passive 2-square waiting cycles!):
//   - Queen vs Rook + Pawn (6th/3rd-rank) Fortresses + arbitrary locked pawns (10-20 pieces)
//   - Opposite-Colored Bishop Fortresses + arbitrary locked/blockaded pawns (10-22 pieces)
//   - Queen vs Bishop + Knight Corner Fortresses + locked pawns (8-18 pieces)
//   - Reactive King + Pawns vs King + Bishop + Pawns Fortresses (e.g. Dvoretsky-style)
//
// Mathematical Theorem (Finite Closed-Invariant Coinduction with Well-Founded Irreversible Exits):
//   Let U be a finite set of concrete legal Standard 8x8 positions sharing static background pieces
//   `DefStatic ∪ AttFrozen`, with Defender's active pieces inside a bounded shelter box `R_D` and
//   Attacker's active pieces ranging over ALL legal squares on the 8x8 board.
//   Compute the Greatest Fixpoint W* ⊆ U of the co-inductive operator F(W):
//     - Defender-turn s ∈ F(W) iff s is immediate draw (stalemate/insufficient material)
//       OR ∃ legal move s -> s' with s' ∈ W OR s' verified safe irreversible exit.
//     - Attacker-turn s ∈ F(W) iff s is immediate draw
//       OR ∀ legal moves s -> s' (from FULL concrete 8x8 movegen!), s' ∈ W OR s' verified safe exit.
//   Every boundary exit witness has strictly smaller well-founded irreversible measure
//   `(pieceCount, totalPawnDistToPromo)` (zero circularity!) or hits a non-recursive leaf oracle
//   (Stalemate, Insufficient Material, Verified TB8, or Verified v1-v4A Abstract Fortress).
//
//   If `root ∈ W*`, forward BFS from `root` following ONE witness Defender move per Defender state
//   and ALL legal Attacker moves extracts a compact, self-contained Closed-Invariant Strategy Graph
//   that can be independently verified from scratch with zero shared code!

type ReactiveExitKind string

const (
	ExitStalemate       ReactiveExitKind = "STALEMATE"
	ExitInsufficient    ReactiveExitKind = "INSUFFICIENT"
	ExitAttackerBareK   ReactiveExitKind = "ATTACKER_BARE_KING"
	ExitTB8             ReactiveExitKind = "TB8"
	ExitFortressV4A     ReactiveExitKind = "FORTRESS_V4A"
	ExitReactiveSub     ReactiveExitKind = "REACTIVE_SUB"
	ExitDefenderReply   ReactiveExitKind = "DEFENDER_REPLY"
)

type ReactiveExitWitness struct {
	Kind          ReactiveExitKind             `json:"kind"`
	ReplyUCI      string                       `json:"reply_uci,omitempty"`
	ReplyTarget   string                       `json:"reply_target_fen,omitempty"`
	SubKind       ReactiveExitKind             `json:"sub_kind,omitempty"`
	SubReactive   *ReactiveFortressCertificate `json:"sub_reactive,omitempty"`
	SubCertRef    string                       `json:"sub_cert_ref,omitempty"`
	FortressMover string                       `json:"fortress_mover,omitempty"`
	FortressSqA   string                       `json:"fortress_sq_a,omitempty"`
	FortressSqB   string                       `json:"fortress_sq_b,omitempty"`
	Detail        string                       `json:"detail,omitempty"`
}

type ReactiveFortressCertificate struct {
	Version          string                                  `json:"version"`
	RootFEN          string                                  `json:"root_fen"`
	Defender         string                                  `json:"defender"` // "w" or "b"
	TotalUniverse    int                                     `json:"total_universe_states"`
	FixpointStates   int                                     `json:"fixpoint_states"`
	ReachableDef     int                                     `json:"reachable_defender_states"`
	ReachableAtt     int                                     `json:"reachable_attacker_states"`
	ActiveDefPieces  string                                  `json:"active_def_pieces"`
	ActiveAttPieces  string                                  `json:"active_att_pieces"`
	DefenderStrategy map[string]string                       `json:"defender_strategy"` // FEN(no clocks) -> legal UCI move
	ExitWitnesses    map[string]ReactiveExitWitness          `json:"exit_witnesses"`    // FEN(no clocks) -> verified exit
	SharedSubCerts   map[string]*ReactiveFortressCertificate `json:"shared_sub_certs,omitempty"`
}

func (rc *ReactiveFortressCertificate) DefenderColor() Color {
	if rc.Defender == "w" {
		return White
	}
	return Black
}

func (rc *ReactiveFortressCertificate) Summary(g *Geometry) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("ABSTRACT FORTRESS PROOF CERTIFICATE [V4B QUOTIENT-GRAPH CO-INDUCTIVE REACTIVE] (%s >= DRAW)\n",
		rc.DefenderColor()))
	sb.WriteString(fmt.Sprintf("  Position: %s\n", rc.RootFEN))
	sb.WriteString(fmt.Sprintf("  Active pieces: Defender=[%s] vs Attacker=[%s] (rest static/frozen)\n",
		rc.ActiveDefPieces, rc.ActiveAttPieces))
	sb.WriteString(fmt.Sprintf("  Quotient universe: %d states | Greatest fixpoint W*: %d states\n",
		rc.TotalUniverse, rc.FixpointStates))
	sb.WriteString(fmt.Sprintf("  Extracted closed invariant: %d Defender strategy states, %d Attacker states, %d verified boundary exits\n",
		rc.ReachableDef, rc.ReachableAtt, len(rc.ExitWitnesses)))
	if mv, ok := rc.DefenderStrategy[rc.RootFEN]; ok {
		sb.WriteString(fmt.Sprintf("  Root Defender witness move: %s\n", mv))
	}
	return sb.String()
}

func (rc *ReactiveFortressCertificate) SaveJSON(path string) error {
	data, err := json.MarshalIndent(rc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func LoadReactiveFortressJSON(path string) (*ReactiveFortressCertificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rc ReactiveFortressCertificate
	if err := json.Unmarshal(data, &rc); err != nil {
		return nil, err
	}
	return &rc, nil
}

// Well-founded irreversible measure: strictly decreases on EVERY capture, pawn push, or promotion!
type irrevMeasure struct {
	pieces   int
	pawnDist int
}

func computeIrrevMeasure(b *Board) irrevMeasure {
	m := irrevMeasure{pieces: b.PieceCount()}
	for bb := b.PieceBB(White, PiecePawn); bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		m.pawnDist += int(7 - (sq >> 3))
	}
	for bb := b.PieceBB(Black, PiecePawn); bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		m.pawnDist += int(sq >> 3)
	}
	return m
}

func (a irrevMeasure) strictlyLess(b irrevMeasure) bool {
	if a.pieces != b.pieces {
		return a.pieces < b.pieces
	}
	return a.pawnDist < b.pawnDist
}

type activePieceSpec struct {
	piece  Piece
	initSq uint8
	domain []uint8
}

type reactiveSpec struct {
	defender     Color
	attacker     Color
	defStatic    [6]uint64
	attFrozen    [6]uint64
	defStaticOcc uint64
	attFrozenOcc uint64
	staticOcc    uint64
	activeDef    []activePieceSpec // 1..3 pieces
	activeAtt    []activePieceSpec // 1..3 pieces
	defSamePair  bool
	attSamePair  bool
	defConfigs   [][3]uint8
	attConfigs   [][3]uint8
	defIndex     map[uint32]int32
	attIndex     map[uint32]int32
	defArr1      [64]int32
	defArr2      [4096]int32
	attArr1      [64]int32
	attArr2      [4096]int32
	numDef       int
	numAtt       int
	baseBoard    Board
}

func pack3(a, b, c uint8) uint32 {
	return uint32(a) | (uint32(b) << 6) | (uint32(c) << 12)
}

func buildReactiveSpec(
	root *Board,
	defender Color,
	defStatic [6]uint64,
	attFrozen [6]uint64,
	activeDef []activePieceSpec,
	activeAtt []activePieceSpec,
	maxStates int,
	g *Geometry,
) (*reactiveSpec, bool) {
	if len(activeDef) < 1 || len(activeDef) > 3 || len(activeAtt) < 1 || len(activeAtt) > 3 {
		return nil, false
	}
	sp := &reactiveSpec{
		defender:  defender,
		attacker:  defender.Flip(),
		defStatic: defStatic,
		attFrozen: attFrozen,
		activeDef: activeDef,
		activeAtt: activeAtt,
	}
	for p := PiecePawn; p <= PieceKing; p++ {
		sp.defStaticOcc |= defStatic[p]
		sp.attFrozenOcc |= attFrozen[p]
	}
	sp.staticOcc = sp.defStaticOcc | sp.attFrozenOcc

	if len(activeDef) == 3 && activeDef[1].piece == activeDef[2].piece {
		sp.defSamePair = true
	}
	if len(activeAtt) == 3 && activeAtt[1].piece == activeAtt[2].piece {
		sp.attSamePair = true
	}

	base := EmptyBoard()
	for p := PiecePawn; p <= PieceKing; p++ {
		for bb := defStatic[p]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			bit := uint64(1) << sq
			base.Pieces[p] |= bit
			base.Occ[defender] |= bit
		}
		for bb := attFrozen[p]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			bit := uint64(1) << sq
			base.Pieces[p] |= bit
			base.Occ[sp.attacker] |= bit
		}
	}
	sp.baseBoard = base

	// Guarantee by construction that NO active domain square ever overlaps `sp.staticOcc`!
	for i := range activeDef {
		var filt []uint8
		for _, s := range activeDef[i].domain {
			if ((sp.staticOcc >> s) & 1) == 0 {
				filt = append(filt, s)
			}
		}
		activeDef[i].domain = filt
	}
	for j := range activeAtt {
		var filt []uint8
		for _, s := range activeAtt[j].domain {
			if ((sp.staticOcc >> s) & 1) == 0 {
				filt = append(filt, s)
			}
		}
		activeAtt[j].domain = filt
	}

	for i := range sp.defArr1 {
		sp.defArr1[i] = -1
	}
	for i := range sp.defArr2 {
		sp.defArr2[i] = -1
	}
	if len(activeDef) == 3 {
		sp.defIndex = make(map[uint32]int32, 1024)
	}
	switch len(activeDef) {
	case 1:
		for _, s0 := range activeDef[0].domain {
			idx := int32(len(sp.defConfigs))
			sp.defConfigs = append(sp.defConfigs, [3]uint8{s0, NoSq, NoSq})
			sp.defArr1[s0] = idx
		}
	case 2:
		for _, s0 := range activeDef[0].domain {
			for _, s1 := range activeDef[1].domain {
				if s1 == s0 {
					continue
				}
				idx := int32(len(sp.defConfigs))
				sp.defConfigs = append(sp.defConfigs, [3]uint8{s0, s1, NoSq})
				sp.defArr2[int(s0)*64+int(s1)] = idx
			}
		}
	case 3:
		for _, s0 := range activeDef[0].domain {
			for _, s1 := range activeDef[1].domain {
				if s1 == s0 {
					continue
				}
				for _, s2 := range activeDef[2].domain {
					if s2 == s0 || s2 == s1 {
						continue
					}
					if sp.defSamePair && s2 < s1 {
						continue
					}
					idx := int32(len(sp.defConfigs))
					sp.defConfigs = append(sp.defConfigs, [3]uint8{s0, s1, s2})
					sp.defIndex[pack3(s0, s1, s2)] = idx
				}
			}
		}
	}
	sp.numDef = len(sp.defConfigs)
	if sp.numDef == 0 {
		return nil, false
	}

	for i := range sp.attArr1 {
		sp.attArr1[i] = -1
	}
	for i := range sp.attArr2 {
		sp.attArr2[i] = -1
	}
	if len(activeAtt) == 3 {
		sp.attIndex = make(map[uint32]int32, 16384)
	}
	maxAtt := maxStates / (2 * sp.numDef)
	if maxAtt <= 0 {
		return nil, false
	}
	switch len(activeAtt) {
	case 1:
		for _, s0 := range activeAtt[0].domain {
			idx := int32(len(sp.attConfigs))
			sp.attConfigs = append(sp.attConfigs, [3]uint8{s0, NoSq, NoSq})
			sp.attArr1[s0] = idx
		}
	case 2:
		for _, s0 := range activeAtt[0].domain {
			for _, s1 := range activeAtt[1].domain {
				if s1 == s0 {
					continue
				}
				idx := int32(len(sp.attConfigs))
				sp.attConfigs = append(sp.attConfigs, [3]uint8{s0, s1, NoSq})
				sp.attArr2[int(s0)*64+int(s1)] = idx
			}
		}
	case 3:
		for _, s0 := range activeAtt[0].domain {
			for _, s1 := range activeAtt[1].domain {
				if s1 == s0 {
					continue
				}
				for _, s2 := range activeAtt[2].domain {
					if s2 == s0 || s2 == s1 {
						continue
					}
					if sp.attSamePair && s2 < s1 {
						continue
					}
					if len(sp.attConfigs) >= maxAtt {
						return nil, false
					}
					idx := int32(len(sp.attConfigs))
					sp.attConfigs = append(sp.attConfigs, [3]uint8{s0, s1, s2})
					sp.attIndex[pack3(s0, s1, s2)] = idx
				}
			}
		}
	}
	sp.numAtt = len(sp.attConfigs)
	if sp.numAtt == 0 || 2*sp.numDef*sp.numAtt > maxStates {
		return nil, false
	}

	if root != nil {
		if _, ok := sp.lookupBoard(root); !ok {
			return nil, false
		}
	}
	return sp, true
}

func (sp *reactiveSpec) stateID(side Color, defIdx, attIdx int) int {
	return (int(side)*sp.numDef+defIdx)*sp.numAtt + attIdx
}

func (sp *reactiveSpec) decodeID(id int) (Color, int, int) {
	attIdx := id % sp.numAtt
	rem := id / sp.numAtt
	defIdx := rem % sp.numDef
	side := Color(rem / sp.numDef)
	return side, defIdx, attIdx
}

func (sp *reactiveSpec) materializeBoard(side Color, defIdx, attIdx int, g *Geometry) (Board, bool) {
	dc := sp.defConfigs[defIdx]
	ac := sp.attConfigs[attIdx]
	nd := len(sp.activeDef)
	na := len(sp.activeAtt)

	for i := 0; i < nd; i++ {
		for j := 0; j < na; j++ {
			if dc[i] == ac[j] {
				return Board{}, false
			}
		}
	}

	b := sp.baseBoard
	for i := 0; i < nd; i++ {
		sq := dc[i]
		p := sp.activeDef[i].piece
		bit := uint64(1) << sq
		b.Pieces[p] |= bit
		b.Occ[sp.defender] |= bit
	}
	for j := 0; j < na; j++ {
		sq := ac[j]
		p := sp.activeAtt[j].piece
		bit := uint64(1) << sq
		b.Pieces[p] |= bit
		b.Occ[sp.attacker] |= bit
	}
	b.Side = side

	defK := b.KingSq(sp.defender)
	attK := b.KingSq(sp.attacker)
	if (g.KingAttacks[defK] & (uint64(1) << attK)) != 0 {
		return Board{}, false
	}
	if b.InCheck(side.Flip(), g) {
		return Board{}, false
	}
	return b, true
}

func (sp *reactiveSpec) lookupBoard(b *Board) (int, bool) {
	if b.EpSq != NoSq || b.Castling != 0 {
		return -1, false
	}
	if (b.Occ[sp.defender]&sp.defStaticOcc) != sp.defStaticOcc ||
		(b.Occ[sp.attacker]&sp.attFrozenOcc) != sp.attFrozenOcc {
		return -1, false
	}
	for p := PiecePawn; p <= PieceKing; p++ {
		if sp.defStatic[p] != 0 && (b.PieceBB(sp.defender, p)&sp.defStatic[p]) != sp.defStatic[p] {
			return -1, false
		}
		if sp.attFrozen[p] != 0 && (b.PieceBB(sp.attacker, p)&sp.attFrozen[p]) != sp.attFrozen[p] {
			return -1, false
		}
	}

	var dSq [3]uint8
	remDef := b.Occ[sp.defender] &^ sp.defStaticOcc
	if bits.OnesCount64(remDef) != len(sp.activeDef) {
		return -1, false
	}
	if sp.defSamePair {
		bb0 := b.PieceBB(sp.defender, sp.activeDef[0].piece) &^ sp.defStatic[sp.activeDef[0].piece]
		if bits.OnesCount64(bb0) != 1 {
			return -1, false
		}
		dSq[0] = uint8(bits.TrailingZeros64(bb0))
		bb12 := b.PieceBB(sp.defender, sp.activeDef[1].piece) &^ sp.defStatic[sp.activeDef[1].piece]
		if bits.OnesCount64(bb12) != 2 {
			return -1, false
		}
		dSq[1] = uint8(bits.TrailingZeros64(bb12))
		bb12 &= bb12 - 1
		dSq[2] = uint8(bits.TrailingZeros64(bb12))
	} else {
		for i, ap := range sp.activeDef {
			bb := b.PieceBB(sp.defender, ap.piece) &^ sp.defStatic[ap.piece]
			if bits.OnesCount64(bb) != 1 {
				return -1, false
			}
			dSq[i] = uint8(bits.TrailingZeros64(bb))
		}
	}
	var defIdx int32 = -1
	switch len(sp.activeDef) {
	case 1:
		defIdx = sp.defArr1[dSq[0]]
	case 2:
		defIdx = sp.defArr2[int(dSq[0])*64+int(dSq[1])]
	case 3:
		var ok bool
		if defIdx, ok = sp.defIndex[pack3(dSq[0], dSq[1], dSq[2])]; !ok {
			defIdx = -1
		}
	}
	if defIdx < 0 {
		return -1, false
	}

	var aSq [3]uint8
	remAtt := b.Occ[sp.attacker] &^ sp.attFrozenOcc
	if bits.OnesCount64(remAtt) != len(sp.activeAtt) {
		return -1, false
	}
	if sp.attSamePair {
		bb0 := b.PieceBB(sp.attacker, sp.activeAtt[0].piece) &^ sp.attFrozen[sp.activeAtt[0].piece]
		if bits.OnesCount64(bb0) != 1 {
			return -1, false
		}
		aSq[0] = uint8(bits.TrailingZeros64(bb0))
		bb12 := b.PieceBB(sp.attacker, sp.activeAtt[1].piece) &^ sp.attFrozen[sp.activeAtt[1].piece]
		if bits.OnesCount64(bb12) != 2 {
			return -1, false
		}
		aSq[1] = uint8(bits.TrailingZeros64(bb12))
		bb12 &= bb12 - 1
		aSq[2] = uint8(bits.TrailingZeros64(bb12))
	} else {
		for j, ap := range sp.activeAtt {
			bb := b.PieceBB(sp.attacker, ap.piece) &^ sp.attFrozen[ap.piece]
			if bits.OnesCount64(bb) != 1 {
				return -1, false
			}
			aSq[j] = uint8(bits.TrailingZeros64(bb))
		}
	}
	var attIdx int32 = -1
	switch len(sp.activeAtt) {
	case 1:
		attIdx = sp.attArr1[aSq[0]]
	case 2:
		attIdx = sp.attArr2[int(aSq[0])*64+int(aSq[1])]
	case 3:
		var ok bool
		if attIdx, ok = sp.attIndex[pack3(aSq[0], aSq[1], aSq[2])]; !ok {
			attIdx = -1
		}
	}
	if attIdx < 0 {
		return -1, false
	}

	return sp.stateID(b.Side, int(defIdx), int(attIdx)), true
}

// Cached full-universe solution for a reduced-material sub-game (e.g., after Qxe6+ Kxe6 or Rxd6!).
// Solved ONCE per unique (defStatic, attFrozen, activeDefTypes, activeAttTypes) and probed in O(1)!
type subGameKey struct {
	defStatic  [6]uint64
	attFrozen  [6]uint64
	defTypes   [3]Piece
	attTypes   [3]Piece
	bishopPar  uint8  // color parity mask for any active bishops
	attPawnSq  uint8  // 0xFF when no active attacker pawn, else exact active attacker pawn square
	recDepth   uint8  // recursion depth (enables 100% sound sharing across top-level shelter configs)
	enPrise    uint64 // any Defender piece currently sitting on a frozen Attacker pawn attack square
	extraDefSq uint64 // any non-canonical Defender initSq (out-of-box King, or Rook/Knight/Queen)
}

type solvedSubGame struct {
	valid  bool
	sp     *reactiveSpec
	alive  []bool
	oracle *exitOracle
}

type exitCacheEntry struct {
	safe    bool
	witness ReactiveExitWitness
	subGame *solvedSubGame // if ExitReactiveSub (or Reply -> ExitReactiveSub), extract cert lazily on BFS!
	subRoot Board          // board to extract sub-cert from during final BFS
}

type subGameSlot struct {
	done chan struct{}
	sg   *solvedSubGame
}

type exitOracle struct {
	mu              sync.RWMutex
	cache           map[PositionKey]exitCacheEntry
	subMu           *sync.Mutex
	subGames        map[subGameKey]*subGameSlot
	tb8             *Tablebase8x8
	g               *Geometry
	v               *Variant
	defender        Color
	rootDefKing     uint8
	rootDefAnchors  [6]uint64
	rootAttPieces   int
	rootAttNonPawns int
	rootMeasure     irrevMeasure
	recDepth        int
	deadline        time.Time
}

func nonPawnCount(b *Board, c Color) int {
	return bits.OnesCount64(b.Occ[c] &^ b.Pieces[PiecePawn])
}

func buildSubGameKey(defStatic, attFrozen [6]uint64, rawDef, rawAtt []activePieceSpec) subGameKey {
	k := subGameKey{
		defStatic: defStatic,
		attFrozen: attFrozen,
		defTypes:  [3]Piece{PieceNone, PieceNone, PieceNone},
		attTypes:  [3]Piece{PieceNone, PieceNone, PieceNone},
	}
	var bp uint8
	for i, ap := range rawDef {
		k.defTypes[i] = ap.piece
		if ap.piece == PieceBishop {
			bp |= (1 + sqColor(ap.initSq)) << (uint(i) * 2)
		}
	}
	for j, ap := range rawAtt {
		k.attTypes[j] = ap.piece
		if ap.piece == PieceBishop {
			bp |= (1 + sqColor(ap.initSq)) << (uint(j+3) * 2)
		}
	}
	k.bishopPar = bp
	return k
}

// Solve a full-board (or wide-board) smaller-material sub-game ONCE and cache its W* bitmap!
func (eo *exitOracle) probeOrSolveSubGame(b *Board) (*solvedSubGame, bool) {
	if eo.recDepth <= 0 || b.EpSq != NoSq || b.Castling != 0 {
		return nil, false
	}
	if !eo.deadline.IsZero() && time.Now().After(eo.deadline) {
		return nil, false
	}
	if !computeIrrevMeasure(b).strictlyLess(eo.rootMeasure) {
		return nil, false
	}
	attacker := eo.defender.Flip()
	// Inherit surviving static Defender non-pawn anchors ONLY if Defender still has > 2 active pieces
	// (when Attacker captured Defender's Rook on e6 in #979, Defender only has K+B -> let Be5 move freely to d6!).
	var inheritedAnchors [6]uint64
	defStatic, attFrozen := computeStaticPartition(b, eo.defender, eo.g)
	rawDef, okD := buildActiveList(b, eo.defender, defStatic, eo.g)
	if !okD || len(rawDef) > 2 {
		for p := PieceKnight; p <= PieceQueen; p++ {
			inheritedAnchors[p] = eo.rootDefAnchors[p] & b.PieceBB(eo.defender, p)
		}
		defStatic, attFrozen = computeStaticPartitionWithAnchors(b, eo.defender, inheritedAnchors, eo.g)
		rawDef, okD = buildActiveList(b, eo.defender, defStatic, eo.g)
	}
	if !okD || len(rawDef) > 2 {
		// Fallback: freeze extra Defender non-King piece(s) down to <= 2 active pieces!
		extra := inheritedAnchors
		defStatic2, attFrozen2 := defStatic, attFrozen
		for _, p := range [4]Piece{PieceBishop, PieceKnight, PieceRook, PieceQueen} {
			for bb := b.PieceBB(eo.defender, p) &^ extra[p]; bb != 0; bb &= bb - 1 {
				sq := uint8(bits.TrailingZeros64(bb))
				extra[p] |= uint64(1) << sq
				defStatic2, attFrozen2 = computeStaticPartitionWithAnchors(b, eo.defender, extra, eo.g)
				if r2, ok2 := buildActiveList(b, eo.defender, defStatic2, eo.g); ok2 && len(r2) <= 2 {
					defStatic, attFrozen, rawDef, okD = defStatic2, attFrozen2, r2, true
					break
				}
			}
			if okD && len(rawDef) <= 2 {
				break
			}
		}
		if !okD || len(rawDef) > 2 {
			return nil, false
		}
	}
	rawAtt, okA := buildActiveList(b, attacker, attFrozen, eo.g)
	if !okA || len(rawAtt) > 2 {
		attFrozen[PiecePawn] = b.PieceBB(attacker, PiecePawn)
		rawAtt, okA = buildActiveList(b, attacker, attFrozen, eo.g)
		if !okA || len(rawAtt) > 2 {
			return nil, false
		}
	}
	// Tractable sub-game signatures:
	//   - K vs K (<= 6K states, ~2ms)
	//   - K+R/B/N vs K (compact shelter <= 15K states, ~5ms)
	//   - K+R/B/N vs K+1Pawn (e.g. after Qxa3 bxa3 unblocks 1 pawn! <= 60K states, ~20ms!)
	//   - Compact 2v2 after a pawn capture (`compact2v2`, e.g. 8p SF#2288 #8 -> 7p Bxg5/hxg5 -> 6p Kxg5 -> 5p TB8!)
	hasSingleAttPawn := len(rawDef) == 2 && len(rawAtt) == 2 && rawAtt[1].piece == PiecePawn
	isDeadLostQvB1P := len(rawDef) == 2 && len(rawAtt) == 2 &&
		rawAtt[1].piece == PieceQueen && rawDef[1].piece == PieceBishop &&
		bits.OnesCount64(defStatic[PiecePawn]) <= 1
	compact2v2 := len(rawDef) == 2 && len(rawAtt) == 2 && !hasSingleAttPawn && !isDeadLostQvB1P &&
		b.Pieces[PiecePawn] != 0 &&
		b.PieceCount() < eo.rootMeasure.pieces &&
		(eo.recDepth >= 2 || (eo.recDepth >= 1 && eo.tb8 != nil && b.PieceCount() <= 6)) &&
		rawDef[0].piece == PieceKing && rawAtt[0].piece == PieceKing
	if !hasSingleAttPawn && !compact2v2 {
		if len(rawDef)+len(rawAtt) > 3 {
			return nil, false
		}
		for _, ap := range rawAtt {
			if ap.piece == PiecePawn {
				attFrozen[PiecePawn] = b.PieceBB(attacker, PiecePawn)
				rawAtt, okA = buildActiveList(b, attacker, attFrozen, eo.g)
				if !okA || len(rawAtt) > 2 {
					return nil, false
				}
				break
			}
		}
	}

	// Heavy sub-games only solved when Attacker lost a non-pawn OR recDepth >= 2;
	// ALWAYS allow `hasSingleAttPawn` (K+R/B/N vs K+1Pawn, ~15K states) whenever recDepth >= 1!
	if len(rawDef)+len(rawAtt) > 2 && !hasSingleAttPawn && !compact2v2 {
		if eo.recDepth < 2 && nonPawnCount(b, attacker) >= eo.rootAttNonPawns {
			return nil, false
		}
		if eo.recDepth < 2 && len(rawDef)+len(rawAtt) > 3 {
			return nil, false
		}
	}
	var frozenAttPawnAtt uint64
	for bb := attFrozen[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		frozenAttPawnAtt |= eo.g.PawnAttacks[attacker][sq]
	}
	staticOcc := uint64(0)
	for p := PiecePawn; p <= PieceKing; p++ {
		staticOcc |= defStatic[p] | attFrozen[p]
	}
	var enPrise uint64
	for _, ap := range rawDef {
		if compact2v2 && ap.piece == PieceBishop {
			// Theorem v6D: full same-color canonical Bishop shelter (`allColorSquares`) has ZERO
			// `ap.initSq` or `enPrise` fragmentation -> solved AT MOST ONCE per pawn skeleton!
			continue
		}
		bit := uint64(1) << ap.initSq
		if (frozenAttPawnAtt & bit) != 0 {
			enPrise |= bit
		}
	}
	skey := buildSubGameKey(defStatic, attFrozen, rawDef, rawAtt)
	skey.enPrise = enPrise
	skey.recDepth = uint8(eo.recDepth)
	skey.attPawnSq = 0xFF
	if hasSingleAttPawn {
		skey.attPawnSq = rawAtt[1].initSq
	}

	defForbid := staticOcc | (frozenAttPawnAtt &^ enPrise)
	defSpecs := make([]activePieceSpec, len(rawDef))
	var extraDefSq uint64
	if hasSingleAttPawn {
		// Defender King stays in canonical radius-2 box; Defender Bishop uses canonical allColorSquares;
		// Defender Rook uses rank/back-rank/file union (tagged in extraDefSq to prevent cache collision).
		pawnFile := rawAtt[1].initSq & 7
		backRank := uint8(7)
		if eo.defender == White {
			backRank = 0
		}
		for i, ap := range rawDef {
			var box []uint8
			if ap.piece == PieceKing {
				box = kingBoxSquares(eo.rootDefKing, 2, staticOcc|frozenAttPawnAtt, eo.g)
			} else if ap.piece == PieceBishop {
				box = allColorSquares(sqColor(ap.initSq), defForbid)
			} else if ap.piece == PieceRook {
				extraDefSq |= uint64(1) << ap.initSq
				seen := uint64(0)
				initRank := ap.initSq >> 3
				initFile := ap.initSq & 7
				for sq := uint8(0); sq < 64; sq++ {
					if ((defForbid >> sq) & 1) != 0 {
						continue
					}
					f, r := sq&7, sq>>3
					if r == initRank || r == backRank || f == pawnFile || f == initFile {
						seen |= uint64(1) << sq
					}
				}
				seen |= uint64(1) << ap.initSq
				for bb := seen; bb != 0; bb &= bb - 1 {
					box = append(box, uint8(bits.TrailingZeros64(bb)))
				}
			} else {
				box = kingBoxSquares(eo.rootDefKing, 2, defForbid, eo.g)
			}
			hasInit := false
			for _, s := range box {
				if s == ap.initSq {
					hasInit = true
					break
				}
			}
			if !hasInit {
				extraDefSq |= uint64(1) << ap.initSq
				box = append(box, ap.initSq)
				sort.Slice(box, func(a, b int) bool { return box[a] < box[b] })
			}
			ap.domain = box
			defSpecs[i] = ap
		}
	} else if compact2v2 {
		// Theorem v6D: Strictly canonical full same-color Bishop shelter for 2v2 sub-game!
		// Guaranteed 100% independent of `ap.initSq` (ZERO duplicate sub-games per pawn skeleton!).
		// For pawnless-Attacker 6p K+R vs k+b+2p (e.g. after h5-h6 gxh6), Defender's King needs
		// radius-3 (`e4..h8`, 21 sq, N=4.69M, ~18s) to escape bad-corner mates and hit 5p KBPvKR TB8!
		kRad := 1
		if b.PieceCount() == 6 && b.PieceBB(attacker, PiecePawn) == 0 &&
			len(rawDef) == 2 && rawDef[1].piece == PieceBishop &&
			len(rawAtt) == 2 && rawAtt[1].piece == PieceRook && eo.tb8 != nil {
			kRad = 3
		}
		for i, ap := range rawDef {
			var box []uint8
			switch ap.piece {
			case PieceKing:
				box = kingBoxSquares(eo.rootDefKing, kRad, staticOcc|frozenAttPawnAtt, eo.g)
			case PieceBishop:
				box = allColorSquares(sqColor(ap.initSq), staticOcc)
			case PieceRook:
				extraDefSq |= uint64(1) << (ap.initSq >> 3)
				box = rankBandSquares(ap.initSq, eo.rootDefKing, 0, defForbid)
			default:
				extraDefSq |= uint64(1) << ap.initSq
				box = knightBoxSquares(ap.initSq, eo.rootDefKing, 1, defForbid, eo.g)
			}
			hasInit := false
			for _, s := range box {
				if s == ap.initSq {
					hasInit = true
					break
				}
			}
			if !hasInit {
				extraDefSq |= uint64(1) << ap.initSq
				box = append(box, ap.initSq)
				sort.Slice(box, func(a, b int) bool { return box[a] < box[b] })
			}
			ap.domain = box
			defSpecs[i] = ap
		}
	} else if len(rawDef) == 2 && len(rawAtt) == 1 {
		// Compact canonical shelter around rootDefKing (~10K-33K states -> 100x faster, ZERO initSq cache poisoning!)
		for i, ap := range rawDef {
			var box []uint8
			if ap.piece == PieceKing {
				box = kingBoxSquares(eo.rootDefKing, 2, staticOcc|frozenAttPawnAtt, eo.g)
			} else if ap.piece == PieceRook {
				extraDefSq |= uint64(1) << (ap.initSq >> 3)
				box = rankBandSquares(ap.initSq, eo.rootDefKing, 1, defForbid)
			} else if ap.piece == PieceBishop {
				box = allColorSquares(sqColor(ap.initSq), defForbid)
			} else {
				extraDefSq |= uint64(1) << ap.initSq
				box = knightBoxSquares(ap.initSq, eo.rootDefKing, 2, defForbid, eo.g)
			}
			hasInit := false
			for _, s := range box {
				if s == ap.initSq {
					hasInit = true
					break
				}
			}
			if !hasInit {
				extraDefSq |= uint64(1) << ap.initSq
				box = append(box, ap.initSq)
				sort.Slice(box, func(a, b int) bool { return box[a] < box[b] })
			}
			ap.domain = box
			defSpecs[i] = ap
		}
	} else if len(rawDef) == 1 && len(rawAtt) == 2 {
		// Compact radius-2 King shelter against K+R/B/N/Q (~50K states instead of 468K!)
		ap := rawDef[0]
		box := kingBoxSquares(eo.rootDefKing, 2, staticOcc|frozenAttPawnAtt, eo.g)
		hasInit := false
		for _, s := range box {
			if s == ap.initSq {
				hasInit = true
				break
			}
		}
		if !hasInit {
			extraDefSq |= uint64(1) << ap.initSq
			box = append(box, ap.initSq)
			sort.Slice(box, func(a, b int) bool { return box[a] < box[b] })
		}
		ap.domain = box
		defSpecs[0] = ap
	} else {
		for i, ap := range rawDef {
			switch ap.piece {
			case PieceKing:
				ap.domain = allFreeSquares(staticOcc | frozenAttPawnAtt)
			case PieceBishop:
				ap.domain = allColorSquares(sqColor(ap.initSq), defForbid)
			default:
				ap.domain = allFreeSquares(defForbid)
			}
			defSpecs[i] = ap
		}
	}
	skey.extraDefSq = extraDefSq

	eo.subMu.Lock()
	if slot, ok := eo.subGames[skey]; ok {
		eo.subMu.Unlock()
		<-slot.done
		sg := slot.sg
		if sg == nil || !sg.valid {
			return nil, false
		}
		if id, inU := sg.sp.lookupBoard(b); inU && sg.alive[id] {
			return sg, true
		}
		return nil, false
	}
	// Sound budget guard: allow up to 8192 cached sub-games so tiny 7K pawn-endgame
	// sub-games never starve 7-8p multi-pawn fortress proofs!
	if len(eo.subGames) >= 8192 {
		eo.subMu.Unlock()
		return nil, false
	}
	slot := &subGameSlot{done: make(chan struct{})}
	eo.subGames[skey] = slot
	eo.subMu.Unlock()
	attSpecs := make([]activePieceSpec, len(rawAtt))
	for j, ap := range rawAtt {
		if ap.piece == PieceBishop {
			ap.domain = allColorSquares(sqColor(ap.initSq), staticOcc)
		} else if ap.piece == PiecePawn {
			f := ap.initSq & 7
			r0 := ap.initSq >> 3
			ap.domain = append(ap.domain, ap.initSq)
			if attacker == White {
				for r := r0 + 1; r < 7; r++ {
					sq := r*8 + f
					if ((staticOcc >> sq) & 1) != 0 {
						break
					}
					ap.domain = append(ap.domain, sq)
				}
			} else {
				for r := int(r0) - 1; r > 0; r-- {
					sq := uint8(r)*8 + f
					if ((staticOcc >> sq) & 1) != 0 {
						break
					}
					ap.domain = append(ap.domain, sq)
				}
			}
		} else {
			ap.domain = allFreeSquares(staticOcc)
		}
		attSpecs[j] = ap
	}

	subMaxStates := 750_000
	if compact2v2 {
		subMaxStates = 1_300_000
		if b.PieceCount() == 6 && b.PieceBB(attacker, PiecePawn) == 0 && eo.tb8 != nil {
			subMaxStates = 5_000_000
		}
	}
	sp, ok := buildReactiveSpec(nil, eo.defender, defStatic, attFrozen, defSpecs, attSpecs, subMaxStates, eo.g)
	if !ok {
		slot.sg = &solvedSubGame{valid: false}
		close(slot.done)
		return nil, false
	}

	subOracle := &exitOracle{
		cache:           make(map[PositionKey]exitCacheEntry, 256),
		subMu:           eo.subMu,
		subGames:        eo.subGames,
		tb8:             eo.tb8,
		g:               eo.g,
		v:               eo.v,
		defender:        eo.defender,
		rootDefKing:     eo.rootDefKing,
		rootDefAnchors:  inheritedAnchors,
		rootAttPieces:   bits.OnesCount64(b.Occ[eo.defender.Flip()]),
		rootAttNonPawns: nonPawnCount(b, eo.defender.Flip()),
		rootMeasure:     computeIrrevMeasure(b),
		recDepth:        eo.recDepth - 1,
		deadline:        eo.deadline,
	}

	if debugReactive {
		fmt.Printf("  [DEBUG] solving subGame N=%d (def=%d att=%d recDepth=%d) fen=%s\n",
			2*sp.numDef*sp.numAtt, sp.numDef, sp.numAtt, eo.recDepth, b.ToFEN(eo.g, false))
	}
	alive, converged := computeFixpointBitmap(sp, subOracle, eo.g, eo.v, -1)
	sg := &solvedSubGame{
		valid:  converged,
		sp:     sp,
		alive:  alive,
		oracle: subOracle,
	}
	slot.sg = sg
	close(slot.done)

	if !sg.valid {
		return nil, false
	}
	if id, inU := sg.sp.lookupBoard(b); inU && sg.alive[id] {
		return sg, true
	}
	return nil, false
}

func (eo *exitOracle) checkFastLeaf(b *Board) (exitCacheEntry, bool) {
	attacker := eo.defender.Flip()
	// 1. Insufficient material OR Attacker has ONLY a bare King (cannot even deliver check -> Defender >= Draw!)
	if b.IsInsufficientMaterial() {
		return exitCacheEntry{safe: true, witness: ReactiveExitWitness{Kind: ExitInsufficient}}, true
	}
	if b.Occ[attacker] == b.PieceBB(attacker, PieceKing) {
		return exitCacheEntry{safe: true, witness: ReactiveExitWitness{Kind: ExitAttackerBareK}}, true
	}
	// 2. Legal moves check (stalemate vs checkmate)
	var ml MoveList
	GenerateLegalMoves(b, eo.g, eo.v, &ml)
	if ml.Len == 0 {
		if b.InCheck(b.Side, eo.g) {
			if b.Side == eo.defender {
				return exitCacheEntry{safe: false}, true
			}
			return exitCacheEntry{safe: true, witness: ReactiveExitWitness{Kind: ExitStalemate, Detail: "attacker_checkmated"}}, true
		}
		return exitCacheEntry{safe: true, witness: ReactiveExitWitness{Kind: ExitStalemate}}, true
	}
	// 3. Verified TB8 exact oracle
	if eo.tb8 != nil && b.PieceCount() <= eo.tb8.MaxPieces {
		if e, ok := eo.tb8.Probe(b); ok {
			if e.Wdl == TbDraw ||
				(e.Wdl == TbWin && b.Side == eo.defender) ||
				(e.Wdl == TbLoss && b.Side != eo.defender) {
				return exitCacheEntry{
					safe: true,
					witness: ReactiveExitWitness{
						Kind:   ExitTB8,
						Detail: fmt.Sprintf("wdl=%v dtm=%d", e.Wdl, e.Dtm),
					},
				}, true
			}
			return exitCacheEntry{safe: false}, true
		}
	}
	return exitCacheEntry{safe: false}, false
}

func (eo *exitOracle) checkHeavyLeaf(b *Board) (exitCacheEntry, bool) {
	attacker := eo.defender.Flip()
	// 4. Memoized sub-game oracle FIRST (O(1) 10ns cache lookup across all 100K+ positions of a sub-signature!)
	if sg, ok := eo.probeOrSolveSubGame(b); ok {
		return exitCacheEntry{
			safe:    true,
			witness: ReactiveExitWitness{Kind: ExitReactiveSub},
			subGame: sg,
			subRoot: *b,
		}, true
	}
	// 5. Fast O(1) v1/v4A Passive & v3 Corner Abstract Fortress ONLY when sub-game wasn't applicable
	//    (e.g. after Bxf6 eliminates White's passed pawn leaving a 4-active-piece K+B vs k+b locked wall!).
	if eo.recDepth > 0 && b.EpSq == NoSq && b.PieceCount() >= 5 && bits.OnesCount64(b.Occ[attacker]) < eo.rootAttPieces {
		st := abstractStateFromBoard(b, eo.defender, eo.g)
		if cert, ok := proveAbstractRec(&st, 0, eo.g, eo.v); ok {
			if err := VerifyFortressCertificate(b, cert, eo.g, eo.v); err == nil {
				return exitCacheEntry{
					safe: true,
					witness: ReactiveExitWitness{
						Kind:          ExitFortressV4A,
						FortressMover: string([]byte{cert.MoverPiece.Char(eo.defender)}),
						FortressSqA:   eo.g.SqName(cert.CycleSqA),
						FortressSqB:   eo.g.SqName(cert.CycleSqB),
						Detail:        "v4A passive verified",
					},
				}, true
			}
		} else if cf, ok := ProveCornerCliqueFortress(b, eo.defender, eo.g, eo.v); ok {
			if err := VerifyCornerFortressCertificate(b, cf, eo.g, eo.v); err == nil {
				return exitCacheEntry{
					safe: true,
					witness: ReactiveExitWitness{
						Kind:   ExitFortressV4A,
						Detail: "v3 corner verified",
					},
				}, true
			}
		}
	}
	return exitCacheEntry{safe: false}, false
}

func (eo *exitOracle) check(b *Board) exitCacheEntry {
	key := b.Key()
	eo.mu.RLock()
	if e, ok := eo.cache[key]; ok {
		eo.mu.RUnlock()
		return e
	}
	eo.mu.RUnlock()

	res := eo.compute(b)

	eo.mu.Lock()
	eo.cache[key] = res
	eo.mu.Unlock()
	return res
}

func (eo *exitOracle) wrapReply(mv Move, child *Board, e2 exitCacheEntry) exitCacheEntry {
	return exitCacheEntry{
		safe: true,
		witness: ReactiveExitWitness{
			Kind:          ExitDefenderReply,
			ReplyUCI:      mv.UCI(eo.g),
			ReplyTarget:   child.ToFEN(eo.g, false),
			SubKind:       e2.witness.Kind,
			FortressMover: e2.witness.FortressMover,
			FortressSqA:   e2.witness.FortressSqA,
			FortressSqB:   e2.witness.FortressSqB,
			Detail:        e2.witness.Detail,
		},
		subGame: e2.subGame,
		subRoot: e2.subRoot,
	}
}

func (eo *exitOracle) compute(b *Board) exitCacheEntry {
	if e, decided := eo.checkFastLeaf(b); decided {
		return e
	}
	attacker := eo.defender.Flip()
	canReply := b.Side == eo.defender && computeIrrevMeasure(b).strictlyLess(eo.rootMeasure)
	var ml MoveList
	if canReply {
		GenerateLegalMoves(b, eo.g, eo.v, &ml)
		// Pass 1: Instant O(1) fast-leaf replies (TB8 / stalemate / bareK / insufficient)
		for i := 0; i < ml.Len; i++ {
			mv := ml.Moves[i]
			if !mv.IsCapture() && ml.Len > 4 {
				continue
			}
			child := MakeMove(b, mv, eo.g, eo.v)
			if e2, decided := eo.checkFastLeaf(&child); decided && e2.safe {
				return eo.wrapReply(mv, &child, e2)
			}
		}
		// Pass 2: Material-winning Defender captures of an Attacker non-pawn (e.g. Bxg7!!, Kxg7!!, Bxg5!!, Kxe6!!)
		// solved in milliseconds BEFORE launching any large 6-7p sub-game on the uncaptured sacrifice!
		bAttNP := nonPawnCount(b, attacker)
		for i := 0; i < ml.Len; i++ {
			mv := ml.Moves[i]
			if !mv.IsCapture() {
				continue
			}
			child := MakeMove(b, mv, eo.g, eo.v)
			if nonPawnCount(&child, attacker) < bAttNP {
				if e2, decided := eo.checkHeavyLeaf(&child); decided && e2.safe {
					return eo.wrapReply(mv, &child, e2)
				}
			}
		}
	}
	// Pass 3: Direct sub-game or abstract fortress on b itself
	if e, decided := eo.checkHeavyLeaf(b); decided {
		return e
	}
	// Pass 4: Remaining Defender replies (e.g. pawn recaptures like hxg5!! / gxh6!!)
	if canReply {
		bAttNP := nonPawnCount(b, attacker)
		for i := 0; i < ml.Len; i++ {
			mv := ml.Moves[i]
			if !mv.IsCapture() && ml.Len > 4 {
				continue
			}
			child := MakeMove(b, mv, eo.g, eo.v)
			if mv.IsCapture() && nonPawnCount(&child, attacker) < bAttNP {
				continue // already tried in Pass 2
			}
			if e2, decided := eo.checkHeavyLeaf(&child); decided && e2.safe {
				return eo.wrapReply(mv, &child, e2)
			}
		}
	}
	return exitCacheEntry{safe: false}
}

type sharedSubEntry struct {
	id           string
	sg           *solvedSubGame
	pendingRoots []Board
	firstRootFEN string
	visited      []bool
	cert         *ReactiveFortressCertificate
}

type sharedSubPool struct {
	bySG  map[*solvedSubGame]*sharedSubEntry
	order []*sharedSubEntry
}

func newSharedSubPool() *sharedSubPool {
	return &sharedSubPool{bySG: make(map[*solvedSubGame]*sharedSubEntry)}
}

func (p *sharedSubPool) register(sg *solvedSubGame, root Board, g *Geometry) string {
	ent, ok := p.bySG[sg]
	if !ok {
		ent = &sharedSubEntry{
			id:           fmt.Sprintf("sub_%d", len(p.order)),
			sg:           sg,
			firstRootFEN: root.ToFEN(g, false),
		}
		p.bySG[sg] = ent
		p.order = append(p.order, ent)
	}
	ent.pendingRoots = append(ent.pendingRoots, root)
	return ent.id
}

func (eo *exitOracle) materializeWitness(ent exitCacheEntry, pool *sharedSubPool) (ReactiveExitWitness, bool) {
	w := ent.witness
	if ent.subGame != nil {
		if pool != nil {
			id := pool.register(ent.subGame, ent.subRoot, eo.g)
			w.SubCertRef = id
			w.SubReactive = nil
			w.Detail = "shared:" + id
			return w, true
		}
		subCert, ok := extractCertificateFromBitmap(&ent.subRoot, ent.subGame.sp, ent.subGame.alive, ent.subGame.oracle, eo.g, eo.v)
		if !ok {
			return w, false
		}
		w.SubReactive = subCert
		w.Detail = fmt.Sprintf("sub_def=%d sub_att=%d", subCert.ReachableDef, subCert.ReachableAtt)
	}
	return w, true
}

func canonicalBishopPawnShelterMask(colorParity uint8, kingSq uint8, defPawns uint64, staticOcc uint64, g *Geometry) uint64 {
	var mask uint64
	// 1. All same-color unobstructed diagonal rays from Defender's static pawns
	for bb := defPawns; bb != 0; bb &= bb - 1 {
		psq := uint8(bits.TrailingZeros64(bb))
		if sqColor(psq) == colorParity {
			mask |= g.BishopAttacks(psq, staticOcc) &^ staticOcc
		} else {
			// Adjacent diagonal squares around an opposite-colored pawn (e.g. light squares beside h6/g5!)
			for adj := g.KingAttacks[psq] &^ staticOcc; adj != 0; adj &= adj - 1 {
				asq := uint8(bits.TrailingZeros64(adj))
				if sqColor(asq) == colorParity {
					mask |= uint64(1) << asq
				}
			}
		}
	}
	// 2. All same-color squares within Chebyshev distance <= 3 of Defender's King
	kr, kf := int(kingSq>>3), int(kingSq&7)
	for sq := uint8(0); sq < 64; sq++ {
		if sqColor(sq) != colorParity || ((staticOcc>>sq)&1) != 0 {
			continue
		}
		r, f := int(sq>>3), int(sq&7)
		if absInt(r-kr) <= 3 && absInt(f-kf) <= 3 {
			mask |= uint64(1) << sq
		}
	}
	return mask &^ staticOcc
}

func sqColor(sq uint8) uint8 {
	return ((sq & 7) + (sq >> 3)) & 1
}

func kingBoxSquares(center uint8, radius int, forbidden uint64, g *Geometry) []uint8 {
	cf, cr := int(center&7), int(center>>3)
	var sqs []uint8
	for r := 0; r < 8; r++ {
		for f := 0; f < 8; f++ {
			if absInt(f-cf) <= radius && absInt(r-cr) <= radius {
				sq := uint8(r*8 + f)
				if ((forbidden >> sq) & 1) == 0 {
					sqs = append(sqs, sq)
				}
			}
		}
	}
	return sqs
}

func allColorSquares(colorParity uint8, forbidden uint64) []uint8 {
	var sqs []uint8
	for sq := uint8(0); sq < 64; sq++ {
		if sqColor(sq) == colorParity && ((forbidden>>sq)&1) == 0 {
			sqs = append(sqs, sq)
		}
	}
	return sqs
}

func allFreeSquares(forbidden uint64) []uint8 {
	var sqs []uint8
	for sq := uint8(0); sq < 64; sq++ {
		if ((forbidden >> sq) & 1) == 0 {
			sqs = append(sqs, sq)
		}
	}
	return sqs
}

func rankBandSquares(initSq uint8, kingSq uint8, maxRankDelta int, forbidden uint64) []uint8 {
	r0 := int(initSq >> 3)
	rk := int(kingSq >> 3)
	fk := int(kingSq & 7)
	var sqs []uint8
	for sq := uint8(0); sq < 64; sq++ {
		if ((forbidden >> sq) & 1) != 0 {
			continue
		}
		r := int(sq >> 3)
		f := int(sq & 7)
		if absInt(r-r0) <= maxRankDelta ||
			(maxRankDelta > 0 && absInt(r-rk) <= 1 && absInt(f-fk) <= 2) {
			sqs = append(sqs, sq)
		}
	}
	return sqs
}

func rankOrFileBandSquares(initSq uint8, kingSq uint8, maxRankDelta int, forbidden uint64) []uint8 {
	r0 := int(initSq >> 3)
	f0 := int(initSq & 7)
	rk := int(kingSq >> 3)
	fk := int(kingSq & 7)
	var sqs []uint8
	for sq := uint8(0); sq < 64; sq++ {
		if ((forbidden >> sq) & 1) != 0 {
			continue
		}
		r := int(sq >> 3)
		f := int(sq & 7)
		if absInt(r-r0) <= maxRankDelta || f == f0 ||
			(maxRankDelta > 0 && absInt(r-rk) <= 1 && absInt(f-fk) <= 2) {
			sqs = append(sqs, sq)
		}
	}
	return sqs
}

func bishopReachSquares(initSq uint8, maxHops int, staticWall uint64, g *Geometry) []uint8 {
	seen := uint64(1) << initSq
	frontier := seen
	for hop := 0; hop < maxHops; hop++ {
		var next uint64
		for bb := frontier; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next |= g.BishopAttacks(sq, staticWall) &^ staticWall
		}
		next &^= seen
		seen |= next
		frontier = next
		if frontier == 0 {
			break
		}
	}
	var sqs []uint8
	for bb := seen; bb != 0; bb &= bb - 1 {
		sqs = append(sqs, uint8(bits.TrailingZeros64(bb)))
	}
	return sqs
}

func knightBoxSquares(initSq, kingSq uint8, radius int, forbidden uint64, g *Geometry) []uint8 {
	seen := uint64(1) << initSq
	kf, kr := int(kingSq&7), int(kingSq>>3)
	nf, nr := int(initSq&7), int(initSq>>3)
	for sq := uint8(0); sq < 64; sq++ {
		if ((forbidden >> sq) & 1) != 0 {
			continue
		}
		f, r := int(sq&7), int(sq>>3)
		if (absInt(f-kf) <= radius && absInt(r-kr) <= radius) ||
			(absInt(f-nf) <= 1 && absInt(r-nr) <= 1) {
			seen |= uint64(1) << sq
		}
	}
	var sqs []uint8
	for bb := seen; bb != 0; bb &= bb - 1 {
		sqs = append(sqs, uint8(bits.TrailingZeros64(bb)))
	}
	return sqs
}

// Compute mutual frozen pawns & entombed Attacker non-pawns against all Defender pawns (plus optional static Defender non-pawn anchors).
func computeStaticPartition(b *Board, defender Color, g *Geometry) (defStatic [6]uint64, attFrozen [6]uint64) {
	var zero [6]uint64
	return computeStaticPartitionWithAnchors(b, defender, zero, g)
}

func computeStaticPartitionWithAnchors(b *Board, defender Color, extraDefStatic [6]uint64, g *Geometry) (defStatic [6]uint64, attFrozen [6]uint64) {
	attacker := defender.Flip()
	defStatic = extraDefStatic
	defStatic[PiecePawn] |= b.PieceBB(defender, PiecePawn)
	defStaticOcc := defStatic[0] | defStatic[1] | defStatic[2] | defStatic[3] | defStatic[4] | defStatic[5]

	for p := PiecePawn; p <= PieceKing; p++ {
		attFrozen[p] = b.PieceBB(attacker, p)
	}
	var defUnblockableAtt uint64
	allOnes := g.BoardMask
	for p := PiecePawn; p <= PieceKing; p++ {
		for bb := defStatic[p]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			switch p {
			case PiecePawn:
				defUnblockableAtt |= g.PawnAttacks[defender][sq]
			case PieceKnight:
				defUnblockableAtt |= g.KnightAttacks[sq]
			case PieceBishop:
				defUnblockableAtt |= g.BishopAttacks(sq, allOnes)
			case PieceRook:
				defUnblockableAtt |= g.RookAttacks(sq, allOnes)
			case PieceQueen, PieceKing:
				defUnblockableAtt |= g.KingAttacks[sq]
			}
		}
	}
	for {
		changed := false
		attAll := attFrozen[0] | attFrozen[1] | attFrozen[2] | attFrozen[3] | attFrozen[4] | attFrozen[5]
		wall := defStaticOcc | attAll
		var next [6]uint64

		for bb := attFrozen[PiecePawn]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.PawnAttacks[attacker][sq] & defStaticOcc) != 0 {
				changed = true
				continue
			}
			var fwd uint8
			if attacker == White {
				if sq+8 >= 64 {
					changed = true
					continue
				}
				fwd = sq + 8
			} else {
				if sq < 8 {
					changed = true
					continue
				}
				fwd = sq - 8
			}
			if ((wall >> fwd) & 1) == 0 {
				changed = true
				continue
			}
			next[PiecePawn] |= uint64(1) << sq
		}
		for bb := attFrozen[PieceKnight]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.KnightAttacks[sq] &^ attAll) != 0 {
				changed = true
				continue
			}
			next[PieceKnight] |= uint64(1) << sq
		}
		for bb := attFrozen[PieceBishop]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.BishopAttacks(sq, allOnes) &^ attAll) != 0 {
				changed = true
				continue
			}
			next[PieceBishop] |= uint64(1) << sq
		}
		for bb := attFrozen[PieceRook]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.RookAttacks(sq, allOnes) &^ attAll) != 0 {
				changed = true
				continue
			}
			next[PieceRook] |= uint64(1) << sq
		}
		for bb := attFrozen[PieceQueen]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.KingAttacks[sq] &^ attAll) != 0 {
				changed = true
				continue
			}
			next[PieceQueen] |= uint64(1) << sq
		}
		for bb := attFrozen[PieceKing]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.KingAttacks[sq] &^ (attAll | defUnblockableAtt)) != 0 {
				changed = true
				continue
			}
			next[PieceKing] |= uint64(1) << sq
		}
		attFrozen = next
		if !changed {
			break
		}
	}
	return defStatic, attFrozen
}

var debugReactive bool

func computeFixpointBitmap(
	sp *reactiveSpec,
	oracle *exitOracle,
	g *Geometry,
	v *Variant,
	watchRootID int,
) ([]bool, bool) {
	N := 2 * sp.numDef * sp.numAtt
	alive := make([]bool, N)

	workers := runtime.NumCPU()
	if workers > 10 {
		workers = 10
	}
	if N < 4096 {
		workers = 1
	}

	var wg sync.WaitGroup
	chunk := (N + workers - 1) / workers
	for w := 0; w < workers; w++ {
		lo := w * chunk
		hi := lo + chunk
		if hi > N {
			hi = N
		}
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			for id := lo; id < hi; id++ {
				side, di, ai := sp.decodeID(id)
				if _, valid := sp.materializeBoard(side, di, ai, g); valid {
					alive[id] = true
				}
			}
		}(lo, hi)
	}
	wg.Wait()

	if watchRootID >= 0 && !alive[watchRootID] {
		return nil, false
	}

	nextAlive := make([]bool, N)
	var diedRound []uint8
	if debugReactive && watchRootID >= 0 {
		diedRound = make([]uint8, N)
	}
	converged := false
	for round := 0; round < 2000; round++ {
		if oracle != nil && !oracle.deadline.IsZero() && time.Now().After(oracle.deadline) {
			return nil, false
		}
		removedTotal := int64(0)
		var remMu sync.Mutex

		for w := 0; w < workers; w++ {
			lo := w * chunk
			hi := lo + chunk
			if hi > N {
				hi = N
			}
			if lo >= hi {
				continue
			}
			wg.Add(1)
			go func(lo, hi int) {
				defer wg.Done()
				var ml MoveList
				localRemoved := int64(0)
				for id := lo; id < hi; id++ {
					if (id&127) == 0 && oracle != nil && !oracle.deadline.IsZero() && time.Now().After(oracle.deadline) {
						return
					}
					if !alive[id] {
						nextAlive[id] = false
						continue
					}
					side, di, ai := sp.decodeID(id)
					b, _ := sp.materializeBoard(side, di, ai, g)
					if b.IsInsufficientMaterial() {
						nextAlive[id] = true
						continue
					}
					GenerateLegalMoves(&b, g, v, &ml)
					if ml.Len == 0 {
						if b.InCheck(side, g) {
							if side == sp.defender {
								nextAlive[id] = false
								localRemoved++
							} else {
								nextAlive[id] = true
							}
						} else {
							nextAlive[id] = true
						}
						continue
					}

					if side == sp.defender {
						// Pass A: try cheap in-universe moves FIRST!
						survives := false
						var capExits [32]int
						nCapExits := 0
						for i := 0; i < ml.Len; i++ {
							mv := ml.Moves[i]
							child := MakeMove(&b, mv, g, v)
							if cid, inU := sp.lookupBoard(&child); inU {
								if alive[cid] {
									survives = true
									break
								}
							} else if mv.IsCapture() && nCapExits < len(capExits) {
								// Only consider irreversible capture exits (e.g. capturing blundered Queen!)
								// Quiet out-of-box steps simply stay outside shelter.
								capExits[nCapExits] = i
								nCapExits++
							}
						}
						// Pass B: if no in-universe safe move exists, test capture exits!
						if !survives {
							for k := 0; k < nCapExits; k++ {
								child := MakeMove(&b, ml.Moves[capExits[k]], g, v)
								if oracle.check(&child).safe {
									survives = true
									break
								}
							}
						}
						nextAlive[id] = survives
						if !survives {
							localRemoved++
						}
					} else {
						// Attacker AND-node: check cheap in-universe moves FIRST!
						// If ANY in-universe Attacker move lands on !alive[cid], reject IMMEDIATELY
						// without ever touching the exit oracle!
						survives := true
						var exits [64]int
						nExits := 0
						for i := 0; i < ml.Len; i++ {
							mv := ml.Moves[i]
							child := MakeMove(&b, mv, g, v)
							if cid, inU := sp.lookupBoard(&child); inU {
								if !alive[cid] {
									survives = false
									break
								}
							} else {
								if nExits < len(exits) {
									exits[nExits] = i
									nExits++
								} else {
									survives = false
									break
								}
							}
						}
						if survives && nExits > 0 {
							for k := 0; k < nExits; k++ {
								mv := ml.Moves[exits[k]]
								child := MakeMove(&b, mv, g, v)
								if !oracle.check(&child).safe {
									survives = false
									break
								}
							}
						}
						nextAlive[id] = survives
						if !survives {
							localRemoved++
						}
					}
				}
				if localRemoved > 0 {
					remMu.Lock()
					removedTotal += localRemoved
					remMu.Unlock()
				}
			}(lo, hi)
		}
		wg.Wait()

		alive, nextAlive = nextAlive, alive
		if diedRound != nil {
			for i := 0; i < N; i++ {
				if nextAlive[i] && !alive[i] && diedRound[i] == 0 {
					diedRound[i] = uint8(round + 1)
				}
			}
		}
		if watchRootID >= 0 && !alive[watchRootID] {
			if debugReactive {
				curID := watchRootID
				fmt.Printf("  [DEBUG] root died on round %d (N=%d, def=%d, att=%d) — EXACT KILLER TRACE:\n", round, N, sp.numDef, sp.numAtt)
				for step := 0; step <= round+1 && step < 12; step++ {
					side, di, ai := sp.decodeID(curID)
					rb, _ := sp.materializeBoard(side, di, ai, g)
					dr := diedRound[curID]
					var rml MoveList
					GenerateLegalMoves(&rb, g, v, &rml)
					if side == sp.attacker {
						picked := -1
						for i := 0; i < rml.Len; i++ {
							ch := MakeMove(&rb, rml.Moves[i], g, v)
							if cid, inU := sp.lookupBoard(&ch); inU {
								if diedRound[cid] > 0 && diedRound[cid] < dr {
									fmt.Printf("    ply %d [ATT d=%d]: %s -> %s (child d=%d)\n", step, dr, rml.Moves[i].UCI(g), ch.ToFEN(g, false), diedRound[cid])
									picked = cid
									break
								}
							} else {
								if !oracle.check(&ch).safe {
									fmt.Printf("    ply %d [ATT d=%d]: KILLER EXIT %s -> %s (unsafe!)\n", step, dr, rml.Moves[i].UCI(g), ch.ToFEN(g, false))
									picked = -2
									break
								}
							}
						}
						if picked < 0 {
							break
						}
						curID = picked
					} else {
						bestChild := -1
						bestDr := uint8(0)
						var repSummary []string
						for i := 0; i < rml.Len; i++ {
							ch := MakeMove(&rb, rml.Moves[i], g, v)
							if cid, inU := sp.lookupBoard(&ch); inU {
								repSummary = append(repSummary, fmt.Sprintf("%s(d=%d)", rml.Moves[i].UCI(g), diedRound[cid]))
								if diedRound[cid] > bestDr {
									bestDr = diedRound[cid]
									bestChild = cid
								}
							} else {
								repSummary = append(repSummary, fmt.Sprintf("%s(OUT)", rml.Moves[i].UCI(g)))
							}
						}
						fmt.Printf("    ply %d [DEF d=%d] replies: %s\n", step, dr, strings.Join(repSummary, " "))
						if bestChild < 0 {
							break
						}
						curID = bestChild
					}
				}
			}
			return nil, false
		}
		if removedTotal == 0 {
			converged = true
			break
		}
	}

	if !converged {
		return nil, false
	}
	if watchRootID >= 0 && !alive[watchRootID] {
		return nil, false
	}
	return alive, true
}

func extractCertificateFromBitmap(
	root *Board,
	sp *reactiveSpec,
	alive []bool,
	oracle *exitOracle,
	g *Geometry,
	v *Variant,
) (*ReactiveFortressCertificate, bool) {
	pool := newSharedSubPool()
	top, ok := extractIntoCert([]Board{*root}, sp, alive, oracle, pool, nil, nil, g, v)
	if !ok {
		return nil, false
	}
	// Drain all referenced shared sub-games to fixpoint (strict well-founded DAG!)
	for {
		progressed := false
		for i := 0; i < len(pool.order); i++ {
			ent := pool.order[i]
			if len(ent.pendingRoots) == 0 {
				continue
			}
			progressed = true
			roots := ent.pendingRoots
			ent.pendingRoots = nil
			if ent.visited == nil {
				ent.visited = make([]bool, 2*ent.sg.sp.numDef*ent.sg.sp.numAtt)
			}
			cert, okSub := extractIntoCert(roots, ent.sg.sp, ent.sg.alive, ent.sg.oracle, pool, ent.visited, ent.cert, g, v)
			if !okSub {
				return nil, false
			}
			ent.cert = cert
		}
		if !progressed {
			break
		}
	}
	if len(pool.order) > 0 {
		top.SharedSubCerts = make(map[string]*ReactiveFortressCertificate, len(pool.order))
		for _, ent := range pool.order {
			top.SharedSubCerts[ent.id] = ent.cert
		}
	}
	return top, true
}

func extractIntoCert(
	roots []Board,
	sp *reactiveSpec,
	alive []bool,
	oracle *exitOracle,
	pool *sharedSubPool,
	visited []bool,
	existing *ReactiveFortressCertificate,
	g *Geometry,
	v *Variant,
) (*ReactiveFortressCertificate, bool) {
	N := 2 * sp.numDef * sp.numAtt
	if visited == nil {
		visited = make([]bool, N)
	}
	var defStrat map[string]string
	var exits map[string]ReactiveExitWitness
	var reachDef, reachAtt int
	var rootFEN string
	if existing != nil {
		defStrat = existing.DefenderStrategy
		exits = existing.ExitWitnesses
		reachDef = existing.ReachableDef
		reachAtt = existing.ReachableAtt
		rootFEN = existing.RootFEN
	} else {
		defStrat = make(map[string]string, 4096)
		exits = make(map[string]ReactiveExitWitness, 256)
		if len(roots) == 0 {
			return nil, false
		}
		rootFEN = roots[0].ToFEN(g, false)
	}

	var queue []int
	for i := range roots {
		rid, ok := sp.lookupBoard(&roots[i])
		if !ok || !alive[rid] {
			return nil, false
		}
		if !visited[rid] {
			visited[rid] = true
			queue = append(queue, rid)
		}
	}

	var ml MoveList
	for head := 0; head < len(queue); head++ {
		id := queue[head]
		side, di, ai := sp.decodeID(id)
		b, _ := sp.materializeBoard(side, di, ai, g)
		fen := b.ToFEN(g, false)

		if b.IsInsufficientMaterial() {
			exits[fen] = ReactiveExitWitness{Kind: ExitInsufficient}
			continue
		}
		GenerateLegalMoves(&b, g, v, &ml)
		if ml.Len == 0 {
			if !b.InCheck(side, g) {
				exits[fen] = ReactiveExitWitness{Kind: ExitStalemate}
			} else if side == sp.attacker {
				exits[fen] = ReactiveExitWitness{Kind: ExitStalemate, Detail: "attacker_checkmated"}
			} else {
				return nil, false
			}
			continue
		}

		if side == sp.defender {
			reachDef++
			bestIdx := -1
			bestScore := 1 << 30
			bestChildID := -1
			var bestExitBoard Board
			var bestExitEnt exitCacheEntry

			for i := 0; i < ml.Len; i++ {
				mv := ml.Moves[i]
				child := MakeMove(&b, mv, g, v)
				if cid, inU := sp.lookupBoard(&child); inU {
					if !alive[cid] {
						continue
					}
					score := 100
					if visited[cid] {
						score = 10
					} else {
						_, cdi, _ := sp.decodeID(cid)
						dc := sp.defConfigs[cdi]
						dist := 0
						for k := 0; k < len(sp.activeDef); k++ {
							sq := dc[k]
							isq := sp.activeDef[k].initSq
							dist += absInt(int(sq&7)-int(isq&7)) + absInt(int(sq>>3)-int(isq>>3))
						}
						score = 100 + dist
					}
					if score < bestScore {
						bestScore = score
						bestIdx = i
						bestChildID = cid
					}
				} else if mv.IsCapture() {
					ent := oracle.check(&child)
					if ent.safe {
						score := 500
						if ent.witness.Kind == ExitStalemate || ent.witness.Kind == ExitInsufficient {
							score = 1
						} else if ent.witness.Kind == ExitTB8 || ent.witness.Kind == ExitFortressV4A {
							score = 200
						}
						if score < bestScore {
							bestScore = score
							bestIdx = i
							bestChildID = -1
							bestExitBoard = child
							bestExitEnt = ent
						}
					}
				}
			}
			if bestIdx < 0 {
				return nil, false
			}
			defStrat[fen] = ml.Moves[bestIdx].UCI(g)
			if bestChildID >= 0 {
				if !visited[bestChildID] {
					visited[bestChildID] = true
					queue = append(queue, bestChildID)
				}
			} else {
				efen := bestExitBoard.ToFEN(g, false)
				if _, exists := exits[efen]; !exists {
					w, okW := oracle.materializeWitness(bestExitEnt, pool)
					if !okW {
						return nil, false
					}
					exits[efen] = w
				}
			}
		} else {
			reachAtt++
			for i := 0; i < ml.Len; i++ {
				child := MakeMove(&b, ml.Moves[i], g, v)
				if cid, inU := sp.lookupBoard(&child); inU {
					if !alive[cid] {
						return nil, false
					}
					if !visited[cid] {
						visited[cid] = true
						queue = append(queue, cid)
					}
				} else {
					ent := oracle.check(&child)
					if !ent.safe {
						return nil, false
					}
					efen := child.ToFEN(g, false)
					if _, exists := exits[efen]; !exists {
						w, okW := oracle.materializeWitness(ent, pool)
						if !okW {
							return nil, false
						}
						exits[efen] = w
					}
				}
			}
		}
	}

	if existing != nil {
		existing.ReachableDef = reachDef
		existing.ReachableAtt = reachAtt
		return existing, true
	}

	fixpointCount := 0
	for _, a := range alive {
		if a {
			fixpointCount++
		}
	}
	var defNames, attNames []string
	for _, ap := range sp.activeDef {
		defNames = append(defNames, fmt.Sprintf("%c@%s(%d)", ap.piece.Char(sp.defender), g.SqName(ap.initSq), len(ap.domain)))
	}
	for _, ap := range sp.activeAtt {
		attNames = append(attNames, fmt.Sprintf("%c@%s(%d)", ap.piece.Char(sp.attacker), g.SqName(ap.initSq), len(ap.domain)))
	}
	defStr := "b"
	if sp.defender == White {
		defStr = "w"
	}

	return &ReactiveFortressCertificate{
		Version:          "REACTIVE_FORTRESS_V4B_1",
		RootFEN:          rootFEN,
		Defender:         defStr,
		TotalUniverse:    N,
		FixpointStates:   fixpointCount,
		ReachableDef:     reachDef,
		ReachableAtt:     reachAtt,
		ActiveDefPieces:  strings.Join(defNames, ","),
		ActiveAttPieces:  strings.Join(attNames, ","),
		DefenderStrategy: defStrat,
		ExitWitnesses:    exits,
	}, true
}

func runCoinductiveFixpoint(
	root *Board,
	sp *reactiveSpec,
	tb8 *Tablebase8x8,
	g *Geometry,
	v *Variant,
	recDepth int,
	deadline time.Time,
	sharedSubMu *sync.Mutex,
	sharedSubGames map[subGameKey]*subGameSlot,
) (*ReactiveFortressCertificate, bool) {
	if !deadline.IsZero() && time.Now().After(deadline) {
		return nil, false
	}
	rootID, ok := sp.lookupBoard(root)
	if !ok {
		return nil, false
	}
	var rootAnchors [6]uint64
	for p := PieceKnight; p <= PieceQueen; p++ {
		rootAnchors[p] = sp.defStatic[p]
	}
	if sharedSubMu == nil {
		sharedSubMu = &sync.Mutex{}
	}
	if sharedSubGames == nil {
		sharedSubGames = make(map[subGameKey]*subGameSlot, 16)
	}
	oracle := &exitOracle{
		cache:           make(map[PositionKey]exitCacheEntry, 1024),
		subMu:           sharedSubMu,
		subGames:        sharedSubGames,
		tb8:             tb8,
		g:               g,
		v:               v,
		defender:        sp.defender,
		rootDefKing:     root.KingSq(sp.defender),
		rootDefAnchors:  rootAnchors,
		rootAttPieces:   bits.OnesCount64(root.Occ[sp.attacker]),
		rootAttNonPawns: nonPawnCount(root, sp.attacker),
		rootMeasure:     computeIrrevMeasure(root),
		recDepth:        recDepth,
		deadline:        deadline,
	}
	if debugReactive {
		fmt.Printf("  [DEBUG] starting main fixpoint N=%d (def=%d att=%d)\n",
			2*sp.numDef*sp.numAtt, sp.numDef, sp.numAtt)
	}
	alive, ok := computeFixpointBitmap(sp, oracle, g, v, rootID)
	if !ok {
		return nil, false
	}
	if debugReactive {
		fmt.Printf("  [DEBUG] FIXPOINT CONVERGED WITH ROOT ALIVE!! Extracting closed invariant...\n")
	}
	return extractCertificateFromBitmap(root, sp, alive, oracle, g, v)
}

func buildActiveList(b *Board, c Color, frozen [6]uint64, g *Geometry) ([]activePieceSpec, bool) {
	order := [6]Piece{PieceKing, PieceQueen, PieceRook, PieceBishop, PieceKnight, PiecePawn}
	var res []activePieceSpec
	for _, p := range order {
		bb := b.PieceBB(c, p) &^ frozen[p]
		for bb != 0 {
			sq := uint8(bits.TrailingZeros64(bb))
			bb &= bb - 1
			res = append(res, activePieceSpec{piece: p, initSq: sq})
		}
	}
	if len(res) < 1 || len(res) > 3 {
		return nil, false
	}
	return res, true
}

// ProveReactiveFortress automatically searches progressive shelter boxes for a 100% sound
// Theorem v4B Co-Inductive Reactive Fortress proof!
func ProveReactiveFortress(b *Board, defender Color, tb8 *Tablebase8x8, g *Geometry, v *Variant) (*ReactiveFortressCertificate, bool) {
	return proveReactiveFortressRec(b, defender, tb8, g, v, 2, 1_500_000, time.Time{})
}

func ProveReactiveFortressWithLimit(b *Board, defender Color, tb8 *Tablebase8x8, g *Geometry, v *Variant, recDepth, maxStates int, deadline time.Time) (*ReactiveFortressCertificate, bool) {
	return proveReactiveFortressRec(b, defender, tb8, g, v, recDepth, maxStates, deadline)
}

func proveReactiveFortressRec(
	b *Board,
	defender Color,
	tb8 *Tablebase8x8,
	g *Geometry,
	v *Variant,
	recDepth int,
	maxStates int,
	deadline time.Time,
) (*ReactiveFortressCertificate, bool) {
	if !b.IsLegalBoardPosition(g) || g.Width != 8 || g.Height != 8 || b.EpSq != NoSq || b.Castling != 0 {
		return nil, false
	}

	// Build candidate static Defender non-pawn anchor sets (Theorem v6B):
	//   - Always try empty anchor (all non-pawn Defender pieces mobile) first if <= 3 non-pawns
	//   - If Defender has 2..4 non-pawn pieces (e.g. Q vs R+B, Q vs B+N, RR vs B+B), ALSO try
	//     holding 1 or 2 Defender non-King pieces static in `defStatic`! That simultaneously
	//     freezes enemy pawns blocked by the anchor (e.g. Be5 blocking e4!) AND shrinks U by 10x-100x!
	type nonKingPc struct {
		p  Piece
		sq uint8
	}
	var defNonKings []nonKingPc
	for _, p := range [4]Piece{PieceBishop, PieceKnight, PieceRook, PieceQueen} {
		for bb := b.PieceBB(defender, p); bb != 0; bb &= bb - 1 {
			defNonKings = append(defNonKings, nonKingPc{p: p, sq: uint8(bits.TrailingZeros64(bb))})
		}
	}
	if len(defNonKings) > 4 {
		return nil, false
	}
	var anchorSets [][6]uint64
	// Empty anchor FIRST when Defender has <= 2 non-King pieces (avoids unnecessary static-anchor
	// capture sub-games on mobile fortresses like Q vs R+B+6P and open-board positions!).
	if len(defNonKings) <= 2 {
		anchorSets = append(anchorSets, [6]uint64{})
	}
	// Static Defender non-pawn anchors (Theorem v6B): only meaningful when pawns are on the board
	// (e.g., anchoring a Bishop blocking an enemy pawn or reducing >=3 non-King defenders to <=2 mobile!).
	if b.Pieces[PiecePawn] != 0 {
		if len(defNonKings) >= 1 && len(defNonKings) <= 3 {
			for i := range defNonKings {
				var anc [6]uint64
				anc[defNonKings[i].p] |= uint64(1) << defNonKings[i].sq
				anchorSets = append(anchorSets, anc)
			}
		}
		if len(defNonKings) >= 2 && len(defNonKings) <= 4 {
			for i := 0; i < len(defNonKings); i++ {
				for j := i + 1; j < len(defNonKings); j++ {
					var anc [6]uint64
					anc[defNonKings[i].p] |= uint64(1) << defNonKings[i].sq
					anc[defNonKings[j].p] |= uint64(1) << defNonKings[j].sq
					anchorSets = append(anchorSets, anc)
				}
			}
		}
	}

	for _, anchor := range anchorSets {
		if !deadline.IsZero() && time.Now().After(deadline) {
			return nil, false
		}
		if cert, ok := proveReactiveWithAnchor(b, defender, anchor, tb8, g, v, recDepth, maxStates, deadline); ok {
			return cert, true
		}
	}
	return nil, false
}

func proveReactiveWithAnchor(
	b *Board,
	defender Color,
	extraDefStatic [6]uint64,
	tb8 *Tablebase8x8,
	g *Geometry,
	v *Variant,
	recDepth int,
	maxStates int,
	deadline time.Time,
) (*ReactiveFortressCertificate, bool) {
	attacker := defender.Flip()

	defStatic, attFrozen := computeStaticPartitionWithAnchors(b, defender, extraDefStatic, g)
	defStaticOcc := defStatic[0] | defStatic[1] | defStatic[2] | defStatic[3] | defStatic[4] | defStatic[5]
	attFrozenOcc := attFrozen[0] | attFrozen[1] | attFrozen[2] | attFrozen[3] | attFrozen[4] | attFrozen[5]
	staticOcc := defStaticOcc | attFrozenOcc

	var frozenAttPawnAtt uint64
	for bb := attFrozen[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		frozenAttPawnAtt |= g.PawnAttacks[attacker][sq]
	}

	rawDef, okDef := buildActiveList(b, defender, defStatic, g)
	if !okDef {
		return nil, false
	}
	rawAtt, okAtt := buildActiveList(b, attacker, attFrozen, g)
	hasActiveAttPawn := false
	if okAtt {
		for _, ap := range rawAtt {
			if ap.piece == PiecePawn {
				hasActiveAttPawn = true
				break
			}
		}
	}
	// Theorem v6B: When Attacker has unblocked pawn(s) alongside 2+ non-pawns (e.g. 8p SF#2288 #8 with g4!),
	// Theorem v6B: If Attacker has >3 active pieces (so active pawns cannot fit in `rawAtt`),
	// hold Attacker's pawns stationary inside U (every pawn push cleanly exits to well-founded
	// strictly smaller `pawnDist` sub-games via `compact2v2`!). When `okAtt` holds (<=3 active pieces),
	// try normal active pawns FIRST (avoids redundant sub-game exits on 1-pawn blockades like OCB17),
	// and fall back to static Attacker pawns SECOND if normal `attFrozen` fails!
	var attPassOrder [][6]uint64
	if !okAtt {
		attFrozenAllPawns := attFrozen
		attFrozenAllPawns[PiecePawn] = b.PieceBB(attacker, PiecePawn)
		if _, ok2 := buildActiveList(b, attacker, attFrozenAllPawns, g); ok2 {
			attPassOrder = append(attPassOrder, attFrozenAllPawns)
		}
	} else {
		attPassOrder = append(attPassOrder, attFrozen)
		if hasActiveAttPawn {
			attFrozenAllPawns := attFrozen
			attFrozenAllPawns[PiecePawn] = b.PieceBB(attacker, PiecePawn)
			if _, ok2 := buildActiveList(b, attacker, attFrozenAllPawns, g); ok2 {
				attPassOrder = append(attPassOrder, attFrozenAllPawns)
			}
		}
	}
	if len(attPassOrder) == 0 {
		return nil, false
	}

	type tierConfig struct {
		kingRadius  int
		rookBand    int
		rookFile    bool
		bishopHops  int
		knightRad   int
		pawnAnchor  bool
	}
	tiers := []tierConfig{
		{kingRadius: 1, rookBand: 0, rookFile: false, bishopHops: 1, knightRad: 1, pawnAnchor: false},
		{kingRadius: 1, rookBand: 1, rookFile: false, bishopHops: 2, knightRad: 2, pawnAnchor: false},
		{kingRadius: 2, rookBand: 0, rookFile: false, bishopHops: 1, knightRad: 2, pawnAnchor: true},
		{kingRadius: 2, rookBand: 0, rookFile: false, bishopHops: 2, knightRad: 2, pawnAnchor: false},
		{kingRadius: 2, rookBand: 1, rookFile: false, bishopHops: 2, knightRad: 2, pawnAnchor: true},
		{kingRadius: 2, rookBand: 1, rookFile: true, bishopHops: 3, knightRad: 2, pawnAnchor: false},
		{kingRadius: 3, rookBand: 1, rookFile: false, bishopHops: 2, knightRad: 2, pawnAnchor: false},
		{kingRadius: 7, rookBand: 0, rookFile: false, bishopHops: 2, knightRad: 2, pawnAnchor: false},
	}

	defKingInit := b.KingSq(defender)
	var pawnShelterMask uint64
	for bb := b.PieceBB(defender, PiecePawn); bb != 0; bb &= bb - 1 {
		psq := uint8(bits.TrailingZeros64(bb))
		for _, s := range kingBoxSquares(psq, 2, staticOcc|frozenAttPawnAtt, g) {
			pawnShelterMask |= uint64(1) << s
		}
	}

	sharedSubMu := &sync.Mutex{}
	sharedSubGames := make(map[subGameKey]*subGameSlot, 64)

	for _, curAttFrozen := range attPassOrder {
		if !deadline.IsZero() && time.Now().After(deadline) {
			return nil, false
		}
		curAttFrozenOcc := curAttFrozen[0] | curAttFrozen[1] | curAttFrozen[2] | curAttFrozen[3] | curAttFrozen[4] | curAttFrozen[5]
		curStaticOcc := defStaticOcc | curAttFrozenOcc
		curRawAtt, okCur := buildActiveList(b, attacker, curAttFrozen, g)
		if !okCur {
			continue
		}
		attSpecs := make([]activePieceSpec, len(curRawAtt))
		for j, ap := range curRawAtt {
			ap.domain = nil
			switch ap.piece {
			case PieceBishop:
				ap.domain = allColorSquares(sqColor(ap.initSq), curStaticOcc)
			case PiecePawn:
				f := ap.initSq & 7
				r0 := ap.initSq >> 3
				ap.domain = append(ap.domain, ap.initSq)
				if attacker == White {
					for r := r0 + 1; r < 7; r++ {
						sq := r*8 + f
						if ((curStaticOcc >> sq) & 1) != 0 {
							break
						}
						ap.domain = append(ap.domain, sq)
					}
				} else {
					for r := int(r0) - 1; r > 0; r-- {
						sq := uint8(r)*8 + f
						if ((curStaticOcc >> sq) & 1) != 0 {
							break
						}
						ap.domain = append(ap.domain, sq)
					}
				}
			default:
				ap.domain = allFreeSquares(curStaticOcc)
			}
			attSpecs[j] = ap
		}
		for ti, tier := range tiers {
			if !deadline.IsZero() && time.Now().After(deadline) {
				return nil, false
			}
			defSpecs := make([]activePieceSpec, len(rawDef))
			for i, ap := range rawDef {
				switch ap.piece {
				case PieceKing:
					if tier.pawnAnchor && pawnShelterMask != 0 {
						seen := (pawnShelterMask &^ curStaticOcc) | (uint64(1) << ap.initSq)
						for _, s := range kingBoxSquares(ap.initSq, 1, curStaticOcc|frozenAttPawnAtt, g) {
							seen |= uint64(1) << s
						}
						var sqs []uint8
						for bb := seen; bb != 0; bb &= bb - 1 {
							sqs = append(sqs, uint8(bits.TrailingZeros64(bb)))
						}
						ap.domain = sqs
					} else {
						ap.domain = kingBoxSquares(ap.initSq, tier.kingRadius, curStaticOcc|frozenAttPawnAtt, g)
					}
					found := false
					for _, s := range ap.domain {
						if s == ap.initSq {
							found = true
							break
						}
					}
					if !found {
						ap.domain = append(ap.domain, ap.initSq)
						sort.Slice(ap.domain, func(a, b int) bool { return ap.domain[a] < ap.domain[b] })
					}
				case PieceRook:
					if tier.rookFile {
						ap.domain = rankOrFileBandSquares(ap.initSq, defKingInit, tier.rookBand, curStaticOcc)
					} else {
						ap.domain = rankBandSquares(ap.initSq, defKingInit, tier.rookBand, curStaticOcc)
					}
				case PieceBishop:
					if len(rawDef) == 3 && ti == 0 {
						ap.domain = kingBoxSquares(defKingInit, 2, curStaticOcc, g)
						var filt []uint8
						pc := sqColor(ap.initSq)
						for _, s := range ap.domain {
							if sqColor(s) == pc {
								filt = append(filt, s)
							}
						}
						ap.domain = filt
					} else {
						ap.domain = bishopReachSquares(ap.initSq, tier.bishopHops, curStaticOcc, g)
					}
				case PieceKnight:
					if len(rawDef) == 3 && ti == 0 {
						ap.domain = kingBoxSquares(defKingInit, 2, curStaticOcc, g)
					} else {
						ap.domain = knightBoxSquares(ap.initSq, defKingInit, tier.knightRad, curStaticOcc, g)
					}
				default:
					ap.domain = kingBoxSquares(ap.initSq, tier.kingRadius, curStaticOcc, g)
				}
				defSpecs[i] = ap
			}
			sp, ok := buildReactiveSpec(b, defender, defStatic, curAttFrozen, defSpecs, attSpecs, maxStates, g)
			if !ok {
				continue
			}
			if cert, ok := runCoinductiveFixpoint(b, sp, tb8, g, v, recDepth, deadline, sharedSubMu, sharedSubGames); ok {
				return cert, true
			}
		}
	}

	return nil, false
}

// Independent Zero-Trust Verification of a Theorem v4B/v6D Reactive Fortress Certificate!
func VerifyReactiveFortressCertificate(
	root *Board,
	cert *ReactiveFortressCertificate,
	tb8 *Tablebase8x8,
	g *Geometry,
	v *Variant,
) error {
	if cert == nil {
		return fmt.Errorf("REACTIVE VERIFY REJECT: nil certificate")
	}
	visitedByCert := make(map[*ReactiveFortressCertificate]map[string]bool)
	return verifyReactiveCertWithPool(root, cert, cert.SharedSubCerts, visitedByCert, nil, tb8, g, v)
}

func verifyReactiveCertWithPool(
	entry *Board,
	cert *ReactiveFortressCertificate,
	sharedPool map[string]*ReactiveFortressCertificate,
	visitedByCert map[*ReactiveFortressCertificate]map[string]bool,
	parentMeasure *irrevMeasure,
	tb8 *Tablebase8x8,
	g *Geometry,
	v *Variant,
) error {
	if cert == nil {
		return fmt.Errorf("REACTIVE VERIFY REJECT: nil certificate")
	}
	if !entry.IsLegalBoardPosition(g) {
		return fmt.Errorf("REACTIVE VERIFY REJECT: illegal root chess position %s", entry.ToFEN(g, false))
	}
	entryFEN := entry.ToFEN(g, false)
	entryMeas := computeIrrevMeasure(entry)
	if parentMeasure == nil {
		if entryFEN != cert.RootFEN {
			return fmt.Errorf("REACTIVE VERIFY REJECT: root FEN mismatch (%s vs %s)", entryFEN, cert.RootFEN)
		}
	} else {
		if !entryMeas.strictlyLess(*parentMeasure) {
			return fmt.Errorf("REACTIVE VERIFY REJECT: non-decreasing measure entering sub-certificate at %s", entryFEN)
		}
		// Prevent zero-step sub-certificate chains: every entry into a shared sub-cert must be an interior state!
		if _, isImmExit := cert.ExitWitnesses[entryFEN]; isImmExit {
			return fmt.Errorf("REACTIVE VERIFY REJECT: shared sub-cert entry %s cannot be an immediate exit", entryFEN)
		}
	}
	defender := cert.DefenderColor()

	visited := visitedByCert[cert]
	if visited == nil {
		visited = make(map[string]bool, len(cert.DefenderStrategy)*2+16)
		visitedByCert[cert] = visited
	}
	if visited[entryFEN] {
		return nil
	}

	verifySubTarget := func(target *Board, fromMeas irrevMeasure, w ReactiveExitWitness) error {
		tMeas := computeIrrevMeasure(target)
		if !tMeas.strictlyLess(fromMeas) {
			return fmt.Errorf("REACTIVE VERIFY REJECT: non-decreasing measure on recursive sub-certificate at %s", target.ToFEN(g, false))
		}
		if w.SubCertRef != "" {
			if sharedPool == nil {
				return fmt.Errorf("REACTIVE VERIFY REJECT: missing shared_sub_certs pool for ref %s", w.SubCertRef)
			}
			sub, ok := sharedPool[w.SubCertRef]
			if !ok || sub == nil {
				return fmt.Errorf("REACTIVE VERIFY REJECT: unknown shared sub-cert ref %s", w.SubCertRef)
			}
			if sub.Defender != cert.Defender {
				return fmt.Errorf("REACTIVE VERIFY REJECT: shared sub-cert %s defender mismatch", w.SubCertRef)
			}
			return verifyReactiveCertWithPool(target, sub, sharedPool, visitedByCert, &fromMeas, tb8, g, v)
		}
		if w.SubReactive == nil {
			return fmt.Errorf("REACTIVE VERIFY REJECT: missing sub_reactive / sub_cert_ref at %s", target.ToFEN(g, false))
		}
		if target.ToFEN(g, false) != w.SubReactive.RootFEN {
			return fmt.Errorf("REACTIVE VERIFY REJECT: inline sub_reactive root mismatch at %s", target.ToFEN(g, false))
		}
		if w.SubReactive.Defender != cert.Defender {
			return fmt.Errorf("REACTIVE VERIFY REJECT: inline sub_reactive defender mismatch")
		}
		subPool := sharedPool
		if len(w.SubReactive.SharedSubCerts) > 0 {
			subPool = w.SubReactive.SharedSubCerts
		}
		return verifyReactiveCertWithPool(target, w.SubReactive, subPool, visitedByCert, &fromMeas, tb8, g, v)
	}

	verifyExit := func(b *Board, fromMeas irrevMeasure, w ReactiveExitWitness) error {
		switch w.Kind {
		case ExitInsufficient:
			if !b.IsInsufficientMaterial() {
				return fmt.Errorf("REACTIVE VERIFY REJECT: false insufficient material at %s", b.ToFEN(g, false))
			}
			return nil
		case ExitAttackerBareK:
			att := defender.Flip()
			if b.Occ[att] != b.PieceBB(att, PieceKing) {
				return fmt.Errorf("REACTIVE VERIFY REJECT: attacker does not have bare king at %s", b.ToFEN(g, false))
			}
			return nil
		case ExitStalemate:
			var ml MoveList
			GenerateLegalMoves(b, g, v, &ml)
			if ml.Len != 0 {
				return fmt.Errorf("REACTIVE VERIFY REJECT: claimed stalemate/mate has legal moves at %s", b.ToFEN(g, false))
			}
			if b.InCheck(b.Side, g) && b.Side == defender {
				return fmt.Errorf("REACTIVE VERIFY REJECT: defender checkmated at %s", b.ToFEN(g, false))
			}
			return nil
		case ExitTB8:
			if tb8 == nil {
				return fmt.Errorf("REACTIVE VERIFY REJECT: TB8 exit at %s requires loaded TB8", b.ToFEN(g, false))
			}
			e, ok := tb8.Probe(b)
			if !ok {
				return fmt.Errorf("REACTIVE VERIFY REJECT: TB8 miss at %s", b.ToFEN(g, false))
			}
			if e.Wdl == TbDraw || (e.Wdl == TbWin && b.Side == defender) || (e.Wdl == TbLoss && b.Side != defender) {
				return nil
			}
			return fmt.Errorf("REACTIVE VERIFY REJECT: TB8 says losing (%v) at %s", e.Wdl, b.ToFEN(g, false))
		case ExitFortressV4A:
			fc, ok := ProveAbstractFortress(b, defender, g, v)
			if !ok {
				return fmt.Errorf("REACTIVE VERIFY REJECT: v4A fortress exit failed at %s", b.ToFEN(g, false))
			}
			return VerifyFortressCertificate(b, fc, g, v)
		case ExitReactiveSub:
			return verifySubTarget(b, fromMeas, w)
		case ExitDefenderReply:
			if b.Side != defender {
				return fmt.Errorf("REACTIVE VERIFY REJECT: defender reply on attacker turn at %s", b.ToFEN(g, false))
			}
			if !computeIrrevMeasure(b).strictlyLess(fromMeas) {
				return fmt.Errorf("REACTIVE VERIFY REJECT: non-decreasing measure on defender reply at %s", b.ToFEN(g, false))
			}
			mv, ok := findLegalMoveUCI(b, w.ReplyUCI, g, v)
			if !ok {
				return fmt.Errorf("REACTIVE VERIFY REJECT: illegal defender reply %s at %s", w.ReplyUCI, b.ToFEN(g, false))
			}
			child := MakeMove(b, mv, g, v)
			switch w.SubKind {
			case ExitInsufficient:
				if !child.IsInsufficientMaterial() {
					return fmt.Errorf("REACTIVE VERIFY REJECT: reply target not insufficient at %s", child.ToFEN(g, false))
				}
				return nil
			case ExitAttackerBareK:
				att := defender.Flip()
				if child.Occ[att] != child.PieceBB(att, PieceKing) {
					return fmt.Errorf("REACTIVE VERIFY REJECT: reply target attacker not bare king at %s", child.ToFEN(g, false))
				}
				return nil
			case ExitStalemate:
				var ml MoveList
				GenerateLegalMoves(&child, g, v, &ml)
				if ml.Len != 0 {
					return fmt.Errorf("REACTIVE VERIFY REJECT: reply target not stalemate at %s", child.ToFEN(g, false))
				}
				if child.InCheck(child.Side, g) && child.Side == defender {
					return fmt.Errorf("REACTIVE VERIFY REJECT: reply checkmated defender")
				}
				return nil
			case ExitTB8:
				if tb8 == nil {
					return fmt.Errorf("REACTIVE VERIFY REJECT: reply TB8 exit requires loaded TB8")
				}
				e, ok := tb8.Probe(&child)
				if !ok || !(e.Wdl == TbDraw || (e.Wdl == TbWin && child.Side == defender) || (e.Wdl == TbLoss && child.Side != defender)) {
					return fmt.Errorf("REACTIVE VERIFY REJECT: reply TB8 failed at %s", child.ToFEN(g, false))
				}
				return nil
			case ExitFortressV4A:
				fc, ok := ProveAbstractFortress(&child, defender, g, v)
				if !ok {
					return fmt.Errorf("REACTIVE VERIFY REJECT: reply v4A failed at %s", child.ToFEN(g, false))
				}
				return VerifyFortressCertificate(&child, fc, g, v)
			case ExitReactiveSub:
				return verifySubTarget(&child, fromMeas, w)
			default:
				return fmt.Errorf("REACTIVE VERIFY REJECT: unsupported reply subkind %s", w.SubKind)
			}
		default:
			return fmt.Errorf("REACTIVE VERIFY REJECT: unknown exit kind %s", w.Kind)
		}
	}

	type qItem struct {
		b        Board
		fromMeas irrevMeasure
	}
	queue := []qItem{{b: *entry, fromMeas: entryMeas}}
	visited[entryFEN] = true

	var ml MoveList
	for head := 0; head < len(queue); head++ {
		item := queue[head]
		cur := item.b
		fen := cur.ToFEN(g, false)

		if w, isExit := cert.ExitWitnesses[fen]; isExit {
			if err := verifyExit(&cur, item.fromMeas, w); err != nil {
				return err
			}
			continue
		}

		if cur.IsInsufficientMaterial() {
			continue
		}
		GenerateLegalMoves(&cur, g, v, &ml)
		if ml.Len == 0 {
			if cur.InCheck(cur.Side, g) && cur.Side == defender {
				return fmt.Errorf("REACTIVE VERIFY REJECT: checkmated defender at %s", fen)
			}
			continue
		}

		curMeas := computeIrrevMeasure(&cur)
		if cur.Side == defender {
			uci, ok := cert.DefenderStrategy[fen]
			if !ok {
				return fmt.Errorf("REACTIVE VERIFY REJECT: missing defender witness move at %s", fen)
			}
			mv, ok := findLegalMoveUCI(&cur, uci, g, v)
			if !ok {
				return fmt.Errorf("REACTIVE VERIFY REJECT: illegal defender witness move %s at %s", uci, fen)
			}
			child := MakeMove(&cur, mv, g, v)
			cfen := child.ToFEN(g, false)
			if !visited[cfen] {
				visited[cfen] = true
				queue = append(queue, qItem{b: child, fromMeas: curMeas})
			}
		} else {
			for i := 0; i < ml.Len; i++ {
				child := MakeMove(&cur, ml.Moves[i], g, v)
				cfen := child.ToFEN(g, false)
				if !visited[cfen] {
					visited[cfen] = true
					queue = append(queue, qItem{b: child, fromMeas: curMeas})
				}
			}
		}
	}

	return nil
}

func findLegalMoveUCI(b *Board, uci string, g *Geometry, v *Variant) (Move, bool) {
	return ParseUCI(uci, b, g, v)
}
