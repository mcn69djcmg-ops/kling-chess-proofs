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

// Abstract Fortress Theorem v5: Hybrid Abstract-Exact Quotient-Graph Co-Inductive Prover!
//
// Bridges Theorem v4A (Cousot Abstract Interpretation over arbitrarily many pieces) and
// Theorem v4B (Exact Co-Inductive Concrete Reactive Fortress Automaton):
//
// Partitions ANY Standard 8x8 position (up to 32 pieces!) into 5 disjoint sets:
//   1. `DefStatic`  — Defender static pieces held motionless forever.
//   2. `ActiveDef`  — 1..3 frontline Defender pieces tracked EXACTLY inside shelter box `R_D`.
//   3. `AttFrozen`  — Attacker pieces proven 100% permanently immobilized across all 6 piece types (v4A).
//   4. `AttBG`      — ARBITRARILY MANY free roaming Attacker pieces (e.g. 2 Rooks behind a locked wall,
//                     or 3-4 free same-color Bishops roaming all 32 squares = 10^12+ states!),
//                     over-approximated by least-fixpoint `(BG_zone[0..6], BG_attacks)` over
//                     `PERM_WALL = DefStatic | AttFrozen` (treating ALL ActiveDef & ActiveAtt as EMPTY!).
//   5. `ActiveAtt`  — 1..3 frontline Attacker pieces tracked EXACTLY over their full reachable domains.
//
// 100% Soundness Invariants (H1-H4):
//   (H1) Background Isolation:
//        `(BG_zone_union | BG_attacks) & (DefStaticOcc | DefBoxUnion) == 0`, AND `AttFrozen` pieces
//        have zero legal moves against `DefStatic | DefBoxUnion`.
//   (H2) Safe Defender Transitions:
//        Every Defender witness move `from -> to` must obey `to ∉ (BG_zone_union | BG_attacks)` AND
//        `between(from, to) & BG_zone_union == 0` (guaranteed unobstructed, legal, and unrecapturable by AttBG!).
//   (H3) Universal Attacker Closure + Tempo-Pass Closure + BG-Interposition Closure:
//        From every Attacker-turn state `(A, d, a) ∈ W*`:
//          - Every legal concrete move of `ActiveAtt` stays in `W*` or hits a verified `AttBG`-preserving exit;
//          - If `AttBG != ∅` and Attacker's King is NOT in check: Tempo-Pass `(D, d, a)` MUST ALSO be in `W*`
//            (covers EVERY quiet move of ANY piece in `AttBG`!);
//          - If `AttBG != ∅` and Attacker's King IS in check along a ray intersecting `BG_zone_union`:
//            there must exist a safe H2 Defender move from `(d, a)` (not capturing Attacker's King) into `W*`!
//   (H4) Well-Founded Exits Preserving `AttBG`:
//        Every boundary exit preserves the full `BG_zone` / `BG_attacks` over-approximation (never claims
//        Bare-King or Insufficient-Material when `AttBG != ∅`), and recursive sub-proofs strictly decrease
//        the well-founded irreversible measure `(pieceCount, totalPawnDistToPromo)`.

type HybridExitKind string

const (
	HybridExitStalemate     HybridExitKind = "STALEMATE"
	HybridExitInsufficient  HybridExitKind = "INSUFFICIENT"
	HybridExitBareKing      HybridExitKind = "ATTACKER_BARE_KING"
	HybridExitFortressV4A   HybridExitKind = "FORTRESS_V4A"
	HybridExitHybridSub     HybridExitKind = "HYBRID_SUB"
	HybridExitDefenderReply HybridExitKind = "DEFENDER_REPLY"
)

type HybridExitWitness struct {
	Kind          HybridExitKind             `json:"kind"`
	ReplyUCI      string                     `json:"reply_uci,omitempty"`
	ReplyTarget   string                     `json:"reply_target_fen,omitempty"`
	SubKind       HybridExitKind             `json:"sub_kind,omitempty"`
	SubHybrid     *HybridFortressCertificate `json:"sub_hybrid,omitempty"`
	FortressMover string                     `json:"fortress_mover,omitempty"`
	FortressSqA   string                     `json:"fortress_sq_a,omitempty"`
	FortressSqB   string                     `json:"fortress_sq_b,omitempty"`
	Detail        string                     `json:"detail,omitempty"`
}

type HybridFortressCertificate struct {
	Version          string                       `json:"version"`
	RootFEN          string                       `json:"root_fen"`
	Defender         string                       `json:"defender"` // "w" or "b"
	BGPieceSquares   []string                     `json:"bg_piece_squares"`
	BGZoneMask       uint64                       `json:"bg_zone_mask,string"`
	BGAttacksMask    uint64                       `json:"bg_attacks_mask,string"`
	DefBoxMask       uint64                       `json:"def_box_mask,string"`
	FrozenAttMask    uint64                       `json:"frozen_att_mask,string"`
	ActiveDefPieces  string                       `json:"active_def_pieces"`
	ActiveAttPieces  string                       `json:"active_att_pieces"`
	BGAttPieces      string                       `json:"bg_att_pieces"`
	TotalUniverse    int                          `json:"total_universe_states"`
	FixpointStates   int                          `json:"fixpoint_states"`
	ReachableDef     int                          `json:"reachable_defender_states"`
	ReachableAtt     int                          `json:"reachable_attacker_states"`
	TempoPassChecked int                          `json:"tempo_pass_checked"`
	DefenderStrategy map[string]string            `json:"defender_strategy"` // Reduced-board FEN(no clocks, BG removed) -> legal UCI
	ExitWitnesses    map[string]HybridExitWitness `json:"exit_witnesses"`    // Reduced-board FEN -> verified exit
}

func (hc *HybridFortressCertificate) DefenderColor() Color {
	if hc.Defender == "w" {
		return White
	}
	return Black
}

func (hc *HybridFortressCertificate) Summary(g *Geometry) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("ABSTRACT FORTRESS PROOF CERTIFICATE [V5 HYBRID ABSTRACT-EXACT COINDUCTIVE] (%s >= DRAW)\n",
		hc.DefenderColor()))
	sb.WriteString(fmt.Sprintf("  Position: %s\n", hc.RootFEN))
	sb.WriteString(fmt.Sprintf("  Abstracted BG Attacker army (%d free pieces): [%s] | BG_zone=%d/64 sq | BG_attacks=%d/64 sq\n",
		len(hc.BGPieceSquares), hc.BGAttPieces,
		bits.OnesCount64(hc.BGZoneMask), bits.OnesCount64(hc.BGAttacksMask)))
	sb.WriteString(fmt.Sprintf("  Exact Frontline: Defender=[%s] vs Attacker=[%s] | Frozen Attacker=%d pieces\n",
		hc.ActiveDefPieces, hc.ActiveAttPieces, bits.OnesCount64(hc.FrozenAttMask)))
	sb.WriteString(fmt.Sprintf("  Quotient universe: %d states | Greatest fixpoint W*: %d states\n",
		hc.TotalUniverse, hc.FixpointStates))
	sb.WriteString(fmt.Sprintf("  Closed invariant: %d Defender states, %d Attacker states, %d Tempo-Pass checks, %d boundary exits\n",
		hc.ReachableDef, hc.ReachableAtt, hc.TempoPassChecked, len(hc.ExitWitnesses)))
	if mv, ok := hc.DefenderStrategy[stripBGPiecesFEN(hc.RootFEN, hc.BGPieceSquares, g)]; ok {
		sb.WriteString(fmt.Sprintf("  Root Defender witness move: %s\n", mv))
	}
	return sb.String()
}

func (hc *HybridFortressCertificate) SaveJSON(path string) error {
	data, err := json.MarshalIndent(hc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func stripBGPiecesFromBoard(b *Board, bgMask uint64, attacker Color, g *Geometry) Board {
	nb := *b
	nb.Occ[attacker] &^= bgMask
	for p := PiecePawn; p <= PieceKing; p++ {
		nb.Pieces[p] &^= bgMask
	}
	nb.RecomputeHash(g)
	return nb
}

func stripBGPiecesFEN(fen string, bgSquares []string, g *Geometry) string {
	b, err := BoardFromFEN(fen, g)
	if err != nil {
		return fen
	}
	var mask uint64
	for _, s := range bgSquares {
		if sq, ok := g.ParseSq(s); ok {
			mask |= uint64(1) << sq
		}
	}
	// Strip bits from whichever side owns them
	b.Occ[0] &^= mask
	b.Occ[1] &^= mask
	for p := PiecePawn; p <= PieceKing; p++ {
		b.Pieces[p] &^= mask
	}
	return b.ToFEN(g, false)
}

// Compute conservative reachability & attack footprint of a set of Attacker pieces over `permWall`
// (treating all non-permWall squares as EMPTY — 100% sound over-approximation!).
func computeBGAbstractZones(
	bgSeeds [6]uint64,
	attacker Color,
	permWall uint64,
	defAllMask uint64, // DefStaticOcc | DefBoxUnion (for pawn capture check)
	unblockableDef uint64,
	g *Geometry,
	v *Variant,
) (zones [6]uint64, zoneUnion uint64, attacks uint64) {
	zones = bgSeeds
	for p := PiecePawn; p <= PieceKing; p++ {
		zones[p] &^= permWall
	}
	kingForbidden := permWall | unblockableDef
	promoRank := uint8(0)
	startRank := uint8(6)
	if attacker == White {
		promoRank = 7
		startRank = 1
	}

	for {
		next := zones
		for bb := zones[PieceKnight]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next[PieceKnight] |= g.KnightAttacks[sq] &^ permWall
		}
		for bb := zones[PieceKing]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next[PieceKing] |= g.KingAttacks[sq] &^ kingForbidden
		}
		for bb := zones[PieceBishop]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next[PieceBishop] |= g.BishopAttacks(sq, permWall) &^ permWall
		}
		for bb := zones[PieceRook]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next[PieceRook] |= g.RookAttacks(sq, permWall) &^ permWall
		}
		for bb := zones[PieceQueen]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next[PieceQueen] |= g.QueenAttacks(sq, permWall) &^ permWall
		}
		for bb := zones[PiecePawn]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if diagHit := g.PawnAttacks[attacker][sq] & defAllMask; diagHit != 0 {
				next[PiecePawn] |= diagHit
			}
			var pushSq uint8
			var hasPush bool
			if attacker == White {
				if sq+8 < 64 {
					pushSq = sq + 8
					hasPush = true
				}
			} else {
				if sq >= 8 {
					pushSq = sq - 8
					hasPush = true
				}
			}
			if hasPush && ((permWall>>pushSq)&1) == 0 {
				if (pushSq >> 3) == promoRank {
					for _, pp := range v.PromotionPieces {
						next[pp] |= uint64(1) << pushSq
					}
				} else {
					next[PiecePawn] |= uint64(1) << pushSq
					if v.AllowDoublePawnPush && (sq>>3) == startRank {
						var dblSq uint8
						var hasDbl bool
						if attacker == White && pushSq+8 < 64 {
							dblSq = pushSq + 8
							hasDbl = true
						} else if attacker == Black && pushSq >= 8 {
							dblSq = pushSq - 8
							hasDbl = true
						}
						if hasDbl && ((permWall>>dblSq)&1) == 0 {
							next[PiecePawn] |= uint64(1) << dblSq
						}
					}
				}
			}
		}
		if next == zones {
			break
		}
		zones = next
	}

	for p := PiecePawn; p <= PieceKing; p++ {
		zoneUnion |= zones[p]
	}
	for bb := zones[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacks |= g.PawnAttacks[attacker][sq]
	}
	for bb := zones[PieceKnight]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacks |= g.KnightAttacks[sq]
	}
	for bb := zones[PieceKing]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacks |= g.KingAttacks[sq]
	}
	for bb := zones[PieceBishop]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacks |= g.BishopAttacks(sq, permWall)
	}
	for bb := zones[PieceRook]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacks |= g.RookAttacks(sq, permWall)
	}
	for bb := zones[PieceQueen]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacks |= g.QueenAttacks(sq, permWall)
	}
	return zones, zoneUnion, attacks
}

