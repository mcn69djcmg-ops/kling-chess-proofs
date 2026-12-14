package main

import (
	"fmt"
	"math/bits"
	"strconv"
	"strings"
)

const (
	NoSq uint8 = 64

	CastleWK uint8 = 1
	CastleWQ uint8 = 2
	CastleBK uint8 = 4
	CastleBQ uint8 = 8
)

type Color uint8

const (
	White Color = 0
	Black Color = 1
)

func (c Color) Flip() Color { return c ^ 1 }

func (c Color) String() string {
	if c == White {
		return "White"
	}
	return "Black"
}

type Piece uint8

const (
	PiecePawn   Piece = 0
	PieceKnight Piece = 1
	PieceBishop Piece = 2
	PieceRook   Piece = 3
	PieceQueen  Piece = 4
	PieceKing   Piece = 5
	PieceNone   Piece = 6
)

func (p Piece) Char(c Color) byte {
	var ch byte
	switch p {
	case PiecePawn:
		ch = 'P'
	case PieceKnight:
		ch = 'N'
	case PieceBishop:
		ch = 'B'
	case PieceRook:
		ch = 'R'
	case PieceQueen:
		ch = 'Q'
	case PieceKing:
		ch = 'K'
	default:
		ch = '?'
	}
	if c == Black {
		ch += 32
	}
	return ch
}

func (p Piece) PromoChar() byte {
	switch p {
	case PieceKnight:
		return 'n'
	case PieceBishop:
		return 'b'
	case PieceRook:
		return 'r'
	case PieceQueen:
		return 'q'
	default:
		return '?'
	}
}

func PieceFromChar(ch byte) (Color, Piece, bool) {
	c := White
	u := ch
	if ch >= 'a' && ch <= 'z' {
		c = Black
		u = ch - 32
	}
	switch u {
	case 'P':
		return c, PiecePawn, true
	case 'N':
		return c, PieceKnight, true
	case 'B':
		return c, PieceBishop, true
	case 'R':
		return c, PieceRook, true
	case 'Q':
		return c, PieceQueen, true
	case 'K':
		return c, PieceKing, true
	default:
		return White, PieceNone, false
	}
}

const (
	dirN  = 0
	dirNE = 1
	dirE  = 2
	dirNW = 3
	dirS  = 4
	dirSW = 5
	dirW  = 6
	dirSE = 7
)

type Geometry struct {
	Width         uint8
	Height        uint8
	NumSq         uint8
	BoardMask     uint64
	KnightAttacks [64]uint64
	KingAttacks   [64]uint64
	PawnAttacks   [2][64]uint64
	RayAttacks    [8][64]uint64

	ZobristPiece    [2][6][64]uint64
	ZobristSide     uint64
	ZobristCastling [16]uint64
	ZobristEp       [65]uint64
}

func NewGeometry(width, height uint8) *Geometry {
	g := &Geometry{
		Width:  width,
		Height: height,
		NumSq:  width * height,
	}
	if g.NumSq == 64 {
		g.BoardMask = ^uint64(0)
	} else {
		g.BoardMask = (uint64(1) << g.NumSq) - 1
	}

	knightDeltas := [8][2]int{
		{-2, -1}, {-2, 1}, {-1, -2}, {-1, 2},
		{1, -2}, {1, 2}, {2, -1}, {2, 1},
	}
	kingDeltas := [8][2]int{
		{-1, -1}, {-1, 0}, {-1, 1},
		{0, -1}, {0, 1},
		{1, -1}, {1, 0}, {1, 1},
	}
	rayDeltas := [8][2]int{
		{1, 0}, {1, 1}, {0, 1}, {1, -1},
		{-1, 0}, {-1, -1}, {0, -1}, {-1, 1},
	}

	w, h := int(width), int(height)
	for r := 0; r < h; r++ {
		for f := 0; f < w; f++ {
			sq := r*w + f
			for _, d := range knightDeltas {
				nr, nf := r+d[0], f+d[1]
				if nr >= 0 && nr < h && nf >= 0 && nf < w {
					g.KnightAttacks[sq] |= uint64(1) << (nr*w + nf)
				}
			}
			for _, d := range kingDeltas {
				nr, nf := r+d[0], f+d[1]
				if nr >= 0 && nr < h && nf >= 0 && nf < w {
					g.KingAttacks[sq] |= uint64(1) << (nr*w + nf)
				}
			}
			if r+1 < h {
				if f-1 >= 0 {
					g.PawnAttacks[White][sq] |= uint64(1) << ((r+1)*w + (f - 1))
				}
				if f+1 < w {
					g.PawnAttacks[White][sq] |= uint64(1) << ((r+1)*w + (f + 1))
				}
			}
			if r-1 >= 0 {
				if f-1 >= 0 {
					g.PawnAttacks[Black][sq] |= uint64(1) << ((r-1)*w + (f - 1))
				}
				if f+1 < w {
					g.PawnAttacks[Black][sq] |= uint64(1) << ((r-1)*w + (f + 1))
				}
			}
			for dir, d := range rayDeltas {
				nr, nf := r+d[0], f+d[1]
				var mask uint64
				for nr >= 0 && nr < h && nf >= 0 && nf < w {
					mask |= uint64(1) << (nr*w + nf)
					nr += d[0]
					nf += d[1]
				}
				g.RayAttacks[dir][sq] = mask
			}
		}
	}

	// Deterministic SplitMix64 Zobrist keys
	seed := uint64(0x9E3779B97F4A7C15) ^ (uint64(width) << 8) ^ uint64(height)
	nextU64 := func() uint64 {
		seed += 0x9E3779B97F4A7C15
		z := seed
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		return z ^ (z >> 31)
	}
	for c := 0; c < 2; c++ {
		for p := 0; p < 6; p++ {
			for sq := 0; sq < 64; sq++ {
				g.ZobristPiece[c][p][sq] = nextU64()
			}
		}
	}
	g.ZobristSide = nextU64()
	for i := 0; i < 16; i++ {
		g.ZobristCastling[i] = nextU64()
	}
	for i := 0; i < 64; i++ {
		g.ZobristEp[i] = nextU64()
	}
	g.ZobristEp[64] = 0
	return g
}

