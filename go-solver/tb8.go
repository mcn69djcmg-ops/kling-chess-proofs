package main

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Symmetry-compressed exact DTM Retrograde Tablebase specifically for Standard 8x8 Chess!
//
// - Pawnless slices use D4 8-fold symmetry: White King is canonically mapped into the
//   10-square triangle T10 = { (f,r) | 0 <= r <= f <= 3 } -> 6.4x direct memory/compute reduction!
// - Pawn slices use horizontal mirror symmetry: White King is mapped to files a..d (32 squares)
//   -> 2.0x exact reduction!
// - Pawn slots only range over the 48 legal pawn squares (ranks 2..7, indices 8..55) -> extra 1.33x per pawn!

var (
	// T10 canonical White King squares on 8x8: 0 <= r <= f <= 3
	t10Squares = [10]uint8{
		0, 1, 2, 3, // a1, b1, c1, d1
		9, 10, 11, // b2, c2, d2
		18, 19, // c3, d3
		27, // d4
	}
	t10Index [64]int8 // -1 if not in T10, else 0..9

	// Left-half canonical White King squares on 8x8: file 0..3, rank 0..7 (32 squares)
	halfSquares [32]uint8
	halfIndex   [64]int8 // -1 if file >= 4, else 0..31
)

func init() {
	for i := 0; i < 64; i++ {
		t10Index[i] = -1
		halfIndex[i] = -1
	}
	for idx, sq := range t10Squares {
		t10Index[sq] = int8(idx)
	}
	hi := 0
	for r := uint8(0); r < 8; r++ {
		for f := uint8(0); f < 4; f++ {
			sq := r*8 + f
			halfSquares[hi] = sq
			halfIndex[sq] = int8(hi)
			hi++
		}
	}
}

// D4 symmetry transform bitflags: bit0=flipH, bit1=flipV, bit2=flipDiag (applied in order H -> V -> Diag)
func applySymSq(sq uint8, sym uint8) uint8 {
	f := sq & 7
	r := sq >> 3
	if (sym & 1) != 0 {
		f = 7 - f
	}
	if (sym & 2) != 0 {
		r = 7 - r
	}
	if (sym & 4) != 0 {
		f, r = r, f
	}
	return r*8 + f
}

func symTransformForBoard(wk uint8, hasPawns bool) uint8 {
	f := wk & 7
	r := wk >> 3
	var sym uint8
	if f >= 4 {
		sym |= 1
		f = 7 - f
	}
	if !hasPawns {
		if r >= 4 {
			sym |= 2
			r = 7 - r
		}
		if r > f {
			sym |= 4
		}
	}
	return sym
}

func applySymBB(bb uint64, sym uint8) uint64 {
	if sym == 0 {
		return bb
	}
	var out uint64
	for bb != 0 {
		sq := uint8(bits.TrailingZeros64(bb))
		bb &= bb - 1
		out |= uint64(1) << applySymSq(sq, sym)
	}
	return out
}

