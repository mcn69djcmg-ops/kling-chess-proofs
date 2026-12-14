package main

import (
	"bufio"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func materialScoreSide(b *Board, c Color) int {
	return bits.OnesCount64(b.PieceBB(c, PiecePawn))*1 +
		bits.OnesCount64(b.PieceBB(c, PieceKnight))*3 +
		bits.OnesCount64(b.PieceBB(c, PieceBishop))*3 +
		bits.OnesCount64(b.PieceBB(c, PieceRook))*5 +
		bits.OnesCount64(b.PieceBB(c, PieceQueen))*9
}

func materialClassLabel(b *Board, def Color) string {
	att := def.Flip()
	sideStr := func(c Color) string {
		var sb strings.Builder
		for _, pc := range []struct {
			p  Piece
			ch byte
		}{
			{PieceQueen, 'Q'}, {PieceRook, 'R'}, {PieceBishop, 'B'}, {PieceKnight, 'N'},
		} {
			for k := 0; k < bits.OnesCount64(b.PieceBB(c, pc.p)); k++ {
				sb.WriteByte(pc.ch)
			}
		}
		if sb.Len() == 0 {
			sb.WriteString("K")
		}
		if pn := bits.OnesCount64(b.PieceBB(c, PiecePawn)); pn > 0 {
			sb.WriteString("+P")
		}
		return sb.String()
	}
	return sideStr(att) + " vs " + sideStr(def)
}

// cmdBenchFortress runs our Zero-Trust Theorem v1-v5 Fortress Provers across an external EPD/FEN suite
// (e.g. OpenBench fortresses_150_250.epd), immediately verifies EVERY certificate with Zero-Trust checks,
// exports verified JSON certificates to `--out-dir`, and prints a full breakdown of proven vs unproven classes!
func cmdBenchFortress(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: chess-solver bench-fortress <epd_file> [--limit <N>] [--reactive] [--hybrid] [--tb8 <dir>] [--out-dir <dir>]")
		os.Exit(1)
	}
	epdPath := args[0]
	limit := getOptInt(args, "--limit", 0)
	useReactive := hasFlag(args, "--reactive")
	useHybrid := hasFlag(args, "--hybrid")
	defaultThreads := runtime.NumCPU()
	if useReactive || useHybrid {
		// v4B/v5 already parallelize internally across all CPU cores inside computeFixpointBitmap!
		defaultThreads = 1
	}
	threads := getOptInt(args, "--threads", defaultThreads)
	if threads < 1 {
		threads = 1
	}
	maxStates := getOptInt(args, "--max-states", 120_000)
	recDepth := getOptInt(args, "--rec-depth", 1)
	timeoutMs := getOptInt(args, "--timeout-ms", 1500)
	outDir, hasOutDir := getOpt(args, "--out-dir")
	if hasOutDir {
		_ = os.MkdirAll(outDir, 0o755)
	}

	var tb8 *Tablebase8x8
	if tb8Dir, ok := getOpt(args, "--tb8"); ok {
		tb8 = NewTablebase8x8(tb8Dir)
		nLoaded, err := tb8.LoadAllFromDir()
		if err != nil {
			panic(err)
		}
		fmt.Printf("Indexed %d verified 8x8 tablebase slices from %s (lazy on-demand 5/6-piece)\n", nLoaded, tb8Dir)
	}

	f, err := os.Open(epdPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed opening %s: %v\n", epdPath, err)
		os.Exit(1)
	}
	defer f.Close()

	v := VariantStandard8x8
	g := NewGeometry(8, 8)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 4*1024*1024)

	type jobRec struct {
		idx int
		fen string
		b   Board
	}
	var jobs []jobRec
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if semi := strings.IndexByte(line, ';'); semi >= 0 {
			line = strings.TrimSpace(line[:semi])
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		fen := strings.Join(fields[:4], " ") + " 0 1"
		b, err := BoardFromFEN(fen, g)
		if err != nil || !b.IsLegalBoardPosition(g) {
			continue
		}
		jobs = append(jobs, jobRec{idx: len(jobs) + 1, fen: fen, b: b})
		if limit > 0 && len(jobs) >= limit {
			break
		}
	}
	total := len(jobs)

	type hitRec struct {
		idx     int
		fen     string
		def     Color
		pieces  int
		matDiff int
		method  string
		elapsed float64
		certOut string
	}

	t0 := time.Now()
	var mu sync.Mutex
	var hits []hitRec
	unprovenClasses := make(map[string]int)
	provenByMethod := make(map[string]int)
	var nextJob atomic.Int32
	var doneCnt atomic.Int32

	var wg sync.WaitGroup
	for wi := 0; wi < threads; wi++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				ji := int(nextJob.Add(1) - 1)
				if ji >= total {
					return
				}
				job := jobs[ji]
				b := job.b
				fen := job.fen

				wMat := materialScoreSide(&b, White)
				bMat := materialScoreSide(&b, Black)
				var defs []Color
				if wMat < bMat {
					defs = []Color{White}
				} else if bMat < wMat {
					defs = []Color{Black}
				} else {
					defs = []Color{Black, White}
				}

				proved := false
				for _, def := range defs {
					ts := time.Now()
					if cert, ok := ProveAbstractFortress(&b, def, g, &v); ok {
						if err := VerifyFortressCertificate(&b, cert, g, &v); err != nil {
							fmt.Fprintf(os.Stderr, "FATAL VERIFY ERROR on #%d (%s): %v\n", job.idx, fen, err)
							os.Exit(2)
						}
						mName := "v1-v4A_ABSTRACT"
						certPath := ""
						if hasOutDir {
							certPath = filepath.Join(outDir, fmt.Sprintf("openbench_%04d_%dp_%s.json", job.idx, b.PieceCount(), def))
							_ = cert.SaveJSON(certPath, g)
						}
						hr := hitRec{
							idx: job.idx, fen: fen, def: def, pieces: b.PieceCount(),
							matDiff: materialScoreSide(&b, def.Flip()) - materialScoreSide(&b, def),
							method: mName, elapsed: time.Since(ts).Seconds(), certOut: certPath,
						}
						mu.Lock()
						hits = append(hits, hr)
						provenByMethod[mName]++
						fmt.Printf("  [HIT #%04d] %2dp | att+%2d | %-15s | def=%-5s | %.3fs | %s\n",
							hr.idx, hr.pieces, hr.matDiff, hr.method, hr.def, hr.elapsed, hr.fen)
						mu.Unlock()
						proved = true
						break
					}
					if useReactive {
						var dl time.Time
						if timeoutMs > 0 {
							dl = time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
						}
						if rcert, ok := ProveReactiveFortressWithLimit(&b, def, tb8, g, &v, recDepth, maxStates, dl); ok {
							if err := VerifyReactiveFortressCertificate(&b, rcert, tb8, g, &v); err != nil {
								fmt.Fprintf(os.Stderr, "FATAL REACTIVE VERIFY ERROR on #%d (%s): %v\n", job.idx, fen, err)
								os.Exit(2)
							}
							mName := "v4B_REACTIVE"
							certPath := ""
							if hasOutDir {
								certPath = filepath.Join(outDir, fmt.Sprintf("openbench_%04d_%dp_%s_v4b.json", job.idx, b.PieceCount(), def))
								_ = rcert.SaveJSON(certPath)
							}
							hr := hitRec{
								idx: job.idx, fen: fen, def: def, pieces: b.PieceCount(),
								matDiff: materialScoreSide(&b, def.Flip()) - materialScoreSide(&b, def),
								method: mName, elapsed: time.Since(ts).Seconds(), certOut: certPath,
							}
							mu.Lock()
							hits = append(hits, hr)
							provenByMethod[mName]++
							fmt.Printf("  [HIT #%04d] %2dp | att+%2d | %-15s | def=%-5s | %.3fs | %s\n",
								hr.idx, hr.pieces, hr.matDiff, hr.method, hr.def, hr.elapsed, hr.fen)
							mu.Unlock()
							proved = true
							break
						}
					}
					if useHybrid {
						var dl time.Time
						if timeoutMs > 0 {
							dl = time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
						}
						if hcert, ok := ProveHybridFortressWithLimit(&b, def, g, &v, recDepth, maxStates, dl); ok {
							if err := VerifyHybridFortressCertificate(&b, hcert, g, &v); err != nil {
								fmt.Fprintf(os.Stderr, "FATAL HYBRID VERIFY ERROR on #%d (%s): %v\n", job.idx, fen, err)
								os.Exit(2)
							}
							mName := "v5_HYBRID"
							certPath := ""
							if hasOutDir {
								certPath = filepath.Join(outDir, fmt.Sprintf("openbench_%04d_%dp_%s_v5.json", job.idx, b.PieceCount(), def))
								_ = hcert.SaveJSON(certPath)
							}
							hr := hitRec{
								idx: job.idx, fen: fen, def: def, pieces: b.PieceCount(),
								matDiff: materialScoreSide(&b, def.Flip()) - materialScoreSide(&b, def),
								method: mName, elapsed: time.Since(ts).Seconds(), certOut: certPath,
							}
							mu.Lock()
							hits = append(hits, hr)
							provenByMethod[mName]++
							fmt.Printf("  [HIT #%04d] %2dp | att+%2d | %-15s | def=%-5s | %.3fs | %s\n",
								hr.idx, hr.pieces, hr.matDiff, hr.method, hr.def, hr.elapsed, hr.fen)
							mu.Unlock()
							proved = true
							break
						}
					}
				}
				if !proved {
					cls := materialClassLabel(&b, defs[0])
					mu.Lock()
					unprovenClasses[cls]++
					mu.Unlock()
				}
				d := doneCnt.Add(1)
				if d%100 == 0 {
					mu.Lock()
					fmt.Printf("  [PROGRESS] %d/%d scanned (%.1fs), %d ZERO-TRUST PROVEN so far...\n",
						d, total, time.Since(t0).Seconds(), len(hits))
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	fmt.Printf("\n=== EXTERNAL BENCHMARK SUMMARY (%s) ===\n", epdPath)
	fmt.Printf("Scanned %d unseen real-world positions in %.2fs | ZERO-TRUST PROVEN: %d (%.2f%%)\n",
		total, time.Since(t0).Seconds(), len(hits), 100.0*float64(len(hits))/maxF(float64(total), 1))
	for k, cnt := range provenByMethod {
		fmt.Printf("  %-22s: %d\n", k, cnt)
	}
	if len(hits) > 0 {
		// Sort hits by pieces desc, then matDiff desc to highlight biggest breakthroughs!
		sort.Slice(hits, func(i, j int) bool {
			if hits[i].pieces != hits[j].pieces {
				return hits[i].pieces > hits[j].pieces
			}
			return hits[i].matDiff > hits[j].matDiff
		})
		show := len(hits)
		if show > 25 {
			show = 25
		}
		fmt.Printf("\nTop %d Proven Unseen Real-World Fortresses (sorted by piece count & material deficit):\n", show)
		for i := 0; i < show; i++ {
			h := hits[i]
			fmt.Printf("  #%-4d | %2dp | att+%2d | %-14s | def=%-5s | %.4fs | %s\n",
				h.idx, h.pieces, h.matDiff, h.method, h.def, h.elapsed, h.fen)
		}
	}

	// Print Top 12 Unproven Material Classes (guides Theorem v6 design!)
	type kv struct {
		k string
		v int
	}
	var uc []kv
	for k, cnt := range unprovenClasses {
		uc = append(uc, kv{k, cnt})
	}
	sort.Slice(uc, func(i, j int) bool { return uc[i].v > uc[j].v })
	fmt.Printf("\nTop 12 Unproven Real-World Fortress Classes (Targets for Theorem v6):\n")
	for i := 0; i < len(uc) && i < 12; i++ {
		fmt.Printf("  %-22s: %d positions\n", uc[i].k, uc[i].v)
	}
}