func (g *Geometry) Sq(file, rank uint8) uint8 { return rank*g.Width + file }
func (g *Geometry) FileOf(sq uint8) uint8     { return sq % g.Width }
func (g *Geometry) RankOf(sq uint8) uint8     { return sq / g.Width }

func (g *Geometry) SqName(sq uint8) string {
	return string([]byte{'a' + g.FileOf(sq), '1' + g.RankOf(sq)})
}

func (g *Geometry) ParseSq(s string) (uint8, bool) {
	if len(s) != 2 {
		return 0, false
	}
	if s[0] < 'a' || s[1] < '1' {
		return 0, false
	}
	f := s[0] - 'a'
	r := s[1] - '1'
	if f >= g.Width || r >= g.Height {
		return 0, false
	}
	return g.Sq(f, r), true
}

func (g *Geometry) posRay(dir int, sq uint8, occ uint64) uint64 {
	ray := g.RayAttacks[dir][sq]
	blockers := ray & occ
	if blockers != 0 {
		first := bits.TrailingZeros64(blockers)
		return ray ^ g.RayAttacks[dir][first]
	}
	return ray
}

func (g *Geometry) negRay(dir int, sq uint8, occ uint64) uint64 {
	ray := g.RayAttacks[dir][sq]
	blockers := ray & occ
	if blockers != 0 {
		first := 63 - bits.LeadingZeros64(blockers)
		return ray ^ g.RayAttacks[dir][first]
	}
	return ray
}

func (g *Geometry) RookAttacks(sq uint8, occ uint64) uint64 {
	return g.posRay(dirN, sq, occ) | g.posRay(dirE, sq, occ) |
		g.negRay(dirS, sq, occ) | g.negRay(dirW, sq, occ)
}

func (g *Geometry) BishopAttacks(sq uint8, occ uint64) uint64 {
	return g.posRay(dirNE, sq, occ) | g.posRay(dirNW, sq, occ) |
		g.negRay(dirSW, sq, occ) | g.negRay(dirSE, sq, occ)
}

func (g *Geometry) QueenAttacks(sq uint8, occ uint64) uint64 {
	return g.RookAttacks(sq, occ) | g.BishopAttacks(sq, occ)
}

// PositionKey uniquely identifies a chess position ignoring halfmove clock.
type PositionKey struct {
	Pieces [6]uint64
	Occ    [2]uint64
	Meta   uint16
}

type Board struct {
	Pieces   [6]uint64
	Occ      [2]uint64
	Side     Color
	Castling uint8
	EpSq     uint8
	Halfmove uint16
	Hash     uint64
}

func EmptyBoard() Board {
	return Board{EpSq: NoSq}
}

func (b *Board) AllOcc() uint64 { return b.Occ[0] | b.Occ[1] }

func (b *Board) PieceBB(c Color, p Piece) uint64 { return b.Pieces[p] & b.Occ[c] }

func (b *Board) KingSq(c Color) uint8 { return uint8(bits.TrailingZeros64(b.Pieces[PieceKing] & b.Occ[c])) }

func (b *Board) PieceCount() int { return bits.OnesCount64(b.Occ[0] | b.Occ[1]) }

func (b *Board) PieceTypeAt(sq uint8) Piece {
	bit := uint64(1) << sq
	for p := PiecePawn; p <= PieceKing; p++ {
		if (b.Pieces[p] & bit) != 0 {
			return p
		}
	}
	return PieceNone
}

