package main

import (
	"fmt"
	"math/bits"
)

// Abstract Fortress Theorem v3: The K4 Corner-Clique Stalemate & Wrong-Bishop Rook-Pawn Theorem!
//
// Proves mathematically (100% sound on 3 to 32 pieces!) that `defender` guarantees >= Draw
// even when NO safe 2-square passive waiting cycle exists (e.g. Wrong-Colored Bishop + Rook Pawn(s)
// + arbitrary locked pawns across files a..f, or multiple same-color Bishops where all 3 neighbors
// of the corner are attacked, relying on Stalemate + the K4 corner clique property!).
//
// Mathematical Theorem (K4 Corner-Clique Stalemate Shelter):
//   Let `corner ∈ {a1, h1, a8, h8}` (the 2x2 corner `{corner} ∪ KingAttacks[corner]` forms a K4 clique
//   in the King graph: EVERY neighbor of `corner` is adjacent to EVERY other neighbor of `corner`!).
//   Suppose:
//     (K1) Defender has ZERO non-king non-pawn pieces, and ALL Defender pawns are permanently frozen
//          (`P_def_immob`, mutually blocked with `P_att_immob`, never attackable by Attacker).
//     (K2) No Attacker piece can ever step onto any capture square of `P_def_immob`
//          (so Defender pawns ALWAYS have zero legal moves — stalemate is preserved!).
//     (K3) No non-King, non-rook-file-pawn Attacker piece in the over-approximated reachability
//          fixpoint `A_zone` (treating `corner`, Defender's King, and rook-file pawns as EMPTY!)
//          can EVER occupy OR attack `corner`.
//     (K4) Any mobile Attacker pawns lie strictly on the `corner` file heading toward `corner`
//          (zero other mobile Attacker pawns).
//     (K5) Initially: if Attacker's turn, Defender King sits on `corner`; if Defender's turn,
//          Defender King sits on `corner` or an adjacent K4 square with `corner` empty & unattacked.
//   Proof:
//     Whenever Defender King sits on `corner`, it is never in check (K3) and pawns have 0 legal moves (K2).
//     Either Defender has 0 legal moves (STALEMATE = DRAW!) or steps to some `adj ∈ KingAttacks[corner]`.
//     Because `{corner} ∪ KingAttacks[corner]` is a K4 clique, while Defender King stands on `adj`,
//     Attacker's King can NEVER occupy or attack `corner`! By (K3), no non-rook-pawn Attacker piece
//     can occupy or attack `corner`. Thus on Defender's very next turn, either `corner` is empty and
//     unattacked (`adj -> corner` is 100% legal!), OR a rook-file pawn just promoted on `corner`
//     completely undefended (`adj x corner` is 100% legal and strictly reduces rook-file pawn count!).
//     By induction on `(rook_file_pawns, ply)` + Pigeonhole Principle => Defender guarantees >= DRAW! Q.E.D.

type CornerFortressCertificate struct {
	FEN                    string
	Defender               Color
	CornerSq               uint8
	DefenderFrozenPawns    uint64
	AttackerFrozenPawns    uint64
	AttackerRookFilePawns  uint64
	NonKingNonRookZones    uint64
	NonKingNonRookAttacks  uint64
}

func (cf *CornerFortressCertificate) Summary(g *Geometry) string {
	return fmt.Sprintf(
		"ABSTRACT FORTRESS PROOF CERTIFICATE [V3 K4 CORNER-CLIQUE STALEMATE SHELTER] (%s >= DRAW)\n"+
			"  Position: %s\n"+
			"  K4 Corner Anchor: %s (2x2 King clique guaranteed unattackable!)\n"+
			"  Frozen Defender pawns (%d): %s\n"+
			"  Frozen Attacker pawns (%d): %s\n"+
			"  Attacker rook-file pawns (%d, all promotions refuted by Kx%s): %s\n"+
			"  Non-King/Non-RookPawn reachable zone (%d/64 sq)\n",
		cf.Defender, cf.FEN, g.SqName(cf.CornerSq),
		bits.OnesCount64(cf.DefenderFrozenPawns), formatBB(cf.DefenderFrozenPawns, g),
		bits.OnesCount64(cf.AttackerFrozenPawns), formatBB(cf.AttackerFrozenPawns, g),
		bits.OnesCount64(cf.AttackerRookFilePawns), g.SqName(cf.CornerSq), formatBB(cf.AttackerRookFilePawns, g),
		bits.OnesCount64(cf.NonKingNonRookZones),
	)
}

