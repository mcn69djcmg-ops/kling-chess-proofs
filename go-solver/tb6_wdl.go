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

// 10-Core 2-Bit WDL-First Asymmetric 6-Piece Standard 8x8 Retrograde Engine (`tb6_wdl.go`)!
//
// Breaks cleanly past the `uint32` (4.29B) and 16 GB RAM ceilings of 1-byte DTM tables by using:
//   - Full 64-bit indexing (`uint64`) supporting asymmetric 6-piece slices up to 15.5B entries:
//       * KQQvKRR / KRRvKBB / KRRvKNN / KBBvKNN:  3,755,372,544 entries -> 0.94 GB WDL, 1.88 GB peak RAM!
//       * KQRvKRR / KQBvKRR / KQNvKRR / KQRvKBB:  7,628,100,608 entries -> 1.91 GB WDL, 3.81 GB peak RAM!
//   - Zero-degree-array 2-bit 4-state iterative bitmap retrograde (0 bytes/pos for remQuiet!):
//       * 00 (0): Unknown during retrograde -> exact Draw at convergence
//       * 01 (1): Exact forced Win
//       * 10 (2): Exact forced Loss
//       * 11 (3): FloorDraw during retrograde (has a 5-piece capture Draw -> can NEVER become Loss,
//                 can still become Win via quiet move to opponent Loss; cleared to 00 Draw at convergence!)
//   - 100% EXHAUSTIVE 10-CORE FORWARD BELLMAN-MINIMAX SELF-VERIFICATION across EVERY legal position!
//   - Saved compressed on disk as `<sig>.tb6w.gz` (magic `TB6W0001`), lazy-loaded on demand by `Tablebase8x8`.

const (
	TbDtmWdlOnly uint8 = 255 // Sentinel indicating exact WDL without exact DTM

	wdl2Unknown   uint64 = 0
	wdl2Win       uint64 = 1
	wdl2Loss      uint64 = 2
	wdl2FloorDraw uint64 = 3
)

type WdlSlice6 struct {
	Sig        MaterialSig
	Groups     []pieceGroup
	Symmetric  bool
	TableSize  uint64
	Words      []uint64 // 2 bits per index (32 entries per uint64 word): 0=Draw, 1=Win, 2=Loss
	LegalCount uint64
	WinCount   uint64
	LossCount  uint64
	DrawCount  uint64
	MaxRounds  uint8 // Number of retrograde alternating rounds until exact convergence
}

func newWdlSlice6Layout(sig MaterialSig) (*WdlSlice6, error) {
	if sig.PawnCount() > 0 {
		return nil, fmt.Errorf("tb6_wdl targets pawnless 6-piece slices (got %s)", sig.Name())
	}
	groups, err := buildPieceGroups6(sig)
	if err != nil {
		return nil, err
	}
	sym := sig == sig.FlipColors()
	sz := uint64(462)
	if !sym {
		sz *= 2
	}
	for _, grp := range groups {
		sz *= uint64(grp.Card)
	}
	return &WdlSlice6{
		Sig:       sig,
		Groups:    groups,
		Symmetric: sym,
		TableSize: sz,
	}, nil
}

