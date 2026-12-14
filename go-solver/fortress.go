package main

import (
	"encoding/json"
	"fmt"
	"math/bits"
	"os"
	"strings"
)

// Abstract Reachability Fortress Theorem Prover v4A (Standard 8x8 Chess).
//
// Combines three 100% mathematically sound Cousot Abstract Interpretation theorems:
//
// 1. Passive Fortress Theorem + v4A Simultaneous All-Piece Entombed Prison Fixpoint:
//    Synthesizes a Defender 2-square waiting cycle `sqA <-> sqB`, unblockable permanent Defender
//    barrier attacks (`defFixed` pawns/knights/king), and the SIMULTANEOUS GREATEST FIXPOINT
//    `attImmob` of permanently immobilized Attacker pieces across ALL 6 piece types (P, N, B, R, Q, K):
//      - Pawn: forward square ∈ defFixed | attImmob, diagonal captures disjoint from defUnion.
//      - Knight: all KnightAttacks[sq] ⊆ attImmob.
//      - Bishop/Rook/Queen: all 1-step ray neighbors ⊆ attImmob.
//      - King: all KingAttacks[sq] ⊆ attImmob | unblockableDefAttacks.
//    Then computes least-fixpoint Attacker mobile reachability `A_zone[P..K]` over
//    `PERM_WALL = defFixed | attImmob`.
//    If `(A_zone_union & (defUnion | between)) == 0` AND `(allAttacks & defUnion) == 0`,
//    then Defender guarantees `>= Draw` across arbitrarily many (10^15+) concrete Attacker states
//    (proving Sir Roger Penrose's 2017 +28 anti-AI puzzle in microseconds!).
//
// 2. Self-Healing Active Fortress Theorem (v2 — Breach-Event Sacrifice Refutation!):
//    When Attacker CAN touch a small set of wall squares `breachTargets = allAttacks & defFixed`
//    (e.g. a Dark-squared Bishop sacrificing `Bxa5` or Rook sacrificing `Rxe5`), while Defender's King
//    and waiting cycle `sqA <-> sqB` remain completely untouched:
//    We perform well-founded induction on Attacker's mobile piece count!
//    For EVERY Attacker mobile piece type `pAtt` that can attack a breach square `t ∈ breachTargets`:
//      - Defender MUST have an unobstructed recapture move `r -> t` (`between(r, t)` disjoint from `defFixed | A_zone_union`)
//        that leaves Defender's King safe from all remaining Attacker pieces.
//      - Removing ONE mobile copy of `pAtt` from Attacker's army (preserving exact squares ONLY for
//        previously-entombed `attImmob` pieces, while keeping ALL remaining mobile Attacker pieces
//        conservatively over-approximated by their FULL prior `A_zone`!) and moving Defender's `r -> t`
//        MUST recursively satisfy Passive or Active Fortress!
//    By well-founded induction on `(remaining Attacker mobile pieces, ply)` + Pigeonhole Principle,
//    ANY sequence of quiet moves and wall-breaking sacrifices is strictly refuted as `Defender >= Draw`!

type BreachRefutation struct {
	AttackerPiece Piece
	TargetSq      uint8
	RecapPiece    Piece
	RecapFromSq   uint8
	SubCert       *FortressCertificate // verified when breach occurs from D0 (mover at sqA)
	SubCertD1     *FortressCertificate // verified when breach occurs from D1 (mover at sqB)
}

type FortressCertificate struct {
	FEN                string
	Defender           Color
	MoverPiece         Piece
	CycleSqA           uint8
	CycleSqB           uint8
	DefenderFixed      uint64
	DefenderUnion      uint64
	ImmobileAttPawns   uint64
	ImmobileAttAll     uint64
	ImmobileAttByType  [6]uint64
	PermanentWall      uint64
	AttackerZones      [6]uint64
	AttackerZoneUnion  uint64
	AllAttackerAttacks uint64
	// v2 Active Self-Healing Breach Refutations (empty for pure Passive Fortress)
	Breaches []BreachRefutation
	// v3 K4 Corner-Clique Stalemate Shelter (non-nil iff proven by Theorem 3A)
	CornerCert *CornerFortressCertificate
}

func (fc *FortressCertificate) Summary(g *Geometry) string {
	if fc.CornerCert != nil {
		return fc.CornerCert.Summary(g)
	}
	var sb strings.Builder
	kind := "PASSIVE"
	if (fc.ImmobileAttAll &^ fc.ImmobileAttPawns) != 0 {
		kind = "V4A ENTOMBED-PRISON PASSIVE"
	}
	if len(fc.Breaches) > 0 {
		kind = fmt.Sprintf("ACTIVE SELF-HEALING (%d sacrifice refutations)", len(fc.Breaches))
	}
	sb.WriteString(fmt.Sprintf("ABSTRACT FORTRESS PROOF CERTIFICATE [%s] (%s >= DRAW)\n", kind, fc.Defender))
	if fc.FEN != "" {
		sb.WriteString(fmt.Sprintf("  Position: %s\n", fc.FEN))
	}
	sb.WriteString(fmt.Sprintf("  Defender waiting cycle: %c (%s <-> %s)\n",
		fc.MoverPiece.Char(fc.Defender), g.SqName(fc.CycleSqA), g.SqName(fc.CycleSqB)))
	sb.WriteString(fmt.Sprintf("  Permanent wall squares (%d): %s\n",
		bits.OnesCount64(fc.PermanentWall), formatBB(fc.PermanentWall, g)))
	sb.WriteString(fmt.Sprintf("  Frozen Attacker pieces (%d total, %d non-pawn): %s\n",
		bits.OnesCount64(fc.ImmobileAttAll),
		bits.OnesCount64(fc.ImmobileAttAll&^fc.ImmobileAttPawns),
		formatBB(fc.ImmobileAttAll, g)))
	sb.WriteString(fmt.Sprintf("  Attacker reachable zone union (%d/%d sq): %s\n",
		bits.OnesCount64(fc.AttackerZoneUnion), g.NumSq, formatBB(fc.AttackerZoneUnion, g)))
	for i, br := range fc.Breaches {
		sb.WriteString(fmt.Sprintf("  Breach #%d: if Attacker sacrifices %c on %s -> Defender recaptures %c(%s->%s) => Sub-Fortress (%c %s<->%s, %d breaches)\n",
			i+1,
			br.AttackerPiece.Char(fc.Defender.Flip()), g.SqName(br.TargetSq),
			br.RecapPiece.Char(fc.Defender), g.SqName(br.RecapFromSq), g.SqName(br.TargetSq),
			br.SubCert.MoverPiece.Char(fc.Defender), g.SqName(br.SubCert.CycleSqA), g.SqName(br.SubCert.CycleSqB),
			len(br.SubCert.Breaches)))
	}
	return sb.String()
}