// Compute exact reachable squares of a single concrete ActiveAtt piece over `permWall`
// (starting from initSq). Sound over-approximation because real board has >= permWall blockers!
func activeAttReachableDomain(piece Piece, initSq uint8, attacker Color, permWall uint64, g *Geometry) []uint8 {
	if piece == PiecePawn {
		f := initSq & 7
		r0 := initSq >> 3
		sqs := []uint8{initSq}
		if attacker == White {
			for r := r0 + 1; r < 7; r++ {
				sq := r*8 + f
				if ((permWall >> sq) & 1) != 0 {
					break
				}
				sqs = append(sqs, sq)
			}
		} else {
			for r := int(r0) - 1; r > 0; r-- {
				sq := uint8(r)*8 + f
				if ((permWall >> sq) & 1) != 0 {
					break
				}
				sqs = append(sqs, sq)
			}
		}
		return sqs
	}
	seen := uint64(1) << initSq
	for {
		next := seen
		for bb := seen; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			switch piece {
			case PieceKing:
				next |= g.KingAttacks[sq] &^ permWall
			case PieceKnight:
				next |= g.KnightAttacks[sq] &^ permWall
			case PieceBishop:
				next |= g.BishopAttacks(sq, permWall) &^ permWall
			case PieceRook:
				next |= g.RookAttacks(sq, permWall) &^ permWall
			case PieceQueen:
				next |= g.QueenAttacks(sq, permWall) &^ permWall
			}
		}
		if next == seen {
			break
		}
		seen = next
	}
	var sqs []uint8
	for bb := seen; bb != 0; bb &= bb - 1 {
		sqs = append(sqs, uint8(bits.TrailingZeros64(bb)))
	}
	return sqs
}

// Check Rule (H2): Defender move `from -> to` is unobstructed and unrecapturable by `AttBG`!
func isDefenderMoveBGSafe(b *Board, mv Move, bgZoneUnion, bgAttacks uint64, g *Geometry) bool {
	to := mv.To()
	toBit := uint64(1) << to
	if ((bgZoneUnion | bgAttacks) & toBit) != 0 {
		return false
	}
	from := mv.From()
	p := b.PieceTypeAt(from)
	if p == PieceBishop || p == PieceRook || p == PieceQueen {
		between, ok := squaresBetween(from, to, g)
		if !ok || (between&bgZoneUnion) != 0 {
			return false
		}
	}
	return true
}

// computeHybridShieldableMask returns all squares strictly behind any `bgZoneUnion` square
// along any ray of any Defender sliding piece (B, R, Q) starting from any allowed Defender square,
// stopping at `permWall`. Rule (H1b): No ActiveAtt piece or AttKing-adjacent square may lie in it!
func computeHybridShieldableMask(
	fullRoot *Board,
	defender Color,
	defStatic [6]uint64,
	defBoxUnion uint64,
	permWall uint64,
	bgZoneUnion uint64,
	g *Geometry,
) uint64 {
	if bgZoneUnion == 0 {
		return 0
	}
	var hasLightB, hasDarkB bool
	for bb := fullRoot.PieceBB(defender, PieceBishop); bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		if sqColor(sq) == 0 {
			hasDarkB = true
		} else {
			hasLightB = true
		}
	}
	hasR := fullRoot.PieceBB(defender, PieceRook) != 0
	hasQ := fullRoot.PieceBB(defender, PieceQueen) != 0
	if !hasLightB && !hasDarkB && !hasR && !hasQ {
		return 0
	}

	var shieldable uint64
	traceDir := func(sq uint8, df, dr int) {
		f := int(sq&7) + df
		r := int(sq>>3) + dr
		passedBG := false
		for f >= 0 && f < 8 && r >= 0 && r < 8 {
			s := uint8(r*8 + f)
			bit := uint64(1) << s
			if (permWall & bit) != 0 {
				break
			}
			if passedBG {
				shieldable |= bit
			}
			if (bgZoneUnion & bit) != 0 {
				passedBG = true
			}
			f += df
			r += dr
		}
	}
	orthoDirs := [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}
	diagDirs := [4][2]int{{1, 1}, {1, -1}, {-1, 1}, {-1, -1}}

	if hasR || hasQ {
		origins := defStatic[PieceRook] | defStatic[PieceQueen] | defBoxUnion
		for bb := origins; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			for _, d := range orthoDirs {
				traceDir(sq, d[0], d[1])
			}
		}
	}
	if hasLightB || hasDarkB || hasQ {
		origins := defStatic[PieceBishop] | defStatic[PieceQueen] | defBoxUnion
		for bb := origins; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if !hasQ {
				col := sqColor(sq)
				if (col == 0 && !hasDarkB) || (col == 1 && !hasLightB) {
					continue
				}
			}
			for _, d := range diagDirs {
				traceDir(sq, d[0], d[1])
			}
		}
	}
	return shieldable
}

// Verify Rule (H4b): when a parent hybrid proof transitions into a recursive `HYBRID_SUB`,
// `subCert` MUST keep all parent BG piece counts abstracted (allowing clean relocation inside
// `parentBGZones[p] &^ redPos.Occ` if a concrete piece stepped onto an initial BG seed square)
// AND subsume every per-type `parentBGZones[p]`!
func verifySubHybridBGSubsumption(
	reducedSub *Board,
	subCert *HybridFortressCertificate,
	defender Color,
	parentBGCounts [6]uint8,
	parentBGZones [6]uint64,
	parentBGZoneUnion uint64,
	g *Geometry,
	v *Variant,
) (*Board, error) {
	hasParentBG := false
	for p := PiecePawn; p <= PieceKing; p++ {
		if parentBGCounts[p] > 0 {
			hasParentBG = true
			break
		}
	}
	if subCert == nil {
		return nil, fmt.Errorf("HYBRID VERIFY REJECT: nil sub_hybrid")
	}
	fullSub, err := BoardFromFEN(subCert.RootFEN+" 0 1", g)
	if err != nil || !fullSub.IsLegalBoardPosition(g) {
		return nil, fmt.Errorf("HYBRID VERIFY REJECT: invalid sub_hybrid root_fen %s", subCert.RootFEN)
	}
	if !hasParentBG {
		if fullSub.ToFEN(g, false) != reducedSub.ToFEN(g, false) {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid root mismatch without BG")
		}
		return &fullSub, nil
	}
	attacker := defender.Flip()
	if fullSub.Side != reducedSub.Side || fullSub.EpSq != reducedSub.EpSq || fullSub.Castling != reducedSub.Castling {
		return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid side/ep/castling mismatch")
	}
	if fullSub.Occ[defender] != reducedSub.Occ[defender] {
		return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid altered defender pieces")
	}
	for p := PiecePawn; p <= PieceKing; p++ {
		if fullSub.PieceBB(defender, p) != reducedSub.PieceBB(defender, p) {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid altered defender piece type %d", p)
		}
	}
	// Every extra Attacker piece in `fullSub` compared to `reducedSub` MUST match `parentBGCounts[p]`,
	// lie strictly inside `parentBGZones[p] &^ reducedSub.AllOcc()`, AND be abstracted in `subCert.BGPieceSquares`!
	var addedMask uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		fBB := fullSub.PieceBB(attacker, p)
		rBB := reducedSub.PieceBB(attacker, p)
		if (rBB &^ fBB) != 0 {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid dropped concrete attacker piece %d", p)
		}
		diff := fBB &^ rBB
		if bits.OnesCount64(diff) != int(parentBGCounts[p]) {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid injected wrong count of BG piece %d (%d vs %d)",
				p, bits.OnesCount64(diff), parentBGCounts[p])
		}
		if (diff &^ parentBGZones[p]) != 0 || (diff&reducedSub.AllOcc()) != 0 {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid placed BG piece %d outside parent BG_zone", p)
		}
		addedMask |= diff
	}

	var subBGSeeds [6]uint64
	var subBGMask uint64
	for _, s := range subCert.BGPieceSquares {
		sq, ok := g.ParseSq(s)
		if !ok {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: bad sub BG square %s", s)
		}
		c, p, present := fullSub.PieceAt(sq)
		if !present || c != attacker || p == PieceKing {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub BG square %s invalid", s)
		}
		bit := uint64(1) << sq
		if (subBGMask & bit) != 0 {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: duplicate sub BG square %s", s)
		}
		subBGSeeds[p] |= bit
		subBGMask |= bit
	}
	if (addedMask &^ subBGMask) != 0 {
		return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid did not abstract inherited AttBG pieces")
	}
	var subDefStatic [6]uint64
	subDefStatic[PiecePawn] = fullSub.PieceBB(defender, PiecePawn)
	subDefStaticOcc := subDefStatic[PiecePawn]
	subDefAll := subDefStaticOcc | subCert.DefBoxMask
	if (parentBGZoneUnion & subDefAll) != 0 {
		return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid DefBox/DefStatic overlaps parent BG_zone")
	}
	subAttFrozen := computeHybridFrozenAttacker(&fullSub, defender, subDefStatic, subCert.DefBoxMask, g)
	subFrozenOcc := subAttFrozen[0] | subAttFrozen[1] | subAttFrozen[2] | subAttFrozen[3] | subAttFrozen[4] | subAttFrozen[5]
	subPermWall := subDefStaticOcc | subFrozenOcc
	var subUnblockable uint64
	for bb := subDefStatic[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		subUnblockable |= g.PawnAttacks[defender][sq]
	}
	subBGZones, _, _ := computeBGAbstractZones(subBGSeeds, attacker, subPermWall, subDefAll, subUnblockable, g, v)
	for p := PiecePawn; p <= PieceKing; p++ {
		if (parentBGZones[p] &^ subBGZones[p]) != 0 {
			return nil, fmt.Errorf("HYBRID VERIFY REJECT: sub_hybrid BG_zone does not subsume parent BG_zone for piece %d", p)
		}
	}
	return &fullSub, nil
}