func canonicalizeBoard8x8(b *Board, hasPawns bool) Board {
	sym := symTransformForBoard(b.KingSq(White), hasPawns)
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

type Slice8x8 struct {
	Sig        MaterialSig
	Slots      []pieceSlot
	HasPawns   bool
	Entries    []TbEntry
	LegalCount int
	WinCount   int
	LossCount  int
	DrawCount  int
	MaxDtm     uint8
	MaxDtmFEN  string
}

func slice8x8TableSize(slots []pieceSlot, hasPawns bool) int {
	wkRange := 10
	if hasPawns {
		wkRange = 32
	}
	sz := wkRange * 64 * 2
	for _, sl := range slots {
		if sl.Piece == PiecePawn {
			sz *= 48
		} else {
			sz *= 64
		}
	}
	return sz
}

func (st *Slice8x8) IndexOfCanonicalBoard(b *Board) int {
	wk := b.KingSq(White)
	bk := b.KingSq(Black)
	var wkIdx int
	if st.HasPawns {
		wkIdx = int(halfIndex[wk])
	} else {
		wkIdx = int(t10Index[wk])
	}
	idx := wkIdx*64 + int(bk)
	for p := Piece(0); p < 5; p++ {
		bb := b.PieceBB(White, p)
		for bb != 0 {
			sq := bits.TrailingZeros64(bb)
			bb &= bb - 1
			if p == PiecePawn {
				idx = idx*48 + (sq - 8)
			} else {
				idx = idx*64 + sq
			}
		}
	}
	for p := Piece(0); p < 5; p++ {
		bb := b.PieceBB(Black, p)
		for bb != 0 {
			sq := bits.TrailingZeros64(bb)
			bb &= bb - 1
			if p == PiecePawn {
				idx = idx*48 + (sq - 8)
			} else {
				idx = idx*64 + sq
			}
		}
	}
	return idx*2 + int(b.Side)
}

func (st *Slice8x8) Probe(b *Board) TbEntry {
	cb := canonicalizeBoard8x8(b, st.HasPawns)
	return st.Entries[st.IndexOfCanonicalBoard(&cb)]
}

type Tablebase8x8 struct {
	Dir            string
	MaxPieces      int
	mu             sync.RWMutex
	Slices         map[MaterialSig]*Slice8x8
	CompactSlices  map[MaterialSig]*CompactSlice8x8
	CompactSlices6 map[MaterialSig]*CompactSlice6
	WdlSlices6     map[MaterialSig]*WdlSlice6
	Available5     map[MaterialSig]bool
	Available6     map[MaterialSig]bool
	Available6W    map[MaterialSig]bool
}

func NewTablebase8x8(dir string) *Tablebase8x8 {
	return &Tablebase8x8{
		Dir:            dir,
		Slices:         make(map[MaterialSig]*Slice8x8),
		CompactSlices:  make(map[MaterialSig]*CompactSlice8x8),
		CompactSlices6: make(map[MaterialSig]*CompactSlice6),
		WdlSlices6:     make(map[MaterialSig]*WdlSlice6),
		Available5:     make(map[MaterialSig]bool),
		Available6:     make(map[MaterialSig]bool),
		Available6W:    make(map[MaterialSig]bool),
	}
}

func (s MaterialSig) FlipColors() MaterialSig {
	return MaterialSig{s[5], s[6], s[7], s[8], s[9], s[0], s[1], s[2], s[3], s[4]}
}

// NeedsColorFlip returns true iff swapping White<->Black yields a strictly more canonical signature.
// Canonical rule: White has more non-king pieces, or on tie White's [Q,R,B,N,P] tuple is lexicographically >= Black's.
func (s MaterialSig) NeedsColorFlip() bool {
	wTot := int(s[0]) + int(s[1]) + int(s[2]) + int(s[3]) + int(s[4])
	bTot := int(s[5]) + int(s[6]) + int(s[7]) + int(s[8]) + int(s[9])
	if wTot != bTot {
		return wTot < bTot
	}
	for i := 4; i >= 0; i-- {
		if s[i] != s[5+i] {
			return s[i] < s[5+i]
		}
	}
	return false
}

func (s MaterialSig) CanonicalColor() MaterialSig {
	if s.NeedsColorFlip() {
		return s.FlipColors()
	}
	return s
}

func flipBoardColorsVertical8x8(b *Board) Board {
	var nb Board
	for p := PiecePawn; p <= PieceKing; p++ {
		nb.Pieces[p] = bits.ReverseBytes64(b.Pieces[p])
	}
	nb.Occ[White] = bits.ReverseBytes64(b.Occ[Black])
	nb.Occ[Black] = bits.ReverseBytes64(b.Occ[White])
	nb.Side = b.Side.Flip()
	nb.Castling = 0
	if b.EpSq != NoSq {
		nb.EpSq = b.EpSq ^ 56
	} else {
		nb.EpSq = NoSq
	}
	nb.Halfmove = b.Halfmove
	return nb
}

func (tb *Tablebase8x8) probeCanonical(sig MaterialSig, b *Board) (TbEntry, bool) {
	tb.mu.RLock()
	if sl, ok := tb.Slices[sig]; ok {
		tb.mu.RUnlock()
		e := sl.Probe(b)
		if e.Wdl != TbUnknown {
			return e, true
		}
		return tbEntryUnknown, false
	}
	if cs, ok := tb.CompactSlices[sig]; ok {
		tb.mu.RUnlock()
		e := cs.Probe(b)
		if e.Wdl != TbUnknown {
			return e, true
		}
		return tbEntryUnknown, false
	}
	if cs6, ok := tb.CompactSlices6[sig]; ok {
		tb.mu.RUnlock()
		e := cs6.Probe(b)
		if e.Wdl != TbUnknown {
			return e, true
		}
		return tbEntryUnknown, false
	}
	if ws6, ok := tb.WdlSlices6[sig]; ok {
		tb.mu.RUnlock()
		e := ws6.Probe(b)
		if e.Wdl != TbUnknown {
			return e, true
		}
		return tbEntryUnknown, false
	}
	avail5 := tb.Available5[sig]
	avail6 := tb.Available6[sig]
	avail6W := tb.Available6W[sig]
	tb.mu.RUnlock()

	// On-demand lazy loading of .tb5.gz / .tb6.gz slices from SSD (prevents loading 20+ GB into 16 GB RAM!)
	if avail5 {
		tb.mu.Lock()
		cs, ok := tb.CompactSlices[sig]
		if !ok {
			if loaded, lok := tb.LoadCompactSlice(sig); lok {
				tb.CompactSlices[sig] = loaded
				cs = loaded
				ok = true
			} else {
				delete(tb.Available5, sig)
			}
		}
		tb.mu.Unlock()
		if ok {
			e := cs.Probe(b)
			if e.Wdl != TbUnknown {
				return e, true
			}
		}
	} else if avail6 {
		tb.mu.Lock()
		cs6, ok := tb.CompactSlices6[sig]
		if !ok {
			if loaded, lok := tb.LoadCompactSlice6(sig); lok {
				tb.CompactSlices6[sig] = loaded
				cs6 = loaded
				ok = true
			} else {
				delete(tb.Available6, sig)
			}
		}
		tb.mu.Unlock()
		if ok {
			e := cs6.Probe(b)
			if e.Wdl != TbUnknown {
				return e, true
			}
		}
	} else if avail6W {
		tb.mu.Lock()
		ws6, ok := tb.WdlSlices6[sig]
		if !ok {
			if loaded, lok := tb.LoadWdlSlice6(sig); lok {
				tb.WdlSlices6[sig] = loaded
				ws6 = loaded
				ok = true
			} else {
				delete(tb.Available6W, sig)
			}
		}
		tb.mu.Unlock()
		if ok {
			e := ws6.Probe(b)
			if e.Wdl != TbUnknown {
				return e, true
			}
		}
	}
	return tbEntryUnknown, false
}

func (tb *Tablebase8x8) Probe(b *Board) (TbEntry, bool) {
	if tb == nil || b.PieceCount() > tb.MaxPieces || b.Castling != 0 || b.EpSq != NoSq {
		return tbEntryUnknown, false
	}
	sig := MaterialSigFromBoard(b)
	if sig.NeedsColorFlip() {
		fb := flipBoardColorsVertical8x8(b)
		return tb.probeCanonical(sig.FlipColors(), &fb)
	}
	return tb.probeCanonical(sig, b)
}

// ParseMaterialSig parses strings like "KBNvK", "KQvKR", "KRvKP", "KPvK", "KvK".
func ParseMaterialSig(name string) (MaterialSig, error) {
	parts := strings.Split(strings.ToUpper(strings.TrimSpace(name)), "V")
	if len(parts) != 2 {
		return MaterialSig{}, fmt.Errorf("invalid material signature %q (expected e.g. KBNvK)", name)
	}
	var sig MaterialSig
	parseSide := func(s string, offset int) error {
		hasK := false
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case 'K':
				hasK = true
			case 'P':
				sig[offset+0]++
			case 'N':
				sig[offset+1]++
			case 'B':
				sig[offset+2]++
			case 'R':
				sig[offset+3]++
			case 'Q':
				sig[offset+4]++
			default:
				return fmt.Errorf("unknown piece %q in %q", s[i], name)
			}
		}
		if !hasK {
			return fmt.Errorf("missing King in %q", name)
		}
		return nil
	}
	if err := parseSide(parts[0], 0); err != nil {
		return MaterialSig{}, err
	}
	if err := parseSide(parts[1], 5); err != nil {
		return MaterialSig{}, err
	}
	return sig, nil
}