func checkCornerCliqueFortress(b *Board, defender Color, corner uint8, g *Geometry, v *Variant) (*CornerFortressCertificate, bool) {
	if !b.IsLegalBoardPosition(g) || b.EpSq != NoSq || g.Width != 8 || g.Height != 8 {
		return nil, false
	}
	attacker := defender.Flip()

	// (K1a) Defender must have ZERO non-king non-pawn pieces (otherwise Defender might not be stalemated!)
	for p := PieceKnight; p <= PieceQueen; p++ {
		if b.PieceBB(defender, p) != 0 {
			return nil, false
		}
	}

	defKing := b.KingSq(defender)
	cornerBit := uint64(1) << corner

	// (K5) Initial King placement inside K4 corner clique
	if b.Side == attacker {
		if defKing != corner {
			return nil, false
		}
	} else {
		if defKing != corner {
			if (g.KingAttacks[corner] & (uint64(1) << defKing)) == 0 {
				return nil, false
			}
			// Corner must be empty and not currently attacked by Attacker's King (so defKing -> corner is legal now!)
			if (b.AllOcc()&cornerBit) != 0 || (g.KingAttacks[b.KingSq(attacker)]&cornerBit) != 0 {
				return nil, false
			}
		}
	}

	// Step 1: Simultaneous greatest fixpoint of mutually frozen pawns (P_def_immob, P_att_immob).
	// Neither pawn set may occupy `corner` or `KingAttacks[corner]`? Wait: a Defender pawn can't be on rank 1/8 anyway,
	// and must not have any push or diagonal capture!
	defPawns := b.PieceBB(defender, PiecePawn)
	attPawns := b.PieceBB(attacker, PiecePawn)

	// Corner rook-file pawns (only valid if corner is on Attacker's promotion rank!)
	cornerFile := corner & 7
	cornerRank := corner >> 3
	var cornerFileMask uint64
	for r := uint8(0); r < 8; r++ {
		cornerFileMask |= uint64(1) << (r*8 + cornerFile)
	}
	isAttPromoCorner := (attacker == White && cornerRank == 7) || (attacker == Black && cornerRank == 0)

	pDefImmob := defPawns
	pAttImmob := attPawns
	for {
		changed := false
		wall := pDefImmob | pAttImmob

		// Filter pDefImmob: blocked ahead by wall AND zero diagonal attacks onto attPawns
		var nextDef uint64
		for bb := pDefImmob; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.PawnAttacks[defender][sq] & attPawns) != 0 {
				changed = true
				continue
			}
			var fwd uint8
			if defender == White {
				fwd = sq + 8
			} else {
				fwd = sq - 8
			}
			if ((wall >> fwd) & 1) == 0 {
				changed = true
				continue
			}
			nextDef |= uint64(1) << sq
		}

		// Filter pAttImmob: blocked ahead by wall AND zero diagonal attacks onto defPawns
		var nextAtt uint64
		for bb := pAttImmob; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			if (g.PawnAttacks[attacker][sq] & defPawns) != 0 {
				changed = true
				continue
			}
			var fwd uint8
			if attacker == White {
				fwd = sq + 8
			} else {
				fwd = sq - 8
			}
			if ((wall >> fwd) & 1) == 0 {
				changed = true
				continue
			}
			nextAtt |= uint64(1) << sq
		}

		pDefImmob = nextDef
		pAttImmob = nextAtt
		if !changed {
			break
		}
	}

	// (K1b) ALL Defender pawns must be permanently frozen!
	if pDefImmob != defPawns {
		return nil, false
	}

	// (K4) Every mobile Attacker pawn must be strictly on the corner file heading toward `corner`!
	mobileAttPawns := attPawns &^ pAttImmob
	var rookFilePawns uint64
	if mobileAttPawns != 0 {
		if !isAttPromoCorner {
			return nil, false
		}
		if (mobileAttPawns &^ cornerFileMask) != 0 {
			return nil, false
		}
		rookFilePawns = mobileAttPawns
	}

	permWall := pDefImmob | pAttImmob
	if (permWall & cornerBit) != 0 {
		return nil, false
	}

	// Unblockable permanent Defender pawn attacks (forbidden to Attacker's King!)
	var defPawnAttacks uint64
	for bb := pDefImmob; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		defPawnAttacks |= g.PawnAttacks[defender][sq]
	}
	kingForbidden := permWall | defPawnAttacks

	// Step 2: Least fixpoint of Attacker pieces (N, B, R, Q, K) over `permWall`
	// (treating Defender King, `corner`, and `rookFilePawns` as EMPTY for maximum soundness!)
	var zones [6]uint64
	for p := PieceKnight; p <= PieceKing; p++ {
		zones[p] = b.PieceBB(attacker, p) &^ permWall
	}
	if v.AllowCastling && b.Castling != 0 {
		if attacker == White {
			if (b.Castling & CastleWK) != 0 {
				zones[PieceKing] |= (uint64(1) << 6) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 5) &^ permWall
			}
			if (b.Castling & CastleWQ) != 0 {
				zones[PieceKing] |= (uint64(1) << 2) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 3) &^ permWall
			}
		} else {
			if (b.Castling & CastleBK) != 0 {
				zones[PieceKing] |= (uint64(1) << 62) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 61) &^ permWall
			}
			if (b.Castling & CastleBQ) != 0 {
				zones[PieceKing] |= (uint64(1) << 58) &^ kingForbidden
				zones[PieceRook] |= (uint64(1) << 59) &^ permWall
			}
		}
	}

	for {
		next := zones
		for bb := zones[PieceKnight]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next[PieceKnight] |= g.KnightAttacks[sq] &^ permWall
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
		for bb := zones[PieceKing]; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			next[PieceKing] |= g.KingAttacks[sq] &^ kingForbidden
		}
		if next == zones {
			break
		}
		zones = next
	}

	// Non-King, Non-Rook-File-Pawn reachable zones & attacks over `permWall`
	nonKingZones := pAttImmob | zones[PieceKnight] | zones[PieceBishop] | zones[PieceRook] | zones[PieceQueen]
	var nonKingAttacks uint64
	for bb := pAttImmob; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		nonKingAttacks |= g.PawnAttacks[attacker][sq]
	}
	for bb := zones[PieceKnight]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		nonKingAttacks |= g.KnightAttacks[sq]
	}
	for bb := zones[PieceBishop]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		nonKingAttacks |= g.BishopAttacks(sq, permWall)
	}
	for bb := zones[PieceRook]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		nonKingAttacks |= g.RookAttacks(sq, permWall)
	}
	for bb := zones[PieceQueen]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		nonKingAttacks |= g.QueenAttacks(sq, permWall)
	}

	// (K3) Corner MUST be completely unreachable and unattackable by ALL non-King, non-rook-pawn pieces!
	if ((nonKingZones | nonKingAttacks) & cornerBit) != 0 {
		return nil, false
	}

	// Compute conservative rook-file pawn path & diagonal attacks
	var rookPawnPath, rookPawnAttacks uint64
	if rookFilePawns != 0 {
		for bb := rookFilePawns; bb != 0; bb &= bb - 1 {
			sq := uint8(bits.TrailingZeros64(bb))
			r := sq >> 3
			if attacker == White {
				for nr := r; nr < 7; nr++ {
					s := nr*8 + cornerFile
					if ((permWall >> s) & 1) != 0 {
						break
					}
					rookPawnPath |= uint64(1) << s
					rookPawnAttacks |= g.PawnAttacks[White][s]
				}
			} else {
				for nr := int(r); nr > 0; nr-- {
					s := uint8(nr)*8 + cornerFile
					if ((permWall >> s) & 1) != 0 {
						break
					}
					rookPawnPath |= uint64(1) << s
					rookPawnAttacks |= g.PawnAttacks[Black][s]
				}
			}
		}
	}

	var attKingAttacks uint64
	for bb := zones[PieceKing]; bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		attKingAttacks |= g.KingAttacks[sq]
	}

	allAttZones := nonKingZones | zones[PieceKing] | rookPawnPath
	allAttAttacks := nonKingAttacks | attKingAttacks | rookPawnAttacks

	// (K1c) No Attacker piece can ever capture or occupy any frozen Defender pawn!
	if (allAttZones&pDefImmob) != 0 || (allAttAttacks&pDefImmob) != 0 {
		return nil, false
	}

	// (K2) No Attacker piece can ever step onto a capture square of a frozen Defender pawn!
	// (Otherwise Defender's pawn might gain a legal capture and lose Stalemate immunity!)
	if (allAttZones & defPawnAttacks) != 0 {
		return nil, false
	}

	return &CornerFortressCertificate{
		FEN:                   b.ToFEN(g, false),
		Defender:              defender,
		CornerSq:              corner,
		DefenderFrozenPawns:   pDefImmob,
		AttackerFrozenPawns:   pAttImmob,
		AttackerRookFilePawns: rookFilePawns,
		NonKingNonRookZones:   nonKingZones,
		NonKingNonRookAttacks: nonKingAttacks,
	}, true
}