type fortressBreachJSON struct {
	AttackerPiece string            `json:"attacker_piece"`
	TargetSq      string            `json:"target_sq"`
	RecapPiece    string            `json:"recap_piece"`
	RecapFromSq   string            `json:"recap_from_sq"`
	SubCert       *fortressCertJSON `json:"sub_cert,omitempty"`
	SubCertD1     *fortressCertJSON `json:"sub_cert_d1,omitempty"`
}

type fortressCertJSON struct {
	Version        string               `json:"version,omitempty"`
	Kind           string               `json:"kind"`
	RootFEN        string               `json:"root_fen,omitempty"`
	Defender       string               `json:"defender"`
	MoverPiece     string               `json:"mover_piece,omitempty"`
	CycleSqA       string               `json:"cycle_sq_a,omitempty"`
	CycleSqB       string               `json:"cycle_sq_b,omitempty"`
	CornerSq       string               `json:"corner_sq,omitempty"`
	PermanentWall  string               `json:"permanent_wall,omitempty"`
	FrozenAttacker string               `json:"frozen_attacker,omitempty"`
	AttackerZoneSq int                  `json:"attacker_zone_sq,omitempty"`
	Breaches       []fortressBreachJSON `json:"breaches,omitempty"`
}

func (fc *FortressCertificate) toJSONObj(g *Geometry, isRoot bool) *fortressCertJSON {
	defStr := "b"
	if fc.Defender == White {
		defStr = "w"
	}
	jc := &fortressCertJSON{
		Defender: defStr,
	}
	if isRoot {
		jc.Version = "ABSTRACT_FORTRESS_V4A_1"
		jc.RootFEN = fc.FEN
	}
	if fc.CornerCert != nil {
		jc.Kind = "V3_CORNER_CLIQUE"
		jc.CornerSq = g.SqName(fc.CornerCert.CornerSq)
		jc.AttackerZoneSq = bits.OnesCount64(fc.CornerCert.NonKingNonRookZones)
	} else {
		if len(fc.Breaches) > 0 {
			jc.Kind = "V2_ACTIVE_BREACH"
		} else if (fc.ImmobileAttAll &^ fc.ImmobileAttPawns) != 0 {
			jc.Kind = "V4A_ENTOMBED_PRISON"
		} else {
			jc.Kind = "V1_PASSIVE"
		}
		jc.MoverPiece = string([]byte{fc.MoverPiece.Char(fc.Defender)})
		jc.CycleSqA = g.SqName(fc.CycleSqA)
		jc.CycleSqB = g.SqName(fc.CycleSqB)
		jc.PermanentWall = formatBB(fc.PermanentWall, g)
		jc.FrozenAttacker = formatBB(fc.ImmobileAttAll, g)
		jc.AttackerZoneSq = bits.OnesCount64(fc.AttackerZoneUnion)
		for _, br := range fc.Breaches {
			jb := fortressBreachJSON{
				AttackerPiece: string([]byte{br.AttackerPiece.Char(fc.Defender.Flip())}),
				TargetSq:      g.SqName(br.TargetSq),
				RecapPiece:    string([]byte{br.RecapPiece.Char(fc.Defender)}),
				RecapFromSq:   g.SqName(br.RecapFromSq),
			}
			if br.SubCert != nil {
				jb.SubCert = br.SubCert.toJSONObj(g, false)
			}
			if br.SubCertD1 != nil {
				jb.SubCertD1 = br.SubCertD1.toJSONObj(g, false)
			}
			jc.Breaches = append(jc.Breaches, jb)
		}
	}
	return jc
}