// DependencyClosure returns all canonical (color-normalized) material signatures needed
// (via captures & promotions) to strictly solve `targets`, sorted in topological dependency order.
func DependencyClosure(targets []MaterialSig) []MaterialSig {
	seen := make(map[MaterialSig]bool)
	var stack []MaterialSig
	add := func(s MaterialSig) {
		cs := s.CanonicalColor()
		if !seen[cs] {
			seen[cs] = true
			stack = append(stack, cs)
		}
	}
	for _, s := range targets {
		add(s)
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		// 1. Any capture removes 1 non-king piece
		for i := 0; i < 10; i++ {
			if cur[i] > 0 {
				nxt := cur
				nxt[i]--
				add(nxt)
			}
		}
		// 2. Any pawn promotion replaces a pawn with N/B/R/Q (and optionally captures an enemy piece!)
		for _, pawnSlot := range [2]int{0, 5} {
			if cur[pawnSlot] > 0 {
				enemyOff := 5 - pawnSlot
				for promo := 1; promo <= 4; promo++ {
					nxt := cur
					nxt[pawnSlot]--
					nxt[pawnSlot+promo]++
					add(nxt)
					for ep := 0; ep < 5; ep++ {
						if cur[enemyOff+ep] > 0 {
							nxt2 := nxt
							nxt2[enemyOff+ep]--
							add(nxt2)
						}
					}
				}
			}
		}
	}

	out := make([]MaterialSig, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NonKingCount() != out[j].NonKingCount() {
			return out[i].NonKingCount() < out[j].NonKingCount()
		}
		if out[i].PawnCount() != out[j].PawnCount() {
			return out[i].PawnCount() < out[j].PawnCount()
		}
		return out[i].Name() < out[j].Name()
	})
	return out
}

