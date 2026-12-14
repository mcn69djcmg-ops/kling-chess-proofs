package main

import (
	"math/bits"
	"sort"
)

// Lightweight Alpha-Beta + Quiescence + TB8 Tactical Guide for df-pn!
//
// Soundness invariant: abGuide is ONLY used to rank candidate moves and initialize
// finite heuristic (pn, dn) >= 1. Exact proofs (0 / INF) ALWAYS come solely from
// terminal rules, verified Tablebases, verified Abstract Fortresses, or exhaustive df-pn.

const (
	abInf     int32 = 1_000_000
	abMate    int32 = 500_000
	abTbWin   int32 = 200_000
)

type abGuide struct {
	v   *Variant
	g   *Geometry
	tb  *Tablebase
	tb8 *Tablebase8x8
}

func evalStaticSideToMove(b *Board, g *Geometry) int32 {
	us := b.Side
	them := us.Flip()
	var sc int32
	sc += int32(bits.OnesCount64(b.PieceBB(us, PiecePawn))-bits.OnesCount64(b.PieceBB(them, PiecePawn))) * 100
	sc += int32(bits.OnesCount64(b.PieceBB(us, PieceKnight))-bits.OnesCount64(b.PieceBB(them, PieceKnight))) * 310
	sc += int32(bits.OnesCount64(b.PieceBB(us, PieceBishop))-bits.OnesCount64(b.PieceBB(them, PieceBishop))) * 330
	sc += int32(bits.OnesCount64(b.PieceBB(us, PieceRook))-bits.OnesCount64(b.PieceBB(them, PieceRook))) * 500
	sc += int32(bits.OnesCount64(b.PieceBB(us, PieceQueen))-bits.OnesCount64(b.PieceBB(them, PieceQueen))) * 950

	// Passed / advanced pawn bonus + king proximity to enemy king in endgames
	h := int32(g.Height)
	for bb := b.PieceBB(us, PiecePawn); bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		r := int32(g.RankOf(sq))
		adv := r
		if us == Black {
			adv = h - 1 - r
		}
		sc += adv * adv * 10
	}
	for bb := b.PieceBB(them, PiecePawn); bb != 0; bb &= bb - 1 {
		sq := uint8(bits.TrailingZeros64(bb))
		r := int32(g.RankOf(sq))
		adv := r
		if them == Black {
			adv = h - 1 - r
		}
		sc -= adv * adv * 10
	}

	// King centralization & opposition hint in low-piece endgames
	uk := b.KingSq(us)
	tk := b.KingSq(them)
	dist := absInt(int(g.FileOf(uk))-int(g.FileOf(tk))) + absInt(int(g.RankOf(uk))-int(g.RankOf(tk)))
	if sc > 150 {
		sc += int32((14 - dist) * 5)
		// When ahead, prefer simplifying pieces closer to our verified 5-piece tablebase!
		sc += int32((16 - minInt(b.PieceCount(), 16)) * 8)
	}
	return sc
}

func (ag *abGuide) quiesce(b *Board, alpha, beta int32, qDepth int) int32 {
	if entry, ok := probeAnyTB(b, ag.tb, ag.tb8); ok {
		switch entry.Wdl {
		case TbWin:
			return abTbWin - int32(entry.Dtm)*10
		case TbLoss:
			return -abTbWin + int32(entry.Dtm)*10
		case TbDraw:
			return 0
		}
	}

	standPat := evalStaticSideToMove(b, ag.g)
	if standPat >= beta {
		return beta
	}
	if standPat > alpha {
		alpha = standPat
	}
	if qDepth <= 0 {
		return alpha
	}

	var moves MoveList
	GenerateLegalMoves(b, ag.g, ag.v, &moves)
	if moves.Len == 0 {
		if b.InCheck(b.Side, ag.g) {
			return -abMate
		}
		return 0
	}

	for i := 0; i < moves.Len; i++ {
		mv := moves.Moves[i]
		if !mv.IsCapture() && !mv.IsPromotion() {
			continue
		}
		next := MakeMove(b, mv, ag.g, ag.v)
		sc := -ag.quiesce(&next, -beta, -alpha, qDepth-1)
		if sc >= beta {
			return beta
		}
		if sc > alpha {
			alpha = sc
		}
	}
	return alpha
}

func (ag *abGuide) search(b *Board, depth int, alpha, beta int32, ply int) int32 {
	if b.IsInsufficientMaterial() || b.Halfmove >= ag.v.FiftyMoveLimit {
		return 0
	}
	if entry, ok := probeAnyTB(b, ag.tb, ag.tb8); ok {
		switch entry.Wdl {
		case TbWin:
			return abTbWin - int32(entry.Dtm)*10 - int32(ply)
		case TbLoss:
			return -abTbWin + int32(entry.Dtm)*10 + int32(ply)
		case TbDraw:
			return 0
		}
	}
	if depth <= 0 {
		return ag.quiesce(b, alpha, beta, 3)
	}

	var moves MoveList
	GenerateLegalMoves(b, ag.g, ag.v, &moves)
	if moves.Len == 0 {
		if b.InCheck(b.Side, ag.g) {
			return -abMate + int32(ply)
		}
		return 0
	}

	// Quick MVV-LVA + promo ordering
	type sm struct {
		mv Move
		sc int32
	}
	var ordered [256]sm
	for i := 0; i < moves.Len; i++ {
		mv := moves.Moves[i]
		var s int32
		if mv.IsPromotion() {
			s += 2000 + pieceVal(mv.PromoPiece())
		}
		if mv.IsCapture() {
			s += 1000 + pieceVal(b.PieceTypeAt(mv.To()))*4 - pieceVal(b.PieceTypeAt(mv.From()))
		}
		ordered[i] = sm{mv: mv, sc: s}
	}
	for i := 1; i < moves.Len; i++ {
		cur := ordered[i]
		j := i
		for j > 0 && ordered[j-1].sc < cur.sc {
			ordered[j] = ordered[j-1]
			j--
		}
		ordered[j] = cur
	}

	best := -abInf
	for i := 0; i < moves.Len; i++ {
		next := MakeMove(b, ordered[i].mv, ag.g, ag.v)
		sc := -ag.search(&next, depth-1, -beta, -alpha, ply+1)
		if sc > best {
			best = sc
		}
		if sc > alpha {
			alpha = sc
		}
		if alpha >= beta {
			break
		}
	}
	return best
}

type scoredMove struct {
	Move  Move
	Score int32 // from `b.Side`'s perspective!
}

// RankMovesAlphaBeta evaluates all legal moves from `b` with depth-`depth` Alpha-Beta + TB8 probing
// and returns them sorted best-first for `b.Side`.
func RankMovesAlphaBeta(b *Board, depth int, v *Variant, g *Geometry, tb *Tablebase, tb8 *Tablebase8x8) []scoredMove {
	ag := &abGuide{v: v, g: g, tb: tb, tb8: tb8}
	var moves MoveList
	GenerateLegalMoves(b, g, v, &moves)
	out := make([]scoredMove, 0, moves.Len)
	for i := 0; i < moves.Len; i++ {
		mv := moves.Moves[i]
		next := MakeMove(b, mv, g, v)
		sc := -ag.search(&next, depth-1, -abInf, abInf, 1)
		out = append(out, scoredMove{Move: mv, Score: sc})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}