// ProveCornerCliqueFortress searches all 4 board corners for a valid v3 K4 Corner-Clique Stalemate proof.
func ProveCornerCliqueFortress(b *Board, defender Color, g *Geometry, v *Variant) (*CornerFortressCertificate, bool) {
	if g.Width != 8 || g.Height != 8 {
		return nil, false
	}
	for _, corner := range [4]uint8{0, 7, 56, 63} {
		if cf, ok := checkCornerCliqueFortress(b, defender, corner, g, v); ok {
			return cf, true
		}
	}
	return nil, false
}

func VerifyCornerFortressCertificate(b *Board, cert *CornerFortressCertificate, g *Geometry, v *Variant) error {
	recomp, ok := checkCornerCliqueFortress(b, cert.Defender, cert.CornerSq, g, v)
	if !ok {
		return fmt.Errorf("CORNER FORTRESS VERIFY REJECT: K1-K5 failed at %s", b.ToFEN(g, false))
	}
	if recomp.DefenderFrozenPawns != cert.DefenderFrozenPawns ||
		recomp.AttackerFrozenPawns != cert.AttackerFrozenPawns ||
		recomp.AttackerRookFilePawns != cert.AttackerRookFilePawns ||
		recomp.NonKingNonRookZones != cert.NonKingNonRookZones ||
		recomp.NonKingNonRookAttacks != cert.NonKingNonRookAttacks {
		return fmt.Errorf("CORNER FORTRESS VERIFY REJECT: fixpoint mismatch")
	}
	return nil
}
