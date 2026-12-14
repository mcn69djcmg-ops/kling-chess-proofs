package main

import (
	"fmt"
	"math/bits"
	"runtime"
	"sort"
	"sync"
	"time"
)

type TbWdl uint8

const (
	TbUnknown TbWdl = 0
	TbWin     TbWdl = 1
	TbLoss    TbWdl = 2
	TbDraw    TbWdl = 3
)

type TbEntry struct {
	Wdl TbWdl
	Dtm uint8
}

var (
	tbEntryUnknown = TbEntry{Wdl: TbUnknown, Dtm: 0}
	tbEntryDraw    = TbEntry{Wdl: TbDraw, Dtm: 0}
)

// MaterialSig holds [wP, wN, wB, wR, wQ, bP, bN, bB, bR, bQ].
type MaterialSig [10]uint8

func MaterialSigFromBoard(b *Board) MaterialSig {
	var sig MaterialSig
	for p := Piece(0); p < 5; p++ {
		sig[p] = uint8(bits.OnesCount64(b.PieceBB(White, p)))
		sig[5+p] = uint8(bits.OnesCount64(b.PieceBB(Black, p)))
	}
	return sig
}

func (s MaterialSig) NonKingCount() int {
	sum := 0
	for _, c := range s {
		sum += int(c)
	}
	return sum
}

func (s MaterialSig) PawnCount() int {
	return int(s[0]) + int(s[5])
}

type pieceSlot struct {
	Color Color
	Piece Piece
}

func (s MaterialSig) PieceSlots() []pieceSlot {
	slots := make([]pieceSlot, 0, s.NonKingCount())
	for p := Piece(0); p < 5; p++ {
		for i := uint8(0); i < s[p]; i++ {
			slots = append(slots, pieceSlot{White, p})
		}
	}
	for p := Piece(0); p < 5; p++ {
		for i := uint8(0); i < s[5+p]; i++ {
			slots = append(slots, pieceSlot{Black, p})
		}
	}
	return slots
}

func (s MaterialSig) Name() string {
	syms := [5]byte{'P', 'N', 'B', 'R', 'Q'}
	w := []byte{'K'}
	b := []byte{'K'}
	for i := 4; i >= 0; i-- {
		for j := uint8(0); j < s[i]; j++ {
			w = append(w, syms[i])
		}
		for j := uint8(0); j < s[5+i]; j++ {
			b = append(b, syms[i])
		}
	}
	return string(w) + "v" + string(b)
}

type SliceTable struct {
	Sig        MaterialSig
	Slots      []pieceSlot
	NumSq      int
	Entries    []TbEntry
	LegalCount int
	WinCount   int
	LossCount  int
	DrawCount  int
	MaxDtm     uint8
}

func (st *SliceTable) IndexOfBoard(b *Board) int {
	n := st.NumSq
	idx := int(b.KingSq(White))*n + int(b.KingSq(Black))
	for p := Piece(0); p < 5; p++ {
		bb := b.PieceBB(White, p)
		for bb != 0 {
			idx = idx*n + bits.TrailingZeros64(bb)
			bb &= bb - 1
		}
	}
	for p := Piece(0); p < 5; p++ {
		bb := b.PieceBB(Black, p)
		for bb != 0 {
			idx = idx*n + bits.TrailingZeros64(bb)
			bb &= bb - 1
		}
	}
	return idx*2 + int(b.Side)
}

func (st *SliceTable) Probe(b *Board) TbEntry {
	return st.Entries[st.IndexOfBoard(b)]
}

type Tablebase struct {
	Variant   Variant
	MaxPieces int
	Slices    map[MaterialSig]*SliceTable
}

type TablebaseStats struct {
	SliceCount          int
	TotalLegalPositions int
	TotalWins           int
	TotalLosses         int
	TotalDraws          int
	MaxDtm              uint8
	ElapsedSecs         float64
	Verified            bool
}

func (tb *Tablebase) Probe(b *Board) (TbEntry, bool) {
	if tb == nil || tb.MaxPieces == 0 || b.PieceCount() > tb.MaxPieces || b.Castling != 0 || b.EpSq != NoSq {
		return tbEntryUnknown, false
	}
	sig := MaterialSigFromBoard(b)
	slice, ok := tb.Slices[sig]
	if !ok {
		return tbEntryUnknown, false
	}
	e := slice.Probe(b)
	if e.Wdl == TbUnknown {
		return tbEntryUnknown, false
	}
	return e, true
}