func (b *Board) PieceAt(sq uint8) (Color, Piece, bool) {
	bit := uint64(1) << sq
	var c Color
	if (b.Occ[0] & bit) != 0 {
		c = White
	} else if (b.Occ[1] & bit) != 0 {
		c = Black
	} else {
		return White, PieceNone, false
	}
	return c, b.PieceTypeAt(sq), true
}

func (b *Board) Key() PositionKey {
	meta := uint16(b.Side) | (uint16(b.Castling) << 1) | (uint16(b.EpSq) << 5)
	return PositionKey{
		Pieces: b.Pieces,
		Occ:    b.Occ,
		Meta:   meta,
	}
}

func (b *Board) RecomputeHash(g *Geometry) {
	var h uint64
	for c := Color(0); c < 2; c++ {
		for p := PiecePawn; p <= PieceKing; p++ {
			bb := b.PieceBB(c, p)
			for bb != 0 {
				sq := bits.TrailingZeros64(bb)
				bb &= bb - 1
				h ^= g.ZobristPiece[c][p][sq]
			}
		}
	}
	if b.Side == Black {
		h ^= g.ZobristSide
	}
	h ^= g.ZobristCastling[b.Castling]
	h ^= g.ZobristEp[b.EpSq]
	b.Hash = h
}

func BoardFromFEN(fen string, g *Geometry) (Board, error) {
	parts := strings.Fields(fen)
	if len(parts) < 2 {
		return Board{}, fmt.Errorf("invalid FEN (too few fields): %s", fen)
	}
	b := EmptyBoard()
	ranks := strings.Split(parts[0], "/")
	if len(ranks) != int(g.Height) {
		return Board{}, fmt.Errorf("FEN rank count %d != height %d", len(ranks), g.Height)
	}
	for ri, rankStr := range ranks {
		r := g.Height - 1 - uint8(ri)
		var f uint8
		for i := 0; i < len(rankStr); i++ {
			ch := rankStr[i]
			if ch >= '1' && ch <= '8' {
				f += ch - '0'
			} else if c, p, ok := PieceFromChar(ch); ok {
				if f >= g.Width {
					return Board{}, fmt.Errorf("rank overflow in FEN: %s", rankStr)
				}
				sq := g.Sq(f, r)
				bit := uint64(1) << sq
				b.Pieces[p] |= bit
				b.Occ[c] |= bit
				f++
			} else {
				return Board{}, fmt.Errorf("unexpected FEN char '%c'", ch)
			}
		}
		if f != g.Width {
			return Board{}, fmt.Errorf("FEN rank '%s' width %d != %d", rankStr, f, g.Width)
		}
	}

	switch parts[1] {
	case "w":
		b.Side = White
	case "b":
		b.Side = Black
	default:
		return Board{}, fmt.Errorf("invalid side: %s", parts[1])
	}

	if len(parts) >= 3 && parts[2] != "-" {
		for i := 0; i < len(parts[2]); i++ {
			switch parts[2][i] {
			case 'K':
				b.Castling |= CastleWK
			case 'Q':
				b.Castling |= CastleWQ
			case 'k':
				b.Castling |= CastleBK
			case 'q':
				b.Castling |= CastleBQ
			default:
				return Board{}, fmt.Errorf("invalid castling char '%c'", parts[2][i])
			}
		}
	}

	if len(parts) >= 4 && parts[3] != "-" {
		sq, ok := g.ParseSq(parts[3])
		if !ok {
			return Board{}, fmt.Errorf("invalid ep square '%s'", parts[3])
		}
		b.EpSq = sq
	}

	if len(parts) >= 5 {
		hm, err := strconv.Atoi(parts[4])
		if err != nil || hm < 0 {
			return Board{}, fmt.Errorf("invalid halfmove '%s'", parts[4])
		}
		b.Halfmove = uint16(hm)
	}

	if bits.OnesCount64(b.PieceBB(White, PieceKing)) != 1 || bits.OnesCount64(b.PieceBB(Black, PieceKing)) != 1 {
		return Board{}, fmt.Errorf("FEN must have exactly one king per side")
	}

	b.RecomputeHash(g)
	return b, nil
}

func BoardFromVariant(v Variant, g *Geometry) Board {
	b, err := BoardFromFEN(v.InitialFEN, g)
	if err != nil {
		panic(err)
	}
	return b
}

