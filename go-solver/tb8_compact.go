package main

import (
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// Zero-Reverse-Graph Multi-Core Exact DTM Retrograde Engine for Standard 8x8 5-Piece Endgames!
//
// Memory architecture (fits easily inside 16 GB Apple M4 RAM):
//   - Pawnless slices use exact D4 462 canonical (wk, bk) pairs + triangular identical-piece indexing:
//       * KQvKBB / KQvKNN / KQvKRR / KRRvKR / KBBvKN: 462 * 2016 * 64 * 2 = 119.2M entries (227 MB RAM!)
//       * KQvKBN / KBNvKR / KQRvKR:                   462 * 64^3 * 2      = 242.2M entries (462 MB RAM!)
//   - Pawn slices use exact horizontal-mirror 1,806 canonical (wk, bk) pairs + 48-square pawn indexing:
//       * KRPvKR (Lucena & Philidor Rook+Pawn vs Rook): 1806 * 48 * 64 * 64 * 2 = 710.1M entries (1.35 GB RAM!)
//   - ZERO reverse-edge adjacency lists and ZERO degree arrays stored in RAM!
//     Instead, Dial's exact DTM BFS propagates directly via exact quiet unmove generation across all 10 M4 cores.
//   - Saved to disk gzip-compressed as `<sig>.tb5.gz` and 100% exhaustively self-verified across all 10 cores.

const tbWinCand TbWdl = 4 // temporary marker during Pass 0 / BFS for lower-slice WIN candidates

var (
	kp462List    [462][2]uint8
	kp462Map     [64][64]int16
	kp1806List   [1806][2]uint8
	kp1806Map    [64][64]int16
	pairDecode64 [2016][2]uint8
	pairDecode48 [1128][2]uint8
)

func init() {
	for i := 0; i < 64; i++ {
		for j := 0; j < 64; j++ {
			kp462Map[i][j] = -1
			kp1806Map[i][j] = -1
		}
	}
	g := NewGeometry(8, 8)

	// Build exact 462 canonical pawnless (wk, bk) pairs:
	// wk in T10 (0 <= r <= f <= 3); if wk on main diagonal (r == f), require bk.r <= bk.f.
	idx462 := 0
	for _, wk := range t10Squares {
		wkOnDiag := (wk & 7) == (wk >> 3)
		adj := g.KingAttacks[wk] | (uint64(1) << wk)
		for bk := uint8(0); bk < 64; bk++ {
			if (adj & (uint64(1) << bk)) != 0 {
				continue
			}
			if wkOnDiag && (bk>>3) > (bk&7) {
				continue
			}
			kp462List[idx462] = [2]uint8{wk, bk}
			kp462Map[wk][bk] = int16(idx462)
			idx462++
		}
	}
	if idx462 != 462 {
		panic(fmt.Sprintf("expected 462 canonical king pairs, got %d", idx462))
	}

	// Build exact 1,806 canonical pawn (wk, bk) pairs: wk.file in 0..3, non-adjacent bk.
	idx1806 := 0
	for _, wk := range halfSquares {
		adj := g.KingAttacks[wk] | (uint64(1) << wk)
		for bk := uint8(0); bk < 64; bk++ {
			if (adj & (uint64(1) << bk)) != 0 {
				continue
			}
			kp1806List[idx1806] = [2]uint8{wk, bk}
			kp1806Map[wk][bk] = int16(idx1806)
			idx1806++
		}
	}
	if idx1806 != 1806 {
		panic(fmt.Sprintf("expected 1806 canonical pawn king pairs, got %d", idx1806))
	}

	// Precompute O(1) triangular pair decoders: idx = x1*(x1-1)/2 + x0 for 0 <= x0 < x1 < N
	for x1 := uint8(1); x1 < 64; x1++ {
		base := int(x1) * int(x1-1) / 2
		for x0 := uint8(0); x0 < x1; x0++ {
			pairDecode64[base+int(x0)] = [2]uint8{x0, x1}
		}
	}
	for x1 := uint8(1); x1 < 48; x1++ {
		base := int(x1) * int(x1-1) / 2
		for x0 := uint8(0); x0 < x1; x0++ {
			pairDecode48[base+int(x0)] = [2]uint8{x0, x1}
		}
	}
}

func symTransformCompact8x8(wk, bk uint8, hasPawns bool) uint8 {
	sym := symTransformForBoard(wk, hasPawns)
	if !hasPawns {
		cwk := applySymSq(wk, sym)
		if (cwk & 7) == (cwk >> 3) {
			cbk := applySymSq(bk, sym)
			if (cbk >> 3) > (cbk & 7) {
				sym ^= 4 // apply diagonal flip (fixes cwk, puts cbk into r <= f)
			}
		}
	}
	return sym
}

func canonicalizeCompact8x8(b *Board, hasPawns bool) Board {
	sym := symTransformCompact8x8(b.KingSq(White), b.KingSq(Black), hasPawns)
	if sym == 0 {
		return *b
	}
	var nb Board
	for p := PiecePawn; p <= PieceKing; p++ {
		nb.Pieces[p] = applySymBB(b.Pieces[p], sym)
	}
	nb.Occ[0] = applySymBB(b.Occ[0], sym)
	nb.Occ[1] = applySymBB(b.Occ[1], sym)
	nb.Side = b.Side
	nb.Castling = 0
	nb.EpSq = NoSq
	nb.Halfmove = b.Halfmove
	return nb
}

func diagFlipBoard8x8(b *Board) Board {
	var nb Board
	for p := PiecePawn; p <= PieceKing; p++ {
		nb.Pieces[p] = applySymBB(b.Pieces[p], 4)
	}
	nb.Occ[0] = applySymBB(b.Occ[0], 4)
	nb.Occ[1] = applySymBB(b.Occ[1], 4)
	nb.Side = b.Side
	nb.Castling = 0
	nb.EpSq = NoSq
	nb.Halfmove = b.Halfmove
	return nb
}

type pieceGroup struct {
	Color Color
	Piece Piece
	Count int // 1, 2, or 3
	Card  int // 48/64 for count=1; 1128/2016 for count=2; C(N,3) for count=3
}

func buildPieceGroups(sig MaterialSig) []pieceGroup {
	var groups []pieceGroup
	add := func(c Color, p Piece, cnt int) {
		if cnt == 0 {
			return
		}
		n := 64
		if p == PiecePawn {
			n = 48
		}
		var card int
		switch cnt {
		case 1:
			card = n
		case 2:
			card = n * (n - 1) / 2
		case 3:
			card = n * (n - 1) * (n - 2) / 6
		default:
			panic("piece group count > 3 unsupported in compact TB")
		}
		groups = append(groups, pieceGroup{Color: c, Piece: p, Count: cnt, Card: card})
	}
	for p := Piece(0); p < 5; p++ {
		add(White, p, int(sig[p]))
	}
	for p := Piece(0); p < 5; p++ {
		add(Black, p, int(sig[5+p]))
	}
	return groups
}

type CompactSlice8x8 struct {
	Sig        MaterialSig
	Groups     []pieceGroup
	HasPawns   bool
	KpCount    int
	TableSize  int
	Entries    []TbEntry
	LegalCount int
	WinCount   int
	LossCount  int
	DrawCount  int
	MaxDtm     uint8
	MaxDtmFEN  string
}

func newCompactSliceLayout(sig MaterialSig) *CompactSlice8x8 {
	groups := buildPieceGroups(sig)
	hasPawns := sig.PawnCount() > 0
	kpCount := 462
	if hasPawns {
		kpCount = 1806
	}
	sz := kpCount * 2
	for _, grp := range groups {
		sz *= grp.Card
	}
	return &CompactSlice8x8{
		Sig:       sig,
		Groups:    groups,
		HasPawns:  hasPawns,
		KpCount:   kpCount,
		TableSize: sz,
	}
}

func encodeTriple(x0, x1, x2 int) int {
	return x2*(x2-1)*(x2-2)/6 + x1*(x1-1)/2 + x0
}

func decodeTriple(val, n int) (uint8, uint8, uint8) {
	// Binary search x2 such that C(x2, 3) <= val < C(x2+1, 3)
	lo, hi := 2, n-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if mid*(mid-1)*(mid-2)/6 <= val {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	x2 := lo
	rem := val - x2*(x2-1)*(x2-2)/6
	p := pairDecode64[rem]
	return p[0], p[1], uint8(x2)
}

func (cs *CompactSlice8x8) IndexOfCanonicalBoard(b *Board) int {
	wk := b.KingSq(White)
	bk := b.KingSq(Black)
	var idx int
	if cs.HasPawns {
		idx = int(kp1806Map[wk][bk])
	} else {
		idx = int(kp462Map[wk][bk])
	}
	for _, grp := range cs.Groups {
		bb := b.PieceBB(grp.Color, grp.Piece)
		off := 0
		if grp.Piece == PiecePawn {
			off = 8
		}
		switch grp.Count {
		case 1:
			x0 := bits.TrailingZeros64(bb) - off
			idx = idx*grp.Card + x0
		case 2:
			x0 := bits.TrailingZeros64(bb) - off
			bb &= bb - 1
			x1 := bits.TrailingZeros64(bb) - off
			idx = idx*grp.Card + (x1*(x1-1)/2 + x0)
		case 3:
			x0 := bits.TrailingZeros64(bb) - off
			bb &= bb - 1
			x1 := bits.TrailingZeros64(bb) - off
			bb &= bb - 1
			x2 := bits.TrailingZeros64(bb) - off
			idx = idx*grp.Card + encodeTriple(x0, x1, x2)
		}
	}
	return idx*2 + int(b.Side)
}

// DecodeIndex decodes a flat index into a Board, returning false if squares overlap or illegal check.
func (cs *CompactSlice8x8) DecodeIndex(idx int, g *Geometry) (Board, bool) {
	side := Color(idx & 1)
	rem := idx >> 1

	var b Board
	b.Side = side
	b.EpSq = NoSq
	var occ uint64

	for gi := len(cs.Groups) - 1; gi >= 0; gi-- {
		grp := cs.Groups[gi]
		val := rem % grp.Card
		rem /= grp.Card
		off := uint8(0)
		if grp.Piece == PiecePawn {
			off = 8
		}
		switch grp.Count {
		case 1:
			sq := uint8(val) + off
			bit := uint64(1) << sq
			if (occ & bit) != 0 {
				return Board{}, false
			}
			occ |= bit
			b.Pieces[grp.Piece] |= bit
			b.Occ[grp.Color] |= bit
		case 2:
			var pair [2]uint8
			if grp.Piece == PiecePawn {
				pair = pairDecode48[val]
			} else {
				pair = pairDecode64[val]
			}
			sq0 := pair[0] + off
			sq1 := pair[1] + off
			mask := (uint64(1) << sq0) | (uint64(1) << sq1)
			if (occ & mask) != 0 {
				return Board{}, false
			}
			occ |= mask
			b.Pieces[grp.Piece] |= mask
			b.Occ[grp.Color] |= mask
		case 3:
			n := 64
			if grp.Piece == PiecePawn {
				n = 48
			}
			a, c, d := decodeTriple(val, n)
			mask := (uint64(1) << (a + off)) | (uint64(1) << (c + off)) | (uint64(1) << (d + off))
			if (occ & mask) != 0 {
				return Board{}, false
			}
			occ |= mask
			b.Pieces[grp.Piece] |= mask
			b.Occ[grp.Color] |= mask
		}
	}

	var wk, bk uint8
	if cs.HasPawns {
		wk, bk = kp1806List[rem][0], kp1806List[rem][1]
	} else {
		wk, bk = kp462List[rem][0], kp462List[rem][1]
	}
	kMask := (uint64(1) << wk) | (uint64(1) << bk)
	if (occ & kMask) != 0 {
		return Board{}, false
	}
	b.Pieces[PieceKing] = kMask
	b.Occ[White] |= uint64(1) << wk
	b.Occ[Black] |= uint64(1) << bk

	if b.InCheck(side.Flip(), g) {
		return Board{}, false
	}
	return b, true
}

func (cs *CompactSlice8x8) Probe(b *Board) TbEntry {
	cb := canonicalizeCompact8x8(b, cs.HasPawns)
	return cs.Entries[cs.IndexOfCanonicalBoard(&cb)]
}

// forEachQuietPredecessor invokes `fn(predIdx)` for every canonical same-slice quiet predecessor of `u`.
// If `hasBothPawns` is true, double-pawn unmoves whose resulting ep position has a legal ep capture are
// skipped (those edges belong to the ephemeral ep-node graph instead!).
func (cs *CompactSlice8x8) forEachQuietPredecessor(u *Board, g *Geometry, v *Variant, hasBothPawns bool, fn func(predIdx uint32)) {
	mover := u.Side.Flip()
	occ := u.AllOcc()
	empty := ^occ

	emitPred := func(p *Board) {
		if p.InCheck(u.Side, g) {
			return
		}
		cp := canonicalizeCompact8x8(p, cs.HasPawns)
		pIdx := uint32(cs.IndexOfCanonicalBoard(&cp))
		fn(pIdx)
		// For pawnless D4 symmetry, if BOTH kings lie on the main diagonal,
		// also emit the diagonal reflection twin so both stored orbit twins stay 100% synchronized!
		if !cs.HasPawns {
			cwk := cp.KingSq(White)
			cbk := cp.KingSq(Black)
			if (cwk&7) == (cwk>>3) && (cbk&7) == (cbk>>3) {
				dp := diagFlipBoard8x8(&cp)
				dIdx := uint32(cs.IndexOfCanonicalBoard(&dp))
				if dIdx != pIdx {
					fn(dIdx)
				}
			}
		}
	}

	// Unmove each piece of `mover` from its current square `to` back to an empty square `from`.
	for piece := PiecePawn; piece <= PieceKing; piece++ {
		bb := u.PieceBB(mover, piece)
		for bb != 0 {
			to := uint8(bits.TrailingZeros64(bb))
			bb &= bb - 1
			toBit := uint64(1) << to

			var froms uint64
			switch piece {
			case PiecePawn:
				if mover == White {
					r := to >> 3
					if r >= 2 && ((empty>>(to-8))&1) != 0 {
						froms |= uint64(1) << (to - 8)
						if r == 3 && ((empty>>(to-16))&1) != 0 {
							skipDbl := false
							if hasBothPawns {
								tmp := *u
								tmp.EpSq = to - 8
								if hasLegalEpCapture(&tmp, g, v) {
									skipDbl = true
								}
							}
							if !skipDbl {
								froms |= uint64(1) << (to - 16)
							}
						}
					}
				} else {
					r := to >> 3
					if r <= 5 && ((empty>>(to+8))&1) != 0 {
						froms |= uint64(1) << (to + 8)
						if r == 4 && ((empty>>(to+16))&1) != 0 {
							skipDbl := false
							if hasBothPawns {
								tmp := *u
								tmp.EpSq = to + 8
								if hasLegalEpCapture(&tmp, g, v) {
									skipDbl = true
								}
							}
							if !skipDbl {
								froms |= uint64(1) << (to + 16)
							}
						}
					}
				}
			case PieceKnight:
				froms = g.KnightAttacks[to] & empty
			case PieceBishop:
				froms = g.BishopAttacks(to, occ) & empty
			case PieceRook:
				froms = g.RookAttacks(to, occ) & empty
			case PieceQueen:
				froms = g.QueenAttacks(to, occ) & empty
			case PieceKing:
				oppK := u.KingSq(u.Side)
				froms = g.KingAttacks[to] & empty &^ g.KingAttacks[oppK]
			}

			for froms != 0 {
				from := uint8(bits.TrailingZeros64(froms))
				froms &= froms - 1
				swap := toBit | (uint64(1) << from)
				p := *u
				p.Pieces[piece] ^= swap
				p.Occ[mover] ^= swap
				p.Side = mover
				p.EpSq = NoSq
				emitPred(&p)
			}
		}
	}
}

func canonicalizeEpBoard8x8(b *Board) Board {
	sym := symTransformForBoard(b.KingSq(White), true)
	if sym == 0 {
		return *b
	}
	cEp := applySymSq(b.EpSq, sym)
	nb := canonicalizeBoard8x8(b, true)
	nb.EpSq = cEp
	return nb
}

// SolveCompactSlice8x8 solves ANY 4-piece or 5-piece Standard 8x8 slice (including two-sided pawn
// endgames with exact double-pawn-push en passant!) using zero reverse-edge graphs and 10-core parallelism!
func SolveCompactSlice8x8(
	sig MaterialSig,
	lowerTB *Tablebase8x8,
	verify bool,
	verbose bool,
) (*CompactSlice8x8, error) {
	hasBothPawns := sig[0] > 0 && sig[5] > 0

	t0 := time.Now()
	g := NewGeometry(8, 8)
	v := VariantStandard8x8
	v.AllowCastling = false

	cs := newCompactSliceLayout(sig)
	baseSize := cs.TableSize
	workers := runtime.NumCPU()
	const maxDtmBucket = 255

	// If both sides have pawns, first discover all sparse canonical ephemeral en-passant states!
	// Each ephemeral ep state gets virtual node ID `baseSize + ei` and has a single unique double-push parent!
	var epBoards []Board
	var epParentNormal []uint32
	var epMap map[PositionKey]uint32
	var noEpToEp map[uint32][]uint32

	chunkSize := (baseSize + workers - 1) / workers
	var wg sync.WaitGroup

	if hasBothPawns {
		type epDisc struct {
			board     Board
			parentIdx uint32
		}
		workerEp := make([][]epDisc, workers)
		for w := 0; w < workers; w++ {
			lo := w * chunkSize
			hi := lo + chunkSize
			if hi > baseSize {
				hi = baseSize
			}
			if lo >= hi {
				continue
			}
			wg.Add(1)
			go func(wid, s, e int) {
				defer wg.Done()
				var moves MoveList
				var local []epDisc
				for idx := s; idx < e; idx++ {
					b, ok := cs.DecodeIndex(idx, g)
					if !ok {
						continue
					}
					// Fast skip: double push only exists if mover has a pawn on start rank
					startRankMask := uint64(0x0000_0000_0000_FF00)
					if b.Side == Black {
						startRankMask = uint64(0x00FF_0000_0000_0000)
					}
					if (b.PieceBB(b.Side, PiecePawn) & startRankMask) == 0 {
						continue
					}
					GenerateLegalMoves(&b, g, &v, &moves)
					for i := 0; i < moves.Len; i++ {
						if moves.Moves[i].Flags() == FlagDoublePawn {
							next := MakeMove(&b, moves.Moves[i], g, &v)
							if hasLegalEpCapture(&next, g, &v) {
								ce := canonicalizeEpBoard8x8(&next)
								local = append(local, epDisc{board: ce, parentIdx: uint32(idx)})
							}
						}
					}
				}
				workerEp[wid] = local
			}(w, lo, hi)
		}
		wg.Wait()

		epMap = make(map[PositionKey]uint32)
		noEpToEp = make(map[uint32][]uint32)
		for w := 0; w < workers; w++ {
			for _, d := range workerEp[w] {
				k := d.board.Key()
				if _, exists := epMap[k]; !exists {
					epID := uint32(baseSize + len(epBoards))
					epMap[k] = epID
					epBoards = append(epBoards, d.board)
					epParentNormal = append(epParentNormal, d.parentIdx)
					bNoEp := d.board
					bNoEp.EpSq = NoSq
					noEpIdx := uint32(cs.IndexOfCanonicalBoard(&bNoEp))
					noEpToEp[noEpIdx] = append(noEpToEp[noEpIdx], epID)
				}
			}
			workerEp[w] = nil
		}
	}

	totalNodes := baseSize + len(epBoards)
	entries := make([]TbEntry, totalNodes)
	// 1-byte exact remaining-unique-same-slice-children counter (255 = cannot become Loss).
	remQuiet := make([]uint8, totalNodes)
	for i := range remQuiet {
		remQuiet[i] = 255
	}

	if verbose {
		fmt.Printf("[TB5 %s] Starting 10-core retrograde: table=%d (+%d ep) entries (%.1f MB entries + %.1f MB deg)...\n",
			sig.Name(), baseSize, len(epBoards), float64(totalNodes*2)/(1024*1024), float64(totalNodes)/(1024*1024))
	}

	decodeAny := func(nid int) (Board, bool) {
		if nid < baseSize {
			return cs.DecodeIndex(nid, g)
		}
		return epBoards[nid-baseSize], true
	}

	resolveSameChild := func(next *Board) uint32 {
		if hasBothPawns && next.EpSq != NoSq && hasLegalEpCapture(next, g, &v) {
			ce := canonicalizeEpBoard8x8(next)
			return epMap[ce.Key()]
		}
		next.EpSq = NoSq
		cb := canonicalizeCompact8x8(next, cs.HasPawns)
		return uint32(cs.IndexOfCanonicalBoard(&cb))
	}

	// Pass 0: Parallel scan of 0..totalNodes
	var lossFrontiers [maxDtmBucket + 1][]uint32
	var winCands [maxDtmBucket + 1][]uint32
	var totalLegal atomic.Int64

	perWorkerLoss := make([][maxDtmBucket + 1][]uint32, workers)
	perWorkerWinCand := make([][maxDtmBucket + 1][]uint32, workers)
	var pass0Err atomic.Value

	totalChunk := (totalNodes + workers - 1) / workers
	for w := 0; w < workers; w++ {
		start := w * totalChunk
		end := start + totalChunk
		if end > totalNodes {
			end = totalNodes
		}
		if start >= end {
			continue
		}
		wg.Add(1)
		go func(wid, lo, hi int) {
			defer wg.Done()
			var moves MoveList
			var uniqChildren [128]uint32
			localLegal := int64(0)
			for idx := lo; idx < hi; idx++ {
				b, ok := decodeAny(idx)
				if !ok {
					continue
				}
				if idx < baseSize {
					localLegal++
				}
				GenerateLegalMoves(&b, g, &v, &moves)
				if moves.Len == 0 {
					if b.InCheck(b.Side, g) {
						entries[idx] = TbEntry{Wdl: TbLoss, Dtm: 0}
						perWorkerLoss[wid][0] = append(perWorkerLoss[wid][0], uint32(idx))
					} else {
						entries[idx] = tbEntryDraw
					}
					continue
				}

				bestLowerWin := 1000
				hasDraw := false
				worstLoss := uint8(0)
				uniqCount := 0

				for i := 0; i < moves.Len; i++ {
					mv := moves.Moves[i]
					next := MakeMove(&b, mv, g, &v)
					if !mv.IsCapture() && !mv.IsPromotion() {
						cIdx := resolveSameChild(&next)
						dup := false
						for j := 0; j < uniqCount; j++ {
							if uniqChildren[j] == cIdx {
								dup = true
								break
							}
						}
						if !dup && uniqCount < len(uniqChildren) {
							uniqChildren[uniqCount] = cIdx
							uniqCount++
						}
						continue
					}
					next.EpSq = NoSq
					ce, ok := lowerTB.Probe(&next)
					if !ok {
						pass0Err.Store(fmt.Errorf("missing lower TB entry for %s (from %s)", next.ToFEN(g, false), sig.Name()))
						return
					}
					switch ce.Wdl {
					case TbLoss:
						if d := int(ce.Dtm) + 1; d < bestLowerWin {
							bestLowerWin = d
						}
					case TbDraw:
						hasDraw = true
					case TbWin:
						d := uint8(minInt(int(ce.Dtm)+1, maxDtmBucket))
						if d > worstLoss {
							worstLoss = d
						}
					}
				}

				if bestLowerWin < 1000 {
					d := minInt(bestLowerWin, maxDtmBucket)
					entries[idx] = TbEntry{Wdl: tbWinCand, Dtm: uint8(d)}
					perWorkerWinCand[wid][d] = append(perWorkerWinCand[wid][d], uint32(idx))
				} else if uniqCount == 0 {
					if hasDraw {
						entries[idx] = tbEntryDraw
					} else {
						entries[idx] = TbEntry{Wdl: TbLoss, Dtm: worstLoss}
						perWorkerLoss[wid][worstLoss] = append(perWorkerLoss[wid][worstLoss], uint32(idx))
					}
				} else if !hasDraw {
					remQuiet[idx] = uint8(uniqCount)
				}
			}
			totalLegal.Add(localLegal)
		}(w, start, end)
	}
	wg.Wait()

	if errVal := pass0Err.Load(); errVal != nil {
		return nil, errVal.(error)
	}

	for w := 0; w < workers; w++ {
		for d := 0; d <= maxDtmBucket; d++ {
			if len(perWorkerLoss[w][d]) > 0 {
				lossFrontiers[d] = append(lossFrontiers[d], perWorkerLoss[w][d]...)
				perWorkerLoss[w][d] = nil
			}
			if len(perWorkerWinCand[w][d]) > 0 {
				winCands[d] = append(winCands[d], perWorkerWinCand[w][d]...)
				perWorkerWinCand[w][d] = nil
			}
		}
	}

	if verbose {
		fmt.Printf("[TB5 %s] Pass 0 done in %.2fs: legal=%d, mates(d=0)=%d\n",
			sig.Name(), time.Since(t0).Seconds(), totalLegal.Load(), len(lossFrontiers[0]))
	}

	// Helper: iterate ALL predecessors (normal + ephemeral ep nodes!) of node `uIdx`
	forEachPredAny := func(uIdx uint32, fn func(pIdx uint32)) {
		if int(uIdx) >= baseSize {
			// Ephemeral ep node: ONLY reachable via the unique double pawn push from epParentNormal (and its ep twins!)
			pNormal := epParentNormal[int(uIdx)-baseSize]
			fn(pNormal)
			if twins := noEpToEp[pNormal]; len(twins) > 0 {
				for _, tid := range twins {
					fn(tid)
				}
			}
			return
		}
		ub, ok := cs.DecodeIndex(int(uIdx), g)
		if !ok {
			return
		}
		cs.forEachQuietPredecessor(&ub, g, &v, hasBothPawns, func(pIdx uint32) {
			fn(pIdx)
			if hasBothPawns {
				if twins := noEpToEp[pIdx]; len(twins) > 0 {
					for _, tid := range twins {
						fn(tid)
					}
				}
			}
		})
	}

	// Dial's Multi-Core Exact DTM Retrograde Loop (d = 0..255)
	var winFrontiers [maxDtmBucket + 1][]uint32

	type lossHit struct {
		idx uint32
		dtm uint8
	}

	for d := 0; d <= maxDtmBucket; d++ {
		// Step A: Finalize lower-slice WIN candidates at exact distance d
		if len(winCands[d]) > 0 {
			for _, u := range winCands[d] {
				if entries[u].Wdl == tbWinCand {
					entries[u] = TbEntry{Wdl: TbWin, Dtm: uint8(d)}
					remQuiet[u] = 255
					winFrontiers[d] = append(winFrontiers[d], u)
				}
			}
			winCands[d] = nil
		}

		// Step B: Process Loss(d) -> quiet predecessors become Win(d+1) (10-core parallel!)
		lossCur := lossFrontiers[d]
		lossFrontiers[d] = nil
		if len(lossCur) > 0 && d < maxDtmBucket {
			nextD := uint8(d + 1)
			workerWins := make([][]uint32, workers)
			cSz := (len(lossCur) + workers - 1) / workers
			for w := 0; w < workers; w++ {
				lo := w * cSz
				hi := lo + cSz
				if hi > len(lossCur) {
					hi = len(lossCur)
				}
				if lo >= hi {
					continue
				}
				wg.Add(1)
				go func(wid, s, e int) {
					defer wg.Done()
					local := make([]uint32, 0, (e-s)*4)
					for _, uIdx := range lossCur[s:e] {
						forEachPredAny(uIdx, func(pIdx uint32) {
							pe := entries[pIdx]
							if pe.Wdl == TbUnknown || (pe.Wdl == tbWinCand && nextD < pe.Dtm) {
								local = append(local, pIdx)
							}
						})
					}
					workerWins[wid] = local
				}(w, lo, hi)
			}
			wg.Wait()

			for w := 0; w < workers; w++ {
				for _, pIdx := range workerWins[w] {
					pe := entries[pIdx]
					if pe.Wdl == TbUnknown || (pe.Wdl == tbWinCand && nextD < pe.Dtm) {
						entries[pIdx] = TbEntry{Wdl: TbWin, Dtm: nextD}
						remQuiet[pIdx] = 255
						winFrontiers[nextD] = append(winFrontiers[nextD], pIdx)
					}
				}
				workerWins[w] = nil
			}
		}

		// Step C: Process Win(d) -> decrement remQuiet of predecessors; only check forward when remQuiet hits 0!
		winCur := winFrontiers[d]
		winFrontiers[d] = nil
		if len(winCur) > 0 && d < maxDtmBucket {
			workerDecs := make([][]uint32, workers)
			cSz := (len(winCur) + workers - 1) / workers
			for w := 0; w < workers; w++ {
				lo := w * cSz
				hi := lo + cSz
				if hi > len(winCur) {
					hi = len(winCur)
				}
				if lo >= hi {
					continue
				}
				wg.Add(1)
				go func(wid, s, e int) {
					defer wg.Done()
					local := make([]uint32, 0, (e-s)*4)
					var predUniq [256]uint32
					for _, uIdx := range winCur[s:e] {
						pCnt := 0
						forEachPredAny(uIdx, func(pIdx uint32) {
							rq := remQuiet[pIdx]
							if rq == 0 || rq == 255 {
								return
							}
							for j := 0; j < pCnt; j++ {
								if predUniq[j] == pIdx {
									return
								}
							}
							if pCnt < len(predUniq) {
								predUniq[pCnt] = pIdx
								pCnt++
							}
							local = append(local, pIdx)
						})
					}
					workerDecs[wid] = local
				}(w, lo, hi)
			}
			wg.Wait()

			var zeroCands []uint32
			for w := 0; w < workers; w++ {
				for _, pIdx := range workerDecs[w] {
					rq := remQuiet[pIdx]
					if rq > 0 && rq < 255 {
						rq--
						remQuiet[pIdx] = rq
						if rq == 0 && entries[pIdx].Wdl == TbUnknown {
							zeroCands = append(zeroCands, pIdx)
						}
					}
				}
				workerDecs[w] = nil
			}

			if len(zeroCands) > 0 {
				workerLosses := make([][]lossHit, workers)
				type rqFix struct {
					idx uint32
					rem uint8
				}
				workerFixes := make([][]rqFix, workers)
				zSz := (len(zeroCands) + workers - 1) / workers
				for w := 0; w < workers; w++ {
					lo := w * zSz
					hi := lo + zSz
					if hi > len(zeroCands) {
						hi = len(zeroCands)
					}
					if lo >= hi {
						continue
					}
					wg.Add(1)
					go func(wid, s, e int) {
						defer wg.Done()
						var moves MoveList
						var uniqNonWin [128]uint32
						for _, pIdx := range zeroCands[s:e] {
							pb, ok := decodeAny(int(pIdx))
							if !ok {
								continue
							}
							GenerateLegalMoves(&pb, g, &v, &moves)
							nonWinCnt := 0
							maxChildDtm := uint8(0)
							hasLowerNonWin := false
							for i := 0; i < moves.Len; i++ {
								mv := moves.Moves[i]
								next := MakeMove(&pb, mv, g, &v)
								if mv.IsCapture() || mv.IsPromotion() {
									next.EpSq = NoSq
									ce, found := lowerTB.Probe(&next)
									if !found || ce.Wdl != TbWin {
										hasLowerNonWin = true
										break
									}
									if ce.Dtm > maxChildDtm {
										maxChildDtm = ce.Dtm
									}
								} else {
									cIdx := resolveSameChild(&next)
									ce := entries[cIdx]
									if ce.Wdl != TbWin {
										dup := false
										for j := 0; j < nonWinCnt; j++ {
											if uniqNonWin[j] == cIdx {
												dup = true
												break
											}
										}
										if !dup && nonWinCnt < len(uniqNonWin) {
											uniqNonWin[nonWinCnt] = cIdx
											nonWinCnt++
										}
									} else if ce.Dtm > maxChildDtm {
										maxChildDtm = ce.Dtm
									}
								}
							}
							if hasLowerNonWin {
								workerFixes[wid] = append(workerFixes[wid], rqFix{idx: pIdx, rem: 255})
							} else if nonWinCnt == 0 {
								ld := uint8(minInt(int(maxChildDtm)+1, maxDtmBucket))
								workerLosses[wid] = append(workerLosses[wid], lossHit{idx: pIdx, dtm: ld})
							} else {
								workerFixes[wid] = append(workerFixes[wid], rqFix{idx: pIdx, rem: uint8(nonWinCnt)})
							}
						}
					}(w, lo, hi)
				}
				wg.Wait()

				for w := 0; w < workers; w++ {
					for _, fx := range workerFixes[w] {
						remQuiet[fx.idx] = fx.rem
					}
					for _, hit := range workerLosses[w] {
						if entries[hit.idx].Wdl == TbUnknown {
							entries[hit.idx] = TbEntry{Wdl: TbLoss, Dtm: hit.dtm}
							remQuiet[hit.idx] = 255
							lossFrontiers[hit.dtm] = append(lossFrontiers[hit.dtm], hit.idx)
						}
					}
				}
			}
		}

		if verbose && d > 0 && d%20 == 0 && (len(lossFrontiers[d+1]) > 0 || len(winFrontiers[d+1]) > 0) {
			fmt.Printf("  [TB5 %s] ply=%d (%.1fs) next_win=%d next_loss=%d\n",
				sig.Name(), d, time.Since(t0).Seconds(), len(winFrontiers[d+1]), len(lossFrontiers[d+1]))
		}
	}
	remQuiet = nil
	epBoards = nil
	epParentNormal = nil
	epMap = nil
	noEpToEp = nil

	// Trim ephemeral ep nodes; keep only canonical 0..baseSize table entries!
	cs.Entries = entries[:baseSize]
	entries = cs.Entries

	// Finalize remaining legal Unknown entries as Draw & compute exact counts + maxDTM FEN (10-core parallel!)
	type statsChunk struct {
		legal, wins, losses, draws int
		maxDtm                     uint8
		maxIdx                     int
	}
	chunks := make([]statsChunk, workers)
	for w := 0; w < workers; w++ {
		lo := w * chunkSize
		hi := lo + chunkSize
		if hi > cs.TableSize {
			hi = cs.TableSize
		}
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(wid, s, e int) {
			defer wg.Done()
			var st statsChunk
			st.maxIdx = -1
			for idx := s; idx < e; idx++ {
				ent := entries[idx]
				if ent.Wdl == TbUnknown {
					// Only mark legal positions as Draw; illegal slots remain TbUnknown!
					if _, ok := cs.DecodeIndex(idx, g); !ok {
						continue
					}
					entries[idx] = tbEntryDraw
					st.legal++
					st.draws++
				} else if ent.Wdl == TbDraw {
					st.legal++
					st.draws++
				} else if ent.Wdl == TbWin {
					st.legal++
					st.wins++
					if ent.Dtm > st.maxDtm {
						st.maxDtm = ent.Dtm
						st.maxIdx = idx
					}
				} else if ent.Wdl == TbLoss {
					st.legal++
					st.losses++
					if ent.Dtm > st.maxDtm {
						st.maxDtm = ent.Dtm
						st.maxIdx = idx
					}
				}
			}
			chunks[wid] = st
		}(w, lo, hi)
	}
	wg.Wait()

	bestMaxIdx := -1
	for _, st := range chunks {
		cs.LegalCount += st.legal
		cs.WinCount += st.wins
		cs.LossCount += st.losses
		cs.DrawCount += st.draws
		if st.maxDtm > cs.MaxDtm {
			cs.MaxDtm = st.maxDtm
			bestMaxIdx = st.maxIdx
		}
	}
	if bestMaxIdx >= 0 {
		if b, ok := cs.DecodeIndex(bestMaxIdx, g); ok {
			cs.MaxDtmFEN = b.ToFEN(g, false)
		}
	}

	if verbose {
		fmt.Printf("[TB5 %s] Retrograde finished in %.2fs: legal=%d W=%d L=%d D=%d maxDTM=%d plies (%d moves)\n",
			sig.Name(), time.Since(t0).Seconds(), cs.LegalCount, cs.WinCount, cs.LossCount, cs.DrawCount,
			cs.MaxDtm, (int(cs.MaxDtm)+1)/2)
		if cs.MaxDtmFEN != "" {
			fmt.Printf("  maxDTM pos: %s\n", cs.MaxDtmFEN)
		}
	}

	if verify {
		tv := time.Now()
		if err := VerifyCompactSlice8x8(cs, lowerTB); err != nil {
			return nil, err
		}
		if verbose {
			fmt.Printf("[TB5 %s] 100%% EXHAUSTIVE 10-CORE SELF-VERIFICATION PASSED in %.2fs!\n",
				sig.Name(), time.Since(tv).Seconds())
		}
	}

	return cs, nil
}

// VerifyCompactSlice8x8 exhaustively verifies EVERY SINGLE LEGAL POSITION in `cs` across all 10 CPU cores!
func VerifyCompactSlice8x8(cs *CompactSlice8x8, lowerTB *Tablebase8x8) error {
	g := NewGeometry(8, 8)
	v := VariantStandard8x8
	v.AllowCastling = false

	workers := runtime.NumCPU()
	chunkSize := (cs.TableSize + workers - 1) / workers
	var firstErr atomic.Value
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		lo := w * chunkSize
		hi := lo + chunkSize
		if hi > cs.TableSize {
			hi = cs.TableSize
		}
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(s, e int) {
			defer wg.Done()
			var moves MoveList
			for idx := s; idx < e; idx++ {
				if firstErr.Load() != nil {
					return
				}
				entry := cs.Entries[idx]
				if entry.Wdl == TbUnknown {
					continue
				}
				b, ok := cs.DecodeIndex(idx, g)
				if !ok {
					firstErr.Store(fmt.Errorf("TB5 verify: non-Unknown entry at illegal idx %d", idx))
					return
				}
				GenerateLegalMoves(&b, g, &v, &moves)
				if moves.Len == 0 {
					if b.InCheck(b.Side, g) {
						if entry.Wdl != TbLoss || entry.Dtm != 0 {
							firstErr.Store(fmt.Errorf("TB5 verify: mate not Loss(0) at %s", b.ToFEN(g, false)))
							return
						}
					} else if entry.Wdl != TbDraw {
						firstErr.Store(fmt.Errorf("TB5 verify: stalemate not Draw at %s", b.ToFEN(g, false)))
						return
					}
					continue
				}

				minLoss := 1000
				hasDraw := false
				maxWin := 0
				for i := 0; i < moves.Len; i++ {
					mv := moves.Moves[i]
					next := MakeMove(&b, mv, g, &v)
					var child TbEntry
					if mv.IsCapture() || mv.IsPromotion() {
						next.EpSq = NoSq
						var found bool
						child, found = lowerTB.Probe(&next)
						if !found {
							firstErr.Store(fmt.Errorf("TB5 verify: missing lower TB at %s", next.ToFEN(g, false)))
							return
						}
					} else if next.EpSq != NoSq && hasLegalEpCapture(&next, g, &v) {
						// Exact 1-ply minimax over ephemeral en-passant node (supports chained double-push too!)
						var evalEp func(epb *Board, depth int) (TbEntry, bool)
						evalEp = func(epb *Board, depth int) (TbEntry, bool) {
							var epMoves MoveList
							GenerateLegalMoves(epb, g, &v, &epMoves)
							eMinLoss, eHasDraw, eMaxWin := 1000, false, 0
							for j := 0; j < epMoves.Len; j++ {
								emv := epMoves.Moves[j]
								enext := MakeMove(epb, emv, g, &v)
								var gc TbEntry
								if emv.IsCapture() || emv.IsPromotion() {
									enext.EpSq = NoSq
									var found bool
									gc, found = lowerTB.Probe(&enext)
									if !found {
										return tbEntryUnknown, false
									}
								} else if depth < 2 && enext.EpSq != NoSq && hasLegalEpCapture(&enext, g, &v) {
									var okRec bool
									gc, okRec = evalEp(&enext, depth+1)
									if !okRec {
										return tbEntryUnknown, false
									}
								} else {
									enext.EpSq = NoSq
									gc = cs.Probe(&enext)
								}
								switch gc.Wdl {
								case TbLoss:
									if int(gc.Dtm) < eMinLoss {
										eMinLoss = int(gc.Dtm)
									}
								case TbDraw:
									eHasDraw = true
								case TbWin:
									if int(gc.Dtm) > eMaxWin {
										eMaxWin = int(gc.Dtm)
									}
								}
							}
							if eMinLoss < 1000 {
								return TbEntry{Wdl: TbWin, Dtm: uint8(minInt(eMinLoss+1, 255))}, true
							}
							if eHasDraw {
								return tbEntryDraw, true
							}
							return TbEntry{Wdl: TbLoss, Dtm: uint8(minInt(eMaxWin+1, 255))}, true
						}
						var okEp bool
						child, okEp = evalEp(&next, 0)
						if !okEp {
							firstErr.Store(fmt.Errorf("TB5 verify: missing lower TB under ep at %s", next.ToFEN(g, false)))
							return
						}
					} else {
						next.EpSq = NoSq
						child = cs.Probe(&next)
					}
					switch child.Wdl {
					case TbLoss:
						if int(child.Dtm) < minLoss {
							minLoss = int(child.Dtm)
						}
					case TbDraw:
						hasDraw = true
					case TbWin:
						if int(child.Dtm) > maxWin {
							maxWin = int(child.Dtm)
						}
					default:
						firstErr.Store(fmt.Errorf("TB5 verify: Unknown child at %s", b.ToFEN(g, false)))
						return
					}
				}

				switch entry.Wdl {
				case TbWin:
					if minLoss == 1000 {
						firstErr.Store(fmt.Errorf("TB5 verify: Win without Loss child at %s", b.ToFEN(g, false)))
						return
					}
					exp := uint8(minInt(minLoss+1, 255))
					if entry.Dtm != exp {
						firstErr.Store(fmt.Errorf("TB5 verify: Win DTM %d != %d at %s", entry.Dtm, exp, b.ToFEN(g, false)))
						return
					}
				case TbLoss:
					if minLoss < 1000 || hasDraw {
						firstErr.Store(fmt.Errorf("TB5 verify: Loss has non-Win child at %s", b.ToFEN(g, false)))
						return
					}
					exp := uint8(minInt(maxWin+1, 255))
					if entry.Dtm != exp {
						firstErr.Store(fmt.Errorf("TB5 verify: Loss DTM %d != %d at %s", entry.Dtm, exp, b.ToFEN(g, false)))
						return
					}
				case TbDraw:
					if minLoss < 1000 || !hasDraw {
						firstErr.Store(fmt.Errorf("TB5 verify: Draw minimax violated at %s", b.ToFEN(g, false)))
						return
					}
				}
			}
		}(lo, hi)
	}
	wg.Wait()

	if errVal := firstErr.Load(); errVal != nil {
		return errVal.(error)
	}
	return nil
}

func (tb *Tablebase8x8) compactSlicePath(sig MaterialSig) string {
	return filepath.Join(tb.Dir, sig.Name()+".tb5.gz")
}

func (tb *Tablebase8x8) SaveCompactSlice(cs *CompactSlice8x8) error {
	if tb.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(tb.Dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(tb.compactSlicePath(cs.Sig))
	if err != nil {
		return err
	}
	defer f.Close()

	gw, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		return err
	}
	hdr := make([]byte, 38)
	copy(hdr[0:8], "TB8C0001")
	copy(hdr[8:18], cs.Sig[:])
	binary.LittleEndian.PutUint32(hdr[18:22], uint32(cs.LegalCount))
	binary.LittleEndian.PutUint32(hdr[22:26], uint32(cs.WinCount))
	binary.LittleEndian.PutUint32(hdr[26:30], uint32(cs.LossCount))
	binary.LittleEndian.PutUint32(hdr[30:34], uint32(cs.DrawCount))
	binary.LittleEndian.PutUint32(hdr[34:38], uint32(cs.MaxDtm))
	if _, err := gw.Write(hdr); err != nil {
		return err
	}
	// Stream in 4 MB chunks to avoid allocating a second giant buffer
	chunk := make([]byte, 4*1024*1024)
	pos := 0
	for pos < len(cs.Entries) {
		n := len(cs.Entries) - pos
		if n*2 > len(chunk) {
			n = len(chunk) / 2
		}
		for i := 0; i < n; i++ {
			e := cs.Entries[pos+i]
			chunk[i*2] = byte(e.Wdl)
			chunk[i*2+1] = e.Dtm
		}
		if _, err := gw.Write(chunk[:n*2]); err != nil {
			return err
		}
		pos += n
	}
	return gw.Close()
}

func (tb *Tablebase8x8) LoadCompactSlice(sig MaterialSig) (*CompactSlice8x8, bool) {
	if tb.Dir == "" {
		return nil, false
	}
	f, err := os.Open(tb.compactSlicePath(sig))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, false
	}
	defer gr.Close()

	hdr := make([]byte, 38)
	if _, err := io.ReadFull(gr, hdr); err != nil || string(hdr[0:8]) != "TB8C0001" {
		return nil, false
	}
	cs := newCompactSliceLayout(sig)
	cs.LegalCount = int(binary.LittleEndian.Uint32(hdr[18:22]))
	cs.WinCount = int(binary.LittleEndian.Uint32(hdr[22:26]))
	cs.LossCount = int(binary.LittleEndian.Uint32(hdr[26:30]))
	cs.DrawCount = int(binary.LittleEndian.Uint32(hdr[30:34]))
	cs.MaxDtm = uint8(binary.LittleEndian.Uint32(hdr[34:38]))

	entries := make([]TbEntry, cs.TableSize)
	chunk := make([]byte, 4*1024*1024)
	pos := 0
	for pos < cs.TableSize {
		want := (cs.TableSize - pos) * 2
		if want > len(chunk) {
			want = len(chunk)
		}
		if _, err := io.ReadFull(gr, chunk[:want]); err != nil {
			return nil, false
		}
		n := want / 2
		for i := 0; i < n; i++ {
			entries[pos+i] = TbEntry{Wdl: TbWdl(chunk[i*2]), Dtm: chunk[i*2+1]}
		}
		pos += n
	}
	cs.Entries = entries
	return cs, true
}