func GenerateTablebase(v Variant, g *Geometry, maxPieces int, verify, verbose bool) (*Tablebase, TablebaseStats, error) {
	t0 := time.Now()
	if maxPieces < 2 || maxPieces > 5 {
		return nil, TablebaseStats{}, fmt.Errorf("unsupported max_pieces=%d (supported: 2..5)", maxPieces)
	}

	initBoard := BoardFromVariant(v, g)
	var allowed [5]bool
	for p := Piece(0); p < 5; p++ {
		if initBoard.Pieces[p] != 0 {
			allowed[p] = true
		}
	}
	if allowed[PiecePawn] {
		for _, pp := range v.PromotionPieces {
			if pp < 5 {
				allowed[pp] = true
			}
		}
	}

	maxNK := maxPieces - 2
	maxWP := uint8(bits.OnesCount64(initBoard.PieceBB(White, PiecePawn)))
	maxBP := uint8(bits.OnesCount64(initBoard.PieceBB(Black, PiecePawn)))
	maxWNK := bits.OnesCount64(initBoard.Occ[White]) - 1
	maxBNK := bits.OnesCount64(initBoard.Occ[Black]) - 1

	var allSigs []MaterialSig
	var cur MaterialSig
	var enumSigs func(slot, rem int)
	enumSigs = func(slot, rem int) {
		if slot == 10 {
			if rem == 0 {
				wTot, bTot := 0, 0
				for i := 0; i < 5; i++ {
					wTot += int(cur[i])
					bTot += int(cur[5+i])
				}
				if wTot <= maxWNK && bTot <= maxBNK {
					allSigs = append(allSigs, cur)
				}
			}
			return
		}
		pIdx := slot % 5
		if !allowed[pIdx] {
			cur[slot] = 0
			enumSigs(slot+1, rem)
			return
		}
		capVal := rem
		if slot == 0 && int(maxWP) < capVal {
			capVal = int(maxWP)
		} else if slot == 5 && int(maxBP) < capVal {
			capVal = int(maxBP)
		}
		for c := 0; c <= capVal; c++ {
			cur[slot] = uint8(c)
			enumSigs(slot+1, rem-c)
		}
		cur[slot] = 0
	}
	for nk := 0; nk <= maxNK; nk++ {
		enumSigs(0, nk)
	}

	// Group into topological dependency tiers: (non_king_count, pawn_count).
	// Within the same tier, slices NEVER depend on each other (captures reduce nk, promotions reduce pawns),
	// so every slice in a tier can be solved & verified concurrently across all CPU cores!
	type tierKey struct{ nk, pawns int }
	tiersMap := make(map[tierKey][]MaterialSig)
	var tierKeys []tierKey
	for _, s := range allSigs {
		k := tierKey{s.NonKingCount(), s.PawnCount()}
		if _, exists := tiersMap[k]; !exists {
			tierKeys = append(tierKeys, k)
		}
		tiersMap[k] = append(tiersMap[k], s)
	}
	sort.Slice(tierKeys, func(i, j int) bool {
		if tierKeys[i].nk != tierKeys[j].nk {
			return tierKeys[i].nk < tierKeys[j].nk
		}
		return tierKeys[i].pawns < tierKeys[j].pawns
	})

	tb := &Tablebase{
		Variant:   v,
		MaxPieces: maxPieces,
		Slices:    make(map[MaterialSig]*SliceTable, len(allSigs)),
	}

	var stats TablebaseStats
	workers := runtime.NumCPU()

	for _, tk := range tierKeys {
		sigs := tiersMap[tk]
		sort.Slice(sigs, func(i, j int) bool { return sigs[i].Name() < sigs[j].Name() })

		results := make([]*SliceTable, len(sigs))
		errs := make([]error, len(sigs))

		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for i, sig := range sigs {
			wg.Add(1)
			go func(idx int, s MaterialSig) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				sl, err := solveSlice(s, &v, g, tb)
				if err == nil && verify {
					err = verifySlice(sl, &v, g, tb)
				}
				results[idx] = sl
				errs[idx] = err
			}(i, sig)
		}
		wg.Wait()

		for i, sig := range sigs {
			if errs[i] != nil {
				return nil, TablebaseStats{}, errs[i]
			}
			sl := results[i]
			tb.Slices[sig] = sl
			stats.SliceCount++
			stats.TotalLegalPositions += sl.LegalCount
			stats.TotalWins += sl.WinCount
			stats.TotalLosses += sl.LossCount
			stats.TotalDraws += sl.DrawCount
			if sl.MaxDtm > stats.MaxDtm {
				stats.MaxDtm = sl.MaxDtm
			}
			if verbose && sl.LegalCount > 0 {
				fmt.Printf("  [TB] %-8s legal=%-8d W=%-7d L=%-7d D=%-7d maxDTM=%d\n",
					sig.Name(), sl.LegalCount, sl.WinCount, sl.LossCount, sl.DrawCount, sl.MaxDtm)
			}
		}
	}

	stats.ElapsedSecs = time.Since(t0).Seconds()
	stats.Verified = verify
	return tb, stats, nil
}