// Check if Attacker's King at `b` is in check AND any sliding checker ray intersects `bgZoneUnion`
// (meaning a background `AttBG` piece could theoretically interpose the check!).
func canBGInterposeAttCheck(b *Board, attacker Color, bgZoneUnion uint64, g *Geometry) bool {
	if bgZoneUnion == 0 {
		return false
	}
	attK := b.KingSq(attacker)
	defender := attacker.Flip()
	// Find all Defender sliding attackers giving check to attK
	occ := b.AllOcc()
	orthoCheckers := g.RookAttacks(attK, occ) & (b.PieceBB(defender, PieceRook) | b.PieceBB(defender, PieceQueen))
	diagCheckers := g.BishopAttacks(attK, occ) & (b.PieceBB(defender, PieceBishop) | b.PieceBB(defender, PieceQueen))
	sliders := orthoCheckers | diagCheckers
	nonSliders := (g.KnightAttacks[attK] & b.PieceBB(defender, PieceKnight)) |
		(g.PawnAttacks[attacker][attK] & b.PieceBB(defender, PiecePawn))
	totalCheckers := bits.OnesCount64(sliders | nonSliders)
	if totalCheckers != 1 || nonSliders != 0 {
		// Double check or knight/pawn check cannot be interposed by any piece!
		return false
	}
	chkSq := uint8(bits.TrailingZeros64(sliders))
	between, ok := squaresBetween(chkSq, attK, g)
	return ok && (between&bgZoneUnion) != 0
}

// Compute simultaneous all-piece frozen Attacker set against `defStatic` AND `defBoxUnion`!
// Every piece in `attFrozen` is 100% immobilized regardless of where `ActiveDef` stands inside `defBoxUnion`.
func computeHybridFrozenAttacker(
	b *Board,
	defender Color,
	defStatic [6]uint64,
	defBoxUnion uint64,
	g *Geometry,
) [6]uint64 {
	attacker := defender.Flip()
	var defStaticOcc uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		defStaticOcc |= defStatic[p]
	}
	defUnion := defStaticOcc | defBoxUnion

	var unblockableDef uint64
	for _, p := range [3]Piece{PiecePawn, PieceKnight, PieceKing} {
		for bb := defStatic[p]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			switch p {
			case PiecePawn:
				unblockableDef |= g.PawnAttacks[defender][sq]
			case PieceKnight:
				unblockableDef |= g.KnightAttacks[sq]
			case PieceKing:
				unblockableDef |= g.KingAttacks[sq]
			}
		}
	}

	var attFrozen [6]uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		attFrozen[p] = b.PieceBB(attacker, p) &^ defUnion
	}
	allOnes := g.BoardMask
	for {
		changed := false
		attAll := attFrozen[0] | attFrozen[1] | attFrozen[2] | attFrozen[3] | attFrozen[4] | attFrozen[5]
		wall := defStaticOcc | attAll
		var next [6]uint64

		for bb := attFrozen[PiecePawn]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.PawnAttacks[attacker][sq] & defUnion) != 0 {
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
			if (g.KingAttacks[sq] &^ (attAll | unblockableDef)) != 0 {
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
	return attFrozen
}

type hybridContext struct {
	defender      Color
	attacker      Color
	hasBG         bool
	bgSeeds       [6]uint64
	bgCounts      [6]uint8
	bgMask        uint64
	bgSquares     []string
	bgZones       [6]uint64
	bgZoneUnion   uint64
	bgAttacks     uint64
	defBoxUnion   uint64
	defStaticOcc  uint64
	trueFrozenOcc uint64
	rootMeasure   irrevMeasure
	rootAttPieces int
	recDepth      int
	deadline      time.Time
	g             *Geometry
	v             *Variant
}

type hybridExitCacheEntry struct {
	safe    bool
	witness HybridExitWitness
}

type hybridExitOracle struct {
	mu       sync.RWMutex
	cache    map[PositionKey]hybridExitCacheEntry
	subMu    *sync.Mutex
	subGames map[hybridSubKey]*hybridSubSlot
	ctx      *hybridContext
}

// Verify a reduced-board exit `b` (with `AttBG` stripped from `b`) as Defender >= Draw
// WHILE CONSERVATIVELY PRESERVING ALL `AttBG` PIECES via `ctx.bgZones`!
func (heo *hybridExitOracle) checkLeafNoReply(b *Board) (hybridExitCacheEntry, bool) {
	ctx := heo.ctx
	attacker := ctx.attacker

	// 1. Bare King / Insufficient Material ONLY valid if `AttBG` is EMPTY!
	if !ctx.hasBG {
		if b.IsInsufficientMaterial() {
			return hybridExitCacheEntry{safe: true, witness: HybridExitWitness{Kind: HybridExitInsufficient}}, true
		}
		if b.Occ[attacker] == b.PieceBB(attacker, PieceKing) {
			return hybridExitCacheEntry{safe: true, witness: HybridExitWitness{Kind: HybridExitBareKing}}, true
		}
	}

	// 2. Terminal moves check on reduced board (note: NEVER claim Attacker OR Defender stalemate if `hasBG`!)
	var ml MoveList
	GenerateLegalMoves(b, ctx.g, ctx.v, &ml)
	if ml.Len == 0 {
		if b.InCheck(b.Side, ctx.g) {
			if b.Side == ctx.defender {
				return hybridExitCacheEntry{safe: false}, true
			}
			if !ctx.hasBG || !canBGInterposeAttCheck(b, attacker, ctx.bgZoneUnion, ctx.g) {
				return hybridExitCacheEntry{safe: true, witness: HybridExitWitness{Kind: HybridExitStalemate, Detail: "attacker_checkmated"}}, true
			}
			return hybridExitCacheEntry{safe: false}, true
		}
		if !ctx.hasBG {
			return hybridExitCacheEntry{safe: true, witness: HybridExitWitness{Kind: HybridExitStalemate}}, true
		}
		// When `hasBG`, neither Attacker stalemate (can Tempo-Pass via BG) nor Defender stalemate
		// (BG could shield an ActiveAtt slider ray) is accepted!
		return hybridExitCacheEntry{safe: false}, false
	}

	// 3. v4A Abstract Fortress check WITH FULL `AttBG` CONSERVATIVELY MERGED INTO `attMobileSeeds`!
	//    (Only run when Attacker lost material or pawn pushed so we don't spam unreachable exits!)
	if b.EpSq == NoSq && computeIrrevMeasure(b).strictlyLess(ctx.rootMeasure) && (b.Occ[ctx.defender]&ctx.bgZoneUnion) == 0 {
		st := abstractStateFromBoard(b, ctx.defender, ctx.g)
		// Conservatively merge ALL background `AttBG` pieces via their FULL prior `ctx.bgZones`!
		for p := PiecePawn; p <= PieceKing; p++ {
			if ctx.bgCounts[p] > 0 {
				st.attCounts[p] += ctx.bgCounts[p]
				st.attMobileSeeds[p] |= ctx.bgZones[p] &^ st.defOcc()
			}
		}
		if cert, ok := proveAbstractRec(&st, 0, ctx.g, ctx.v); ok {
			if err := verifyFortressState(&st, cert, ctx.g, ctx.v); err == nil {
				return hybridExitCacheEntry{
					safe: true,
					witness: HybridExitWitness{
						Kind:          HybridExitFortressV4A,
						FortressMover: string([]byte{cert.MoverPiece.Char(ctx.defender)}),
						FortressSqA:   ctx.g.SqName(cert.CycleSqA),
						FortressSqB:   ctx.g.SqName(cert.CycleSqB),
						Detail:        "v4A passive with full BG_zone verified",
					},
				}, true
			}
		}
	}

	// 4. Recursive Hybrid Sub-Proof on strictly smaller well-founded measure!
	//    Uses shared `subGames` cache so each material/skeleton sub-game is solved AT MOST ONCE!
	if ctx.recDepth > 0 && computeIrrevMeasure(b).strictlyLess(ctx.rootMeasure) &&
		b.EpSq == NoSq && b.Castling == 0 &&
		(bits.OnesCount64(b.Occ[attacker]) < ctx.rootAttPieces || ctx.hasBG) {
		if subCert, ok := heo.probeOrSolveSubHybrid(b); ok {
			return hybridExitCacheEntry{
				safe: true,
				witness: HybridExitWitness{
					Kind:      HybridExitHybridSub,
					SubHybrid: subCert,
					Detail:    fmt.Sprintf("sub_def=%d sub_att=%d", subCert.ReachableDef, subCert.ReachableAtt),
				},
			}, true
		}
	}

	return hybridExitCacheEntry{safe: false}, false
}

type hybridSubKey struct {
	defPawns  uint64
	attPawns  uint64
	defCounts [6]uint8
	attCounts [6]uint8
	bishopPar uint8
}

type solvedHybridSub struct {
	valid       bool
	sp          *reactiveSpec
	alive       []bool
	ctx         *hybridContext
	oracle      *hybridExitOracle
}

type hybridSubSlot struct {
	done chan struct{}
	sub  *solvedHybridSub
}

func makeHybridSubKey(b *Board, defender Color) hybridSubKey {
	attacker := defender.Flip()
	k := hybridSubKey{
		defPawns: b.PieceBB(defender, PiecePawn),
		attPawns: b.PieceBB(attacker, PiecePawn),
	}
	var bp uint8
	for p := PiecePawn; p <= PieceKing; p++ {
		k.defCounts[p] = uint8(bits.OnesCount64(b.PieceBB(defender, p)))
		k.attCounts[p] = uint8(bits.OnesCount64(b.PieceBB(attacker, p)))
	}
	for bb := b.PieceBB(defender, PieceBishop); bb != 0; bb &= bb - 1 {
		bp |= 1 << sqColor(uint8(bits.TrailingZeros64(bb)))
	}
	for bb := b.PieceBB(attacker, PieceBishop); bb != 0; bb &= bb - 1 {
		bp |= 1 << (2 + sqColor(uint8(bits.TrailingZeros64(bb))))
	}
	k.bishopPar = bp
	return k
}

func (heo *hybridExitOracle) probeOrSolveSubHybrid(b *Board) (*HybridFortressCertificate, bool) {
	ctx := heo.ctx
	if !ctx.deadline.IsZero() && time.Now().After(ctx.deadline) {
		return nil, false
	}
	attacker := ctx.attacker
	fullB := *b
	occ := b.AllOcc()
	// Re-inject parent BG seeds; if a concrete piece stepped onto an original seed square,
	// cleanly pick an unoccupied representative square inside `ctx.bgZones[p]` (same bishop parity!).
	var injectedMask uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		if ctx.bgCounts[p] == 0 {
			continue
		}
		seeds := ctx.bgSeeds[p]
		for seeds != 0 {
			sq := uint8(bits.TrailingZeros64(seeds))
			seeds &= seeds - 1
			targetSq := sq
			if ((occ | injectedMask) & (uint64(1) << sq)) != 0 {
				cand := ctx.bgZones[p] &^ (occ | injectedMask)
				found := false
				for cand != 0 {
					csq := uint8(bits.TrailingZeros64(cand))
					cand &= cand - 1
					if p == PieceBishop && sqColor(csq) != sqColor(sq) {
						continue
					}
					targetSq = csq
					found = true
					break
				}
				if !found {
					return nil, false
				}
			}
			bit := uint64(1) << targetSq
			fullB.Pieces[p] |= bit
			fullB.Occ[attacker] |= bit
			injectedMask |= bit
		}
	}
	fullB.RecomputeHash(ctx.g)
	if !fullB.IsLegalBoardPosition(ctx.g) {
		return nil, false
	}

	sk := makeHybridSubKey(b, ctx.defender)
	heo.subMu.Lock()
	slot, exists := heo.subGames[sk]
	if !exists {
		if len(heo.subGames) >= 48 {
			heo.subMu.Unlock()
			return nil, false
		}
		slot = &hybridSubSlot{done: make(chan struct{})}
		heo.subGames[sk] = slot
		heo.subMu.Unlock()

		// Solve ONCE with wide sub-game universe (so ANY coordinate of this material skeleton probes in O(1)!)
		solved := solveHybridSubGame(&fullB, injectedMask, ctx, heo.subMu, heo.subGames)
		slot.sub = solved
		close(slot.done)
	} else {
		heo.subMu.Unlock()
		<-slot.done
	}

	sub := slot.sub
	if sub == nil || !sub.valid {
		return nil, false
	}
	// Check if `b` (reduced sub-board) is inside `sub.sp` and alive in `sub.alive`!
	redSub := stripBGPiecesFromBoard(&fullB, injectedMask, attacker, ctx.g)
	rid, ok := sub.sp.lookupBoard(&redSub)
	if !ok || !sub.alive[rid] {
		return nil, false
	}
	// If `injectedMask` relocated a BG piece vs the cached sub-game's initial `bgMask`, align `sub.ctx.bgSquares` via a local copy
	useCtx := sub.ctx
	if injectedMask != sub.ctx.bgMask {
		var sqs []string
		for m := injectedMask; m != 0; m &= m - 1 {
			sqs = append(sqs, ctx.g.SqName(uint8(bits.TrailingZeros64(m))))
		}
		sort.Strings(sqs)
		cCopy := *sub.ctx
		cCopy.bgMask = injectedMask
		cCopy.bgSquares = sqs
		useCtx = &cCopy
	}
	cert, ok := extractHybridCertificate(&fullB, &redSub, sub.sp, sub.alive, sub.oracle, useCtx)
	if !ok {
		return nil, false
	}
	if _, err := verifySubHybridBGSubsumption(b, cert, ctx.defender, ctx.bgCounts, ctx.bgZones, ctx.bgZoneUnion, ctx.g, ctx.v); err != nil {
		return nil, false
	}
	return cert, true
}

