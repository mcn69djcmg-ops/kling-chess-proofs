package main

import (
	"math/bits"
	"sort"
	"strings"
)

const (
	FlagQuiet      uint16 = 0
	FlagDoublePawn uint16 = 1
	FlagCastleK    uint16 = 2
	FlagCastleQ    uint16 = 3
	FlagCapture    uint16 = 4
	FlagEpCapture  uint16 = 5
	FlagPromoN     uint16 = 8
	FlagPromoB     uint16 = 9
	FlagPromoR     uint16 = 10
	FlagPromoQ     uint16 = 11
	FlagCapPromoN  uint16 = 12
	FlagCapPromoB  uint16 = 13
	FlagCapPromoR  uint16 = 14
	FlagCapPromoQ  uint16 = 15
)

type Move uint16

const MoveNone Move = 0

func NewMove(from, to uint8, flags uint16) Move {
	return Move(uint16(from) | (uint16(to) << 6) | (flags << 12))
}

func (m Move) From() uint8        { return uint8(m & 0x3F) }
func (m Move) To() uint8          { return uint8((m >> 6) & 0x3F) }
func (m Move) Flags() uint16      { return uint16(m >> 12) }
func (m Move) IsCapture() bool    { return (m.Flags() & 4) != 0 }
func (m Move) IsPromotion() bool  { return (m.Flags() & 8) != 0 }

func (m Move) PromoPiece() Piece {
	if !m.IsPromotion() {
		return PieceNone
	}
	switch m.Flags() & 3 {
	case 0:
		return PieceKnight
	case 1:
		return PieceBishop
	case 2:
		return PieceRook
	default:
		return PieceQueen
	}
}

func PromoFlag(p Piece, capture bool) uint16 {
	base := uint16(8)
	if capture {
		base = 12
	}
	switch p {
	case PieceKnight:
		return base + 0
	case PieceBishop:
		return base + 1
	case PieceRook:
		return base + 2
	default:
		return base + 3
	}
}

func (m Move) UCI(g *Geometry) string {
	s := g.SqName(m.From()) + g.SqName(m.To())
	if m.IsPromotion() {
		s += string(m.PromoPiece().PromoChar())
	}
	return s
}

func ParseUCI(s string, b *Board, g *Geometry, v *Variant) (Move, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 4 || len(s) > 5 {
		return MoveNone, false
	}
	from, ok1 := g.ParseSq(s[0:2])
	to, ok2 := g.ParseSq(s[2:4])
	if !ok1 || !ok2 {
		return MoveNone, false
	}
	promo := PieceNone
	if len(s) == 5 {
		switch s[4] {
		case 'n', 'N':
			promo = PieceKnight
		case 'b', 'B':
			promo = PieceBishop
		case 'r', 'R':
			promo = PieceRook
		case 'q', 'Q':
			promo = PieceQueen
		default:
			return MoveNone, false
		}
	}
	var list MoveList
	GenerateLegalMoves(b, g, v, &list)
	for i := 0; i < list.Len; i++ {
		m := list.Moves[i]
		if m.From() == from && m.To() == to && m.PromoPiece() == promo {
			return m, true
		}
	}
	return MoveNone, false
}

type MoveList struct {
	Moves [256]Move
	Len   int
}

func (ml *MoveList) Push(m Move) {
	ml.Moves[ml.Len] = m
	ml.Len++
}

func (ml *MoveList) Contains(m Move) bool {
	for i := 0; i < ml.Len; i++ {
		if ml.Moves[i] == m {
			return true
		}
	}
	return false
}

