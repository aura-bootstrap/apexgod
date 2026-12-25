// Command dialect-cli runs short-drama dialect conversion against a specified
// (normally isolated lab) model-center URL and writes a JSON timing/VRAM report.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"apexgod/engine/internal/dialect"
)

type vramSampler struct {
	mu      sync.Mutex
	samples []int
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	done    chan struct{}
}

func startVramSampler(ctx context.Context, binary string, intervalMS int) (*vramSampler, error) {
	if intervalMS <= 0 {
		intervalMS = 200
	}
	sctx, cancel := context.WithCancel(ctx)
	// nvidia-smi expects -lms and value as separate arguments on Windows.
	cmd := exec.CommandContext(sctx, binary, "--query-gpu=memory.used", "--format=csv,noheader,nounits", "-lms", strconv.Itoa(intervalMS))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	s := &vramSampler{cmd: cmd, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			v, err := strconv.Atoi(line)
			if err != nil || v < 0 {
				continue
			}
			s.mu.Lock()
			if len(s.samples) < 200000 {
				s.samples = append(s.samples, v)
			}
			s.mu.Unlock()
		}
	}()
	return s, nil
}

func (s *vramSampler) Stop() int {
	s.cancel()
	_ = s.cmd.Wait()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.samples) == 0 {
		return 0
	}
	return s.samples[len(s.samples)-1]
}

func (s *vramSampler) Stats(intervalMS int) dialect.VramReport {
	s.mu.Lock()
	cp := append([]int(nil), s.samples...)
	s.mu.Unlock()
	r := dialect.VramReport{Source: "nvidia-smi --query-gpu=memory.used (-lms loopback sampling)", SampleIntervalMS: intervalMS}
	if len(cp) == 0 {
		return r
	}
	r.Samples = len(cp)
	// Baseline = median of the first ~2 seconds of samples taken before pipeline start.
	nBase := len(cp) / 10
	if nBase < 1 {
		nBase = 1
	}
	if nBase > 20 {
		nBase = 20
	}
	baseSlice := append([]int(nil), cp[:nBase]...)
	for i := 0; i < len(baseSlice); i++ {
		for j := i + 1; j < len(baseSlice); j++ {
			if baseSlice[j] < baseSlice[i] {
				baseSlice[i], baseSlice[j] = baseSlice[j], baseSlice[i]
			}
		}
	}
	r.BaselineUsedMiB = baseSlice[len(baseSlice)/2]
	peak := 0
	for _, v := range cp {
		if v > peak {
			peak = v
		}
	}
	r.PeakUsedMiB = peak
	r.PeakDeltaMiB = peak - r.BaselineUsedMiB
	r.AfterJobUsedMiB = cp[len(cp)-1]
	return r
}

func checkProtectedCenter(rawURL string, allow bool) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "http" {
		return fmt.Errorf("center URL must be http loopback: %s", rawURL)
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil || host != "127.0.0.1" {
		return fmt.Errorf("center URL must use explicit 127.0.0.1 host: %s", rawURL)
	}
	if allow {
		return nil
	}
	switch portStr {
	case "18120", "18121", "18122", "18220", "18221", "18222":
		return fmt.Errorf("refusing protected formal/isolated center port %s without --allow-protected-port", portStr)
	}
	return nil
}