func solveHybridSubGame(fullB *Board, requiredBGMask uint64, parentCtx *hybridContext, sharedSubMu *sync.Mutex, sharedSubGames map[hybridSubKey]*hybridSubSlot) *solvedHybridSub {
	g := parentCtx.g
	v := parentCtx.v
	defender := parentCtx.defender
	attacker := defender.Flip()

	var defStatic [6]uint64
	defStatic[PiecePawn] = fullB.PieceBB(defender, PiecePawn)
	defStaticOcc := defStatic[PiecePawn]
	rawDef, okDef := buildActiveList(fullB, defender, defStatic, g)
	if !okDef || len(rawDef) > 2 {
		return &solvedHybridSub{valid: false}
	}

	// Build compact sub-game Defender shelter around `fullB`'s Defender King (radius 2)
	initAttFrozen := computeHybridFrozenAttacker(fullB, defender, defStatic, 0, g)
	initStaticOcc := defStaticOcc | initAttFrozen[0] | initAttFrozen[1] | initAttFrozen[2] |
		initAttFrozen[3] | initAttFrozen[4] | initAttFrozen[5]
	var initAttPawnAtt uint64
	for bb := initAttFrozen[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		initAttPawnAtt |= g.PawnAttacks[attacker][sq]
	}

	defKingInit := fullB.KingSq(defender)
	defKingColor := sqColor(defKingInit)

	sameColModes := []bool{true, false}
	if parentCtx.bgCounts[PieceBishop] > 0 && parentCtx.bgCounts[PieceQueen] == 0 && parentCtx.bgCounts[PieceRook] == 0 {
		sameColModes = []bool{true}
	}
	for _, sameCol := range sameColModes {
		defSpecs := make([]activePieceSpec, len(rawDef))
		var defBoxUnion uint64
		for i, ap := range rawDef {
			var dom []uint8
			switch ap.piece {
			case PieceKing:
				cand := kingBoxSquares(ap.initSq, 2, initStaticOcc|initAttPawnAtt, g)
				if sameCol {
					for _, s := range cand {
						if sqColor(s) == defKingColor {
							dom = append(dom, s)
						}
					}
				} else {
					dom = cand
				}
			case PieceRook:
				dom = rankBandSquares(ap.initSq, defKingInit, 1, initStaticOcc)
			case PieceBishop:
				dom = bishopReachSquares(ap.initSq, 2, initStaticOcc, g)
			default:
				dom = kingBoxSquares(ap.initSq, 2, initStaticOcc, g)
			}
			hasInit := false
			for _, s := range dom {
				if s == ap.initSq {
					hasInit = true
					break
				}
			}
			if !hasInit {
				dom = append(dom, ap.initSq)
				sort.Slice(dom, func(a, b int) bool { return dom[a] < dom[b] })
			}
			ap.domain = dom
			defSpecs[i] = ap
			for _, s := range dom {
				defBoxUnion |= uint64(1) << s
			}
		}

		attFrozen := computeHybridFrozenAttacker(fullB, defender, defStatic, defBoxUnion, g)
		attFrozenOcc := attFrozen[0] | attFrozen[1] | attFrozen[2] | attFrozen[3] | attFrozen[4] | attFrozen[5]
		permWall := defStaticOcc | attFrozenOcc
		if (defBoxUnion & permWall) != 0 {
			continue
		}
		defAllMask := defStaticOcc | defBoxUnion
		var unblockableDef uint64
		for bb := defStatic[PiecePawn]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			unblockableDef |= g.PawnAttacks[defender][sq]
		}

		var bgSeeds [6]uint64
		var bgCounts [6]uint8
		var bgMask uint64
		var bgSquares []string
		for p := PiecePawn; p <= PieceQueen; p++ {
			rem := fullB.PieceBB(attacker, p) &^ attFrozen[p]
			for rem != 0 {
				sq := uint8(bits.TrailingZeros64(rem))
				rem &= rem - 1
				var singleSeed [6]uint64
				singleSeed[p] = uint64(1) << sq
				_, zU, aU := computeBGAbstractZones(singleSeed, attacker, permWall, defAllMask, unblockableDef, g, v)
				if ((zU | aU) & defAllMask) == 0 {
					bgSeeds[p] |= uint64(1) << sq
					bgCounts[p]++
					bgMask |= uint64(1) << sq
					bgSquares = append(bgSquares, g.SqName(sq))
				}
			}
		}
		sort.Strings(bgSquares)
		if (requiredBGMask &^ bgMask) != 0 {
			continue
		}
		bgZones, bgZoneUnion, bgAttacks := computeBGAbstractZones(bgSeeds, attacker, permWall, defAllMask, unblockableDef, g, v)
		if ((bgZoneUnion | bgAttacks) & defAllMask) != 0 {
			continue
		}
		subsumed := true
		for p := PiecePawn; p <= PieceKing; p++ {
			if (parentCtx.bgZones[p] &^ bgZones[p]) != 0 {
				subsumed = false
				break
			}
		}
		if !subsumed {
			continue
		}

		// Theorem v6C: hold all non-BG Attacker pawns static inside U (`uAttStatic`),
		// keeping `attFrozen` / `permWall` 100% pure for BG_zone over-approximation!
		uAttStatic := attFrozen
		var excludedAtt [6]uint64
		for p := PiecePawn; p <= PieceKing; p++ {
			excludedAtt[p] = attFrozen[p] | bgSeeds[p]
		}
		rawAtt, okAtt := buildActiveList(fullB, attacker, excludedAtt, g)
		if !okAtt || len(rawAtt) > 2 {
			uAttStatic[PiecePawn] = fullB.PieceBB(attacker, PiecePawn) &^ bgSeeds[PiecePawn]
			excludedAtt[PiecePawn] = uAttStatic[PiecePawn] | bgSeeds[PiecePawn]
			rawAtt, okAtt = buildActiveList(fullB, attacker, excludedAtt, g)
			if !okAtt || len(rawAtt) > 2 {
				continue
			}
		}
		attSpecs := make([]activePieceSpec, len(rawAtt))
		var activeAttReachUnion uint64
		for j, ap := range rawAtt {
			ap.domain = activeAttReachableDomain(ap.piece, ap.initSq, attacker, permWall, g)
			attSpecs[j] = ap
			for _, s := range ap.domain {
				activeAttReachUnion |= uint64(1) << s
				if ap.piece == PieceKing {
					activeAttReachUnion |= g.KingAttacks[s]
				}
			}
		}
		shieldable := computeHybridShieldableMask(fullB, defender, defStatic, defBoxUnion, permWall, bgZoneUnion, g)
		if (shieldable & activeAttReachUnion) != 0 {
			continue
		}

		reducedRoot := stripBGPiecesFromBoard(fullB, bgMask, attacker, g)
		sp, ok := buildReactiveSpec(&reducedRoot, defender, defStatic, uAttStatic, defSpecs, attSpecs, 120_000, g)
		if !ok {
			continue
		}
		subCtx := &hybridContext{
			defender:      defender,
			attacker:      attacker,
			hasBG:         bgMask != 0,
			bgSeeds:       bgSeeds,
			bgCounts:      bgCounts,
			bgMask:        bgMask,
			bgSquares:     bgSquares,
			bgZones:       bgZones,
			bgZoneUnion:   bgZoneUnion,
			bgAttacks:     bgAttacks,
			defBoxUnion:   defBoxUnion,
			defStaticOcc:  defStaticOcc,
			trueFrozenOcc: attFrozenOcc,
			rootMeasure:   computeIrrevMeasure(&reducedRoot),
			rootAttPieces: bits.OnesCount64(reducedRoot.Occ[attacker]),
			recDepth:      parentCtx.recDepth - 1,
			deadline:      parentCtx.deadline,
			g:             g,
			v:             v,
		}
		alive, oracle, okFP := computeHybridFixpoint(nil, sp, subCtx, sharedSubMu, sharedSubGames)
		if okFP {
			return &solvedHybridSub{
				valid:  true,
				sp:     sp,
				alive:  alive,
				ctx:    subCtx,
				oracle: oracle,
			}
		}
	}
	return &solvedHybridSub{valid: false}
}