func MakeMove(board *Board, mv Move, g *Geometry, v *Variant) Board {
	b := *board
	us := b.Side
	them := us.Flip()
	from := mv.From()
	to := mv.To()
	fromBit := uint64(1) << from
	toBit := uint64(1) << to
	flags := mv.Flags()

	movingPiece := b.PieceTypeAt(from)

	b.Hash ^= g.ZobristEp[b.EpSq]
	b.Hash ^= g.ZobristCastling[b.Castling]
	b.EpSq = NoSq

	if movingPiece == PiecePawn || mv.IsCapture() {
		b.Halfmove = 0
	} else {
		b.Halfmove++
	}

	if flags == FlagEpCapture {
		var capSq uint8
		if us == White {
			capSq = to - g.Width
		} else {
			capSq = to + g.Width
		}
		capBit := uint64(1) << capSq
		b.Pieces[PiecePawn] ^= capBit
		b.Occ[them] ^= capBit
		b.Hash ^= g.ZobristPiece[them][PiecePawn][capSq]
	} else if mv.IsCapture() {
		capPiece := b.PieceTypeAt(to)
		b.Pieces[capPiece] ^= toBit
		b.Occ[them] ^= toBit
		b.Hash ^= g.ZobristPiece[them][capPiece][to]
	}

	b.Pieces[movingPiece] ^= fromBit
	b.Occ[us] ^= fromBit | toBit
	b.Hash ^= g.ZobristPiece[us][movingPiece][from]

	if mv.IsPromotion() {
		pp := mv.PromoPiece()
		b.Pieces[pp] ^= toBit
		b.Hash ^= g.ZobristPiece[us][pp][to]
	} else {
		b.Pieces[movingPiece] ^= toBit
		b.Hash ^= g.ZobristPiece[us][movingPiece][to]
	}

	if flags == FlagDoublePawn {
		if us == White {
			b.EpSq = from + g.Width
		} else {
			b.EpSq = from - g.Width
		}
	}

	if flags == FlagCastleK || flags == FlagCastleQ {
		var rFrom, rTo uint8
		if us == White {
			if flags == FlagCastleK {
				rFrom, rTo = 7, 5
			} else {
				rFrom, rTo = 0, 3
			}
		} else {
			if flags == FlagCastleK {
				rFrom, rTo = 63, 61
			} else {
				rFrom, rTo = 56, 59
			}
		}
		rMask := (uint64(1) << rFrom) | (uint64(1) << rTo)
		b.Pieces[PieceRook] ^= rMask
		b.Occ[us] ^= rMask
		b.Hash ^= g.ZobristPiece[us][PieceRook][rFrom]
		b.Hash ^= g.ZobristPiece[us][PieceRook][rTo]
	}

	if v.AllowCastling && b.Castling != 0 {
		for _, sq := range [2]uint8{from, to} {
			switch sq {
			case 0:
				b.Castling &^= CastleWQ
			case 4:
				b.Castling &^= CastleWK | CastleWQ
			case 7:
				b.Castling &^= CastleWK
			case 56:
				b.Castling &^= CastleBQ
			case 60:
				b.Castling &^= CastleBK | CastleBQ
			case 63:
				b.Castling &^= CastleBK
			}
		}
	}

	b.Side = them
	b.Hash ^= g.ZobristSide
	b.Hash ^= g.ZobristCastling[b.Castling]
	b.Hash ^= g.ZobristEp[b.EpSq]
	return b
}

func pushNormalMoves(from uint8, attacks, theirOcc uint64, list *MoveList) {
	caps := attacks & theirOcc
	for caps != 0 {
		to := uint8(bits.TrailingZeros64(caps))
		caps &= caps - 1
		list.Push(NewMove(from, to, FlagCapture))
	}
	quiets := attacks &^ theirOcc
	for quiets != 0 {
		to := uint8(bits.TrailingZeros64(quiets))
		quiets &= quiets - 1
		list.Push(NewMove(from, to, FlagQuiet))
	}
}

