package main

import (
	"math/rand"
	"testing"
)

func TestTB6EncodingAndQuadBijection(t *testing.T) {
	// 1. Exhaustive bijection check of ALL C(64, 4) = 635,376 4-identical-piece indices!
	const totalQuads = 64 * 63 * 62 * 61 / 24
	for val := 0; val < totalQuads; val++ {
		a, b, c, d := decodeQuad(val, 64)
		if !(a < b && b < c && c < d && d < 64) {
			t.Fatalf("decodeQuad(%d) out of order: %d,%d,%d,%d", val, a, b, c, d)
		}
		if got := encodeQuad(int(a), int(b), int(c), int(d)); got != val {
			t.Fatalf("quad round-trip mismatch: val=%d -> (%d,%d,%d,%d) -> %d", val, a, b, c, d, got)
		}
	}

	// 2. 1-byte exact WDL+DTM parity encoding round-trip (Win odd 1..253, Loss even 0..250)
	for d := 1; d <= 253; d += 2 {
		code := tb6EncodeWin(d)
		e := tb6DecodeEntry(code)
		if e.Wdl != TbWin || int(e.Dtm) != d {
			t.Fatalf("tb6 win round-trip failed for d=%d: code=%d got=%v", d, code, e)
		}
	}
	for d := 0; d <= 250; d += 2 {
		code := tb6EncodeLoss(d)
		e := tb6DecodeEntry(code)
		if e.Wdl != TbLoss || int(e.Dtm) != d {
			t.Fatalf("tb6 loss round-trip failed for d=%d: code=%d got=%v", d, code, e)
		}
	}
	if e := tb6DecodeEntry(tb6DrawOrUnknown); e.Wdl != TbDraw || e.Dtm != 0 {
		t.Fatalf("tb6 draw decode mismatch: %v", e)
	}
	t.Logf("All %d quad indices + all Win/Loss 1-byte parity encodings verified 100%% bijective!", totalQuads)
}