func (fc *FortressCertificate) SaveJSON(path string, g *Geometry) error {
	jc := fc.toJSONObj(g, true)
	data, err := json.MarshalIndent(jc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func formatBB(bb uint64, g *Geometry) string {
	if bb == 0 {
		return "(none)"
	}
	var sqs []string
	for bb != 0 {
		sq := uint8(bits.TrailingZeros64(bb))
		bb &= bb - 1
		sqs = append(sqs, g.SqName(sq))
	}
	return strings.Join(sqs, ",")
}

func squaresBetween(a, b uint8, g *Geometry) (uint64, bool) {
	af, ar := int(g.FileOf(a)), int(g.RankOf(a))
	bf, br := int(g.FileOf(b)), int(g.RankOf(b))
	df, dr := bf-af, br-ar
	stepF, stepR := 0, 0
	if df > 0 {
		stepF = 1
	} else if df < 0 {
		stepF = -1
	}
	if dr > 0 {
		stepR = 1
	} else if dr < 0 {
		stepR = -1
	}
	if df != 0 && dr != 0 && absInt(df) != absInt(dr) {
		return 0, false
	}
	var mask uint64
	f, r := af+stepF, ar+stepR
	for f != bf || r != br {
		mask |= uint64(1) << g.Sq(uint8(f), uint8(r))
		f += stepF
		r += stepR
	}
	return mask, true
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func isValidPieceStep(piece Piece, a, b uint8, occ uint64, g *Geometry) (uint64, bool) {
	if a == b {
		return 0, false
	}
	bBit := uint64(1) << b
	switch piece {
	case PieceKing:
		return 0, (g.KingAttacks[a] & bBit) != 0
	case PieceKnight:
		return 0, (g.KnightAttacks[a] & bBit) != 0
	case PieceBishop:
		if (g.BishopAttacks(a, occ) & bBit) == 0 {
			return 0, false
		}
		return squaresBetween(a, b, g)
	case PieceRook:
		if (g.RookAttacks(a, occ) & bBit) == 0 {
			return 0, false
		}
		return squaresBetween(a, b, g)
	case PieceQueen:
		if (g.QueenAttacks(a, occ) & bBit) == 0 {
			return 0, false
		}
		return squaresBetween(a, b, g)
	default:
		return 0, false
	}
}

// abstractFortressState represents an over-approximated board state used during recursive breach induction:
//   - Defender's exact piece bitboards `defPieces[0..6]`
//   - Attacker's exact known piece squares `attExact[0..6]` (eligible for simultaneous immobility fixpoint)
//   - Attacker's conservative mobile reachability seeds `attMobileSeeds[0..6]` (NEVER assumed to block!)
//   - Attacker's total remaining piece counts `attCounts[0..6]` (exact + mobile)
type abstractFortressState struct {
	defender       Color
	defPieces      [6]uint64
	attExact       [6]uint64
	attMobileSeeds [6]uint64
	attCounts      [6]uint8
	castling       uint8
	fen            string
}

func abstractStateFromBoard(b *Board, defender Color, g *Geometry) abstractFortressState {
	att := defender.Flip()
	var st abstractFortressState
	st.defender = defender
	st.castling = b.Castling
	st.fen = b.ToFEN(g, false)
	for p := PiecePawn; p <= PieceKing; p++ {
		st.defPieces[p] = b.PieceBB(defender, p)
		bb := b.PieceBB(att, p)
		st.attExact[p] = bb
		st.attMobileSeeds[p] = 0
		st.attCounts[p] = uint8(bits.OnesCount64(bb))
	}
	return st
}

func (st *abstractFortressState) defOcc() uint64 {
	return st.defPieces[0] | st.defPieces[1] | st.defPieces[2] |
		st.defPieces[3] | st.defPieces[4] | st.defPieces[5]
}

func (st *abstractFortressState) defPieceAt(sq uint8) Piece {
	bit := uint64(1) << sq
	for p := PiecePawn; p <= PieceKing; p++ {
		if (st.defPieces[p] & bit) != 0 {
			return p
		}
	}
	return PieceNone
}

type reachAnalysis struct {
	defFixed       uint64
	defUnion       uint64
	between        uint64
	pImmob         uint64
	attImmobAll    uint64
	attImmobByType [6]uint64
	permWall       uint64
	zones          [6]uint64
	zoneUnion      uint64
	attacksByType  [6]uint64
	allAttacks     uint64
}

func analyzeAbstractReach(
	st *abstractFortressState,
	moverPiece Piece,
	sqA, sqB uint8,
	g *Geometry,
	v *Variant,
) (reachAnalysis, bool) {
	var ra reachAnalysis
	defender := st.defender
	attacker := defender.Flip()

	sqABit := uint64(1) << sqA
	sqBBit := uint64(1) << sqB
	if (st.defPieces[moverPiece] & sqABit) == 0 {
		return ra, false
	}
	defOcc := st.defOcc()
	if (defOcc & sqBBit) != 0 {
		return ra, false
	}

	defFixed := defOcc &^ sqABit
	defUnion := defOcc | sqBBit
	between, okStep := isValidPieceStep(moverPiece, sqA, sqB, defFixed, g)
	if !okStep || (between&defFixed) != 0 {
		return ra, false
	}

	// Ensure Attacker exact pieces & mobile seeds don't already overlap defUnion or between
	var seedUnion uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		if st.attCounts[p] > 0 {
			seedUnion |= st.attExact[p] | st.attMobileSeeds[p]
		}
	}
	if (seedUnion & (defUnion | between)) != 0 {
		return ra, false
	}

	// Unblockable permanent Defender attacks (ZERO intermediate squares!):
	//   - Fixed Pawns, Knights, fixed King (leapers/adjacent)
	//   - Fixed Bishops (1-step diagonal), Rooks (1-step orthogonal), Queens (1-step all 8)
	// Because there are ZERO squares strictly between the piece and the attacked square,
	// NO piece on the board can EVER block these attacks while the fixed piece remains in place!
	allOnes := g.BoardMask
	var unblockableDefAttacks uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		bb := st.defPieces[p] & defFixed
		for bb != 0 {
			sq := uint8(bits.TrailingZeros64(bb))
			bb &= bb - 1
			switch p {
			case PiecePawn:
				unblockableDefAttacks |= g.PawnAttacks[defender][sq]
			case PieceKnight:
				unblockableDefAttacks |= g.KnightAttacks[sq]
			case PieceBishop:
				unblockableDefAttacks |= g.BishopAttacks(sq, allOnes)
			case PieceRook:
				unblockableDefAttacks |= g.RookAttacks(sq, allOnes)
			case PieceQueen:
				unblockableDefAttacks |= g.KingAttacks[sq]
			case PieceKing:
				unblockableDefAttacks |= g.KingAttacks[sq]
			}
		}
	}

	// Step 1 (v4A): Simultaneous Greatest Fixpoint of permanently immobilized Attacker pieces
	// across ALL 6 piece types (P, N, B, R, Q, K) starting from exact known squares `st.attExact`.
	var attImmobByType [6]uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		attImmobByType[p] = st.attExact[p] &^ (defUnion | between)
	}
	// Conservatively exclude Attacker King & Rooks from immobility if Attacker still holds castling rights.
	if v.AllowCastling && g.Width == 8 && g.Height == 8 {
		attCastleMask := CastleWK | CastleWQ
		if attacker == Black {
			attCastleMask = CastleBK | CastleBQ
		}
		if (st.castling & attCastleMask) != 0 {
			attImmobByType[PieceKing] = 0
			attImmobByType[PieceRook] = 0
		}
	}

	for {
		changed := false
		attImmob := attImmobByType[0] | attImmobByType[1] | attImmobByType[2] |
			attImmobByType[3] | attImmobByType[4] | attImmobByType[5]
		wall := defFixed | attImmob
		var nextByType [6]uint64

		// Frozen Attacker Pawns: blocked 1-step ahead by `defFixed | attImmob` and zero captures in `defUnion`.
		for rem := attImmobByType[PiecePawn]; rem != 0; rem &= rem - 1 {
			sq := uint8(bits.TrailingZeros64(rem))
			if (g.PawnAttacks[attacker][sq] & defUnion) != 0 {
				changed = true
				continue
			}
			var fwd uint8
			if attacker == White {
				if sq+g.Width >= g.NumSq {
					changed = true
					continue
				}
				fwd = sq + g.Width
			} else {
				if sq < g.Width {
					changed = true
					continue
				}
				fwd = sq - g.Width
			}
			if ((wall >> fwd) & 1) == 0 {
				changed = true
				continue
			}
			nextByType[PiecePawn] |= uint64(1) << sq
		}

		// Frozen Attacker Knights: EVERY Knight destination is occupied by own frozen piece in `attImmob`.
		for rem := attImmobByType[PieceKnight]; rem != 0; rem &= rem - 1 {
			sq := uint8(bits.TrailingZeros64(rem))
			if (g.KnightAttacks[sq] &^ attImmob) != 0 {
				changed = true
				continue
			}
			nextByType[PieceKnight] |= uint64(1) << sq
		}

		// Frozen Attacker Bishops: EVERY 1-step diagonal neighbor is occupied by own frozen piece in `attImmob`.
		for rem := attImmobByType[PieceBishop]; rem != 0; rem &= rem - 1 {
			sq := uint8(bits.TrailingZeros64(rem))
			if (g.BishopAttacks(sq, allOnes) &^ attImmob) != 0 {
				changed = true
				continue
			}
			nextByType[PieceBishop] |= uint64(1) << sq
		}

		// Frozen Attacker Rooks: EVERY 1-step orthogonal neighbor is occupied by own frozen piece in `attImmob`.
		for rem := attImmobByType[PieceRook]; rem != 0; rem &= rem - 1 {
			sq := uint8(bits.TrailingZeros64(rem))
			if (g.RookAttacks(sq, allOnes) &^ attImmob) != 0 {
				changed = true
				continue
			}
			nextByType[PieceRook] |= uint64(1) << sq
		}

		// Frozen Attacker Queens: EVERY 1-step neighbor (orthogonal + diagonal) is in `attImmob`.
		for rem := attImmobByType[PieceQueen]; rem != 0; rem &= rem - 1 {
			sq := uint8(bits.TrailingZeros64(rem))
			if (g.KingAttacks[sq] &^ attImmob) != 0 {
				changed = true
				continue
			}
			nextByType[PieceQueen] |= uint64(1) << sq
		}

		// Frozen Attacker King: EVERY neighbor is either own frozen piece (`attImmob`)
		// OR permanently attacked by an unblockable fixed Defender piece (`unblockableDefAttacks`).
		kingBlock := attImmob | unblockableDefAttacks
		for rem := attImmobByType[PieceKing]; rem != 0; rem &= rem - 1 {
			sq := uint8(bits.TrailingZeros64(rem))
			if (g.KingAttacks[sq] &^ kingBlock) != 0 {
				changed = true
				continue
			}
			nextByType[PieceKing] |= uint64(1) << sq
		}

		attImmobByType = nextByType
		if !changed {
			break
		}
	}

	attImmobAll := attImmobByType[0] | attImmobByType[1] | attImmobByType[2] |
		attImmobByType[3] | attImmobByType[4] | attImmobByType[5]
	pImmob := attImmobByType[PiecePawn]
	permWall := defFixed | attImmobAll
	kingForbidden := permWall | unblockableDefAttacks

	// Step 2: Least fixpoint of Attacker mobile piece reachability over `permWall`
	var zones [6]uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		if st.attCounts[p] > 0 {
			mobileExact := st.attExact[p] &^ attImmobByType[p]
			zones[p] = (st.attMobileSeeds[p] | mobileExact) &^ permWall
		}
	}
	if v.AllowCastling && g.Width == 8 && g.Height == 8 && st.castling != 0 {
		if attacker == White {
			if (st.castling & CastleWK) != 0 {
				zones[PieceKing] |= (uint64(1) << 6) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 5) &^ permWall
			}
			if (st.castling & CastleWQ) != 0 {
				zones[PieceKing] |= (uint64(1) << 2) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 3) &^ permWall
			}
		} else {
			if (st.castling & CastleBK) != 0 {
				zones[PieceKing] |= (uint64(1) << 62) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 61) &^ permWall
			}
			if (st.castling & CastleBQ) != 0 {
				zones[PieceKing] |= (uint64(1) << 58) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 59) &^ permWall
			}
		}
	}

	promoRank := uint8(0)
	startRank := g.Height - 2
	if attacker == White {
		promoRank = g.Height - 1
		startRank = 1
	}

	for {
		nextZones := zones
		for bb := zones[PieceKnight]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			nextZones[PieceKnight] |= g.KnightAttacks[sq] &^ permWall
		}
		for bb := zones[PieceKing]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			nextZones[PieceKing] |= g.KingAttacks[sq] &^ kingForbidden
		}
		for bb := zones[PieceBishop]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			nextZones[PieceBishop] |= g.BishopAttacks(sq, permWall) &^ permWall
		}
		for bb := zones[PieceRook]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			nextZones[PieceRook] |= g.RookAttacks(sq, permWall) &^ permWall
		}
		for bb := zones[PieceQueen]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			nextZones[PieceQueen] |= g.QueenAttacks(sq, permWall) &^ permWall
		}
		for bb := zones[PiecePawn]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if diagHit := g.PawnAttacks[attacker][sq] & defUnion; diagHit != 0 {
				nextZones[PiecePawn] |= diagHit
			}
			var pushSq uint8
			var hasPush bool
			if attacker == White {
				if sq+g.Width < g.NumSq {
					pushSq = sq + g.Width
					hasPush = true
				}
			} else {
				if sq >= g.Width {
					pushSq = sq - g.Width
					hasPush = true
				}
			}
			if hasPush && ((permWall>>pushSq)&1) == 0 {
				if g.RankOf(pushSq) == promoRank {
					for _, pp := range v.PromotionPieces {
						nextZones[pp] |= uint64(1) << pushSq
					}
				} else {
					nextZones[PiecePawn] |= uint64(1) << pushSq
					if v.AllowDoublePawnPush && g.RankOf(sq) == startRank {
						var dblSq uint8
						var hasDbl bool
						if attacker == White {
							if pushSq+g.Width < g.NumSq {
								dblSq = pushSq + g.Width
								hasDbl = true
							}
						} else {
							if pushSq >= g.Width {
								dblSq = pushSq - g.Width
								hasDbl = true
							}
						}
						if hasDbl && ((permWall>>dblSq)&1) == 0 {
							nextZones[PiecePawn] |= uint64(1) << dblSq
						}
					}
				}
			}
		}
		if nextZones == zones {
			break
		}
		zones = nextZones
	}

	zoneUnion := attImmobAll
	for t := PiecePawn; t <= PieceKing; t++ {
		zoneUnion |= zones[t]
	}

	var attacksByType [6]uint64
	for bb := attImmobByType[PiecePawn] | zones[PiecePawn]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacksByType[PiecePawn] |= g.PawnAttacks[attacker][sq]
	}
	for bb := attImmobByType[PieceKnight] | zones[PieceKnight]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacksByType[PieceKnight] |= g.KnightAttacks[sq]
	}
	// Attacker's King (whether mobile or frozen) can NEVER legally capture a fixed Defender
	// piece permanently defended by an unblockable (zero-intermediate-square) fixed Defender piece!
	protectedDefFixed := defFixed & unblockableDefAttacks
	for bb := zones[PieceKing] | attImmobByType[PieceKing]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacksByType[PieceKing] |= g.KingAttacks[sq] &^ protectedDefFixed
	}
	for bb := attImmobByType[PieceBishop] | zones[PieceBishop]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacksByType[PieceBishop] |= g.BishopAttacks(sq, permWall)
	}
	for bb := attImmobByType[PieceRook] | zones[PieceRook]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacksByType[PieceRook] |= g.RookAttacks(sq, permWall)
	}
	for bb := attImmobByType[PieceQueen] | zones[PieceQueen]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attacksByType[PieceQueen] |= g.QueenAttacks(sq, permWall)
	}

	allAttacks := attacksByType[0] | attacksByType[1] | attacksByType[2] |
		attacksByType[3] | attacksByType[4] | attacksByType[5]

	ra = reachAnalysis{
		defFixed:       defFixed,
		defUnion:       defUnion,
		between:        between,
		pImmob:         pImmob,
		attImmobAll:    attImmobAll,
		attImmobByType: attImmobByType,
		permWall:       permWall,
		zones:          zones,
		zoneUnion:      zoneUnion,
		attacksByType:  attacksByType,
		allAttacks:     allAttacks,
	}
	return ra, true
}