func GeneratePseudoLegalMoves(b *Board, g *Geometry, v *Variant, list *MoveList) {
	list.Len = 0
	us := b.Side
	them := us.Flip()
	ourOcc := b.Occ[us]
	theirOcc := b.Occ[them]
	allOcc := ourOcc | theirOcc
	empty := (^allOcc) & g.BoardMask
	w := g.Width

	// 1. Pawns
	pawns := b.PieceBB(us, PiecePawn)
	promoRank := uint8(0)
	startRank := g.Height - 2
	if us == White {
		promoRank = g.Height - 1
		startRank = 1
	}

	for pawns != 0 {
		from := uint8(bits.TrailingZeros64(pawns))
		pawns &= pawns - 1
		r := g.RankOf(from)

		// Single push
		var hasPush bool
		var pushSq uint8
		if us == White {
			if from+w < g.NumSq {
				pushSq = from + w
				hasPush = true
			}
		} else {
			if from >= w {
				pushSq = from - w
				hasPush = true
			}
		}
		if hasPush && ((empty>>pushSq)&1) != 0 {
			if g.RankOf(pushSq) == promoRank {
				for _, pp := range v.PromotionPieces {
					list.Push(NewMove(from, pushSq, PromoFlag(pp, false)))
				}
			} else {
				list.Push(NewMove(from, pushSq, FlagQuiet))
				if v.AllowDoublePawnPush && r == startRank {
					var hasDbl bool
					var dblSq uint8
					if us == White {
						if pushSq+w < g.NumSq {
							dblSq = pushSq + w
							hasDbl = true
						}
					} else {
						if pushSq >= w {
							dblSq = pushSq - w
							hasDbl = true
						}
					}
					if hasDbl && ((empty>>dblSq)&1) != 0 {
						list.Push(NewMove(from, dblSq, FlagDoublePawn))
					}
				}
			}
		}

		// Captures
		caps := g.PawnAttacks[us][from] & theirOcc
		for caps != 0 {
			to := uint8(bits.TrailingZeros64(caps))
			caps &= caps - 1
			if g.RankOf(to) == promoRank {
				for _, pp := range v.PromotionPieces {
					list.Push(NewMove(from, to, PromoFlag(pp, true)))
				}
			} else {
				list.Push(NewMove(from, to, FlagCapture))
			}
		}

		// En passant
		if b.EpSq != NoSq {
			if (g.PawnAttacks[us][from] & (uint64(1) << b.EpSq)) != 0 {
				list.Push(NewMove(from, b.EpSq, FlagEpCapture))
			}
		}
	}

	// 2. Knights
	knights := b.PieceBB(us, PieceKnight)
	for knights != 0 {
		from := uint8(bits.TrailingZeros64(knights))
		knights &= knights - 1
		pushNormalMoves(from, g.KnightAttacks[from]&^ourOcc, theirOcc, list)
	}

	// 3. Bishops
	bishops := b.PieceBB(us, PieceBishop)
	for bishops != 0 {
		from := uint8(bits.TrailingZeros64(bishops))
		bishops &= bishops - 1
		pushNormalMoves(from, g.BishopAttacks(from, allOcc)&^ourOcc, theirOcc, list)
	}

	// 4. Rooks
	rooks := b.PieceBB(us, PieceRook)
	for rooks != 0 {
		from := uint8(bits.TrailingZeros64(rooks))
		rooks &= rooks - 1
		pushNormalMoves(from, g.RookAttacks(from, allOcc)&^ourOcc, theirOcc, list)
	}

	// 5. Queens
	queens := b.PieceBB(us, PieceQueen)
	for queens != 0 {
		from := uint8(bits.TrailingZeros64(queens))
		queens &= queens - 1
		pushNormalMoves(from, g.QueenAttacks(from, allOcc)&^ourOcc, theirOcc, list)
	}

	// 6. King
	ksq := b.KingSq(us)
	pushNormalMoves(ksq, g.KingAttacks[ksq]&^ourOcc, theirOcc, list)

	// 7. Castling (standard 8x8)
	if v.AllowCastling && g.Width == 8 && g.Height == 8 {
		if us == White {
			if (b.Castling&CastleWK) != 0 &&
				(allOcc&((uint64(1)<<5)|(uint64(1)<<6))) == 0 &&
				!b.IsSqAttacked(4, Black, g) && !b.IsSqAttacked(5, Black, g) && !b.IsSqAttacked(6, Black, g) {
				list.Push(NewMove(4, 6, FlagCastleK))
			}
			if (b.Castling&CastleWQ) != 0 &&
				(allOcc&((uint64(1)<<1)|(uint64(1)<<2)|(uint64(1)<<3))) == 0 &&
				!b.IsSqAttacked(4, Black, g) && !b.IsSqAttacked(3, Black, g) && !b.IsSqAttacked(2, Black, g) {
				list.Push(NewMove(4, 2, FlagCastleQ))
			}
		} else {
			if (b.Castling&CastleBK) != 0 &&
				(allOcc&((uint64(1)<<61)|(uint64(1)<<62))) == 0 &&
				!b.IsSqAttacked(60, White, g) && !b.IsSqAttacked(61, White, g) && !b.IsSqAttacked(62, White, g) {
				list.Push(NewMove(60, 62, FlagCastleK))
			}
			if (b.Castling&CastleBQ) != 0 &&
				(allOcc&((uint64(1)<<57)|(uint64(1)<<58)|(uint64(1)<<59))) == 0 &&
				!b.IsSqAttacked(60, White, g) && !b.IsSqAttacked(59, White, g) && !b.IsSqAttacked(58, White, g) {
				list.Push(NewMove(60, 58, FlagCastleQ))
			}
		}
	}
}

