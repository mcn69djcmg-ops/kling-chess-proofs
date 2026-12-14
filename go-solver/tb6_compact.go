package main

import (
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// 10-Core 6-Piece Standard 8x8 Exact DTM Retrograde Engine (`tb6_compact.go`)!
//
// Engineered specifically for 16 GB Apple Silicon (M4, 10-core) + dedicated SSD storage:
//   - 1-byte exact WDL + exact DTM packing per position (parity theorem: Wins are ALWAYS odd DTM,
//     Losses are ALWAYS even DTM!):
//       * 0          : Draw (or Unknown during BFS)
//       * 1..127     : Win  with exact odd  DTM = 2*v - 1       (1..253 plies = up to 127 moves!)
//       * 128..253   : Loss with exact even DTM = 2*(v - 128)   (0..250 plies = up to 125 moves!)
//       * 254        : Temporary lower-slice Win candidate during BFS (always cleared before end)
//   - 1-byte `remQuiet` degree counter (freed immediately after BFS, before verification & saving)
//     => ONLY 2 bytes/position peak RAM (33% smaller than tb8_compact.go!).
//   - Exact Color-Swap Symmetry (`Symmetric == true`) for symmetric pawnless 6-piece signatures
//     (KQQvKQQ, KRRvKRR, KBBvKBB, KNNvKNN, etc.): stores ONLY White-to-move -> 2x RAM & compute reduction!
//       * KQQvKQQ / KRRvKRR / KBBvKBB / KNNvKNN: 462 * C(64,2)^2 * 1 = 1.88B entries = 3.76 GB peak RAM!
//       * KQQQvKQ / KRRRvKR / KBBBvKB / KNNNvKN: 462 * C(64,3) * 64 * 2 = 2.46B entries = 4.92 GB peak RAM!
//       * KQQQQvK / KRRRRvK / KBBBBvK / KNNNNvK: 462 * C(64,4) * 2 = 587M entries = 1.17 GB peak RAM!
//       * KRRvKBB / KRRvKNN / KBBvKNN / KQQvKRR: 462 * C(64,2)^2 * 2 = 3.76B entries = 7.51 GB peak RAM!
//   - 100% EXHAUSTIVE 10-CORE FORWARD MINIMAX SELF-VERIFICATION over EVERY legal position!
//   - Compressed on disk as `<sig>.tb6.gz` (magic `TB6C0001`).

const (
	tb6DrawOrUnknown uint8 = 0
	tb6WinMin        uint8 = 1
	tb6WinMax        uint8 = 127 // dtm = 253
	tb6LossMin       uint8 = 128 // dtm = 0
	tb6LossMax       uint8 = 253 // dtm = 250
	tb6WinCand       uint8 = 254

	tb6MaxDtmBucket = 253
)

func tb6EncodeWin(dtm int) uint8 {
	if dtm < 1 {
		dtm = 1
	}
	if dtm > 253 {
		dtm = 253
	}
	if (dtm & 1) == 0 {
		dtm--
	}
	return uint8((dtm + 1) / 2)
}

func tb6EncodeLoss(dtm int) uint8 {
	if dtm < 0 {
		dtm = 0
	}
	if dtm > 250 {
		dtm = 250
	}
	if (dtm & 1) == 1 {
		dtm++
		if dtm > 250 {
			dtm = 250
		}
	}
	return uint8(128 + dtm/2)
}

func tb6IsWin(v uint8) bool {
	return v >= tb6WinMin && v <= tb6WinMax
}

func tb6IsLoss(v uint8) bool {
	return v >= tb6LossMin && v <= tb6LossMax
}

func tb6DecodeWinDtm(v uint8) uint8 {
	return v*2 - 1
}

func tb6DecodeLossDtm(v uint8) uint8 {
	return (v - 128) * 2
}

func tb6DecodeEntry(v uint8) TbEntry {
	if v == tb6DrawOrUnknown {
		return tbEntryDraw
	}
	if v <= tb6WinMax {
		return TbEntry{Wdl: TbWin, Dtm: v*2 - 1}
	}
	if v <= tb6LossMax {
		return TbEntry{Wdl: TbLoss, Dtm: (v - 128) * 2}
	}
	return tbEntryUnknown
}

func encodeQuad(x0, x1, x2, x3 int) int {
	return x3*(x3-1)*(x3-2)*(x3-3)/24 + x2*(x2-1)*(x2-2)/6 + x1*(x1-1)/2 + x0
}

func decodeQuad(val, n int) (uint8, uint8, uint8, uint8) {
	lo, hi := 3, n-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if mid*(mid-1)*(mid-2)*(mid-3)/24 <= val {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	x3 := lo
	rem := val - x3*(x3-1)*(x3-2)*(x3-3)/24
	a, b, c := decodeTriple(rem, x3)
	return a, b, c, uint8(x3)
}

func buildPieceGroups6(sig MaterialSig) ([]pieceGroup, error) {
	var groups []pieceGroup
	add := func(c Color, p Piece, cnt int) error {
		if cnt == 0 {
			return nil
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
		case 4:
			card = n * (n - 1) * (n - 2) * (n - 3) / 24
		default:
			return fmt.Errorf("piece group count %d unsupported in tb6", cnt)
		}
		groups = append(groups, pieceGroup{Color: c, Piece: p, Count: cnt, Card: card})
		return nil
	}
	for p := Piece(0); p < 5; p++ {
		if err := add(White, p, int(sig[p])); err != nil {
			return nil, err
		}
	}
	for p := Piece(0); p < 5; p++ {
		if err := add(Black, p, int(sig[5+p])); err != nil {
			return nil, err
		}
	}
	return groups, nil
}

// swapColorsPawnless swaps White/Black piece ownership and Side without vertical flip
// (100% legal & exact for all pawnless Standard 8x8 positions!).
func swapColorsPawnless(b *Board) Board {
	nb := *b
	nb.Occ[White], nb.Occ[Black] = b.Occ[Black], b.Occ[White]
	nb.Side = b.Side.Flip()
	nb.Castling = 0
	nb.EpSq = NoSq
	return nb
}

type CompactSlice6 struct {
	Sig        MaterialSig
	Groups     []pieceGroup
	HasPawns   bool
	Symmetric  bool // true iff pawnless && sig == sig.FlipColors() -> WTM-only storage (2x reduction!)
	KpCount    int
	TableSize  uint64
	Entries    []uint8 // 1-byte exact WDL+DTM encoding!
	LegalCount uint64
	WinCount   uint64
	LossCount  uint64
	DrawCount  uint64
	MaxDtm     uint8
	MaxDtmFEN  string
}

func newCompactSlice6Layout(sig MaterialSig) (*CompactSlice6, error) {
	if sig.PawnCount() > 0 {
		return nil, fmt.Errorf("tb6_compact currently targets pawnless 6-piece slices (got %s)", sig.Name())
	}
	groups, err := buildPieceGroups6(sig)
	if err != nil {
		return nil, err
	}
	sym := sig == sig.FlipColors()
	kpCount := 462
	sz := uint64(kpCount)
	if !sym {
		sz *= 2
	}
	for _, grp := range groups {
		sz *= uint64(grp.Card)
	}
	if sz > math.MaxUint32 {
		return nil, fmt.Errorf("tb6 slice %s table size %d exceeds uint32 addressable limit (%d)", sig.Name(), sz, uint64(math.MaxUint32))
	}
	return &CompactSlice6{
		Sig:       sig,
		Groups:    groups,
		HasPawns:  false,
		Symmetric: sym,
		KpCount:   kpCount,
		TableSize: sz,
	}, nil
}

func (cs *CompactSlice6) IndexOfCanonicalBoard(b *Board) uint32 {
	wk := b.KingSq(White)
	bk := b.KingSq(Black)
	idx := uint64(kp462Map[wk][bk])
	for _, grp := range cs.Groups {
		bb := b.PieceBB(grp.Color, grp.Piece)
		switch grp.Count {
		case 1:
			x0 := bits.TrailingZeros64(bb)
			idx = idx*uint64(grp.Card) + uint64(x0)
		case 2:
			x0 := bits.TrailingZeros64(bb)
			bb &= bb - 1
			x1 := bits.TrailingZeros64(bb)
			idx = idx*uint64(grp.Card) + uint64(x1*(x1-1)/2+x0)
		case 3:
			x0 := bits.TrailingZeros64(bb)
			bb &= bb - 1
			x1 := bits.TrailingZeros64(bb)
			bb &= bb - 1
			x2 := bits.TrailingZeros64(bb)
			idx = idx*uint64(grp.Card) + uint64(encodeTriple(x0, x1, x2))
		case 4:
			x0 := bits.TrailingZeros64(bb)
			bb &= bb - 1
			x1 := bits.TrailingZeros64(bb)
			bb &= bb - 1
			x2 := bits.TrailingZeros64(bb)
			bb &= bb - 1
			x3 := bits.TrailingZeros64(bb)
			idx = idx*uint64(grp.Card) + uint64(encodeQuad(x0, x1, x2, x3))
		}
	}
	if cs.Symmetric {
		return uint32(idx)
	}
	return uint32(idx*2 + uint64(b.Side))
}

func (cs *CompactSlice6) DecodeIndex(idx uint32, g *Geometry) (Board, bool) {
	var side Color
	var rem uint64
	if cs.Symmetric {
		side = White
		rem = uint64(idx)
	} else {
		side = Color(idx & 1)
		rem = uint64(idx >> 1)
	}

	var b Board
	b.Side = side
	b.EpSq = NoSq
	var occ uint64

	for gi := len(cs.Groups) - 1; gi >= 0; gi-- {
		grp := cs.Groups[gi]
		card := uint64(grp.Card)
		val := int(rem % card)
		rem /= card
		switch grp.Count {
		case 1:
			bit := uint64(1) << uint8(val)
			if (occ & bit) != 0 {
				return Board{}, false
			}
			occ |= bit
			b.Pieces[grp.Piece] |= bit
			b.Occ[grp.Color] |= bit
		case 2:
			pair := pairDecode64[val]
			mask := (uint64(1) << pair[0]) | (uint64(1) << pair[1])
			if (occ & mask) != 0 {
				return Board{}, false
			}
			occ |= mask
			b.Pieces[grp.Piece] |= mask
			b.Occ[grp.Color] |= mask
		case 3:
			a, c, d := decodeTriple(val, 64)
			mask := (uint64(1) << a) | (uint64(1) << c) | (uint64(1) << d)
			if (occ & mask) != 0 {
				return Board{}, false
			}
			occ |= mask
			b.Pieces[grp.Piece] |= mask
			b.Occ[grp.Color] |= mask
		case 4:
			a, c, d, e := decodeQuad(val, 64)
			mask := (uint64(1) << a) | (uint64(1) << c) | (uint64(1) << d) | (uint64(1) << e)
			if (occ & mask) != 0 {
				return Board{}, false
			}
			occ |= mask
			b.Pieces[grp.Piece] |= mask
			b.Occ[grp.Color] |= mask
		}
	}

	wk, bk := kp462List[rem][0], kp462List[rem][1]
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

func (cs *CompactSlice6) Probe(b *Board) TbEntry {
	nb := *b
	if cs.Symmetric && nb.Side == Black {
		nb = swapColorsPawnless(&nb)
	}
	cb := canonicalizeCompact8x8(&nb, false)
	return tb6DecodeEntry(cs.Entries[cs.IndexOfCanonicalBoard(&cb)])
}

func (cs *CompactSlice6) resolveSameChild(next *Board) uint32 {
	nb := *next
	nb.EpSq = NoSq
	if cs.Symmetric && nb.Side == Black {
		nb = swapColorsPawnless(&nb)
	}
	cb := canonicalizeCompact8x8(&nb, false)
	return cs.IndexOfCanonicalBoard(&cb)
}

func (cs *CompactSlice6) forEachQuietPredecessor(u *Board, g *Geometry, fn func(predIdx uint32)) {
	base := *u
	if cs.Symmetric {
		// u is canonical WTM; swap colors -> base is BTM, unmove White pieces -> predecessor is WTM!
		base = swapColorsPawnless(&base)
	}
	mover := base.Side.Flip()
	oppSide := base.Side
	occ := base.AllOcc()
	empty := ^occ

	emitPred := func(p *Board) {
		if p.InCheck(oppSide, g) {
			return
		}
		cp := canonicalizeCompact8x8(p, false)
		pIdx := cs.IndexOfCanonicalBoard(&cp)
		fn(pIdx)
		cwk := cp.KingSq(White)
		cbk := cp.KingSq(Black)
		if (cwk&7) == (cwk>>3) && (cbk&7) == (cbk>>3) {
			dp := diagFlipBoard8x8(&cp)
			dIdx := cs.IndexOfCanonicalBoard(&dp)
			if dIdx != pIdx {
				fn(dIdx)
			}
		}
	}

	for piece := PieceKnight; piece <= PieceKing; piece++ {
		bb := base.PieceBB(mover, piece)
		for bb != 0 {
			to := uint8(bits.TrailingZeros64(bb))
			bb &= bb - 1
			toBit := uint64(1) << to

			var froms uint64
			switch piece {
			case PieceKnight:
				froms = g.KnightAttacks[to] & empty
			case PieceBishop:
				froms = g.BishopAttacks(to, occ) & empty
			case PieceRook:
				froms = g.RookAttacks(to, occ) & empty
			case PieceQueen:
				froms = g.QueenAttacks(to, occ) & empty
			case PieceKing:
				oppK := base.KingSq(oppSide)
				froms = g.KingAttacks[to] & empty &^ g.KingAttacks[oppK]
			}

			for froms != 0 {
				from := uint8(bits.TrailingZeros64(froms))
				froms &= froms - 1
				swap := toBit | (uint64(1) << from)
				p := base
				p.Pieces[piece] ^= swap
				p.Occ[mover] ^= swap
				p.Side = mover
				p.EpSq = NoSq
				emitPred(&p)
			}
		}
	}
}

// Immediate5PieceCaptureDeps returns the exact canonical 5-piece capture dependencies of a pawnless 6-piece slice.
func Immediate5PieceCaptureDeps(sig MaterialSig) []MaterialSig {
	seen := make(map[MaterialSig]bool)
	var out []MaterialSig
	for i := 0; i < 10; i++ {
		if sig[i] > 0 {
			sub := sig
			sub[i]--
			c := sub.CanonicalColor()
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// SolveCompactSlice6 solves an exact 6-piece pawnless Standard 8x8 DTM tablebase across all CPU cores,
// using ONLY 2 bytes/position peak RAM (1-byte exact WDL+DTM + 1-byte remQuiet), then runs 100%
// exhaustive 10-core forward minimax self-verification!
func SolveCompactSlice6(sig MaterialSig, lowerTB *Tablebase8x8, verify, verbose bool) (*CompactSlice6, error) {
	sig = sig.CanonicalColor()
	cs, err := newCompactSlice6Layout(sig)
	if err != nil {
		return nil, err
	}
	v, _ := FindVariant("standard8x8")
	v.AllowCastling = false
	v.AllowDoublePawnPush = false
	g := NewGeometry(8, 8)
	t0 := time.Now()
	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}

	totalNodes := cs.TableSize
	entries := make([]uint8, totalNodes)
	remQuiet := make([]uint8, totalNodes)
	for i := range remQuiet {
		remQuiet[i] = 255
	}

	if verbose {
		fmt.Printf("[TB6 %s] Starting %d-core retrograde (symmetric=%v): table=%d entries (%.1f MB entries + %.1f MB deg)...\n",
			sig.Name(), workers, cs.Symmetric, totalNodes, float64(totalNodes)/(1024*1024), float64(totalNodes)/(1024*1024))
	}

	// Pass 0: Parallel scan of all 0..totalNodes-1
	var lossFrontiers [tb6MaxDtmBucket + 1][]uint32
	var winCands [tb6MaxDtmBucket + 1][]uint32
	var totalLegal atomic.Uint64
	var pass0Err atomic.Value

	perWorkerLoss := make([][tb6MaxDtmBucket + 1][]uint32, workers)
	perWorkerWinCand := make([][tb6MaxDtmBucket + 1][]uint32, workers)

	var wg sync.WaitGroup
	chunk := (totalNodes + uint64(workers) - 1) / uint64(workers)
	for w := 0; w < workers; w++ {
		start := uint64(w) * chunk
		end := start + chunk
		if end > totalNodes {
			end = totalNodes
		}
		if start >= end {
			continue
		}
		wg.Add(1)
		go func(wid int, lo, hi uint64) {
			defer wg.Done()
			var moves MoveList
			var uniqChildren [160]uint32
			var localLegal uint64
			for idx := lo; idx < hi; idx++ {
				b, ok := cs.DecodeIndex(uint32(idx), g)
				if !ok {
					continue
				}
				localLegal++
				GenerateLegalMoves(&b, g, &v, &moves)
				if moves.Len == 0 {
					if b.InCheck(b.Side, g) {
						entries[idx] = tb6EncodeLoss(0)
						perWorkerLoss[wid][0] = append(perWorkerLoss[wid][0], uint32(idx))
					}
					// Stalemate stays 0 (Draw) with remQuiet=255 (immutable!)
					continue
				}

				bestLowerWin := 1000
				hasDraw := false
				worstLoss := 0
				uniqCount := 0

				for i := 0; i < moves.Len; i++ {
					mv := moves.Moves[i]
					next := MakeMove(&b, mv, g, &v)
					if !mv.IsCapture() {
						cIdx := cs.resolveSameChild(&next)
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
					ce, found := lowerTB.Probe(&next)
					if !found {
						pass0Err.Store(fmt.Errorf("TB6 %s missing 5-piece dependency for %s", sig.Name(), next.ToFEN(g, false)))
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
						d := int(ce.Dtm) + 1
						if d > worstLoss {
							worstLoss = d
						}
					}
				}

				if bestLowerWin < 1000 {
					d := bestLowerWin
					if d > tb6MaxDtmBucket {
						d = tb6MaxDtmBucket
					}
					if (d & 1) == 0 {
						d--
					}
					entries[idx] = tb6WinCand
					perWorkerWinCand[wid][d] = append(perWorkerWinCand[wid][d], uint32(idx))
				} else if uniqCount == 0 {
					if !hasDraw {
						if worstLoss > 250 {
							worstLoss = 250
						}
						if (worstLoss & 1) == 1 {
							worstLoss++
						}
						entries[idx] = tb6EncodeLoss(worstLoss)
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

	for d := 0; d <= tb6MaxDtmBucket; d++ {
		totL, totW := 0, 0
		for w := 0; w < workers; w++ {
			totL += len(perWorkerLoss[w][d])
			totW += len(perWorkerWinCand[w][d])
		}
		if totL > 0 {
			lossFrontiers[d] = make([]uint32, 0, totL)
			for w := 0; w < workers; w++ {
				lossFrontiers[d] = append(lossFrontiers[d], perWorkerLoss[w][d]...)
				perWorkerLoss[w][d] = nil
			}
		}
		if totW > 0 {
			winCands[d] = make([]uint32, 0, totW)
			for w := 0; w < workers; w++ {
				winCands[d] = append(winCands[d], perWorkerWinCand[w][d]...)
				perWorkerWinCand[w][d] = nil
			}
		}
	}
	perWorkerLoss = nil
	perWorkerWinCand = nil

	if verbose {
		fmt.Printf("[TB6 %s] Pass 0 done in %.2fs: legal=%d, mates(d=0)=%d\n",
			sig.Name(), time.Since(t0).Seconds(), totalLegal.Load(), len(lossFrontiers[0]))
	}

	// Dial's Multi-Core Exact DTM Retrograde Loop (d = 0..253)
	var winFrontiers [tb6MaxDtmBucket + 1][]uint32

	type lossHit6 struct {
		idx uint32
		dtm int
	}

	for d := 0; d <= tb6MaxDtmBucket; d++ {
		// Step A: Finalize lower-slice WIN candidates at exact distance d (odd d only)
		if len(winCands[d]) > 0 {
			code := tb6EncodeWin(d)
			for _, u := range winCands[d] {
				if entries[u] == tb6WinCand {
					entries[u] = code
					remQuiet[u] = 255
					winFrontiers[d] = append(winFrontiers[d], u)
				}
			}
			winCands[d] = nil
		}

		// Step B: Process Loss(d) -> quiet predecessors become Win(d+1)
		lossCur := lossFrontiers[d]
		lossFrontiers[d] = nil
		if len(lossCur) > 0 && d < tb6MaxDtmBucket {
			nextD := d + 1
			winCode := tb6EncodeWin(nextD)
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
						ub, ok := cs.DecodeIndex(uIdx, g)
						if !ok {
							continue
						}
						cs.forEachQuietPredecessor(&ub, g, func(pIdx uint32) {
							pe := entries[pIdx]
							// Because d increases strictly monotonically, any tb6WinCand not yet finalized has candD >= d+1!
							if pe == tb6DrawOrUnknown || pe == tb6WinCand {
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
					if pe == tb6DrawOrUnknown || pe == tb6WinCand {
						entries[pIdx] = winCode
						remQuiet[pIdx] = 255
						winFrontiers[nextD] = append(winFrontiers[nextD], pIdx)
					}
				}
				workerWins[w] = nil
			}
		}

		// Step C: Process Win(d) -> decrement remQuiet of predecessors; check forward when remQuiet hits 0!
		winCur := winFrontiers[d]
		winFrontiers[d] = nil
		if len(winCur) > 0 && d < tb6MaxDtmBucket {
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
						ub, ok := cs.DecodeIndex(uIdx, g)
						if !ok {
							continue
						}
						pCnt := 0
						cs.forEachQuietPredecessor(&ub, g, func(pIdx uint32) {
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
						if rq == 0 && entries[pIdx] == tb6DrawOrUnknown {
							zeroCands = append(zeroCands, pIdx)
						}
					}
				}
				workerDecs[w] = nil
			}

			if len(zeroCands) > 0 {
				workerLosses := make([][]lossHit6, workers)
				type rqFix6 struct {
					idx uint32
					rem uint8
				}
				workerFixes := make([][]rqFix6, workers)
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
						var uniqNonWin [160]uint32
						for _, pIdx := range zeroCands[s:e] {
							pb, ok := cs.DecodeIndex(pIdx, g)
							if !ok {
								continue
							}
							GenerateLegalMoves(&pb, g, &v, &moves)
							nonWinCnt := 0
							maxChildDtm := 0
							hasLowerNonWin := false
							for i := 0; i < moves.Len; i++ {
								mv := moves.Moves[i]
								next := MakeMove(&pb, mv, g, &v)
								if mv.IsCapture() {
									next.EpSq = NoSq
									ce, found := lowerTB.Probe(&next)
									if !found || ce.Wdl != TbWin {
										hasLowerNonWin = true
										break
									}
									if int(ce.Dtm) > maxChildDtm {
										maxChildDtm = int(ce.Dtm)
									}
								} else {
									cIdx := cs.resolveSameChild(&next)
									ce := entries[cIdx]
									if !tb6IsWin(ce) {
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
									} else if cd := int(tb6DecodeWinDtm(ce)); cd > maxChildDtm {
										maxChildDtm = cd
									}
								}
							}
							if hasLowerNonWin {
								workerFixes[wid] = append(workerFixes[wid], rqFix6{idx: pIdx, rem: 255})
							} else if nonWinCnt > 0 {
								workerFixes[wid] = append(workerFixes[wid], rqFix6{idx: pIdx, rem: uint8(nonWinCnt)})
							} else {
								ld := maxChildDtm + 1
								if ld > 250 {
									ld = 250
								}
								workerLosses[wid] = append(workerLosses[wid], lossHit6{idx: pIdx, dtm: ld})
							}
						}
					}(w, lo, hi)
				}
				wg.Wait()

				for w := 0; w < workers; w++ {
					for _, fx := range workerFixes[w] {
						if entries[fx.idx] == tb6DrawOrUnknown {
							remQuiet[fx.idx] = fx.rem
						}
					}
					for _, hit := range workerLosses[w] {
						if entries[hit.idx] == tb6DrawOrUnknown {
							entries[hit.idx] = tb6EncodeLoss(hit.dtm)
							remQuiet[hit.idx] = 255
							lossFrontiers[hit.dtm] = append(lossFrontiers[hit.dtm], hit.idx)
						}
					}
					workerFixes[w] = nil
					workerLosses[w] = nil
				}
			}
		}

		if verbose && d > 0 && d%20 == 0 && d < tb6MaxDtmBucket && (len(winFrontiers[d+1]) > 0 || len(lossFrontiers[d+1]) > 0) {
			fmt.Printf("  [TB6 %s] ply=%d (%.1fs) next_win=%d next_loss=%d\n",
				sig.Name(), d, time.Since(t0).Seconds(), len(winFrontiers[d+1]), len(lossFrontiers[d+1]))
		}
	}

	// Immediately release `remQuiet` RAM BEFORE stats scan, verification, and saving!
	remQuiet = nil
	runtime.GC()

	// Parallel stats aggregation across all legal positions
	var winTot, lossTot, drawTot atomic.Uint64
	type maxInfo6 struct {
		dtm uint8
		idx uint32
	}
	wMax := make([]maxInfo6, workers)
	for w := 0; w < workers; w++ {
		start := uint64(w) * chunk
		end := start + chunk
		if end > totalNodes {
			end = totalNodes
		}
		if start >= end {
			continue
		}
		wg.Add(1)
		go func(wid int, lo, hi uint64) {
			defer wg.Done()
			var lw, ll, ld uint64
			var bestDtm uint8
			var bestIdx uint32
			for idx := lo; idx < hi; idx++ {
				if _, ok := cs.DecodeIndex(uint32(idx), g); !ok {
					continue
				}
				e := entries[idx]
				if tb6IsWin(e) {
					lw++
					if dm := tb6DecodeWinDtm(e); dm > bestDtm {
						bestDtm = dm
						bestIdx = uint32(idx)
					}
				} else if tb6IsLoss(e) {
					ll++
					if dm := tb6DecodeLossDtm(e); dm > bestDtm {
						bestDtm = dm
						bestIdx = uint32(idx)
					}
				} else {
					ld++
				}
			}
			winTot.Add(lw)
			lossTot.Add(ll)
			drawTot.Add(ld)
			wMax[wid] = maxInfo6{dtm: bestDtm, idx: bestIdx}
		}(w, start, end)
	}
	wg.Wait()

	var gMaxDtm uint8
	var gMaxIdx uint32
	for _, mi := range wMax {
		if mi.dtm > gMaxDtm {
			gMaxDtm = mi.dtm
			gMaxIdx = mi.idx
		}
	}

	cs.Entries = entries
	cs.LegalCount = totalLegal.Load()
	cs.WinCount = winTot.Load()
	cs.LossCount = lossTot.Load()
	cs.DrawCount = drawTot.Load()
	cs.MaxDtm = gMaxDtm
	if gMaxDtm > 0 {
		if mb, ok := cs.DecodeIndex(gMaxIdx, g); ok {
			cs.MaxDtmFEN = mb.ToFEN(g, false)
		}
	}

	if verbose {
		fmt.Printf("[TB6 %s] Retrograde finished in %.2fs: legal=%d W=%d L=%d D=%d maxDTM=%d plies (%d moves)\n",
			sig.Name(), time.Since(t0).Seconds(), cs.LegalCount, cs.WinCount, cs.LossCount, cs.DrawCount,
			cs.MaxDtm, (int(cs.MaxDtm)+1)/2)
		if cs.MaxDtmFEN != "" {
			fmt.Printf("  maxDTM pos: %s\n", cs.MaxDtmFEN)
		}
	}

	if verify {
		tv := time.Now()
		if err := VerifyCompactSlice6(cs, lowerTB); err != nil {
			return nil, err
		}
		if verbose {
			fmt.Printf("[TB6 %s] 100%% EXHAUSTIVE %d-CORE SELF-VERIFICATION PASSED in %.2fs!\n",
				sig.Name(), workers, time.Since(tv).Seconds())
		}
	}

	return cs, nil
}

// VerifyCompactSlice6 independently checks EVERY SINGLE LEGAL POSITION in the 6-piece slice
// via forward legal move generation against exact Bellman-minimax optimality!
func VerifyCompactSlice6(cs *CompactSlice6, lowerTB *Tablebase8x8) error {
	v, _ := FindVariant("standard8x8")
	v.AllowCastling = false
	v.AllowDoublePawnPush = false
	g := NewGeometry(8, 8)
	workers := runtime.NumCPU()
	if workers < 1 {
		workers = 1
	}

	var firstErr atomic.Value
	var wg sync.WaitGroup
	chunk := (cs.TableSize + uint64(workers) - 1) / uint64(workers)

	for w := 0; w < workers; w++ {
		lo := uint64(w) * chunk
		hi := lo + chunk
		if hi > cs.TableSize {
			hi = cs.TableSize
		}
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(s, e uint64) {
			defer wg.Done()
			var moves MoveList
			for idx := s; idx < e; idx++ {
				if firstErr.Load() != nil {
					return
				}
				b, ok := cs.DecodeIndex(uint32(idx), g)
				if !ok {
					continue
				}
				raw := cs.Entries[idx]
				if raw == tb6WinCand {
					firstErr.Store(fmt.Errorf("TB6 verify: lingering tb6WinCand at %s", b.ToFEN(g, false)))
					return
				}
				entry := tb6DecodeEntry(raw)
				GenerateLegalMoves(&b, g, &v, &moves)
				if moves.Len == 0 {
					if b.InCheck(b.Side, g) {
						if entry.Wdl != TbLoss || entry.Dtm != 0 {
							firstErr.Store(fmt.Errorf("TB6 verify: checkmate mismatch %v at %s", entry, b.ToFEN(g, false)))
							return
						}
					} else if entry.Wdl != TbDraw {
						firstErr.Store(fmt.Errorf("TB6 verify: stalemate mismatch %v at %s", entry, b.ToFEN(g, false)))
						return
					}
					continue
				}

				minLoss := 1000
				maxWin := -1
				hasDraw := false
				for i := 0; i < moves.Len; i++ {
					mv := moves.Moves[i]
					next := MakeMove(&b, mv, g, &v)
					var ce TbEntry
					if !mv.IsCapture() {
						ce = cs.Probe(&next)
					} else {
						next.EpSq = NoSq
						var found bool
						ce, found = lowerTB.Probe(&next)
						if !found {
							firstErr.Store(fmt.Errorf("TB6 verify: missing lower TB for %s", next.ToFEN(g, false)))
							return
						}
					}
					switch ce.Wdl {
					case TbLoss:
						if int(ce.Dtm) < minLoss {
							minLoss = int(ce.Dtm)
						}
					case TbDraw:
						hasDraw = true
					case TbWin:
						if int(ce.Dtm) > maxWin {
							maxWin = int(ce.Dtm)
						}
					default:
						firstErr.Store(fmt.Errorf("TB6 verify: unknown child at %s", next.ToFEN(g, false)))
						return
					}
				}

				switch entry.Wdl {
				case TbWin:
					if minLoss == 1000 {
						firstErr.Store(fmt.Errorf("TB6 verify: Win without Loss child at %s", b.ToFEN(g, false)))
						return
					}
					exp := minLoss + 1
					if exp > 253 {
						exp = 253
					}
					if int(entry.Dtm) != exp {
						firstErr.Store(fmt.Errorf("TB6 verify: Win DTM %d != %d at %s", entry.Dtm, exp, b.ToFEN(g, false)))
						return
					}
				case TbLoss:
					if minLoss < 1000 || hasDraw {
						firstErr.Store(fmt.Errorf("TB6 verify: Loss has non-Win child at %s", b.ToFEN(g, false)))
						return
					}
					exp := maxWin + 1
					if exp > 250 {
						exp = 250
					}
					if int(entry.Dtm) != exp {
						firstErr.Store(fmt.Errorf("TB6 verify: Loss DTM %d != %d at %s", entry.Dtm, exp, b.ToFEN(g, false)))
						return
					}
				case TbDraw:
					if minLoss < 1000 || !hasDraw {
						firstErr.Store(fmt.Errorf("TB6 verify: Draw minimax violated at %s", b.ToFEN(g, false)))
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

func (tb *Tablebase8x8) compactSlice6Path(sig MaterialSig) string {
	return filepath.Join(tb.Dir, sig.Name()+".tb6.gz")
}

func (tb *Tablebase8x8) SaveCompactSlice6(cs *CompactSlice6) error {
	if tb.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(tb.Dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(tb.compactSlice6Path(cs.Sig))
	if err != nil {
		return err
	}
	defer f.Close()

	gw, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		return err
	}
	hdr := make([]byte, 56)
	copy(hdr[0:8], "TB6C0001")
	copy(hdr[8:18], cs.Sig[:])
	if cs.Symmetric {
		hdr[18] = 1
	}
	hdr[19] = cs.MaxDtm
	binary.LittleEndian.PutUint64(hdr[20:28], cs.LegalCount)
	binary.LittleEndian.PutUint64(hdr[28:36], cs.WinCount)
	binary.LittleEndian.PutUint64(hdr[36:44], cs.LossCount)
	binary.LittleEndian.PutUint64(hdr[44:52], cs.DrawCount)
	binary.LittleEndian.PutUint32(hdr[52:56], uint32(cs.TableSize))
	if _, err := gw.Write(hdr); err != nil {
		return err
	}

	const chunkSz = 4 * 1024 * 1024
	for pos := uint64(0); pos < cs.TableSize; pos += chunkSz {
		end := pos + chunkSz
		if end > cs.TableSize {
			end = cs.TableSize
		}
		if _, err := gw.Write(cs.Entries[pos:end]); err != nil {
			return err
		}
	}
	return gw.Close()
}

func (tb *Tablebase8x8) LoadCompactSlice6(sig MaterialSig) (*CompactSlice6, bool) {
	if tb.Dir == "" {
		return nil, false
	}
	f, err := os.Open(tb.compactSlice6Path(sig))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, false
	}
	defer gr.Close()

	hdr := make([]byte, 56)
	if _, err := io.ReadFull(gr, hdr); err != nil || string(hdr[0:8]) != "TB6C0001" {
		return nil, false
	}
	cs, err := newCompactSlice6Layout(sig)
	if err != nil {
		return nil, false
	}
	cs.MaxDtm = hdr[19]
	cs.LegalCount = binary.LittleEndian.Uint64(hdr[20:28])
	cs.WinCount = binary.LittleEndian.Uint64(hdr[28:36])
	cs.LossCount = binary.LittleEndian.Uint64(hdr[36:44])
	cs.DrawCount = binary.LittleEndian.Uint64(hdr[44:52])
	ts := uint64(binary.LittleEndian.Uint32(hdr[52:56]))
	if ts != cs.TableSize {
		return nil, false
	}

	entries := make([]uint8, cs.TableSize)
	const chunkSz = 4 * 1024 * 1024
	for pos := uint64(0); pos < cs.TableSize; pos += chunkSz {
		end := pos + chunkSz
		if end > cs.TableSize {
			end = cs.TableSize
		}
		if _, err := io.ReadFull(gr, entries[pos:end]); err != nil {
			return nil, false
		}
	}
	cs.Entries = entries
	return cs, true
}