func TestTB6PredecessorForwardBijection(t *testing.T) {
	// Verify that for BOTH symmetric (KRRvKRR, WTM-only!) and asymmetric (KRRRRvK, KRRvKBB) 6-piece slices,
	// EVERY legal quiet move p -> u implies u's forEachQuietPredecessor emits p, AND EVERY predecessor
	// emitted by u has a legal quiet move back to u!
	v, _ := FindVariant("standard8x8")
	v.AllowCastling = false
	v.AllowDoublePawnPush = false
	g := NewGeometry(8, 8)
	rng := rand.New(rand.NewSource(20261214))

	for _, sigName := range []string{"KRRvKRR", "KBBvKBB", "KRRRRvK", "KRRvKBB"} {
		sig, err := ParseMaterialSig(sigName)
		if err != nil {
			t.Fatal(err)
		}
		cs, err := newCompactSlice6Layout(sig.CanonicalColor())
		if err != nil {
			t.Fatal(err)
		}

		checked := 0
		var ml MoveList
		for attempts := 0; attempts < 50000 && checked < 600; attempts++ {
			idx := uint32(rng.Uint64() % cs.TableSize)
			p, ok := cs.DecodeIndex(idx, g)
			if !ok {
				continue
			}
			// Round-trip IndexOfCanonicalBoard
			if got := cs.IndexOfCanonicalBoard(&p); got != idx {
				t.Fatalf("%s round-trip index mismatch: idx=%d got=%d fen=%s", sigName, idx, got, p.ToFEN(g, false))
			}

			// Forward check: every quiet child u of p MUST list idx as a predecessor!
			GenerateLegalMoves(&p, g, &v, &ml)
			for i := 0; i < ml.Len; i++ {
				mv := ml.Moves[i]
				if mv.IsCapture() {
					continue
				}
				next := MakeMove(&p, mv, g, &v)
				uIdx := cs.resolveSameChild(&next)
				u, uok := cs.DecodeIndex(uIdx, g)
				if !uok {
					t.Fatalf("%s child uIdx=%d failed DecodeIndex (from %s mv=%s)", sigName, uIdx, p.ToFEN(g, false), mv.UCI(g))
				}
				foundBack := false
				cs.forEachQuietPredecessor(&u, g, func(predIdx uint32) {
					if predIdx == idx {
						foundBack = true
					}
				})
				if !foundBack {
					t.Fatalf("%s MISSING REVERSE EDGE! forward %s (idx=%d) --%s--> %s (uIdx=%d) not emitted by forEachQuietPredecessor!",
						sigName, p.ToFEN(g, false), idx, mv.UCI(g), u.ToFEN(g, false), uIdx)
				}
			}

			// Backward check: every predecessor predIdx emitted by p MUST have a quiet move whose resolveSameChild == idx!
			cs.forEachQuietPredecessor(&p, g, func(predIdx uint32) {
				pb, pok := cs.DecodeIndex(predIdx, g)
				if !pok {
					t.Fatalf("%s emitted ILLEGAL predIdx=%d from %s", sigName, predIdx, p.ToFEN(g, false))
				}
				var pml MoveList
				GenerateLegalMoves(&pb, g, &v, &pml)
				foundFwd := false
				for i := 0; i < pml.Len; i++ {
					if pml.Moves[i].IsCapture() {
						continue
					}
					nxt := MakeMove(&pb, pml.Moves[i], g, &v)
					if cs.resolveSameChild(&nxt) == idx {
						foundFwd = true
						break
					}
					// If p has both kings on diagonal, diagonal twin is also valid!
					cwk, cbk := p.KingSq(White), p.KingSq(Black)
					if (cwk&7) == (cwk>>3) && (cbk&7) == (cbk>>3) {
						dp := diagFlipBoard8x8(&p)
						if cs.resolveSameChild(&nxt) == cs.IndexOfCanonicalBoard(&dp) {
							foundFwd = true
							break
						}
					}
				}
				if !foundFwd {
					t.Fatalf("%s SPURIOUS REVERSE EDGE! pred %s (predIdx=%d) has NO quiet move to %s (idx=%d)!",
						sigName, pb.ToFEN(g, false), predIdx, p.ToFEN(g, false), idx)
				}
			})
			checked++
		}
		t.Logf("[TB6 BIJECTION] %-8s (symmetric=%-5v table=%d): %d random boards 100%% forward<->backward exact!",
			sigName, cs.Symmetric, cs.TableSize, checked)
	}
}

func TestTB6Wdl64BitBijectionOnKQRvKRRAndKQQvKRR(t *testing.T) {
	v, _ := FindVariant("standard8x8")
	v.AllowCastling = false
	v.AllowDoublePawnPush = false
	g := NewGeometry(8, 8)
	rng := rand.New(rand.NewSource(20261215))

	for _, sigName := range []string{"KQQvKRR", "KQRvKRR", "KRRvKBB"} {
		sig, err := ParseMaterialSig(sigName)
		if err != nil {
			t.Fatal(err)
		}
		ws, err := newWdlSlice6Layout(sig.CanonicalColor())
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		var ml MoveList
		for attempts := 0; attempts < 50000 && checked < 500; attempts++ {
			idx := rng.Uint64() % ws.TableSize
			p, ok := ws.DecodeIndex64(idx, g)
			if !ok {
				continue
			}
			if got := ws.IndexOfCanonicalBoard64(&p); got != idx {
				t.Fatalf("%s 64-bit round-trip mismatch: idx=%d got=%d fen=%s", sigName, idx, got, p.ToFEN(g, false))
			}
			GenerateLegalMoves(&p, g, &v, &ml)
			for i := 0; i < ml.Len; i++ {
				mv := ml.Moves[i]
				if mv.IsCapture() {
					continue
				}
				next := MakeMove(&p, mv, g, &v)
				uIdx := ws.resolveSameChild64(&next)
				u, uok := ws.DecodeIndex64(uIdx, g)
				if !uok {
					t.Fatalf("%s child uIdx=%d illegal", sigName, uIdx)
				}
				foundBack := false
				ws.forEachQuietPredecessor64(&u, g, func(predIdx uint64) {
					if predIdx == idx {
						foundBack = true
					}
				})
				if !foundBack {
					t.Fatalf("%s MISSING 64-BIT REVERSE EDGE %s --%s--> %s", sigName, p.ToFEN(g, false), mv.UCI(g), u.ToFEN(g, false))
				}
			}
			checked++
		}
		t.Logf("[TB6W 64-BIT BIJECTION] %-8s (table=%d >uint32=%v): %d random boards 100%% exact!",
			sigName, ws.TableSize, ws.TableSize > 0xFFFFFFFF, checked)
	}
}