func GenerateLegalMoves(b *Board, g *Geometry, v *Variant, out *MoveList) {
	out.Len = 0
	var pseudo MoveList
	GeneratePseudoLegalMoves(b, g, v, &pseudo)
	us := b.Side
	for i := 0; i < pseudo.Len; i++ {
		mv := pseudo.Moves[i]
		next := MakeMove(b, mv, g, v)
		if !next.InCheck(us, g) {
			out.Push(mv)
		}
	}
}

type Terminal uint8

const (
	TermNotTerminal Terminal = iota
	TermCheckmateWhiteWins
	TermCheckmateBlackWins
	TermStalemate
	TermInsufficientMaterial
	TermFiftyMoveDraw
)

func ClassifyTerminal(b *Board, legal *MoveList, g *Geometry, v *Variant) Terminal {
	if legal.Len == 0 {
		if b.InCheck(b.Side, g) {
			if b.Side == Black {
				return TermCheckmateWhiteWins
			}
			return TermCheckmateBlackWins
		}
		return TermStalemate
	}
	if b.IsInsufficientMaterial() {
		return TermInsufficientMaterial
	}
	if b.Halfmove >= v.FiftyMoveLimit {
		return TermFiftyMoveDraw
	}
	return TermNotTerminal
}

func Perft(b *Board, depth int, g *Geometry, v *Variant) uint64 {
	if depth == 0 {
		return 1
	}
	var moves MoveList
	GenerateLegalMoves(b, g, v, &moves)
	if depth == 1 {
		return uint64(moves.Len)
	}
	var nodes uint64
	for i := 0; i < moves.Len; i++ {
		next := MakeMove(b, moves.Moves[i], g, v)
		nodes += Perft(&next, depth-1, g, v)
	}
	return nodes
}

type PerftRow struct {
	Move  string
	Nodes uint64
}

func PerftDivide(b *Board, depth int, g *Geometry, v *Variant) (uint64, []PerftRow) {
	var moves MoveList
	GenerateLegalMoves(b, g, v, &moves)
	rows := make([]PerftRow, 0, moves.Len)
	var total uint64
	for i := 0; i < moves.Len; i++ {
		mv := moves.Moves[i]
		next := MakeMove(b, mv, g, v)
		var cnt uint64 = 1
		if depth > 1 {
			cnt = Perft(&next, depth-1, g, v)
		}
		total += cnt
		rows = append(rows, PerftRow{Move: mv.UCI(g), Nodes: cnt})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Move < rows[j].Move })
	return total, rows
}