// AllCanonical4PieceSigs returns all 30 canonical 4-piece Standard 8x8 signatures
// (covering 100% of all 55 raw 4-piece material combinations via color-flip symmetry).
func AllCanonical4PieceSigs() []MaterialSig {
	seen := make(map[MaterialSig]bool)
	var out []MaterialSig
	add := func(s MaterialSig) {
		cs := s.CanonicalColor()
		if !seen[cs] {
			seen[cs] = true
			out = append(out, cs)
		}
	}
	for a := 0; a < 10; a++ {
		for b := a; b < 10; b++ {
			var s MaterialSig
			s[a]++
			s[b]++
			add(s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

func (tb *Tablebase8x8) slicePath(sig MaterialSig) string {
	return filepath.Join(tb.Dir, sig.Name()+".tb8")
}

func (tb *Tablebase8x8) saveSlice(sl *Slice8x8) error {
	if tb.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(tb.Dir, 0o755); err != nil {
		return err
	}
	path := tb.slicePath(sl.Sig)
	buf := make([]byte, 8+10+4*5+len(sl.Entries)*2)
	copy(buf[0:8], "TB8DTM01")
	copy(buf[8:18], sl.Sig[:])
	binary.LittleEndian.PutUint32(buf[18:22], uint32(sl.LegalCount))
	binary.LittleEndian.PutUint32(buf[22:26], uint32(sl.WinCount))
	binary.LittleEndian.PutUint32(buf[26:30], uint32(sl.LossCount))
	binary.LittleEndian.PutUint32(buf[30:34], uint32(sl.DrawCount))
	binary.LittleEndian.PutUint32(buf[34:38], uint32(sl.MaxDtm))
	off := 38
	for _, e := range sl.Entries {
		buf[off] = byte(e.Wdl)
		buf[off+1] = e.Dtm
		off += 2
	}
	return os.WriteFile(path, buf, 0o644)
}

func (tb *Tablebase8x8) tryLoadSlice(sig MaterialSig) (*Slice8x8, bool) {
	if tb.Dir == "" {
		return nil, false
	}
	data, err := os.ReadFile(tb.slicePath(sig))
	if err != nil || len(data) < 38 || string(data[0:8]) != "TB8DTM01" {
		return nil, false
	}
	slots := sig.PieceSlots()
	hasPawns := sig.PawnCount() > 0
	expectedSz := slice8x8TableSize(slots, hasPawns)
	if len(data) != 38+expectedSz*2 {
		return nil, false
	}
	entries := make([]TbEntry, expectedSz)
	off := 38
	for i := 0; i < expectedSz; i++ {
		entries[i] = TbEntry{Wdl: TbWdl(data[off]), Dtm: data[off+1]}
		off += 2
	}
	return &Slice8x8{
		Sig:        sig,
		Slots:      slots,
		HasPawns:   hasPawns,
		Entries:    entries,
		LegalCount: int(binary.LittleEndian.Uint32(data[18:22])),
		WinCount:   int(binary.LittleEndian.Uint32(data[22:26])),
		LossCount:  int(binary.LittleEndian.Uint32(data[26:30])),
		DrawCount:  int(binary.LittleEndian.Uint32(data[30:34])),
		MaxDtm:     uint8(binary.LittleEndian.Uint32(data[34:38])),
	}, true
}

// LoadAllFromDir loads every saved .tb8 and .tb5.gz slice from `tb.Dir` in parallel across CPU cores!
func (tb *Tablebase8x8) LoadAllFromDir() (int, error) {
	if tb.Dir == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(tb.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.NumCPU())
	loaded := 0
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if strings.HasSuffix(name, ".tb8") {
			sigName := strings.TrimSuffix(name, ".tb8")
			sig, err := ParseMaterialSig(sigName)
			if err != nil {
				continue
			}
			wg.Add(1)
			go func(s MaterialSig) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if sl, ok := tb.tryLoadSlice(s); ok {
					mu.Lock()
					tb.Slices[s] = sl
					if p := s.NonKingCount() + 2; p > tb.MaxPieces {
						tb.MaxPieces = p
					}
					loaded++
					mu.Unlock()
				}
			}(sig)
		} else if strings.HasSuffix(name, ".tb5.gz") {
			sigName := strings.TrimSuffix(name, ".tb5.gz")
			sig, err := ParseMaterialSig(sigName)
			if err != nil {
				continue
			}
			mu.Lock()
			tb.Available5[sig] = true
			if p := sig.NonKingCount() + 2; p > tb.MaxPieces {
				tb.MaxPieces = p
			}
			loaded++
			mu.Unlock()
		} else if strings.HasSuffix(name, ".tb6.gz") {
			sigName := strings.TrimSuffix(name, ".tb6.gz")
			sig, err := ParseMaterialSig(sigName)
			if err != nil {
				continue
			}
			mu.Lock()
			tb.Available6[sig] = true
			if p := sig.NonKingCount() + 2; p > tb.MaxPieces {
				tb.MaxPieces = p
			}
			loaded++
			mu.Unlock()
		} else if strings.HasSuffix(name, ".tb6w.gz") {
			sigName := strings.TrimSuffix(name, ".tb6w.gz")
			sig, err := ParseMaterialSig(sigName)
			if err != nil {
				continue
			}
			mu.Lock()
			tb.Available6W[sig] = true
			if p := sig.NonKingCount() + 2; p > tb.MaxPieces {
				tb.MaxPieces = p
			}
			loaded++
			mu.Unlock()
		}
	}
	wg.Wait()
	return loaded, nil
}

// BuildSlices builds (or loads from disk cache) `targets` plus their full dependency closure
// on Standard 8x8 chess, with 10-core parallel tier execution and optional exhaustive self-verification.
func (tb *Tablebase8x8) BuildSlices(targets []MaterialSig, verify, forceRebuild, verbose bool) error {
	g := NewGeometry(8, 8)
	v := VariantStandard8x8
	// Disable castling for pure endgame tablebase probing; keep double pawn push!
	v.AllowCastling = false

	closure := DependencyClosure(targets)

	type tierKey struct{ nk, pawns int }
	tierMap := make(map[tierKey][]MaterialSig)
	var tierKeys []tierKey
	for _, s := range closure {
		k := tierKey{s.NonKingCount(), s.PawnCount()}
		if _, ok := tierMap[k]; !ok {
			tierKeys = append(tierKeys, k)
		}
		tierMap[k] = append(tierMap[k], s)
	}
	sort.Slice(tierKeys, func(i, j int) bool {
		if tierKeys[i].nk != tierKeys[j].nk {
			return tierKeys[i].nk < tierKeys[j].nk
		}
		return tierKeys[i].pawns < tierKeys[j].pawns
	})

	workers := runtime.NumCPU()

	for _, tk := range tierKeys {
		sigs := tierMap[tk]
		// Only run multiple large 4-piece slices concurrently up to 4 workers to keep peak RAM comfy on 16 GB M4
		tierWorkers := workers
		if tk.nk >= 2 && tierWorkers > 4 {
			tierWorkers = 4
		}
		results := make([]*Slice8x8, len(sigs))
		errs := make([]error, len(sigs))
		loadedFlags := make([]bool, len(sigs))
		times := make([]float64, len(sigs))

		sem := make(chan struct{}, tierWorkers)
		var wg sync.WaitGroup
		for i, sig := range sigs {
			wg.Add(1)
			go func(idx int, s MaterialSig) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				t0 := time.Now()
				if existing, ok := tb.Slices[s]; ok && !forceRebuild {
					results[idx] = existing
					loadedFlags[idx] = true
					return
				}
				if !forceRebuild {
					if sl, ok := tb.tryLoadSlice(s); ok {
						results[idx] = sl
						loadedFlags[idx] = true
						times[idx] = time.Since(t0).Seconds()
						return
					}
				}
				sl, err := solveSlice8x8(s, &v, g, tb)
				if err == nil && verify {
					err = verifySlice8x8(sl, &v, g, tb)
				}
				if err == nil {
					err = tb.saveSlice(sl)
				}
				results[idx] = sl
				errs[idx] = err
				times[idx] = time.Since(t0).Seconds()
			}(i, sig)
		}
		wg.Wait()

		for i, sig := range sigs {
			if errs[i] != nil {
				return fmt.Errorf("slice %s failed: %w", sig.Name(), errs[i])
			}
			sl := results[i]
			tb.Slices[sig] = sl
			if p := sig.NonKingCount() + 2; p > tb.MaxPieces {
				tb.MaxPieces = p
			}
			if verbose {
				tag := "BUILT"
				if loadedFlags[i] {
					tag = "CACHE"
				}
				fmt.Printf("  [TB8 %s] %-8s legal=%-9d W=%-8d L=%-8d D=%-8d maxDTM=%-3d plies (%d moves) %.3fs\n",
					tag, sig.Name(), sl.LegalCount, sl.WinCount, sl.LossCount, sl.DrawCount,
					sl.MaxDtm, (int(sl.MaxDtm)+1)/2, times[i])
				if sl.MaxDtmFEN != "" {
					fmt.Printf("            maxDTM pos: %s\n", sl.MaxDtmFEN)
				}
			}
		}
	}
	return nil
}

func enumerateCanonicalBoards8x8(slots []pieceSlot, hasPawns bool, g *Geometry) []indexedBoard {
	m := len(slots)
	placed := make([]uint8, m)
	var out []indexedBoard

	var wkList []uint8
	if hasPawns {
		wkList = halfSquares[:]
	} else {
		wkList = t10Squares[:]
	}

	var rec func(depth int, occ uint64, wk, bk uint8, wkIdx int)
	rec = func(depth int, occ uint64, wk, bk uint8, wkIdx int) {
		if depth == m {
			base := EmptyBoard()
			base.Pieces[PieceKing] = (uint64(1) << wk) | (uint64(1) << bk)
			base.Occ[White] |= uint64(1) << wk
			base.Occ[Black] |= uint64(1) << bk
			idxBase := wkIdx*64 + int(bk)
			for i, sl := range slots {
				sq := placed[i]
				bit := uint64(1) << sq
				base.Pieces[sl.Piece] |= bit
				base.Occ[sl.Color] |= bit
				if sl.Piece == PiecePawn {
					idxBase = idxBase*48 + int(sq-8)
				} else {
					idxBase = idxBase*64 + int(sq)
				}
			}
			for side := Color(0); side < 2; side++ {
				b := base
				b.Side = side
				if !b.InCheck(side.Flip(), g) {
					out = append(out, indexedBoard{flatIdx: idxBase*2 + int(side), board: b})
				}
			}
			return
		}
		piece := slots[depth].Piece
		var startSq uint8
		var endSq uint8 = 64
		if piece == PiecePawn {
			startSq = 8
			endSq = 56
		}
		if depth > 0 && slots[depth] == slots[depth-1] {
			if placed[depth-1]+1 > startSq {
				startSq = placed[depth-1] + 1
			}
		}
		for sq := startSq; sq < endSq; sq++ {
			if (occ & (uint64(1) << sq)) != 0 {
				continue
			}
			placed[depth] = sq
			rec(depth+1, occ|(uint64(1)<<sq), wk, bk, wkIdx)
		}
	}

	for wkIdx, wk := range wkList {
		wkBit := uint64(1) << wk
		adjWk := g.KingAttacks[wk] | wkBit
		for bk := uint8(0); bk < 64; bk++ {
			if (adjWk & (uint64(1) << bk)) != 0 {
				continue
			}
			rec(0, wkBit|(uint64(1)<<bk), wk, bk, wkIdx)
		}
	}
	return out
}

// evalEpNode8x8 exactly resolves a double-pawn-push position with legal en passant
// by inspecting the ep capture (which strictly reduces piece count -> already in lowerTB!)
// alongside normal same-slice replies.
func hasLegalEpCapture(b *Board, g *Geometry, v *Variant) bool {
	if b.EpSq == NoSq {
		return false
	}
	var ml MoveList
	GenerateLegalMoves(b, g, v, &ml)
	for i := 0; i < ml.Len; i++ {
		if ml.Moves[i].Flags() == FlagEpCapture {
			return true
		}
	}
	return false
}

func solveSlice8x8(sig MaterialSig, v *Variant, g *Geometry, lowerTB *Tablebase8x8) (*Slice8x8, error) {
	slots := sig.PieceSlots()
	hasPawns := sig.PawnCount() > 0
	tableSize := slice8x8TableSize(slots, hasPawns)

	entries := make([]TbEntry, tableSize)
	legalBoards := enumerateCanonicalBoards8x8(slots, hasPawns, g)
	numLegal := len(legalBoards)

	sl := &Slice8x8{
		Sig:        sig,
		Slots:      slots,
		HasPawns:   hasPawns,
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

	// Extra ephemeral nodes for rare double-pawn-push positions with an immediate legal en passant capture!
	// Storing them directly inside the same retrograde graph makes pawn double-push + en passant 100% EXACT!
	type epExtraNode struct {
		board Board
	}
	var epNodes []epExtraNode
	epMap := make(map[PositionKey]uint32)

	// First discover all reachable legal ep-nodes from our canonical boards
	var moves MoveList
	if hasPawns {
		for _, ib := range legalBoards {
			board := ib.board
			GenerateLegalMoves(&board, g, v, &moves)
			for i := 0; i < moves.Len; i++ {
				if moves.Moves[i].Flags() == FlagDoublePawn {
					next := MakeMove(&board, moves.Moves[i], g, v)
					if hasLegalEpCapture(&next, g, v) {
						// Canonicalize horizontal symmetry (preserving epSq!)
						sym := symTransformForBoard(next.KingSq(White), true)
						if sym != 0 {
							cEp := applySymSq(next.EpSq, sym)
							next = canonicalizeBoard8x8(&next, true)
							next.EpSq = cEp
						}
						k := next.Key()
						if _, ok := epMap[k]; !ok {
							epID := uint32(numLegal + len(epNodes))
							epMap[k] = epID
							epNodes = append(epNodes, epExtraNode{board: next})
						}
					}
				}
			}
		}
	}

	totalNodes := numLegal + len(epNodes)
	remSame := make([]uint16, totalNodes)
	hasDrawEscape := make([]bool, totalNodes)
	hasWinCand := make([]bool, totalNodes)
	worstLossDtm := make([]uint8, totalNodes)
	localEntries := make([]TbEntry, totalNodes)

	type revEdge struct{ child, parent uint32 }
	revEdges := make([]revEdge, 0, totalNodes*8)

	const maxDtmBucket = 255
	var lossBuckets [maxDtmBucket + 1][]uint32
	var winCands [maxDtmBucket + 1][]uint32
	var winBuckets [maxDtmBucket + 1][]uint32

	processNode := func(nid int, board Board) error {
		GenerateLegalMoves(&board, g, v, &moves)
		if moves.Len == 0 {
			if board.InCheck(board.Side, g) {
				localEntries[nid] = TbEntry{Wdl: TbLoss, Dtm: 0}
				lossBuckets[0] = append(lossBuckets[0], uint32(nid))
			} else {
				localEntries[nid] = tbEntryDraw
			}
			return nil
		}

		bestLowerWin := 1000
		for i := 0; i < moves.Len; i++ {
			mv := moves.Moves[i]
			next := MakeMove(&board, mv, g, v)

			if mv.IsCapture() || mv.IsPromotion() {
				next.EpSq = NoSq
				childEntry, ok := lowerTB.Probe(&next)
				if !ok {
					return fmt.Errorf("missing lower TB8 entry for %s (from %s)", next.ToFEN(g, false), sig.Name())
				}
				switch childEntry.Wdl {
				case TbLoss:
					if d := int(childEntry.Dtm) + 1; d < bestLowerWin {
						bestLowerWin = d
					}
				case TbDraw:
					hasDrawEscape[nid] = true
				case TbWin:
					d := uint8(minInt(int(childEntry.Dtm)+1, maxDtmBucket))
					if d > worstLossDtm[nid] {
						worstLossDtm[nid] = d
					}
				}
				continue
			}

			// Same-slice move
			var childNid uint32
			if next.EpSq != NoSq && hasLegalEpCapture(&next, g, v) {
				sym := symTransformForBoard(next.KingSq(White), true)
				if sym != 0 {
					cEp := applySymSq(next.EpSq, sym)
					next = canonicalizeBoard8x8(&next, true)
					next.EpSq = cEp
				}
				var ok bool
				childNid, ok = epMap[next.Key()]
				if !ok {
					return fmt.Errorf("missing ep node in slice %s", sig.Name())
				}
			} else {
				next.EpSq = NoSq
				cb := canonicalizeBoard8x8(&next, hasPawns)
				childFlat := sl.IndexOfCanonicalBoard(&cb)
				childNid = flatToLocal[childFlat]
				if childNid == invalidLocal {
					return fmt.Errorf("invalid child flat idx in slice %s at %s", sig.Name(), cb.ToFEN(g, false))
				}
			}
			remSame[nid]++
			revEdges = append(revEdges, revEdge{child: childNid, parent: uint32(nid)})
		}

		if bestLowerWin < 1000 {
			hasWinCand[nid] = true
			winCands[minInt(bestLowerWin, maxDtmBucket)] = append(winCands[minInt(bestLowerWin, maxDtmBucket)], uint32(nid))
		} else if remSame[nid] == 0 {
			if hasDrawEscape[nid] {
				localEntries[nid] = tbEntryDraw
			} else {
				d := worstLossDtm[nid]
				localEntries[nid] = TbEntry{Wdl: TbLoss, Dtm: d}
				lossBuckets[d] = append(lossBuckets[d], uint32(nid))
			}
		}
		return nil
	}

	for lid, ib := range legalBoards {
		if err := processNode(lid, ib.board); err != nil {
			return nil, err
		}
	}
	for ei, en := range epNodes {
		if err := processNode(numLegal+ei, en.board); err != nil {
			return nil, err
		}
	}

	// Free flatToLocal early to reduce peak memory during BFS
	flatToLocal = nil

	// CSR reverse adjacency
	csrOffsets := make([]int, totalNodes+1)
	for _, e := range revEdges {
		csrOffsets[int(e.child)+1]++
	}
	for i := 0; i < totalNodes; i++ {
		csrOffsets[i+1] += csrOffsets[i]
	}
	csrParents := make([]uint32, len(revEdges))
	cursor := make([]int, totalNodes)
	copy(cursor, csrOffsets[:totalNodes])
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
				sl.MaxDtmFEN = ib.board.ToFEN(g, false)
			}
		case TbLoss:
			sl.LossCount++
			if e.Dtm > sl.MaxDtm {
				sl.MaxDtm = e.Dtm
				sl.MaxDtmFEN = ib.board.ToFEN(g, false)
			}
		case TbDraw:
			sl.DrawCount++
		}
	}

	return sl, nil
}