func TestTB6WdlExactBitForBitMatchAgainstDTM_KRRRRvK(t *testing.T) {
	tbDir := "../tablebases8x8"
	sig, _ := ParseMaterialSig("KRRRRvK")
	tb := NewTablebase8x8(tbDir)
	dtmSlice, ok := tb.LoadCompactSlice6(sig)
	if !ok {
		t.Skip("KRRRRvK.tb6.gz not present in ../tablebases8x8")
	}
	for _, d5 := range Immediate5PieceCaptureDeps(sig) {
		cs5, ok5 := tb.LoadCompactSlice(d5)
		if !ok5 {
			t.Skipf("missing 5p dep %s", d5.Name())
		}
		tb.CompactSlices[d5] = cs5
		if tb.MaxPieces < 5 {
			tb.MaxPieces = 5
		}
	}

	ws, err := SolveWdlSlice6(sig, tb, true, true)
	if err != nil {
		t.Fatalf("SolveWdlSlice6(KRRRRvK) failed: %v", err)
	}
	if ws.LegalCount != dtmSlice.LegalCount || ws.WinCount != dtmSlice.WinCount ||
		ws.LossCount != dtmSlice.LossCount || ws.DrawCount != dtmSlice.DrawCount {
		t.Fatalf("KRRRRvK count mismatch: WDL=(legal=%d W=%d L=%d D=%d) vs DTM=(legal=%d W=%d L=%d D=%d)",
			ws.LegalCount, ws.WinCount, ws.LossCount, ws.DrawCount,
			dtmSlice.LegalCount, dtmSlice.WinCount, dtmSlice.LossCount, dtmSlice.DrawCount)
	}

	g := NewGeometry(8, 8)
	mismatches := 0
	for idx := uint64(0); idx < ws.TableSize; idx++ {
		if _, ok := ws.DecodeIndex64(idx, g); !ok {
			continue
		}
		dtmW := tb6DecodeEntry(dtmSlice.Entries[idx]).Wdl
		code := (ws.Words[idx>>5] >> ((idx & 31) * 2)) & 3
		var gotW TbWdl
		switch code {
		case wdl2Win:
			gotW = TbWin
		case wdl2Loss:
			gotW = TbLoss
		default:
			gotW = TbDraw
		}
		if gotW != dtmW {
			mismatches++
			if mismatches <= 5 {
				b, _ := ws.DecodeIndex64(idx, g)
				t.Errorf("MISMATCH at idx=%d (%s): WDL=%v DTM=%v", idx, b.ToFEN(g, false), gotW, dtmW)
			}
		}
	}
	if mismatches > 0 {
		t.Fatalf("Total bit-for-bit WDL mismatches vs DTM on KRRRRvK: %d", mismatches)
	}
	t.Logf("100.000000%% BIT-FOR-BIT EXACT WDL MATCH ACROSS ALL %d LEGAL POSITIONS OF KRRRRvK (W=%d L=%d D=%d)!",
		ws.LegalCount, ws.WinCount, ws.LossCount, ws.DrawCount)
}