func (heo *hybridExitOracle) check(b *Board) hybridExitCacheEntry {
	key := b.Key()
	heo.mu.RLock()
	if e, ok := heo.cache[key]; ok {
		heo.mu.RUnlock()
		return e
	}
	heo.mu.RUnlock()

	res := heo.compute(b)

	heo.mu.Lock()
	heo.cache[key] = res
	heo.mu.Unlock()
	return res
}

func (heo *hybridExitOracle) compute(b *Board) hybridExitCacheEntry {
	if e, decided := heo.checkLeafNoReply(b); decided {
		return e
	}
	ctx := heo.ctx
	// If Defender's turn right after an Attacker capture/pawn-push that strictly decreased measure:
	// try H2-safe legal Defender replies (captures first)!
	if b.Side == ctx.defender && computeIrrevMeasure(b).strictlyLess(ctx.rootMeasure) {
		var ml MoveList
		GenerateLegalMoves(b, ctx.g, ctx.v, &ml)
		for i := 0; i < ml.Len; i++ {
			mv := ml.Moves[i]
			if !mv.IsCapture() && ml.Len > 4 {
				continue
			}
			// Rule (H2): Defender reply MUST NOT land on or slide through `BG_zone` / `BG_attacks`!
			if !isDefenderMoveBGSafe(b, mv, ctx.bgZoneUnion, ctx.bgAttacks, ctx.g) {
				continue
			}
			child := MakeMove(b, mv, ctx.g, ctx.v)
			if ctx.hasBG && child.InCheck(ctx.attacker, ctx.g) && canBGInterposeAttCheck(&child, ctx.attacker, ctx.bgZoneUnion, ctx.g) {
				continue
			}
			if e2, decided := heo.checkLeafNoReply(&child); decided && e2.safe {
				return hybridExitCacheEntry{
					safe: true,
					witness: HybridExitWitness{
						Kind:          HybridExitDefenderReply,
						ReplyUCI:      mv.UCI(ctx.g),
						ReplyTarget:   child.ToFEN(ctx.g, false),
						SubKind:       e2.witness.Kind,
						SubHybrid:     e2.witness.SubHybrid,
						FortressMover: e2.witness.FortressMover,
						FortressSqA:   e2.witness.FortressSqA,
						FortressSqB:   e2.witness.FortressSqB,
						Detail:        e2.witness.Detail,
					},
				}
			}
		}
	}
	return hybridExitCacheEntry{safe: false}
}

func computeHybridFixpoint(
	reducedRoot *Board,
	sp *reactiveSpec,
	ctx *hybridContext,
	sharedSubMu *sync.Mutex,
	sharedSubGames map[hybridSubKey]*hybridSubSlot,
) ([]bool, *hybridExitOracle, bool) {
	watchRootID := -1
	if reducedRoot != nil {
		rid, ok := sp.lookupBoard(reducedRoot)
		if !ok {
			return nil, nil, false
		}
		watchRootID = rid
	}

	N := 2 * sp.numDef * sp.numAtt
	alive := make([]bool, N)
	g := ctx.g
	v := ctx.v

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
		return nil, nil, false
	}

	if sharedSubMu == nil {
		sharedSubMu = &sync.Mutex{}
	}
	if sharedSubGames == nil {
		sharedSubGames = make(map[hybridSubKey]*hybridSubSlot, 32)
	}
	oracle := &hybridExitOracle{
		cache:    make(map[PositionKey]hybridExitCacheEntry, 1024),
		subMu:    sharedSubMu,
		subGames: sharedSubGames,
		ctx:      ctx,
	}

	nextAlive := make([]bool, N)
	converged := false
	for round := 0; round < 2000; round++ {
		if !ctx.deadline.IsZero() && time.Now().After(ctx.deadline) {
			return nil, nil, false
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
					if (id&127) == 0 && !ctx.deadline.IsZero() && time.Now().After(ctx.deadline) {
						return
					}
					if !alive[id] {
						nextAlive[id] = false
						continue
					}
					side, di, ai := sp.decodeID(id)
					b, _ := sp.materializeBoard(side, di, ai, g)

					if !ctx.hasBG && b.IsInsufficientMaterial() {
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
								if !ctx.hasBG || !canBGInterposeAttCheck(&b, sp.attacker, ctx.bgZoneUnion, g) {
									nextAlive[id] = true
								} else {
									nextAlive[id] = false
									localRemoved++
								}
							}
						} else {
							if !ctx.hasBG {
								nextAlive[id] = true
							} else if side == sp.defender {
								// Rule (H3b): Reject Defender stalemate when `hasBG` (BG could shield ActiveAtt rays!)
								nextAlive[id] = false
								localRemoved++
							} else {
								// Attacker has 0 concrete moves, but has BG pieces -> MUST satisfy Tempo-Pass!
								flipID := sp.stateID(sp.defender, di, ai)
								if alive[flipID] {
									nextAlive[id] = true
								} else {
									nextAlive[id] = false
									localRemoved++
								}
							}
						}
						continue
					}

					if side == sp.defender {
						// Defender OR-node: MUST pick an H2-safe move!
						survives := false
						var capExits [32]int
						nCapExits := 0
						for i := 0; i < ml.Len; i++ {
							mv := ml.Moves[i]
							if !isDefenderMoveBGSafe(&b, mv, ctx.bgZoneUnion, ctx.bgAttacks, g) {
								continue
							}
							child := MakeMove(&b, mv, g, v)
							// Forbid giving a BG-interposable check unless handled (conservative & 100% sound!)
							if ctx.hasBG && child.InCheck(sp.attacker, g) && canBGInterposeAttCheck(&child, sp.attacker, ctx.bgZoneUnion, g) {
								continue
							}
							if cid, inU := sp.lookupBoard(&child); inU {
								if alive[cid] {
									survives = true
									break
								}
							} else if mv.IsCapture() && nCapExits < len(capExits) {
								capExits[nCapExits] = i
								nCapExits++
							}
						}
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
						// Attacker AND-node:
						//   (a) Rule (H3) Tempo-Pass Closure FIRST (if hasBG && !InCheck(attacker)):
						//       Attacker can move ANY BG piece, handing turn to Defender with (di, ai) unchanged!
						survives := true
						if ctx.hasBG {
							if !b.InCheck(sp.attacker, g) {
								flipID := sp.stateID(sp.defender, di, ai)
								if !alive[flipID] {
									survives = false
								}
							} else if canBGInterposeAttCheck(&b, sp.attacker, ctx.bgZoneUnion, g) {
								// Conservatively reject BG-interposable Attacker-in-check states!
								survives = false
							}
						}

						//   (b) ALL legal concrete ActiveAtt moves!
						var exits [64]int
						nExits := 0
						if survives {
							for i := 0; i < ml.Len; i++ {
								child := MakeMove(&b, ml.Moves[i], g, v)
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
						}
						if survives && nExits > 0 {
							for k := 0; k < nExits; k++ {
								child := MakeMove(&b, ml.Moves[exits[k]], g, v)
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
		if watchRootID >= 0 && !alive[watchRootID] {
			if debugReactive {
				fmt.Printf("  [HYBRID-DEBUG] root died at round=%d\n", round)
			}
			return nil, nil, false
		}
		if removedTotal == 0 {
			converged = true
			break
		}
	}

	if !converged || (watchRootID >= 0 && !alive[watchRootID]) {
		return nil, nil, false
	}
	if watchRootID < 0 {
		anyAlive := false
		for _, a := range alive {
			if a {
				anyAlive = true
				break
			}
		}
		if !anyAlive {
			return nil, nil, false
		}
	}
	return alive, oracle, true
}

func runHybridCoinductiveFixpoint(
	fullRoot *Board,
	reducedRoot *Board,
	sp *reactiveSpec,
	ctx *hybridContext,
) (*HybridFortressCertificate, bool) {
	alive, oracle, ok := computeHybridFixpoint(reducedRoot, sp, ctx, nil, nil)
	if !ok {
		return nil, false
	}
	return extractHybridCertificate(fullRoot, reducedRoot, sp, alive, oracle, ctx)
}

func extractHybridCertificate(
	fullRoot *Board,
	reducedRoot *Board,
	sp *reactiveSpec,
	alive []bool,
	oracle *hybridExitOracle,
	ctx *hybridContext,
) (*HybridFortressCertificate, bool) {
	g := ctx.g
	v := ctx.v
	rootID, ok := sp.lookupBoard(reducedRoot)
	if !ok || !alive[rootID] {
		return nil, false
	}
	N := len(alive)

	fixpointCount := 0
	for _, a := range alive {
		if a {
			fixpointCount++
		}
	}

	// Forward BFS extraction (including Tempo-Pass edges when `hasBG`!)
	defStrat := make(map[string]string, 2048)
	exits := make(map[string]HybridExitWitness, 256)
	visited := make([]bool, N)
	queue := []int{rootID}
	visited[rootID] = true

	reachDef := 0
	reachAtt := 0
	tempoPasses := 0
	var ml MoveList

	for head := 0; head < len(queue); head++ {
		id := queue[head]
		side, di, ai := sp.decodeID(id)
		b, _ := sp.materializeBoard(side, di, ai, g)
		fen := b.ToFEN(g, false)

		if !ctx.hasBG && b.IsInsufficientMaterial() {
			exits[fen] = HybridExitWitness{Kind: HybridExitInsufficient}
			continue
		}
		GenerateLegalMoves(&b, g, v, &ml)
		if ml.Len == 0 {
			if !b.InCheck(side, g) {
				if !ctx.hasBG {
					exits[fen] = HybridExitWitness{Kind: HybridExitStalemate}
					continue
				}
				if side == sp.defender {
					return nil, false
				}
				// Attacker has 0 concrete moves but has BG -> enqueue Tempo-Pass!
				flipID := sp.stateID(sp.defender, di, ai)
				if !alive[flipID] {
					return nil, false
				}
				tempoPasses++
				if !visited[flipID] {
					visited[flipID] = true
					queue = append(queue, flipID)
				}
				continue
			} else if side == sp.attacker && (!ctx.hasBG || !canBGInterposeAttCheck(&b, sp.attacker, ctx.bgZoneUnion, g)) {
				exits[fen] = HybridExitWitness{Kind: HybridExitStalemate, Detail: "attacker_checkmated"}
				continue
			}
			return nil, false
		}

		if side == sp.defender {
			reachDef++
			bestIdx := -1
			bestScore := 1 << 30
			bestChildID := -1
			var bestExitBoard Board
			var bestExitWit HybridExitWitness

			for i := 0; i < ml.Len; i++ {
				mv := ml.Moves[i]
				if !isDefenderMoveBGSafe(&b, mv, ctx.bgZoneUnion, ctx.bgAttacks, g) {
					continue
				}
				child := MakeMove(&b, mv, g, v)
				if ctx.hasBG && child.InCheck(sp.attacker, g) && canBGInterposeAttCheck(&child, sp.attacker, ctx.bgZoneUnion, g) {
					continue
				}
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
						score := 300
						if score < bestScore {
							bestScore = score
							bestIdx = i
							bestChildID = -1
							bestExitBoard = child
							bestExitWit = ent.witness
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
				exits[bestExitBoard.ToFEN(g, false)] = bestExitWit
			}
		} else {
			reachAtt++
			// Enqueue Tempo-Pass edge if hasBG && !InCheck(attacker)!
			if ctx.hasBG && !b.InCheck(sp.attacker, g) {
				flipID := sp.stateID(sp.defender, di, ai)
				if !alive[flipID] {
					return nil, false
				}
				tempoPasses++
				if !visited[flipID] {
					visited[flipID] = true
					queue = append(queue, flipID)
				}
			}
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
					exits[child.ToFEN(g, false)] = ent.witness
				}
			}
		}
	}

	var defNames, attNames, bgNames []string
	for _, ap := range sp.activeDef {
		defNames = append(defNames, fmt.Sprintf("%c@%s(%d)", ap.piece.Char(sp.defender), g.SqName(ap.initSq), len(ap.domain)))
	}
	for _, ap := range sp.activeAtt {
		attNames = append(attNames, fmt.Sprintf("%c@%s(%d)", ap.piece.Char(sp.attacker), g.SqName(ap.initSq), len(ap.domain)))
	}
	for p := PiecePawn; p <= PieceKing; p++ {
		for bb := ctx.bgSeeds[p]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			bgNames = append(bgNames, fmt.Sprintf("%c@%s", p.Char(sp.attacker), g.SqName(sq)))
		}
	}
	defStr := "b"
	if sp.defender == White {
		defStr = "w"
	}

	return &HybridFortressCertificate{
		Version:          "HYBRID_FORTRESS_V5_1",
		RootFEN:          fullRoot.ToFEN(g, false),
		Defender:         defStr,
		BGPieceSquares:   ctx.bgSquares,
		BGZoneMask:       ctx.bgZoneUnion,
		BGAttacksMask:    ctx.bgAttacks,
		DefBoxMask:       ctx.defBoxUnion,
		FrozenAttMask:    ctx.trueFrozenOcc,
		ActiveDefPieces:  strings.Join(defNames, ","),
		ActiveAttPieces:  strings.Join(attNames, ","),
		BGAttPieces:      strings.Join(bgNames, ","),
		TotalUniverse:    N,
		FixpointStates:   fixpointCount,
		ReachableDef:     reachDef,
		ReachableAtt:     reachAtt,
		TempoPassChecked: tempoPasses,
		DefenderStrategy: defStrat,
		ExitWitnesses:    exits,
	}, true
}