// Exhaustive independent self-verification of every single legal position in an 8x8 slice!
func verifySlice8x8(sl *Slice8x8, v *Variant, g *Geometry, lowerTB *Tablebase8x8) error {
	legalBoards := enumerateCanonicalBoards8x8(sl.Slots, sl.HasPawns, g)
	var moves MoveList
	for _, ib := range legalBoards {
		board := ib.board
		entry := sl.Entries[ib.flatIdx]
		GenerateLegalMoves(&board, g, v, &moves)
		if moves.Len == 0 {
			if board.InCheck(board.Side, g) {
				if entry.Wdl != TbLoss || entry.Dtm != 0 {
					return fmt.Errorf("TB8 verify: mate not Loss(0) at %s", board.ToFEN(g, false))
				}
			} else if entry.Wdl != TbDraw {
				return fmt.Errorf("TB8 verify: stalemate not Draw at %s", board.ToFEN(g, false))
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
			if mv.IsCapture() || mv.IsPromotion() {
				next.EpSq = NoSq
				var ok bool
				child, ok = lowerTB.Probe(&next)
				if !ok {
					return fmt.Errorf("TB8 verify: missing lower TB at %s", next.ToFEN(g, false))
				}
			} else if next.EpSq != NoSq && hasLegalEpCapture(&next, g, v) {
				// Evaluate exact 1-ply minimax over the ephemeral ep-node
				var epMoves MoveList
				GenerateLegalMoves(&next, g, v, &epMoves)
				epMinLoss, epHasDraw, epMaxWin := 1000, false, 0
				for j := 0; j < epMoves.Len; j++ {
					emv := epMoves.Moves[j]
					enext := MakeMove(&next, emv, g, v)
					enext.EpSq = NoSq
					var gc TbEntry
					if emv.IsCapture() || emv.IsPromotion() {
						var ok bool
						gc, ok = lowerTB.Probe(&enext)
						if !ok {
							return fmt.Errorf("TB8 verify: missing lower TB under ep at %s", enext.ToFEN(g, false))
						}
					} else {
						gc = sl.Probe(&enext)
					}
					switch gc.Wdl {
					case TbLoss:
						if int(gc.Dtm) < epMinLoss {
							epMinLoss = int(gc.Dtm)
						}
					case TbDraw:
						epHasDraw = true
					case TbWin:
						if int(gc.Dtm) > epMaxWin {
							epMaxWin = int(gc.Dtm)
						}
					}
				}
				if epMinLoss < 1000 {
					child = TbEntry{Wdl: TbWin, Dtm: uint8(minInt(epMinLoss+1, 255))}
				} else if epHasDraw {
					child = tbEntryDraw
				} else {
					child = TbEntry{Wdl: TbLoss, Dtm: uint8(minInt(epMaxWin+1, 255))}
				}
			} else {
				next.EpSq = NoSq
				child = sl.Probe(&next)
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
				return fmt.Errorf("TB8 verify: unknown child at %s", board.ToFEN(g, false))
			}
		}

		switch entry.Wdl {
		case TbWin:
			if minLoss == 1000 {
				return fmt.Errorf("TB8 verify: Win without Loss child at %s", board.ToFEN(g, false))
			}
			expected := uint8(minInt(minLoss+1, 255))
			if entry.Dtm != expected {
				return fmt.Errorf("TB8 verify: Win DTM %d != %d at %s", entry.Dtm, expected, board.ToFEN(g, false))
			}
		case TbLoss:
			if minLoss < 1000 || hasDraw {
				return fmt.Errorf("TB8 verify: Loss has non-Win child at %s", board.ToFEN(g, false))
			}
			expected := uint8(minInt(maxWin+1, 255))
			if entry.Dtm != expected {
				return fmt.Errorf("TB8 verify: Loss DTM %d != %d at %s", entry.Dtm, expected, board.ToFEN(g, false))
			}
		case TbDraw:
			if minLoss < 1000 || !hasDraw {
				return fmt.Errorf("TB8 verify: Draw minimax violated at %s", board.ToFEN(g, false))
			}
		default:
			return fmt.Errorf("TB8 verify: unknown entry at %s", board.ToFEN(g, false))
		}
	}
	return nil
}