func proveAbstractRec(
	st *abstractFortressState,
	maxBreachDepth int,
	g *Geometry,
	v *Variant,
) (*FortressCertificate, bool) {
	// Enumerate candidate 2-square waiting cycles for Defender (King first, then Rook, Bishop, Queen, Knight)
	order := [5]Piece{PieceKing, PieceRook, PieceBishop, PieceQueen, PieceKnight}
	defOcc := st.defOcc()
	var seedOcc uint64
	for p := PiecePawn; p <= PieceKing; p++ {
		if st.attCounts[p] > 0 {
			seedOcc |= st.attExact[p] | st.attMobileSeeds[p]
		}
	}
	occInit := defOcc | seedOcc

	type cycleCand struct {
		piece Piece
		sqA   uint8
		sqB   uint8
	}
	var cands []cycleCand
	for _, piece := range order {
		bb := st.defPieces[piece]
		for bb != 0 {
			sqA := uint8(bits.TrailingZeros64(bb))
			bb &= bb - 1
			var targets uint64
			switch piece {
			case PieceKing:
				targets = g.KingAttacks[sqA]
			case PieceKnight:
				targets = g.KnightAttacks[sqA]
			case PieceBishop:
				targets = g.BishopAttacks(sqA, occInit)
			case PieceRook:
				targets = g.RookAttacks(sqA, occInit)
			case PieceQueen:
				targets = g.QueenAttacks(sqA, occInit)
			}
			targets &^= occInit
			for targets != 0 {
				sqB := uint8(bits.TrailingZeros64(targets))
				targets &= targets - 1
				cands = append(cands, cycleCand{piece: piece, sqA: sqA, sqB: sqB})
			}
		}
	}

	// Pass 1: Try pure PASSIVE Fortress first (fastest, zero breaches!)
	for _, c := range cands {
		ra, ok := analyzeAbstractReach(st, c.piece, c.sqA, c.sqB, g, v)
		if !ok {
			continue
		}
		if (ra.zoneUnion&(ra.defUnion|ra.between)) == 0 && (ra.allAttacks&ra.defUnion) == 0 {
			return &FortressCertificate{
				FEN:                st.fen,
				Defender:           st.defender,
				MoverPiece:         c.piece,
				CycleSqA:           c.sqA,
				CycleSqB:           c.sqB,
				DefenderFixed:      ra.defFixed,
				DefenderUnion:      ra.defUnion,
				ImmobileAttPawns:   ra.pImmob,
				ImmobileAttAll:     ra.attImmobAll,
				ImmobileAttByType:  ra.attImmobByType,
				PermanentWall:      ra.permWall,
				AttackerZones:      ra.zones,
				AttackerZoneUnion:  ra.zoneUnion,
				AllAttackerAttacks: ra.allAttacks,
			}, true
		}
	}

	// Pass 2 (v2 Active Self-Healing Fortress!): Refute sacrifice breaches by induction on Attacker piece count!
	if maxBreachDepth <= 0 {
		return nil, false
	}

	for _, c := range cands {
		ra, ok := analyzeAbstractReach(st, c.piece, c.sqA, c.sqB, g, v)
		if !ok {
			continue
		}
		// Require zero mobile Attacker pawns for clean piece-count induction (no pawn-promotion piece creation)
		if ra.zones[PiecePawn] != 0 {
			continue
		}
		// Waiting cycle squares (sqA, sqB, between) and Defender's King must be completely safe!
		cycleMask := (uint64(1) << c.sqA) | (uint64(1) << c.sqB)
		kingMask := st.defPieces[PieceKing]
		if (ra.zoneUnion&(ra.defUnion|ra.between)) != 0 || (ra.allAttacks&(cycleMask|kingMask)) != 0 {
			continue
		}

		// Breach targets are strictly fixed non-King wall pieces attacked by Attacker!
		breachMask := ra.allAttacks & ra.defFixed
		if breachMask == 0 || bits.OnesCount64(breachMask) > 8 {
			continue // keep breach branching tractable and clean
		}
		// Attacker King cannot be sacrificed (cannot capture a defended wall piece cleanly without game-ending)
		if (ra.attacksByType[PieceKing] & breachMask) != 0 {
			continue
		}

		// For EVERY (Attacker piece type pAtt, targetSq t ∈ breachMask) where pAtt attacks t:
		// Defender MUST have an unobstructed recapture `r -> t` that leads to a valid recursive Fortress
		// after removing 1 mobile copy of `pAtt` from Attacker's army!
		var breaches []BreachRefutation
		allRefuted := true

		for pAtt := PieceKnight; pAtt <= PieceQueen && allRefuted; pAtt++ {
			mobileCnt := int(st.attCounts[pAtt]) - bits.OnesCount64(ra.attImmobByType[pAtt])
			if mobileCnt <= 0 {
				continue
			}
			hits := ra.attacksByType[pAtt] & breachMask
			for hits != 0 && allRefuted {
				tSq := uint8(bits.TrailingZeros64(hits))
				hits &= hits - 1
				tBit := uint64(1) << tSq
				victimPiece := st.defPieceAt(tSq)

				// Find a Defender piece `r` (in defFixed, not tSq)
				// that can legally recapture onto `tSq` unobstructed by `defUnion | ra.zoneUnion`!
				// (We exclude Defender's oscillating mover `sqA` so recapture works identically from both D0 and D1!)
				refutedThis := false
				recapOrder := [6]Piece{PieceRook, PieceBishop, PieceQueen, PieceKnight, PiecePawn, PieceKing}
				for _, rPiece := range recapOrder {
					if refutedThis {
						break
					}
					rbb := st.defPieces[rPiece] & ra.defFixed &^ tBit
					for rbb != 0 {
						rSq := uint8(bits.TrailingZeros64(rbb))
						rbb &= rbb - 1
						// Check if `rPiece` on `rSq` can capture on `tSq` unobstructed by `defUnion | ra.zoneUnion`
						var canRecap bool
						var rBetween uint64
						if rPiece == PiecePawn {
							defPromoRank := uint8(0)
							if st.defender == White {
								defPromoRank = g.Height - 1
							}
							if g.RankOf(tSq) != defPromoRank {
								canRecap = (g.PawnAttacks[st.defender][rSq] & tBit) != 0
							}
						} else {
							rBetween, canRecap = isValidPieceStep(rPiece, rSq, tSq, ra.defUnion|ra.zoneUnion, g)
						}
						if !canRecap || (rBetween&(ra.defUnion|ra.zoneUnion)) != 0 {
							continue
						}

						// Build post-recapture abstract state:
						//  - Defender loses `victimPiece` on `tSq`, moves `rPiece` from `rSq` -> `tSq`!
						//  - Attacker loses 1 mobile copy of `pAtt` (captured on `tSq`!).
						//  - ONLY pieces proven motionless before the breach (`ra.attImmobByType`) retain exact squares!
						//  - ALL remaining mobile Attacker pieces keep their FULL prior over-approximated `ra.zones`!
						sub := *st
						sub.fen = ""
						sub.castling = 0 // conservative castling already folded into ra.zones!
						sub.defPieces[victimPiece] &^= tBit
						sub.defPieces[rPiece] &^= uint64(1) << rSq
						sub.defPieces[rPiece] |= tBit
						sub.attCounts[pAtt]--
						for q := PiecePawn; q <= PieceKing; q++ {
							sub.attExact[q] = ra.attImmobByType[q]
							remMobile := int(sub.attCounts[q]) - bits.OnesCount64(sub.attExact[q])
							if remMobile > 0 {
								sub.attMobileSeeds[q] = ra.zones[q] &^ sub.defOcc()
							} else {
								sub.attMobileSeeds[q] = 0
							}
						}

						// Verify sub-fortress holds whether Attacker breaches from D0 (mover at sqA)
						// OR from D1 (mover at sqB)!
						subD1 := sub
						subD1.defPieces[c.piece] &^= uint64(1) << c.sqA
						subD1.defPieces[c.piece] |= uint64(1) << c.sqB
						for q := PiecePawn; q <= PieceKing; q++ {
							remMobile := int(subD1.attCounts[q]) - bits.OnesCount64(subD1.attExact[q])
							if remMobile > 0 {
								subD1.attMobileSeeds[q] = ra.zones[q] &^ subD1.defOcc()
							} else {
								subD1.attMobileSeeds[q] = 0
							}
						}

						if subCert, okSub := proveAbstractRec(&sub, maxBreachDepth-1, g, v); okSub {
							if (subCert.AllAttackerAttacks & sub.defPieces[PieceKing]) == 0 {
								if subCertD1, okSubD1 := proveAbstractRec(&subD1, maxBreachDepth-1, g, v); okSubD1 &&
									(subCertD1.AllAttackerAttacks&subD1.defPieces[PieceKing]) == 0 {
									breaches = append(breaches, BreachRefutation{
										AttackerPiece: pAtt,
										TargetSq:      tSq,
										RecapPiece:    rPiece,
										RecapFromSq:   rSq,
										SubCert:       subCert,
										SubCertD1:     subCertD1,
									})
									refutedThis = true
									break
								}
							}
						}
					}
				}
				if !refutedThis {
					allRefuted = false
				}
			}
		}

		if allRefuted && len(breaches) > 0 {
			return &FortressCertificate{
				FEN:                st.fen,
				Defender:           st.defender,
				MoverPiece:         c.piece,
				CycleSqA:           c.sqA,
				CycleSqB:           c.sqB,
				DefenderFixed:      ra.defFixed,
				DefenderUnion:      ra.defUnion,
				ImmobileAttPawns:   ra.pImmob,
				ImmobileAttAll:     ra.attImmobAll,
				ImmobileAttByType:  ra.attImmobByType,
				PermanentWall:      ra.permWall,
				AttackerZones:      ra.zones,
				AttackerZoneUnion:  ra.zoneUnion,
				AllAttackerAttacks: ra.allAttacks,
				Breaches:           breaches,
			}, true
		}
	}

	return nil, false
}