type indexedBoard struct {
	flatIdx int
	board   Board
}

func enumerateLegalBoards(slots []pieceSlot, g *Geometry) []indexedBoard {
	n := int(g.NumSq)
	m := len(slots)
	placed := make([]uint8, m)
	var out []indexedBoard

	var rec func(depth int, occ uint64, wk, bk uint8)
	rec = func(depth int, occ uint64, wk, bk uint8) {
		if depth == m {
			base := EmptyBoard()
			base.Pieces[PieceKing] = (uint64(1) << wk) | (uint64(1) << bk)
			base.Occ[White] |= uint64(1) << wk
			base.Occ[Black] |= uint64(1) << bk
			idxBase := int(wk)*n + int(bk)
			for i, sl := range slots {
				bit := uint64(1) << placed[i]
				base.Pieces[sl.Piece] |= bit
				base.Occ[sl.Color] |= bit
				idxBase = idxBase*n + int(placed[i])
			}
			for side := Color(0); side < 2; side++ {
				b := base
				b.Side = side
				if !b.InCheck(side.Flip(), g) {
					b.RecomputeHash(g)
					out = append(out, indexedBoard{flatIdx: idxBase*2 + int(side), board: b})
				}
			}
			return
		}
		piece := slots[depth].Piece
		var startSq uint8
		if depth > 0 && slots[depth] == slots[depth-1] {
			startSq = placed[depth-1] + 1
		}
		for sq := startSq; sq < g.NumSq; sq++ {
			if (occ & (uint64(1) << sq)) != 0 {
				continue
			}
			if piece == PiecePawn {
				r := g.RankOf(sq)
				if r == 0 || r >= g.Height-1 {
					continue
				}
			}
			placed[depth] = sq
			rec(depth+1, occ|(uint64(1)<<sq), wk, bk)
		}
	}

	for wk := uint8(0); wk < g.NumSq; wk++ {
		wkBit := uint64(1) << wk
		adjWk := g.KingAttacks[wk] | wkBit
		for bk := uint8(0); bk < g.NumSq; bk++ {
			if (adjWk & (uint64(1) << bk)) != 0 {
				continue
			}
			rec(0, wkBit|(uint64(1)<<bk), wk, bk)
		}
	}
	return out
}