func (b *Board) ToFEN(g *Geometry, includeClocks bool) string {
	var sb strings.Builder
	for r := int(g.Height) - 1; r >= 0; r-- {
		empty := 0
		for f := uint8(0); f < g.Width; f++ {
			sq := g.Sq(f, uint8(r))
			if c, p, ok := b.PieceAt(sq); ok {
				if empty > 0 {
					sb.WriteByte(byte('0' + empty))
					empty = 0
				}
				sb.WriteByte(p.Char(c))
			} else {
				empty++
			}
		}
		if empty > 0 {
			sb.WriteByte(byte('0' + empty))
		}
		if r > 0 {
			sb.WriteByte('/')
		}
	}
	if b.Side == White {
		sb.WriteString(" w ")
	} else {
		sb.WriteString(" b ")
	}
	if b.Castling == 0 {
		sb.WriteByte('-')
	} else {
		if b.Castling&CastleWK != 0 {
			sb.WriteByte('K')
		}
		if b.Castling&CastleWQ != 0 {
			sb.WriteByte('Q')
		}
		if b.Castling&CastleBK != 0 {
			sb.WriteByte('k')
		}
		if b.Castling&CastleBQ != 0 {
			sb.WriteByte('q')
		}
	}
	sb.WriteByte(' ')
	if b.EpSq == NoSq {
		sb.WriteByte('-')
	} else {
		sb.WriteString(g.SqName(b.EpSq))
	}
	if includeClocks {
		sb.WriteString(fmt.Sprintf(" %d 1", b.Halfmove))
	}
	return sb.String()
}

func (b *Board) Pretty(g *Geometry) string {
	var sb strings.Builder
	for r := int(g.Height) - 1; r >= 0; r-- {
		sb.WriteString(fmt.Sprintf("%d | ", r+1))
		for f := uint8(0); f < g.Width; f++ {
			sq := g.Sq(f, uint8(r))
			if c, p, ok := b.PieceAt(sq); ok {
				sb.WriteByte(p.Char(c))
			} else {
				sb.WriteByte('.')
			}
			sb.WriteByte(' ')
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("  +-")
	for f := uint8(0); f < g.Width; f++ {
		sb.WriteString("--")
	}
	sb.WriteString("\n    ")
	for f := uint8(0); f < g.Width; f++ {
		sb.WriteByte('a' + f)
		sb.WriteByte(' ')
	}
	sb.WriteString(fmt.Sprintf("\nSide: %s | FEN: %s\n", b.Side, b.ToFEN(g, true)))
	return sb.String()
}

func (b *Board) IsSqAttacked(sq uint8, attacker Color, g *Geometry) bool {
	attOcc := b.Occ[attacker]
	occ := b.Occ[0] | b.Occ[1]
	if (g.PawnAttacks[attacker.Flip()][sq] & b.Pieces[PiecePawn] & attOcc) != 0 {
		return true
	}
	if (g.KnightAttacks[sq] & b.Pieces[PieceKnight] & attOcc) != 0 {
		return true
	}
	if (g.KingAttacks[sq] & b.Pieces[PieceKing] & attOcc) != 0 {
		return true
	}
	rq := (b.Pieces[PieceRook] | b.Pieces[PieceQueen]) & attOcc
	if rq != 0 && (g.RookAttacks(sq, occ)&rq) != 0 {
		return true
	}
	bq := (b.Pieces[PieceBishop] | b.Pieces[PieceQueen]) & attOcc
	if bq != 0 && (g.BishopAttacks(sq, occ)&bq) != 0 {
		return true
	}
	return false
}

func (b *Board) InCheck(c Color, g *Geometry) bool {
	return b.IsSqAttacked(b.KingSq(c), c.Flip(), g)
}

func (b *Board) IsInsufficientMaterial() bool {
	tot := b.PieceCount()
	if tot == 2 {
		return true
	}
	if tot == 3 {
		return (b.Pieces[PieceKnight] | b.Pieces[PieceBishop]) != 0
	}
	return false
}

// IsLegalBoardPosition enforces basic FIDE legality on any root board before running provers/verifiers:
//   - Exactly 1 White King and 1 Black King
//   - Kings are not adjacent
//   - Side NOT to move is NOT in check
//   - No pawns on rank 0 or top rank (g.Height - 1)
func (b *Board) IsLegalBoardPosition(g *Geometry) bool {
	wkBB := b.PieceBB(White, PieceKing)
	bkBB := b.PieceBB(Black, PieceKing)
	if bits.OnesCount64(wkBB) != 1 || bits.OnesCount64(bkBB) != 1 {
		return false
	}
	wk := uint8(bits.TrailingZeros64(wkBB))
	if (g.KingAttacks[wk] & bkBB) != 0 {
		return false
	}
	if b.InCheck(b.Side.Flip(), g) {
		return false
	}
	// No pawns on first or last rank
	var edgeRanks uint64
	for f := uint8(0); f < g.Width; f++ {
		edgeRanks |= uint64(1) << g.Sq(f, 0)
		edgeRanks |= uint64(1) << g.Sq(f, g.Height-1)
	}
	if (b.Pieces[PiecePawn] & edgeRanks) != 0 {
		return false
	}
	return true
}