// ProveHybridFortress automatically discovers `AttBG` (free roaming abstract background army!)
// + `AttFrozen` (entombed prison!) + `ActiveDef`/`ActiveAtt` frontline shelter and proves
// `Defender >= Draw` by Theorem v5 Hybrid Abstract-Exact Coinduction!
func ProveHybridFortress(b *Board, defender Color, g *Geometry, v *Variant) (*HybridFortressCertificate, bool) {
	return proveHybridRec(b, defender, g, v, 2, 600_000, time.Time{})
}

func ProveHybridFortressWithLimit(b *Board, defender Color, g *Geometry, v *Variant, recDepth, maxStates int, deadline time.Time) (*HybridFortressCertificate, bool) {
	return proveHybridRec(b, defender, g, v, recDepth, maxStates, deadline)
}

func proveHybridRec(
	b *Board,
	defender Color,
	g *Geometry,
	v *Variant,
	recDepth int,
	maxStates int,
	deadline time.Time,
) (*HybridFortressCertificate, bool) {
	if !b.IsLegalBoardPosition(g) || g.Width != 8 || g.Height != 8 || b.EpSq != NoSq || b.Castling != 0 {
		return nil, false
	}
	attacker := defender.Flip()

	var defStatic [6]uint64
	defStatic[PiecePawn] = b.PieceBB(defender, PiecePawn)
	defStaticOcc := defStatic[PiecePawn]

	rawDef, okDef := buildActiveList(b, defender, defStatic, g)
	if !okDef || len(rawDef) > 3 {
		return nil, false
	}

	defKingInit := b.KingSq(defender)
	defKingColor := sqColor(defKingInit)

	// Progressive shelter tiers:
	//   - Color-complex-locked tiers (`sameColorKing: true`) automatically isolate opposite-color
	//     Attacker Bishops into `AttBG` (e.g. 4 free Light-squared Bishops vs Dark-squared shelter!)
	//   - General spatial shelter tiers automatically isolate heavy pieces (`2 Rooks`, `Q+2R`)
	//     trapped behind locked pawn walls into `AttBG`!
	type hybridTier struct {
		kingRadius    int
		rookBand      int
		bishopHops    int
		knightRad     int
		sameColorKing bool
	}
	tiers := []hybridTier{
		{kingRadius: 1, rookBand: 0, bishopHops: 2, knightRad: 1, sameColorKing: true},
		{kingRadius: 2, rookBand: 0, bishopHops: 2, knightRad: 1, sameColorKing: true},
		{kingRadius: 1, rookBand: 0, bishopHops: 1, knightRad: 1, sameColorKing: false},
		{kingRadius: 1, rookBand: 1, bishopHops: 2, knightRad: 2, sameColorKing: false},
		{kingRadius: 2, rookBand: 1, bishopHops: 2, knightRad: 2, sameColorKing: false},
	}

	// Quick initial frozen estimate for building Defender boxes
	initAttFrozen := computeHybridFrozenAttacker(b, defender, defStatic, 0, g)
	initStaticOcc := defStaticOcc | initAttFrozen[0] | initAttFrozen[1] | initAttFrozen[2] |
		initAttFrozen[3] | initAttFrozen[4] | initAttFrozen[5]
	var initAttPawnAtt uint64
	for bb := initAttFrozen[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		initAttPawnAtt |= g.PawnAttacks[attacker][sq]
	}

	for _, tier := range tiers {
		if !deadline.IsZero() && time.Now().After(deadline) {
			return nil, false
		}
		defSpecs := make([]activePieceSpec, len(rawDef))
		var defBoxUnion uint64
		for i, ap := range rawDef {
			var dom []uint8
			switch ap.piece {
			case PieceKing:
				cand := kingBoxSquares(ap.initSq, tier.kingRadius, initStaticOcc|initAttPawnAtt, g)
				if tier.sameColorKing {
					for _, s := range cand {
						if sqColor(s) == defKingColor {
							dom = append(dom, s)
						}
					}
				} else {
					dom = cand
				}
			case PieceRook:
				dom = rankBandSquares(ap.initSq, defKingInit, tier.rookBand, initStaticOcc)
			case PieceBishop:
				dom = bishopReachSquares(ap.initSq, tier.bishopHops, initStaticOcc, g)
				if tier.sameColorKing && tier.kingRadius == 1 {
					// First tight OCB tier clips to radius 3; tier 2 allows full 2-hop dark-complex coverage!
					var filt []uint8
					kf, kr := int(defKingInit&7), int(defKingInit>>3)
					for _, s := range dom {
						if absInt(int(s&7)-kf) <= 3 && absInt(int(s>>3)-kr) <= 3 {
							filt = append(filt, s)
						}
					}
					dom = filt
				}
			case PieceKnight:
				dom = knightBoxSquares(ap.initSq, defKingInit, tier.knightRad, initStaticOcc, g)
			default:
				dom = kingBoxSquares(ap.initSq, tier.kingRadius, initStaticOcc, g)
			}
			// Always ensure initSq is included
			hasInit := false
			for _, s := range dom {
				if s == ap.initSq {
					hasInit = true
					break
				}
			}
			if !hasInit {
				dom = append(dom, ap.initSq)
				sort.Slice(dom, func(a, b int) bool { return dom[a] < dom[b] })
			}
			ap.domain = dom
			defSpecs[i] = ap
			for _, s := range dom {
				defBoxUnion |= uint64(1) << s
			}
		}

		// Step 1: Compute EXACT `attFrozen` valid across the ENTIRE `defBoxUnion`!
		attFrozen := computeHybridFrozenAttacker(b, defender, defStatic, defBoxUnion, g)
		attFrozenOcc := attFrozen[0] | attFrozen[1] | attFrozen[2] | attFrozen[3] | attFrozen[4] | attFrozen[5]
		permWall := defStaticOcc | attFrozenOcc
		// Ensure defBoxUnion doesn't overlap permWall
		if (defBoxUnion & permWall) != 0 {
			continue
		}

		var unblockableDef uint64
		for _, p := range [3]Piece{PiecePawn, PieceKnight, PieceKing} {
			for bb := defStatic[p]; bb != 0; bb &= bb - 1 {
				sq := uint8(bits.TrailingZeros64(bb))
				switch p {
				case PiecePawn:
					unblockableDef |= g.PawnAttacks[defender][sq]
				case PieceKnight:
					unblockableDef |= g.KnightAttacks[sq]
				case PieceKing:
					unblockableDef |= g.KingAttacks[sq]
				}
			}
		}

		// Step 2: Automatically partition non-frozen Attacker pieces into `AttBG` vs `ActiveAtt`!
		// Never put Attacker's King in `AttBG` (keep both Kings concrete on board!).
		var bgSeeds [6]uint64
		var bgCounts [6]uint8
		var bgMask uint64
		var bgSquares []string
		defAllMask := defStaticOcc | defBoxUnion

		for p := PiecePawn; p <= PieceQueen; p++ { // exclude PieceKing!
			rem := b.PieceBB(attacker, p) &^ attFrozen[p]
			for rem != 0 {
				sq := uint8(bits.TrailingZeros64(rem))
				rem &= rem - 1
				var singleSeed [6]uint64
				singleSeed[p] = uint64(1) << sq
				_, zU, aU := computeBGAbstractZones(singleSeed, attacker, permWall, defAllMask, unblockableDef, g, v)
				if ((zU | aU) & defAllMask) == 0 {
					// 100% isolated from DefStatic AND DefBoxUnion -> abstract into AttBG!
					bgSeeds[p] |= uint64(1) << sq
					bgCounts[p]++
					bgMask |= uint64(1) << sq
					bgSquares = append(bgSquares, g.SqName(sq))
				}
			}
		}
		sort.Strings(bgSquares)

		// Compute unified BG_zone & BG_attacks from ALL `bgSeeds`
		bgZones, bgZoneUnion, bgAttacks := computeBGAbstractZones(bgSeeds, attacker, permWall, defAllMask, unblockableDef, g, v)
		// Double-check H1 isolation on the combined BG set!
		if ((bgZoneUnion | bgAttacks) & defAllMask) != 0 {
			continue
		}
		// Theorem v5/v6C Hybrid specifically targets positions with abstract background pieces (`AttBG`)
		// or entombed prisoners (`AttFrozen`); open boards with neither belong strictly to v4B/v6B Reactive!
		if bgMask == 0 && attFrozenOcc == 0 {
			continue
		}

		// Remaining Attacker pieces (not in `attFrozen`, not in `bgSeeds`) are concrete `ActiveAtt`!
		// Theorem v6C: If unblocked Attacker pawns cause `len(rawAtt) > 3` (or `> 1` when `bgMask != 0`),
		// hold non-BG Attacker pawns stationary inside U (`uAttStatic`) while keeping `permWall` & `attFrozen`
		// 100% pure (every legal pawn push/capture exits U cleanly into strictly smaller `pawnDist` sub-proofs!).
		uAttStatic := attFrozen
		var excludedAtt [6]uint64
		for p := PiecePawn; p <= PieceKing; p++ {
			excludedAtt[p] = attFrozen[p] | bgSeeds[p]
		}
		rawAtt, okAtt := buildActiveList(b, attacker, excludedAtt, g)
		if !okAtt || len(rawAtt) > 3 || (bgMask != 0 && len(rawAtt) > 1 && (b.PieceBB(attacker, PiecePawn)&^excludedAtt[PiecePawn]) != 0) {
			uAttStatic[PiecePawn] = b.PieceBB(attacker, PiecePawn) &^ bgSeeds[PiecePawn]
			excludedAtt[PiecePawn] = uAttStatic[PiecePawn] | bgSeeds[PiecePawn]
			rawAtt, okAtt = buildActiveList(b, attacker, excludedAtt, g)
			if !okAtt || len(rawAtt) > 3 {
				continue
			}
		}

		// Build exact reachable domains for `ActiveAtt` over `permWall`!
		attSpecs := make([]activePieceSpec, len(rawAtt))
		var activeAttReachUnion uint64
		for j, ap := range rawAtt {
			ap.domain = activeAttReachableDomain(ap.piece, ap.initSq, attacker, permWall, g)
			attSpecs[j] = ap
			for _, s := range ap.domain {
				activeAttReachUnion |= uint64(1) << s
				if ap.piece == PieceKing {
					activeAttReachUnion |= g.KingAttacks[s]
				}
			}
		}

		// Rule (H1b): Ray-Shielding Freedom — no Defender slider ray crossing `bgZoneUnion`
		// may reach ANY square in `activeAttReachUnion` (so AttBG can never shield/unpin ActiveAtt)!
		shieldable := computeHybridShieldableMask(b, defender, defStatic, defBoxUnion, permWall, bgZoneUnion, g)
		if (shieldable & activeAttReachUnion) != 0 {
			if debugReactive {
				fmt.Printf("  [HYBRID-DEBUG] tier skip: H1b shieldable overlap (%d sq)\n", bits.OnesCount64(shieldable&activeAttReachUnion))
			}
			continue
		}

		reducedRoot := stripBGPiecesFromBoard(b, bgMask, attacker, g)
		sp, ok := buildReactiveSpec(&reducedRoot, defender, defStatic, uAttStatic, defSpecs, attSpecs, maxStates, g)
		if !ok {
			if debugReactive {
				fmt.Printf("  [HYBRID-DEBUG] tier skip: buildReactiveSpec failed (BG=%d, ActiveDef=%d, ActiveAtt=%d)\n",
					len(bgSquares), len(defSpecs), len(attSpecs))
			}
			continue
		}
		if debugReactive {
			fmt.Printf("  [HYBRID-DEBUG] trying tier: BG=%v (%d/%d sq) Frozen=%d ActiveDef=%d ActiveAtt=%d U=%d\n",
				bgSquares, bits.OnesCount64(bgZoneUnion), bits.OnesCount64(bgAttacks),
				bits.OnesCount64(attFrozenOcc), sp.numDef, sp.numAtt, 2*sp.numDef*sp.numAtt)
		}

		ctx := &hybridContext{
			defender:      defender,
			attacker:      attacker,
			hasBG:         bgMask != 0,
			bgSeeds:       bgSeeds,
			bgCounts:      bgCounts,
			bgMask:        bgMask,
			bgSquares:     bgSquares,
			bgZones:       bgZones,
			bgZoneUnion:   bgZoneUnion,
			bgAttacks:     bgAttacks,
			defBoxUnion:   defBoxUnion,
			defStaticOcc:  defStaticOcc,
			trueFrozenOcc: attFrozenOcc,
			rootMeasure:   computeIrrevMeasure(&reducedRoot),
			rootAttPieces: bits.OnesCount64(reducedRoot.Occ[attacker]),
			recDepth:      recDepth,
			deadline:      deadline,
			g:             g,
			v:             v,
		}

		if cert, ok := runHybridCoinductiveFixpoint(b, &reducedRoot, sp, ctx); ok {
			return cert, true
		}
	}

	return nil, false
}