func solveSlice(sig MaterialSig, v *Variant, g *Geometry, lowerTB *Tablebase) (*SliceTable, error) {
	n := int(g.NumSq)
	slots := sig.PieceSlots()
	tableSize := n * n * 2
	for range slots {
		tableSize *= n
	}

	entries := make([]TbEntry, tableSize)
	legalBoards := enumerateLegalBoards(slots, g)
	numLegal := len(legalBoards)

	sl := &SliceTable{
		Sig:        sig,
		Slots:      slots,
		NumSq:      n,
		Entries:    entries,
		LegalCount: numLegal,
	}
	if numLegal == 0 {
		return sl, nil
	}
	if len(slots) == 0 {
		for _, ib := range legalBoards {
			entries[ib.flatIdx] = tbEntryDraw
		}
		sl.DrawCount = numLegal
		return sl, nil
	}

	const invalidLocal = ^uint32(0)
	flatToLocal := make([]uint32, tableSize)
	for i := range flatToLocal {
		flatToLocal[i] = invalidLocal
	}
	for lid, ib := range legalBoards {
		flatToLocal[ib.flatIdx] = uint32(lid)
	}

	remSame := make([]uint16, numLegal)
	hasDrawEscape := make([]bool, numLegal)
	hasWinCand := make([]bool, numLegal)
	worstLossDtm := make([]uint8, numLegal)
	localEntries := make([]TbEntry, numLegal)

	type revEdge struct{ child, parent uint32 }
	revEdges := make([]revEdge, 0, numLegal*8)

	const maxDtmBucket = 255
	var lossBuckets [maxDtmBucket + 1][]uint32
	var winCands [maxDtmBucket + 1][]uint32
	var winBuckets [maxDtmBucket + 1][]uint32

	var moves MoveList
	for lid, ib := range legalBoards {
		board := ib.board
		GenerateLegalMoves(&board, g, v, &moves)
		if moves.Len == 0 {
			if board.InCheck(board.Side, g) {
				localEntries[lid] = TbEntry{Wdl: TbLoss, Dtm: 0}
				lossBuckets[0] = append(lossBuckets[0], uint32(lid))
			} else {
				localEntries[lid] = tbEntryDraw
			}
			continue
		}

		bestLowerWin := 1000
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			next := MakeMove(&board, mv, g, v)
			if next.EpSq != NoSq {
				var epChk MoveList
				GenerateLegalMoves(&next, g, v, &epChk)
				hasEp := false
				for j := 0; j < epChk.Len; j++ {
					if epChk.Moves[j].Flags() == FlagEpCapture {
						hasEp = true
						break
					}
				}
				if !hasEp {
					next.EpSq = NoSq
				}
			}

			if !mv.IsCapture() && !mv.IsPromotion() && next.EpSq == NoSq {
				childFlat := sl.IndexOfBoard(&next)
				childLid := flatToLocal[childFlat]
				remSame[lid]++
				revEdges = append(revEdges, revEdge{child: childLid, parent: uint32(lid)})
			} else if next.EpSq != NoSq {
				hasDrawEscape[lid] = true
			} else {
				childEntry, ok := lowerTB.Probe(&next)
				if !ok {
					return nil, fmt.Errorf("missing lower TB entry for %s (from %s)", next.ToFEN(g, false), sig.Name())
				}
				switch childEntry.Wdl {
				case TbLoss:
					d := int(childEntry.Dtm) + 1
					if d < bestLowerWin {
						bestLowerWin = d
					}
				case TbDraw:
					hasDrawEscape[lid] = true
				case TbWin:
					d := uint8(minInt(int(childEntry.Dtm)+1, maxDtmBucket))
					if d > worstLossDtm[lid] {
						worstLossDtm[lid] = d
					}
				}
			}
		}

		if bestLowerWin < 1000 {
			hasWinCand[lid] = true
			d := minInt(bestLowerWin, maxDtmBucket)
			winCands[d] = append(winCands[d], uint32(lid))
		} else if remSame[lid] == 0 {
			if hasDrawEscape[lid] {
				localEntries[lid] = tbEntryDraw
			} else {
				d := worstLossDtm[lid]
				localEntries[lid] = TbEntry{Wdl: TbLoss, Dtm: d}
				lossBuckets[d] = append(lossBuckets[d], uint32(lid))
			}
		}
	}

	// Build CSR reverse adjacency
	csrOffsets := make([]int, numLegal+1)
	for _, e := range revEdges {
		csrOffsets[int(e.child)+1]++
	}
	for i := 0; i < numLegal; i++ {
		csrOffsets[i+1] += csrOffsets[i]
	}
	csrParents := make([]uint32, len(revEdges))
	cursor := make([]int, numLegal)
	copy(cursor, csrOffsets[:numLegal])
	for _, e := range revEdges {
		c := int(e.child)
		csrParents[cursor[c]] = e.parent
		cursor[c]++
	}
	revEdges = nil
	cursor = nil

	// Dial's bucketed retrograde BFS for exact DTM
	for d := 0; d <= maxDtmBucket; d++ {
		for _, u := range winCands[d] {
			if localEntries[u].Wdl == TbUnknown {
				localEntries[u] = TbEntry{Wdl: TbWin, Dtm: uint8(d)}
				winBuckets[d] = append(winBuckets[d], u)
			}
		}

		nextD := minInt(d+1, maxDtmBucket)
		for li := 0; li < len(lossBuckets[d]); li++ {
			u := int(lossBuckets[d][li])
			for _, pU32 := range csrParents[csrOffsets[u]:csrOffsets[u+1]] {
				p := int(pU32)
				if localEntries[p].Wdl == TbUnknown {
					localEntries[p] = TbEntry{Wdl: TbWin, Dtm: uint8(nextD)}
					winBuckets[nextD] = append(winBuckets[nextD], pU32)
				}
			}
		}

		nextDU8 := uint8(nextD)
		for wi := 0; wi < len(winBuckets[d]); wi++ {
			u := int(winBuckets[d][wi])
			for _, pU32 := range csrParents[csrOffsets[u]:csrOffsets[u+1]] {
				p := int(pU32)
				if localEntries[p].Wdl == TbUnknown {
					remSame[p]--
					if nextDU8 > worstLossDtm[p] {
						worstLossDtm[p] = nextDU8
					}
					if remSame[p] == 0 && !hasDrawEscape[p] && !hasWinCand[p] {
						ld := worstLossDtm[p]
						localEntries[p] = TbEntry{Wdl: TbLoss, Dtm: ld}
						lossBuckets[ld] = append(lossBuckets[ld], pU32)
					}
				}
			}
		}
	}

	for lid, ib := range legalBoards {
		e := localEntries[lid]
		if e.Wdl == TbUnknown {
			e = tbEntryDraw
		}
		entries[ib.flatIdx] = e
		switch e.Wdl {
		case TbWin:
			sl.WinCount++
			if e.Dtm > sl.MaxDtm {
				sl.MaxDtm = e.Dtm
			}
		case TbLoss:
			sl.LossCount++
			if e.Dtm > sl.MaxDtm {
				sl.MaxDtm = e.Dtm
			}
		case TbDraw:
			sl.DrawCount++
		}
	}

	return sl, nil
}