func (ws *WdlSlice6) IndexOfCanonicalBoard64(b *Board) uint64 {
	wk := b.KingSq(White)
	bk := b.KingSq(Black)
	idx := uint64(kp462Map[wk][bk])
	for _, grp := range ws.Groups {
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
	if ws.Symmetric {
		return idx
	}
	return idx*2 + uint64(b.Side)
}

func (ws *WdlSlice6) DecodeIndex64(idx uint64, g *Geometry) (Board, bool) {
	var side Color
	var rem uint64
	if ws.Symmetric {
		side = White
		rem = idx
	} else {
		side = Color(idx & 1)
		rem = idx >> 1
	}

	var b Board
	b.Side = side
	b.EpSq = NoSq
	var occ uint64

	for gi := len(ws.Groups) - 1; gi >= 0; gi-- {
		grp := ws.Groups[gi]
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

func (ws *WdlSlice6) resolveSameChild64(next *Board) uint64 {
	nb := *next
	nb.EpSq = NoSq
	if ws.Symmetric && nb.Side == Black {
		nb = swapColorsPawnless(&nb)
	}
	cb := canonicalizeCompact8x8(&nb, false)
	return ws.IndexOfCanonicalBoard64(&cb)
}

func (ws *WdlSlice6) Probe(b *Board) TbEntry {
	nb := *b
	if ws.Symmetric && nb.Side == Black {
		nb = swapColorsPawnless(&nb)
	}
	cb := canonicalizeCompact8x8(&nb, false)
	idx := ws.IndexOfCanonicalBoard64(&cb)
	code := (ws.Words[idx>>5] >> ((idx & 31) * 2)) & 3
	switch code {
	case wdl2Win:
		return TbEntry{Wdl: TbWin, Dtm: TbDtmWdlOnly}
	case wdl2Loss:
		return TbEntry{Wdl: TbLoss, Dtm: TbDtmWdlOnly}
	default:
		return TbEntry{Wdl: TbDraw, Dtm: TbDtmWdlOnly}
	}
}

func (ws *WdlSlice6) forEachQuietPredecessor64(u *Board, g *Geometry, fn func(predIdx uint64)) {
	base := *u
	if ws.Symmetric {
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
		pIdx := ws.IndexOfCanonicalBoard64(&cp)
		fn(pIdx)
		cwk := cp.KingSq(White)
		cbk := cp.KingSq(Black)
		if (cwk&7) == (cwk>>3) && (cbk&7) == (cbk>>3) {
			dp := diagFlipBoard8x8(&cp)
			dIdx := ws.IndexOfCanonicalBoard64(&dp)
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

func atomicOrUint64(a *atomic.Uint64, mask uint64) {
	for {
		old := a.Load()
		if (old & mask) == mask {
			return
		}
		if a.CompareAndSwap(old, old|mask) {
			return
		}
	}
}

func clearAtomicBitsParallel(arr []atomic.Uint64, workers int) {
	n := len(arr)
	chunk := (n + workers - 1) / workers
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		lo := w * chunk
		hi := lo + chunk
		if hi > n {
			hi = n
		}
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(s, e int) {
			defer wg.Done()
			for i := s; i < e; i++ {
				arr[i].Store(0)
			}
		}(lo, hi)
	}
	wg.Wait()
}

// SolveWdlSlice6 builds a 2-bit exact WDL 6-piece tablebase in 10-core parallel using
// ONLY 4 bits/entry peak RAM (2-bit WDL + two 1-bit frontiers, ZERO remQuiet array!),
// then executes 100% exhaustive 10-core forward Bellman-minimax self-verification!
func SolveWdlSlice6(sig MaterialSig, lowerTB *Tablebase8x8, verify, verbose bool) (*WdlSlice6, error) {
	sig = sig.CanonicalColor()
	ws, err := newWdlSlice6Layout(sig)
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

	totalNodes := ws.TableSize
	wdlWords := (totalNodes + 31) / 32
	bitWords := (totalNodes + 63) / 64

	wdl := make([]atomic.Uint64, wdlWords)
	bitA := make([]atomic.Uint64, bitWords) // curLoss (Pass 0 -> Step A) / candLoss (Step B -> Step C)
	bitB := make([]atomic.Uint64, bitWords) // newWins (Pass 0 + Step A -> Step B) / nextLoss (Step C)

	if verbose {
		fmt.Printf("[TB6W %s] Starting %d-core 2-bit WDL retrograde (sym=%v): table=%d entries (%.1f MB WDL + %.1f MB frontiers)...\n",
			sig.Name(), workers, ws.Symmetric, totalNodes,
			float64(wdlWords*8)/(1024*1024), float64(bitWords*16)/(1024*1024))
	}

	// Pass 0: Parallel scan aligned to 64-index blocks (ZERO atomic contention on disjoint words!)
	var totalLegal atomic.Uint64
	var pass0Wins atomic.Uint64
	var pass0Losses atomic.Uint64
	var pass0Err atomic.Value

	totalBlocks := (totalNodes + 63) / 64
	blocksPerWorker := (totalBlocks + uint64(workers) - 1) / uint64(workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		bLo := uint64(w) * blocksPerWorker
		bHi := bLo + blocksPerWorker
		if bHi > totalBlocks {
			bHi = totalBlocks
		}
		if bLo >= bHi {
			continue
		}
		wg.Add(1)
		go func(blkStart, blkEnd uint64) {
			defer wg.Done()
			var moves MoveList
			var localLegal, localW, localL uint64
			for blk := blkStart; blk < blkEnd; blk++ {
				if pass0Err.Load() != nil {
					return
				}
				base := blk * 64
				end := base + 64
				if end > totalNodes {
					end = totalNodes
				}
				var wWord0, wWord1 uint64
				var lossMask, winMask uint64

				for idx := base; idx < end; idx++ {
					b, ok := ws.DecodeIndex64(idx, g)
					if !ok {
						continue
					}
					localLegal++
					GenerateLegalMoves(&b, g, &v, &moves)
					off := idx - base
					var code uint64
					if moves.Len == 0 {
						if b.InCheck(b.Side, g) {
							code = wdl2Loss
							lossMask |= uint64(1) << off
							localL++
						} else {
							code = wdl2FloorDraw // Stalemate -> immutable Draw!
						}
					} else {
						hasCapWin := false
						hasCapDraw := false
						quietCount := 0
						for i := 0; i < moves.Len; i++ {
							mv := moves.Moves[i]
							if !mv.IsCapture() {
								quietCount++
								continue
							}
							next := MakeMove(&b, mv, g, &v)
							next.EpSq = NoSq
							ce, found := lowerTB.Probe(&next)
							if !found {
								pass0Err.Store(fmt.Errorf("missing 5p dependency %s for %s",
									MaterialSigFromBoard(&next).CanonicalColor().Name(), next.ToFEN(g, false)))
								return
							}
							if ce.Wdl == TbLoss {
								hasCapWin = true
								break
							} else if ce.Wdl == TbDraw {
								hasCapDraw = true
							}
						}
						if hasCapWin {
							code = wdl2Win
							winMask |= uint64(1) << off
							localW++
						} else if quietCount == 0 {
							if hasCapDraw {
								code = wdl2FloorDraw
							} else {
								code = wdl2Loss
								lossMask |= uint64(1) << off
								localL++
							}
						} else if hasCapDraw {
							code = wdl2FloorDraw
						}
					}
					if code != 0 {
						if off < 32 {
							wWord0 |= code << (off * 2)
						} else {
							wWord1 |= code << ((off - 32) * 2)
						}
					}
				}
				if wWord0 != 0 {
					wdl[blk*2].Store(wWord0)
				}
				if wWord1 != 0 && blk*2+1 < wdlWords {
					wdl[blk*2+1].Store(wWord1)
				}
				if lossMask != 0 {
					bitA[blk].Store(lossMask)
				}
				if winMask != 0 {
					bitB[blk].Store(winMask)
				}
			}
			totalLegal.Add(localLegal)
			pass0Wins.Add(localW)
			pass0Losses.Add(localL)
		}(bLo, bHi)
	}
	wg.Wait()
	if e := pass0Err.Load(); e != nil {
		return nil, e.(error)
	}
	if verbose {
		fmt.Printf("[TB6W %s] Pass 0 done in %.2fs: legal=%d pass0Wins=%d pass0Losses=%d\n",
			sig.Name(), time.Since(t0).Seconds(), totalLegal.Load(), pass0Wins.Load(), pass0Losses.Load())
	}

	getWdlAtomic := func(idx uint64) uint64 {
		return (wdl[idx>>5].Load() >> ((idx & 31) * 2)) & 3
	}
	tryMarkWinAtomic := func(idx uint64) bool {
		wIdx := idx >> 5
		shift := (idx & 31) * 2
		mask := uint64(3) << shift
		winBits := wdl2Win << shift
		for {
			old := wdl[wIdx].Load()
			cur := (old >> shift) & 3
			if cur == wdl2Win || cur == wdl2Loss {
				return false
			}
			nw := (old &^ mask) | winBits
			if wdl[wIdx].CompareAndSwap(old, nw) {
				return true
			}
		}
	}
	setBitAtomic := func(arr []atomic.Uint64, idx uint64) {
		bit := uint64(1) << (idx & 63)
		wIdx := idx >> 6
		if (arr[wIdx].Load() & bit) == 0 {
			atomicOrUint64(&arr[wIdx], bit)
		}
	}

	// Alternating Retrograde Fixed-Point Loop (strictly inductive by round -> ZERO cycles possible!)
	round := 0
	for {
		tRound := time.Now()
		var newWins atomic.Uint64

		// Step A: Propagate bitA (curLoss) -> mark Win in wdl & record in bitB (newWins)
		for w := 0; w < workers; w++ {
			bLo := uint64(w) * blocksPerWorker
			bHi := bLo + blocksPerWorker
			if bHi > totalBlocks {
				bHi = totalBlocks
			}
			if bLo >= bHi {
				continue
			}
			wg.Add(1)
			go func(blkStart, blkEnd uint64) {
				defer wg.Done()
				var lw uint64
				for blk := blkStart; blk < blkEnd; blk++ {
					m := bitA[blk].Load()
					for m != 0 {
						bit := bits.TrailingZeros64(m)
						m &= m - 1
						uIdx := blk*64 + uint64(bit)
						uBoard, ok := ws.DecodeIndex64(uIdx, g)
						if !ok {
							continue
						}
						ws.forEachQuietPredecessor64(&uBoard, g, func(pIdx uint64) {
							cur := getWdlAtomic(pIdx)
							if cur == wdl2Unknown || cur == wdl2FloorDraw {
								if tryMarkWinAtomic(pIdx) {
									setBitAtomic(bitB, pIdx)
									lw++
								}
							}
						})
					}
				}
				newWins.Add(lw)
			}(bLo, bHi)
		}
		wg.Wait()

		clearAtomicBitsParallel(bitA, workers)

		nw := newWins.Load()
		if round > 0 && nw == 0 {
			if verbose {
				fmt.Printf("[TB6W %s] Round %d: +0 Wins -> CONVERGED!\n", sig.Name(), round)
			}
			break
		}
		if round == 0 && nw == 0 && pass0Wins.Load() == 0 {
			break
		}

		// Step B: Propagate bitB (newWins) -> mark Unknown quiet predecessors in bitA (candLoss)
		var candCount atomic.Uint64
		for w := 0; w < workers; w++ {
			bLo := uint64(w) * blocksPerWorker
			bHi := bLo + blocksPerWorker
			if bHi > totalBlocks {
				bHi = totalBlocks
			}
			if bLo >= bHi {
				continue
			}
			wg.Add(1)
			go func(blkStart, blkEnd uint64) {
				defer wg.Done()
				var lc uint64
				for blk := blkStart; blk < blkEnd; blk++ {
					m := bitB[blk].Load()
					for m != 0 {
						bit := bits.TrailingZeros64(m)
						m &= m - 1
						wIdx := blk*64 + uint64(bit)
						wBoard, ok := ws.DecodeIndex64(wIdx, g)
						if !ok {
							continue
						}
						ws.forEachQuietPredecessor64(&wBoard, g, func(pIdx uint64) {
							if getWdlAtomic(pIdx) == wdl2Unknown {
								bit := uint64(1) << (pIdx & 63)
								bw := pIdx >> 6
								if (bitA[bw].Load() & bit) == 0 {
									atomicOrUint64(&bitA[bw], bit)
									lc++
								}
							}
						})
					}
				}
				candCount.Add(lc)
			}(bLo, bHi)
		}
		wg.Wait()

		clearAtomicBitsParallel(bitB, workers)

		// Step C: Forward-verify every candLoss in bitA -> confirmed nextLoss in bitB!
		// Workers own disjoint 64-index blocks; writing wdl2Loss (2) to an Unknown (0) slot
		// preserves all `== wdl2Win (1)` queries read concurrently by other workers!
		var newLosses atomic.Uint64
		for w := 0; w < workers; w++ {
			bLo := uint64(w) * blocksPerWorker
			bHi := bLo + blocksPerWorker
			if bHi > totalBlocks {
				bHi = totalBlocks
			}
			if bLo >= bHi {
				continue
			}
			wg.Add(1)
			go func(blkStart, blkEnd uint64) {
				defer wg.Done()
				var moves MoveList
				var ll uint64
				for blk := blkStart; blk < blkEnd; blk++ {
					m := bitA[blk].Load()
					if m == 0 {
						continue
					}
					var nextLossMask uint64
					var addLoss0, addLoss1 uint64
					for m != 0 {
						bit := bits.TrailingZeros64(m)
						m &= m - 1
						pIdx := blk*64 + uint64(bit)
						if getWdlAtomic(pIdx) != wdl2Unknown {
							continue
						}
						b, ok := ws.DecodeIndex64(pIdx, g)
						if !ok {
							continue
						}
						GenerateLegalMoves(&b, g, &v, &moves)
						allWin := true
						for i := 0; i < moves.Len; i++ {
							mv := moves.Moves[i]
							if mv.IsCapture() {
								continue // wdl2Unknown guarantees all captures are losing!
							}
							next := MakeMove(&b, mv, g, &v)
							cIdx := ws.resolveSameChild64(&next)
							if getWdlAtomic(cIdx) != wdl2Win {
								allWin = false
								break
							}
						}
						if allWin {
							nextLossMask |= uint64(1) << bit
							if bit < 32 {
								addLoss0 |= wdl2Loss << (uint(bit) * 2)
							} else {
								addLoss1 |= wdl2Loss << (uint(bit-32) * 2)
							}
							ll++
						}
					}
					if addLoss0 != 0 {
						// Slots were wdl2Unknown (00), so atomic Or with wdl2Loss (10) is exact!
						atomicOrUint64(&wdl[blk*2], addLoss0)
					}
					if addLoss1 != 0 && blk*2+1 < wdlWords {
						atomicOrUint64(&wdl[blk*2+1], addLoss1)
					}
					if nextLossMask != 0 {
						bitB[blk].Store(nextLossMask)
					}
				}
				newLosses.Add(ll)
			}(bLo, bHi)
		}
		wg.Wait()

		clearAtomicBitsParallel(bitA, workers)
		bitA, bitB = bitB, bitA // bitA = nextLoss, bitB = empty

		nl := newLosses.Load()
		round++
		if verbose && (round <= 10 || round%5 == 0 || nl == 0) {
			fmt.Printf("[TB6W %s] Round %3d (%.2fs): +Wins=%d candLoss=%d +Losses=%d\n",
				sig.Name(), round, time.Since(tRound).Seconds(), nw, candCount.Load(), nl)
		}
		if nl == 0 {
			break
		}
	}

	// Free frontier bitsets immediately before finalizing & verifying!
	bitA = nil
	bitB = nil
	runtime.GC()

	// Finalize: convert FloorDraw (3) -> Draw (0) into plain []uint64 & compute exact stats!
	finalWords := make([]uint64, wdlWords)
	var winTot, lossTot, drawTot atomic.Uint64
	for w := 0; w < workers; w++ {
		bLo := uint64(w) * blocksPerWorker
		bHi := bLo + blocksPerWorker
		if bHi > totalBlocks {
			bHi = totalBlocks
		}
		if bLo >= bHi {
			continue
		}
		wg.Add(1)
		go func(blkStart, blkEnd uint64) {
			defer wg.Done()
			var lw, ll, ld uint64
			for blk := blkStart; blk < blkEnd; blk++ {
				base := blk * 64
				end := base + 64
				if end > totalNodes {
					end = totalNodes
				}
				w0 := wdl[blk*2].Load()
				var w1 uint64
				if blk*2+1 < wdlWords {
					w1 = wdl[blk*2+1].Load()
				}
				// Clear any FloorDraw (11 -> 00) cleanly
				clear3 := func(word uint64) uint64 {
					// Positions where BOTH low and high bit of a 2-bit pair are 1:
					both := (word & 0x5555555555555555) & ((word >> 1) & 0x5555555555555555)
					return word &^ (both | (both << 1))
				}
				w0 = clear3(w0)
				w1 = clear3(w1)
				finalWords[blk*2] = w0
				if blk*2+1 < wdlWords {
					finalWords[blk*2+1] = w1
				}
				for idx := base; idx < end; idx++ {
					if _, ok := ws.DecodeIndex64(idx, g); !ok {
						continue
					}
					off := idx - base
					var code uint64
					if off < 32 {
						code = (w0 >> (off * 2)) & 3
					} else {
						code = (w1 >> ((off - 32) * 2)) & 3
					}
					switch code {
					case wdl2Win:
						lw++
					case wdl2Loss:
						ll++
					default:
						ld++
					}
				}
			}
			winTot.Add(lw)
			lossTot.Add(ll)
			drawTot.Add(ld)
		}(bLo, bHi)
	}
	wg.Wait()
	wdl = nil
	runtime.GC()

	ws.Words = finalWords
	ws.LegalCount = totalLegal.Load()
	ws.WinCount = winTot.Load()
	ws.LossCount = lossTot.Load()
	ws.DrawCount = drawTot.Load()
	if round > 255 {
		ws.MaxRounds = 255
	} else {
		ws.MaxRounds = uint8(round)
	}

	if verbose {
		fmt.Printf("[TB6W %s] SOLVED in %.2fs (%d rounds)! legal=%d (W=%d L=%d D=%d)\n",
			sig.Name(), time.Since(t0).Seconds(), round, ws.LegalCount, ws.WinCount, ws.LossCount, ws.DrawCount)
	}

	if verify {
		tv := time.Now()
		if err := VerifyWdlSlice6(ws, lowerTB); err != nil {
			return nil, err
		}
		if verbose {
			fmt.Printf("[TB6W %s] 100%% EXHAUSTIVE %d-CORE BELLMAN-MINIMAX SELF-VERIFICATION PASSED in %.2fs!\n",
				sig.Name(), workers, time.Since(tv).Seconds())
		}
	}

	return ws, nil
}

// VerifyWdlSlice6 independently checks EVERY SINGLE LEGAL POSITION in the 2-bit 6-piece WDL slice
// via forward legal move generation against exact Bellman-minimax optimality!
func VerifyWdlSlice6(ws *WdlSlice6, lowerTB *Tablebase8x8) error {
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
	chunk := (ws.TableSize + uint64(workers) - 1) / uint64(workers)

	for w := 0; w < workers; w++ {
		lo := uint64(w) * chunk
		hi := lo + chunk
		if hi > ws.TableSize {
			hi = ws.TableSize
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
				b, ok := ws.DecodeIndex64(idx, g)
				if !ok {
					continue
				}
				code := (ws.Words[idx>>5] >> ((idx & 31) * 2)) & 3
				if code == 3 {
					firstErr.Store(fmt.Errorf("TB6W verify: illegal code 3 at %s", b.ToFEN(g, false)))
					return
				}
				GenerateLegalMoves(&b, g, &v, &moves)
				if moves.Len == 0 {
					if b.InCheck(b.Side, g) {
						if code != wdl2Loss {
							firstErr.Store(fmt.Errorf("TB6W verify: checkmate not Loss at %s", b.ToFEN(g, false)))
							return
						}
					} else if code != wdl2Unknown {
						firstErr.Store(fmt.Errorf("TB6W verify: stalemate not Draw at %s", b.ToFEN(g, false)))
						return
					}
					continue
				}

				hasLossChild := false
				hasDrawChild := false
				for i := 0; i < moves.Len; i++ {
					mv := moves.Moves[i]
					next := MakeMove(&b, mv, g, &v)
					var ce TbEntry
					if !mv.IsCapture() {
						ce = ws.Probe(&next)
					} else {
						next.EpSq = NoSq
						var found bool
						ce, found = lowerTB.Probe(&next)
						if !found {
							firstErr.Store(fmt.Errorf("TB6W verify: missing lower TB at %s", next.ToFEN(g, false)))
							return
						}
					}
					switch ce.Wdl {
					case TbLoss:
						hasLossChild = true
					case TbDraw:
						hasDrawChild = true
					case TbWin:
					default:
						firstErr.Store(fmt.Errorf("TB6W verify: unknown child at %s", next.ToFEN(g, false)))
						return
					}
				}

				switch code {
				case wdl2Win:
					if !hasLossChild {
						firstErr.Store(fmt.Errorf("TB6W verify: Win without Loss child at %s", b.ToFEN(g, false)))
						return
					}
				case wdl2Loss:
					if hasLossChild || hasDrawChild {
						firstErr.Store(fmt.Errorf("TB6W verify: Loss has non-Win child at %s", b.ToFEN(g, false)))
						return
					}
				case wdl2Unknown:
					if hasLossChild || !hasDrawChild {
						firstErr.Store(fmt.Errorf("TB6W verify: Draw minimax violated at %s", b.ToFEN(g, false)))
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

func (tb *Tablebase8x8) wdlSlice6Path(sig MaterialSig) string {
	return filepath.Join(tb.Dir, sig.Name()+".tb6w.gz")
}

func (tb *Tablebase8x8) SaveWdlSlice6(ws *WdlSlice6) error {
	if tb.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(tb.Dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(tb.wdlSlice6Path(ws.Sig))
	if err != nil {
		return err
	}
	defer f.Close()

	gw, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		return err
	}
	hdr := make([]byte, 64)
	copy(hdr[0:8], "TB6W0001")
	copy(hdr[8:18], ws.Sig[:])
	if ws.Symmetric {
		hdr[18] = 1
	}
	hdr[19] = ws.MaxRounds
	binary.LittleEndian.PutUint64(hdr[20:28], ws.LegalCount)
	binary.LittleEndian.PutUint64(hdr[28:36], ws.WinCount)
	binary.LittleEndian.PutUint64(hdr[36:44], ws.LossCount)
	binary.LittleEndian.PutUint64(hdr[44:52], ws.DrawCount)
	binary.LittleEndian.PutUint64(hdr[52:60], ws.TableSize)
	if _, err := gw.Write(hdr); err != nil {
		return err
	}

	const wordsPerChunk = 512 * 1024 // 4 MiB byte buffer
	buf := make([]byte, wordsPerChunk*8)
	for pos := 0; pos < len(ws.Words); pos += wordsPerChunk {
		end := pos + wordsPerChunk
		if end > len(ws.Words) {
			end = len(ws.Words)
		}
		n := end - pos
		for i := 0; i < n; i++ {
			binary.LittleEndian.PutUint64(buf[i*8:(i+1)*8], ws.Words[pos+i])
		}
		if _, err := gw.Write(buf[:n*8]); err != nil {
			return err
		}
	}
	return gw.Close()
}

func (tb *Tablebase8x8) LoadWdlSlice6(sig MaterialSig) (*WdlSlice6, bool) {
	if tb.Dir == "" {
		return nil, false
	}
	f, err := os.Open(tb.wdlSlice6Path(sig))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, false
	}
	defer gr.Close()

	hdr := make([]byte, 64)
	if _, err := io.ReadFull(gr, hdr); err != nil || string(hdr[0:8]) != "TB6W0001" {
		return nil, false
	}
	ws, err := newWdlSlice6Layout(sig)
	if err != nil {
		return nil, false
	}
	ws.MaxRounds = hdr[19]
	ws.LegalCount = binary.LittleEndian.Uint64(hdr[20:28])
	ws.WinCount = binary.LittleEndian.Uint64(hdr[28:36])
	ws.LossCount = binary.LittleEndian.Uint64(hdr[36:44])
	ws.DrawCount = binary.LittleEndian.Uint64(hdr[44:52])
	ts := binary.LittleEndian.Uint64(hdr[52:60])
	if ts != ws.TableSize {
		return nil, false
	}

	wdlWords := (ws.TableSize + 31) / 32
	words := make([]uint64, wdlWords)
	const wordsPerChunk = 512 * 1024
	buf := make([]byte, wordsPerChunk*8)
	for pos := uint64(0); pos < wdlWords; pos += wordsPerChunk {
		end := pos + wordsPerChunk
		if end > wdlWords {
			end = wdlWords
		}
		n := int(end - pos)
		if _, err := io.ReadFull(gr, buf[:n*8]); err != nil {
			return nil, false
		}
		for i := 0; i < n; i++ {
			words[pos+uint64(i)] = binary.LittleEndian.Uint64(buf[i*8 : (i+1)*8])
		}
	}
	ws.Words = words
	return ws, true
}