// Independent Zero-Trust Verification of a Theorem v5 Hybrid Certificate in Go!
func VerifyHybridFortressCertificate(
	fullRoot *Board,
	cert *HybridFortressCertificate,
	g *Geometry,
	v *Variant,
) error {
	if cert == nil || cert.Version != "HYBRID_FORTRESS_V5_1" {
		return fmt.Errorf("HYBRID VERIFY REJECT: nil or bad version")
	}
	if !fullRoot.IsLegalBoardPosition(g) {
		return fmt.Errorf("HYBRID VERIFY REJECT: illegal root chess position %s", fullRoot.ToFEN(g, false))
	}
	rootFEN := fullRoot.ToFEN(g, false)
	if rootFEN != cert.RootFEN {
		return fmt.Errorf("HYBRID VERIFY REJECT: root FEN mismatch (%s vs %s)", rootFEN, cert.RootFEN)
	}
	if fullRoot.EpSq != NoSq || fullRoot.Castling != 0 {
		return fmt.Errorf("HYBRID VERIFY REJECT: root must have clear ep/castling")
	}
	defender := cert.DefenderColor()
	attacker := defender.Flip()

	// 1. Re-parse BG squares from `fullRoot` and verify every BG square holds a unique non-King Attacker piece
	var bgSeeds [6]uint64
	var bgCounts [6]uint8
	var bgMask uint64
	for _, s := range cert.BGPieceSquares {
		sq, ok := g.ParseSq(s)
		if !ok {
			return fmt.Errorf("HYBRID VERIFY REJECT: bad BG square %s", s)
		}
		c, p, present := fullRoot.PieceAt(sq)
		if !present || c != attacker || p == PieceKing {
			return fmt.Errorf("HYBRID VERIFY REJECT: BG square %s does not hold non-King Attacker piece", s)
		}
		bit := uint64(1) << sq
		if (bgMask & bit) != 0 {
			return fmt.Errorf("HYBRID VERIFY REJECT: duplicate BG square %s", s)
		}
		bgSeeds[p] |= bit
		bgCounts[p]++
		bgMask |= bit
	}

	// 2. Recompute DefStatic, AttFrozen, BG_zone, BG_attacks, ShieldableMask from scratch and verify H1/H1b!
	var defStatic [6]uint64
	defStatic[PiecePawn] = fullRoot.PieceBB(defender, PiecePawn)
	defStaticOcc := defStatic[PiecePawn]
	defBoxUnion := cert.DefBoxMask
	attFrozen := computeHybridFrozenAttacker(fullRoot, defender, defStatic, defBoxUnion, g)
	attFrozenOcc := attFrozen[0] | attFrozen[1] | attFrozen[2] | attFrozen[3] | attFrozen[4] | attFrozen[5]
	if (attFrozenOcc & bgMask) != 0 {
		return fmt.Errorf("HYBRID VERIFY REJECT: BG overlaps AttFrozen")
	}
	permWall := defStaticOcc | attFrozenOcc
	defAllMask := defStaticOcc | defBoxUnion
	if (defBoxUnion & permWall) != 0 {
		return fmt.Errorf("HYBRID VERIFY REJECT: DefBox overlaps PermWall")
	}
	var unblockableDef uint64
	for bb := defStatic[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		unblockableDef |= g.PawnAttacks[defender][sq]
	}

	bgZones, bgZoneUnion, bgAttacks := computeBGAbstractZones(bgSeeds, attacker, permWall, defAllMask, unblockableDef, g, v)
	if ((bgZoneUnion | bgAttacks) & defAllMask) != 0 {
		return fmt.Errorf("HYBRID VERIFY REJECT: H1 isolation violated (BG touches DefStatic or DefBox)")
	}
	if bgZoneUnion != cert.BGZoneMask || bgAttacks != cert.BGAttacksMask || attFrozenOcc != cert.FrozenAttMask {
		return fmt.Errorf("HYBRID VERIFY REJECT: certificate bitmasks mismatch recomputed values (tampered?)")
	}
	shieldableMask := computeHybridShieldableMask(fullRoot, defender, defStatic, defBoxUnion, permWall, bgZoneUnion, g)
	hasBG := bgMask != 0

	reducedRoot := stripBGPiecesFromBoard(fullRoot, bgMask, attacker, g)
	rootMeas := computeIrrevMeasure(&reducedRoot)
	reducedRootFEN := reducedRoot.ToFEN(g, false)

	var verifyExit func(b *Board, w HybridExitWitness) error
	verifyExit = func(b *Board, w HybridExitWitness) error {
		switch w.Kind {
		case HybridExitInsufficient:
			if hasBG || !b.IsInsufficientMaterial() {
				return fmt.Errorf("HYBRID VERIFY REJECT: invalid INSUFFICIENT at %s (hasBG=%v)", b.ToFEN(g, false), hasBG)
			}
			return nil
		case HybridExitBareKing:
			if hasBG || b.Occ[attacker] != b.PieceBB(attacker, PieceKing) {
				return fmt.Errorf("HYBRID VERIFY REJECT: invalid BARE_KING at %s (hasBG=%v)", b.ToFEN(g, false), hasBG)
			}
			return nil
		case HybridExitStalemate:
			var ml MoveList
			GenerateLegalMoves(b, g, v, &ml)
			if ml.Len != 0 {
				return fmt.Errorf("HYBRID VERIFY REJECT: claimed stalemate has moves at %s", b.ToFEN(g, false))
			}
			if b.InCheck(b.Side, g) {
				if b.Side == defender {
					return fmt.Errorf("HYBRID VERIFY REJECT: defender checkmated at %s", b.ToFEN(g, false))
				}
				if hasBG && canBGInterposeAttCheck(b, attacker, bgZoneUnion, g) {
					return fmt.Errorf("HYBRID VERIFY REJECT: BG can interpose checkmate at %s", b.ToFEN(g, false))
				}
				return nil
			}
			if hasBG {
				return fmt.Errorf("HYBRID VERIFY REJECT: cannot claim stalemate while BG non-empty at %s", b.ToFEN(g, false))
			}
			return nil
		case HybridExitFortressV4A:
			if w.FortressMover == "" || w.FortressSqA == "" || w.FortressSqB == "" {
				return fmt.Errorf("HYBRID VERIFY REJECT: missing v4A cycle witness at %s", b.ToFEN(g, false))
			}
			if (b.Occ[defender] & bgZoneUnion) != 0 {
				return fmt.Errorf("HYBRID VERIFY REJECT: defender occupies BG_zone on v4A exit at %s", b.ToFEN(g, false))
			}
			st := abstractStateFromBoard(b, defender, g)
			for p := PiecePawn; p <= PieceKing; p++ {
				if bgCounts[p] > 0 {
					st.attCounts[p] += bgCounts[p]
					st.attMobileSeeds[p] |= bgZones[p] &^ st.defOcc()
				}
			}
			mc, mp, okM := PieceFromChar(w.FortressMover[0])
			sqA, okA := g.ParseSq(w.FortressSqA)
			sqB, okB := g.ParseSq(w.FortressSqB)
			if !okM || mc != defender || !okA || !okB {
				return fmt.Errorf("HYBRID VERIFY REJECT: bad v4A mover/cycle at %s", b.ToFEN(g, false))
			}
			ra, okRA := analyzeAbstractReach(&st, mp, sqA, sqB, g, v)
			if !okRA || (ra.zoneUnion&(ra.defUnion|ra.between)) != 0 || (ra.allAttacks&ra.defUnion) != 0 {
				return fmt.Errorf("HYBRID VERIFY REJECT: v4A with full BG_zone failed at %s", b.ToFEN(g, false))
			}
			return nil
		case HybridExitHybridSub:
			if !computeIrrevMeasure(b).strictlyLess(rootMeas) {
				return fmt.Errorf("HYBRID VERIFY REJECT: non-decreasing measure on HYBRID_SUB at %s", b.ToFEN(g, false))
			}
			fullSub, err := verifySubHybridBGSubsumption(b, w.SubHybrid, defender, bgCounts, bgZones, bgZoneUnion, g, v)
			if err != nil {
				return err
			}
			return VerifyHybridFortressCertificate(fullSub, w.SubHybrid, g, v)
		case HybridExitDefenderReply:
			if b.Side != defender {
				return fmt.Errorf("HYBRID VERIFY REJECT: reply on attacker turn at %s", b.ToFEN(g, false))
			}
			if !computeIrrevMeasure(b).strictlyLess(rootMeas) {
				return fmt.Errorf("HYBRID VERIFY REJECT: non-decreasing measure on reply at %s", b.ToFEN(g, false))
			}
			mv, ok := ParseUCI(w.ReplyUCI, b, g, v)
			if !ok {
				return fmt.Errorf("HYBRID VERIFY REJECT: illegal defender reply %s at %s", w.ReplyUCI, b.ToFEN(g, false))
			}
			if !isDefenderMoveBGSafe(b, mv, bgZoneUnion, bgAttacks, g) {
				return fmt.Errorf("HYBRID VERIFY REJECT: defender reply %s violates H2 BG safety at %s", w.ReplyUCI, b.ToFEN(g, false))
			}
			child := MakeMove(b, mv, g, v)
			if hasBG && child.InCheck(attacker, g) && canBGInterposeAttCheck(&child, attacker, bgZoneUnion, g) {
				return fmt.Errorf("HYBRID VERIFY REJECT: defender reply %s gives BG-interposable check at %s", w.ReplyUCI, b.ToFEN(g, false))
			}
			return verifyExit(&child, HybridExitWitness{
				Kind:          w.SubKind,
				SubHybrid:     w.SubHybrid,
				FortressMover: w.FortressMover,
				FortressSqA:   w.FortressSqA,
				FortressSqB:   w.FortressSqB,
			})
		default:
			return fmt.Errorf("HYBRID VERIFY REJECT: unknown exit kind %s", w.Kind)
		}
	}

	// 3. Walk ENTIRE closed invariant starting from `reducedRoot` verifying H1-H4 on every state!
	visited := make(map[string]bool, len(cert.DefenderStrategy)*2+16)
	queue := []Board{reducedRoot}
	visited[reducedRootFEN] = true
	var ml MoveList

	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		fen := cur.ToFEN(g, false)

		if w, isExit := cert.ExitWitnesses[fen]; isExit {
			if err := verifyExit(&cur, w); err != nil {
				return err
			}
			continue
		}

		// Verify all active Defender pieces stay inside `defBoxUnion`, static Defender pawns stay intact,
		// and Rule (H1b) Ray-Shielding Freedom holds on every concrete ActiveAtt state!
		if (cur.Occ[defender] & defStaticOcc) != defStaticOcc {
			return fmt.Errorf("HYBRID VERIFY REJECT: DefStatic breached inside invariant at %s", fen)
		}
		if ((cur.Occ[defender] &^ defStaticOcc) &^ defBoxUnion) != 0 {
			return fmt.Errorf("HYBRID VERIFY REJECT: ActiveDef stepped outside DefBox at %s", fen)
		}
		if shieldableMask != 0 {
			attK := cur.KingSq(attacker)
			if ((cur.Occ[attacker] | g.KingAttacks[attK]) & shieldableMask) != 0 {
				return fmt.Errorf("HYBRID VERIFY REJECT: H1b ray-shielding violated at %s", fen)
			}
		}

		if !hasBG && cur.IsInsufficientMaterial() {
			continue
		}
		GenerateLegalMoves(&cur, g, v, &ml)
		if ml.Len == 0 {
			if cur.InCheck(cur.Side, g) {
				if cur.Side == defender {
					return fmt.Errorf("HYBRID VERIFY REJECT: defender checkmated at %s", fen)
				}
				if hasBG && canBGInterposeAttCheck(&cur, attacker, bgZoneUnion, g) {
					return fmt.Errorf("HYBRID VERIFY REJECT: BG can interpose check at %s", fen)
				}
				continue
			}
			if !hasBG {
				continue
			}
			if cur.Side == defender {
				return fmt.Errorf("HYBRID VERIFY REJECT: H3b defender stalemate forbidden while BG non-empty at %s", fen)
			}
			// Attacker has 0 concrete moves but BG exists -> verify Tempo-Pass!
			tp := cur
			tp.Side = defender
			tpfen := tp.ToFEN(g, false)
			if !visited[tpfen] {
				visited[tpfen] = true
				queue = append(queue, tp)
			}
			continue
		}

		if cur.Side == defender {
			uci, ok := cert.DefenderStrategy[fen]
			if !ok {
				return fmt.Errorf("HYBRID VERIFY REJECT: missing defender witness move at %s", fen)
			}
			mv, ok := ParseUCI(uci, &cur, g, v)
			if !ok {
				return fmt.Errorf("HYBRID VERIFY REJECT: illegal defender witness move %s at %s", uci, fen)
			}
			if !isDefenderMoveBGSafe(&cur, mv, bgZoneUnion, bgAttacks, g) {
				return fmt.Errorf("HYBRID VERIFY REJECT: defender witness move %s violates H2 BG safety at %s", uci, fen)
			}
			child := MakeMove(&cur, mv, g, v)
			if hasBG && child.InCheck(attacker, g) && canBGInterposeAttCheck(&child, attacker, bgZoneUnion, g) {
				return fmt.Errorf("HYBRID VERIFY REJECT: defender move %s gives BG-interposable check at %s", uci, fen)
			}
			cfen := child.ToFEN(g, false)
			if !visited[cfen] {
				visited[cfen] = true
				queue = append(queue, child)
			}
		} else {
			// Rule (H3) Tempo-Pass Closure & BG-Interposition check!
			if hasBG {
				if !cur.InCheck(attacker, g) {
					tp := cur
					tp.Side = defender
					tpfen := tp.ToFEN(g, false)
					if !visited[tpfen] {
						visited[tpfen] = true
						queue = append(queue, tp)
					}
				} else if canBGInterposeAttCheck(&cur, attacker, bgZoneUnion, g) {
					return fmt.Errorf("HYBRID VERIFY REJECT: BG-interposable check on attacker at %s", fen)
				}
			}
			// Verify EVERY legal concrete Attacker move!
			for i := 0; i < ml.Len; i++ {
				child := MakeMove(&cur, ml.Moves[i], g, v)
				cfen := child.ToFEN(g, false)
				if !visited[cfen] {
					visited[cfen] = true
					queue = append(queue, child)
				}
			}
		}
	}

	return nil
}