func main() {
	center := flag.String("center", "", "model center base URL (e.g. http://127.0.0.1:19531); defaults to APEXGOD_MODEL_CENTER_URL")
	input := flag.String("input", "", "input video absolute path")
	out := flag.String("out", "", "output dialect mp4 absolute path")
	work := flag.String("work-dir", "", "scratch work dir for this run")
	ffmpegBin := flag.String("ffmpeg-bin", "", "directory containing ffmpeg.exe and ffprobe.exe")
	route := flag.String("route", "", "dialect route key (e.g. s2s | cosy3 | qwen3tts or Sichuan timbre-preserving routes)")
	dialectName := flag.String("dialect", "sichuan", "target dialect id (routes with fixed dialect override this)")
	ref := flag.String("ref", "", "dialect reference WAV path (required for s2s)")
	refNote := flag.String("ref-note", "", "provenance note for reference audio")
	speaker := flag.String("speaker", "", "speaker id override (qwen3tts: Eric/Dylan)")
	style := flag.String("style", "", "style tag: happy|angry|sad|excited|serious")
	rewriteVariant := flag.String("rewrite-variant", os.Getenv("DIALECT_REWRITE_VARIANT"), "dialect.rewrite prompt variant ('' or rich for sichuan); defaults to DIALECT_REWRITE_VARIANT")
	maxSegSec := flag.Float64("max-seg-sec", 6.0, "max merged segment seconds")
	maxChars := flag.Int("max-chars", 32, "max merged segment Chinese characters")
	reportPath := flag.String("report", "", "report JSON output path (default <out>.dialect.json)")
	smiBin := flag.String("nvidia-smi", "nvidia-smi", "nvidia-smi binary path")
	intervalMS := flag.Int("vram-interval-ms", 200, "VRAM sampling interval ms")
	allowProtected := flag.Bool("allow-protected-port", false, "allow protected formal/isolated ports")
	flag.Parse()

	centerURL := strings.TrimSpace(*center)
	if centerURL == "" {
		centerURL = strings.TrimSpace(os.Getenv("APEXGOD_MODEL_CENTER_URL"))
	}
	if centerURL == "" {
		log.Fatal("--center or APEXGOD_MODEL_CENTER_URL is required")
	}
	if err := checkProtectedCenter(centerURL, *allowProtected); err != nil {
		log.Fatal(err)
	}
	if *input == "" || *out == "" || *route == "" || *ffmpegBin == "" {
		log.Fatal("--input, --out, --route and --ffmpeg-bin are required")
	}
	inAbs, err := filepath.Abs(*input)
	if err != nil {
		log.Fatal(err)
	}
	outAbs, err := filepath.Abs(*out)
	if err != nil {
		log.Fatal(err)
	}
	workDir := *work
	if workDir == "" {
		workDir = outAbs + ".work"
	}
	workAbs, err := filepath.Abs(workDir)
	if err != nil {
		log.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Baseline warm-up sampling for 2 seconds before starting the pipeline.
	sampler, err := startVramSampler(ctx, *smiBin, *intervalMS)
	if err != nil {
		log.Fatalf("start nvidia-smi sampler: %v", err)
	}
	time.Sleep(2200 * time.Millisecond)

	started := time.Now()
	rep, runErr := dialect.Run(ctx, dialect.Options{
		Route:          *route,
		Dialect:        *dialectName,
		CenterURL:      centerURL,
		InputVideo:     inAbs,
		OutputVideo:    outAbs,
		WorkDir:        workAbs,
		FfmpegBinDir:   *ffmpegBin,
		ReferenceWAV:   *ref,
		Speaker:        *speaker,
		Style:          *style,
		RewriteVariant: *rewriteVariant,
		MaxSegmentSec:  *maxSegSec,
		MaxChars:       *maxChars,
	}, func(format string, args ...any) {
		log.Printf(format, args...)
	})
	_ = sampler.Stop()
	vr := sampler.Stats(*intervalMS)

	if runErr != nil {
		// Write failure diagnostics JSON alongside output for reproducibility.
		failure := map[string]any{
			"schema": 1, "ok": false, "error": runErr.Error(),
			"route": *route, "dialect": *dialectName, "center_url": centerURL,
			"elapsed_ms": time.Since(started).Milliseconds(), "vram": vr,
		}
		raw, _ := json.MarshalIndent(failure, "", "  ")
		_ = os.WriteFile(outAbs+".failed.json", append(raw, '\n'), 0o600)
		log.Fatalf("dialect conversion failed: %v", runErr)
	}
	rep.Vram = &vr
	rep.ReferenceNote = *refNote

	rp := *reportPath
	if rp == "" {
		rp = outAbs + ".dialect.json"
	}
	rpAbs, err := filepath.Abs(rp)
	if err != nil {
		log.Fatal(err)
	}
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(rpAbs, append(raw, '\n'), 0o600); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("DIALECT_OK route=%s dialect=%s segments=%d total_ms=%d convert_ms=%d rewrite_ms=%d peak_vram_delta_mib=%d report=%s\n",
		rep.Route, rep.Dialect, rep.SegmentCount, rep.Timings.TotalMS, rep.Timings.ConvertMS, rep.Timings.RewriteMS, vr.PeakDeltaMiB, rpAbs)
}