// ProveAbstractFortress searches all three sound Fortress Theorems:
//   v1 Passive Fortress -> v2 Active Self-Healing Fortress -> v3 K4 Corner-Clique Stalemate Shelter!
func ProveAbstractFortress(b *Board, defender Color, g *Geometry, v *Variant) (*FortressCertificate, bool) {
	if !b.IsLegalBoardPosition(g) || b.EpSq != NoSq {
		return nil, false
	}
	st := abstractStateFromBoard(b, defender, g)
	if cert, ok := proveAbstractRec(&st, 4, g, v); ok {
		return cert, true
	}
	if cf, ok := ProveCornerCliqueFortress(b, defender, g, v); ok {
		return &FortressCertificate{
			FEN:        cf.FEN,
			Defender:   defender,
			CornerCert: cf,
		}, true
	}
	return nil, false
}

// Independent zero-trust verification of v1 Passive, v2 Active Self-Healing, or v3 K4 Corner-Clique Fortress!
func VerifyFortressCertificate(b *Board, cert *FortressCertificate, g *Geometry, v *Variant) error {
	if !b.IsLegalBoardPosition(g) {
		return fmt.Errorf("FORTRESS VERIFY REJECT: illegal root chess position %s", b.ToFEN(g, false))
	}
	if b.EpSq != NoSq {
		return fmt.Errorf("FORTRESS VERIFY REJECT: pending en passant square")
	}
	if cert.CornerCert != nil {
		return VerifyCornerFortressCertificate(b, cert.CornerCert, g, v)
	}
	st := abstractStateFromBoard(b, cert.Defender, g)
	return verifyFortressState(&st, cert, g, v)
}