func verifySlice(sl *SliceTable, v *Variant, g *Geometry, lowerTB *Tablebase) error {
	if v.AllowDoublePawnPush {
		return nil
	}
	legalBoards := enumerateLegalBoards(sl.Slots, g)
	var moves MoveList
	for _, ib := range legalBoards {
		board := ib.board
		entry := sl.Entries[ib.flatIdx]
		GenerateLegalMoves(&board, g, v, &moves)
		if moves.Len == 0 {
			if board.InCheck(board.Side, g) {
				if entry.Wdl != TbLoss || entry.Dtm != 0 {
					return fmt.Errorf("TB verify: mate not Loss(0) at %s", board.ToFEN(g, false))
				}
			} else if entry.Wdl != TbDraw {
				return fmt.Errorf("TB verify: stalemate not Draw at %s", board.ToFEN(g, false))
			}
			continue
		}

		minLoss := 1000
		hasDraw := false
		maxWin := 0
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			next := MakeMove(&board, mv, g, v)
			var child TbEntry
			if !mv.IsCapture() && !mv.IsPromotion() {
				child = sl.Probe(&next)
			} else {
				var ok bool
				child, ok = lowerTB.Probe(&next)
				if !ok {
					return fmt.Errorf("TB verify: missing lower TB at %s", next.ToFEN(g, false))
				}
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
				return fmt.Errorf("TB verify: unknown child at %s", board.ToFEN(g, false))
			}
		}

		switch entry.Wdl {
		case TbWin:
			if minLoss == 1000 {
				return fmt.Errorf("TB verify: Win without Loss child at %s", board.ToFEN(g, false))
			}
			expected := uint8(minInt(minLoss+1, 255))
			if entry.Dtm != expected {
				return fmt.Errorf("TB verify: Win DTM %d != %d at %s", entry.Dtm, expected, board.ToFEN(g, false))
			}
		case TbLoss:
			if minLoss < 1000 || hasDraw {
				return fmt.Errorf("TB verify: Loss has non-Win child at %s", board.ToFEN(g, false))
			}
			expected := uint8(minInt(maxWin+1, 255))
			if entry.Dtm != expected {
				return fmt.Errorf("TB verify: Loss DTM %d != %d at %s", entry.Dtm, expected, board.ToFEN(g, false))
			}
		case TbDraw:
			if minLoss < 1000 || !hasDraw {
				return fmt.Errorf("TB verify: Draw minimax violated at %s", board.ToFEN(g, false))
			}
		default:
			return fmt.Errorf("TB verify: unknown entry at %s", board.ToFEN(g, false))
		}
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