func verifyFortressState(st *abstractFortressState, cert *FortressCertificate, g *Geometry, v *Variant) error {
	ra, ok := analyzeAbstractReach(st, cert.MoverPiece, cert.CycleSqA, cert.CycleSqB, g, v)
	if !ok {
		return fmt.Errorf("FORTRESS VERIFY REJECT: invalid waiting cycle %s<->%s",
			g.SqName(cert.CycleSqA), g.SqName(cert.CycleSqB))
	}
	if ra.permWall != cert.PermanentWall ||
		ra.attImmobAll != cert.ImmobileAttAll ||
		ra.zoneUnion != cert.AttackerZoneUnion ||
		ra.allAttacks != cert.AllAttackerAttacks {
		return fmt.Errorf("FORTRESS VERIFY REJECT: recomputed fixpoint mismatch")
	}

	if len(cert.Breaches) == 0 {
		if (ra.zoneUnion&(ra.defUnion|ra.between)) != 0 || (ra.allAttacks&ra.defUnion) != 0 {
			return fmt.Errorf("FORTRESS VERIFY REJECT: passive fortress C2/C4 violated")
		}
		return nil
	}

	// Active Self-Healing verification:
	if ra.zones[PiecePawn] != 0 {
		return fmt.Errorf("FORTRESS VERIFY REJECT: mobile attacker pawns in active fortress")
	}
	cycleMask := (uint64(1) << cert.CycleSqA) | (uint64(1) << cert.CycleSqB)
	kingMask := st.defPieces[PieceKing]
	if (ra.zoneUnion&(ra.defUnion|ra.between)) != 0 || (ra.allAttacks&(cycleMask|kingMask)) != 0 {
		return fmt.Errorf("FORTRESS VERIFY REJECT: waiting cycle or king exposed in active fortress")
	}
	breachMask := ra.allAttacks & ra.defFixed
	if (ra.attacksByType[PieceKing] & breachMask) != 0 {
		return fmt.Errorf("FORTRESS VERIFY REJECT: attacker king reaches breach square")
	}

	// Verify EVERY (pAtt, targetSq) breach pair is covered by a valid recapture & valid SubCert!
	for pAtt := PieceKnight; pAtt <= PieceQueen; pAtt++ {
		mobileCnt := int(st.attCounts[pAtt]) - bits.OnesCount64(ra.attImmobByType[pAtt])
		if mobileCnt <= 0 {
			continue
		}
		hits := ra.attacksByType[pAtt] & breachMask
		for hits != 0 {
			tSq := uint8(bits.TrailingZeros64(hits))
			hits &= hits - 1
			var found *BreachRefutation
			for i := range cert.Breaches {
				if cert.Breaches[i].AttackerPiece == pAtt && cert.Breaches[i].TargetSq == tSq {
					found = &cert.Breaches[i]
					break
				}
			}
			if found == nil {
				return fmt.Errorf("FORTRESS VERIFY REJECT: uncovered breach (%v on %s)", pAtt, g.SqName(tSq))
			}
			tBit := uint64(1) << tSq
			rBit := uint64(1) << found.RecapFromSq
			if (st.defPieces[found.RecapPiece]&ra.defFixed&^tBit&rBit) == 0 {
				return fmt.Errorf("FORTRESS VERIFY REJECT: invalid recapturing piece")
			}
			var canRecap bool
			var rBetween uint64
			if found.RecapPiece == PiecePawn {
				defPromoRank := uint8(0)
				if st.defender == White {
					defPromoRank = g.Height - 1
				}
				if g.RankOf(tSq) != defPromoRank {
					canRecap = (g.PawnAttacks[st.defender][found.RecapFromSq] & tBit) != 0
				}
			} else {
				rBetween, canRecap = isValidPieceStep(found.RecapPiece, found.RecapFromSq, tSq, ra.defUnion|ra.zoneUnion, g)
			}
			if !canRecap || (rBetween&(ra.defUnion|ra.zoneUnion)) != 0 {
				return fmt.Errorf("FORTRESS VERIFY REJECT: obstructed recapture")
			}

			victim := st.defPieceAt(tSq)
			sub := *st
			sub.castling = 0
			sub.defPieces[victim] &^= tBit
			sub.defPieces[found.RecapPiece] &^= rBit
			sub.defPieces[found.RecapPiece] |= tBit
			sub.attCounts[pAtt]--
			for q := PiecePawn; q <= PieceKing; q++ {
				sub.attExact[q] = ra.attImmobByType[q]
				remMobile := int(sub.attCounts[q]) - bits.OnesCount64(sub.attExact[q])
				if remMobile > 0 {
					sub.attMobileSeeds[q] = ra.zones[q] &^ sub.defOcc()
				} else {
					sub.attMobileSeeds[q] = 0
				}
			}
			if err := verifyFortressState(&sub, found.SubCert, g, v); err != nil {
				return err
			}
			subD1 := sub
			subD1.defPieces[cert.MoverPiece] &^= uint64(1) << cert.CycleSqA
			subD1.defPieces[cert.MoverPiece] |= uint64(1) << cert.CycleSqB
			for q := PiecePawn; q <= PieceKing; q++ {
				remMobile := int(subD1.attCounts[q]) - bits.OnesCount64(subD1.attExact[q])
				if remMobile > 0 {
					subD1.attMobileSeeds[q] = ra.zones[q] &^ subD1.defOcc()
				} else {
					subD1.attMobileSeeds[q] = 0
				}
			}
			if found.SubCertD1 == nil {
				return fmt.Errorf("FORTRESS VERIFY REJECT: missing D1 sub-certificate")
			}
			if err := verifyFortressState(&subD1, found.SubCertD1, g, v); err != nil {
				return err
			}
		}
	}
	return nil
}
