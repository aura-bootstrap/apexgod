// Package media provides context-aware FFmpeg/FFprobe access for subtitle
// removal. It deliberately contains no model, Python, or network execution.
package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// Range is a half-open source interval in seconds. Zero End means the rest of
// the input only at API boundaries; NewFrameReader validates concrete ranges.
type Range struct {
	Start float64
	End   float64
}

func (r Range) Duration() float64 { return r.End - r.Start }

type binariesKey struct{}

type Binaries struct {
	FFmpeg  string
	FFprobe string
}

func WithBinaries(ctx context.Context, binaries Binaries) context.Context {
	return context.WithValue(ctx, binariesKey{}, binaries)
}

func FFmpeg() string  { return binary("FENGSHEN_FFMPEG", "DESUB_FFMPEG", "ffmpeg") }
func FFprobe() string { return binary("FENGSHEN_FFPROBE", "DESUB_FFPROBE", "ffprobe") }

func FFmpegFor(ctx context.Context) string {
	if binaries, ok := ctx.Value(binariesKey{}).(Binaries); ok && binaries.FFmpeg != "" {
		return binaries.FFmpeg
	}
	return FFmpeg()
}

func FFprobeFor(ctx context.Context) string {
	if binaries, ok := ctx.Value(binariesKey{}).(Binaries); ok && binaries.FFprobe != "" {
		return binaries.FFprobe
	}
	return FFprobe()
}

func binary(primary, legacy, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(primary)); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv(legacy)); v != "" {
		return v
	}
	return fallback
}

// CPUWorkers bounds both detector workers and encoder threads.
func CPUWorkers() int {
	w := runtime.NumCPU() * 4 / 5
	if w > 16 {
		w = 16
	}
	if w < 1 {
		w = 1
	}
	return w
}

type MasteringDisplay struct {
	Rx, Ry, Gx, Gy, Bx, By, Wx, Wy int
	MaxLum, MinLum                 int
}

type MediaInfo struct {
	Path            string            `json:"path"`
	W               int               `json:"width"`
	H               int               `json:"height"`
	FPS             float64           `json:"fps"`
	Duration        float64           `json:"duration"`
	Rotation        int               `json:"rotation"`
	VCodec          string            `json:"vcodec"`
	PixFmt          string            `json:"pix_fmt,omitempty"`
	BitDepth        int               `json:"bit_depth,omitempty"`
	ColorRange      string            `json:"color_range,omitempty"`
	ColorSpace      string            `json:"color_space,omitempty"`
	ColorTransfer   string            `json:"color_transfer,omitempty"`
	ColorPrimaries  string            `json:"color_primaries,omitempty"`
	MasterDisplay   *MasteringDisplay `json:"master_display,omitempty"`
	MaxCLL          int               `json:"max_cll,omitempty"`
	MaxFALL         int               `json:"max_fall,omitempty"`
	DoVi            bool              `json:"dovi,omitempty"`
	HasAudio        bool              `json:"has_audio"`
	SubtitleStreams int               `json:"subtitle_streams"`
	NBytes          int64             `json:"bytes"`
}

func (mi *MediaInfo) ColorEncodeArgs() []string {
	var args []string
	add := func(flag, value string) {
		if value != "" && value != "unknown" {
			args = append(args, flag, value)
		}
	}
	add("-color_range", mi.ColorRange)
	add("-colorspace", mi.ColorSpace)
	add("-color_trc", mi.ColorTransfer)
	add("-color_primaries", mi.ColorPrimaries)
	return args
}

func (mi *MediaInfo) IsHDR() bool {
	return mi.MasterDisplay != nil || mi.ColorTransfer == "smpte2084" || mi.ColorTransfer == "arib-std-b67"
}

// EncodeProfile retains SDR/HDR base-layer fidelity. Dolby Vision RPU cannot
// be preserved by this traditional path and is reported by the pipeline.
func (mi *MediaInfo) EncodeProfile() (codec, pixFmt string, extra []string) {
	codec, pixFmt = "libx264", "yuv420p"
	if mi.BitDepth >= 10 || mi.IsHDR() {
		codec, pixFmt = "libx265", "yuv420p10le"
		extra = append(extra, "-tag:v", "hvc1")
		if md := mi.MasterDisplay; md != nil {
			extra = append(extra, "-x265-params", fmt.Sprintf(
				"master-display=G(%d,%d)B(%d,%d)R(%d,%d)WP(%d,%d)L(%d,%d):max-cll=%d,%d",
				md.Gx, md.Gy, md.Bx, md.By, md.Rx, md.Ry, md.Wx, md.Wy,
				md.MaxLum, md.MinLum, mi.MaxCLL, mi.MaxFALL))
		} else if mi.MaxCLL > 0 {
			extra = append(extra, "-x265-params", fmt.Sprintf("max-cll=%d,%d", mi.MaxCLL, mi.MaxFALL))
		}
	}
	return codec, pixFmt, extra
}

// Go's encoding/json matches case-insensitively, but not snake_case names
// without tags. These aliases make the raw probe structure explicit below.
type rawStream struct {
	CodecType        string `json:"codec_type"`
	CodecName        string `json:"codec_name"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	PixFmt           string `json:"pix_fmt"`
	BitsPerRawSample string `json:"bits_per_raw_sample"`
	ColorRange       string `json:"color_range"`
	ColorSpace       string `json:"color_space"`
	ColorTransfer    string `json:"color_transfer"`
	ColorPrimaries   string `json:"color_primaries"`
	AvgFrameRate     string `json:"avg_frame_rate"`
	RFrameRate       string `json:"r_frame_rate"`
	SideDataList     []struct {
		SideDataType string  `json:"side_data_type"`
		Rotation     float64 `json:"rotation"`
		RedX         string  `json:"red_x"`
		RedY         string  `json:"red_y"`
		GreenX       string  `json:"green_x"`
		GreenY       string  `json:"green_y"`
		BlueX        string  `json:"blue_x"`
		BlueY        string  `json:"blue_y"`
		WhiteX       string  `json:"white_point_x"`
		WhiteY       string  `json:"white_point_y"`
		MinLuminance string  `json:"min_luminance"`
		MaxLuminance string  `json:"max_luminance"`
		MaxContent   int     `json:"max_content"`
		MaxAverage   int     `json:"max_average"`
	} `json:"side_data_list"`
}

func Probe(ctx context.Context, path string) (*MediaInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{"-v", "error", "-print_format", "json", "-show_streams", "-show_format", path}
	out, err := output(ctx, FFprobeFor(ctx), args...)
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	var rp struct {
		Streams []rawStream `json:"streams"`
		Format  struct {
			Duration string `json:"duration"`
			Size     string `json:"size"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &rp); err != nil {
		return nil, fmt.Errorf("ffprobe json: %w", err)
	}
	mi := &MediaInfo{Path: path}
	for _, s := range rp.Streams {
		switch s.CodecType {
		case "video":
			if mi.W != 0 {
				continue
			}
			w, h, rot := s.Width, s.Height, 0
			var md *MasteringDisplay
			cll, fall := 0, 0
			for _, sd := range s.SideDataList {
				switch {
				case sd.Rotation != 0:
					rot = int(sd.Rotation)
				case sd.SideDataType == "Mastering display metadata":
					md = &MasteringDisplay{
						Rx: ratNum(sd.RedX, 50000), Ry: ratNum(sd.RedY, 50000),
						Gx: ratNum(sd.GreenX, 50000), Gy: ratNum(sd.GreenY, 50000),
						Bx: ratNum(sd.BlueX, 50000), By: ratNum(sd.BlueY, 50000),
						Wx: ratNum(sd.WhiteX, 50000), Wy: ratNum(sd.WhiteY, 50000),
						MaxLum: ratNum(sd.MaxLuminance, 10000), MinLum: ratNum(sd.MinLuminance, 10000),
					}
				case sd.SideDataType == "Content light level metadata":
					cll, fall = sd.MaxContent, sd.MaxAverage
				case strings.Contains(sd.SideDataType, "DOVI"):
					mi.DoVi = true
				}
			}
			rot = ((rot % 360) + 360) % 360
			if rot == 90 || rot == 270 {
				w, h = h, w
			}
			mi.W, mi.H, mi.Rotation = w, h, rot
			mi.VCodec, mi.PixFmt = s.CodecName, s.PixFmt
			mi.BitDepth = probeBitDepth(s.BitsPerRawSample, s.PixFmt)
			mi.ColorRange, mi.ColorSpace = s.ColorRange, s.ColorSpace
			mi.ColorTransfer, mi.ColorPrimaries = s.ColorTransfer, s.ColorPrimaries
			mi.MasterDisplay, mi.MaxCLL, mi.MaxFALL = md, cll, fall
			mi.FPS = parseFPS(s.AvgFrameRate)
			if mi.FPS <= 0 {
				mi.FPS = parseFPS(s.RFrameRate)
			}
		case "audio":
			mi.HasAudio = true
		case "subtitle":
			mi.SubtitleStreams++
		}
	}
	if mi.W <= 0 || mi.H <= 0 {
		return nil, fmt.Errorf("ffprobe: no usable video stream")
	}
	if mi.FPS <= 0 {
		return nil, fmt.Errorf("ffprobe: video has no valid frame rate")
	}
	mi.Duration, _ = strconv.ParseFloat(rp.Format.Duration, 64)
	mi.NBytes, _ = strconv.ParseInt(rp.Format.Size, 10, 64)
	if mi.Duration <= 0 {
		return nil, fmt.Errorf("ffprobe: invalid media duration")
	}
	return mi, nil
}

func ratNum(s string, targetDen int) int {
	if s == "" {
		return 0
	}
	num, den, ok := strings.Cut(s, "/")
	if !ok {
		v, _ := strconv.Atoi(s)
		return v
	}
	n, err1 := strconv.ParseFloat(num, 64)
	d, err2 := strconv.ParseFloat(den, 64)
	if err1 != nil || err2 != nil || d == 0 {
		return 0
	}
	return int(n * float64(targetDen) / d)
}

func probeBitDepth(bitsRaw, pixFmt string) int {
	if v, err := strconv.Atoi(bitsRaw); err == nil && v > 0 {
		return v
	}
	for _, suffix := range []string{"12le", "12be", "10le", "10be", "9le", "9be"} {
		if strings.HasSuffix(pixFmt, suffix) {
			v, _ := strconv.Atoi(suffix[:2])
			return v
		}
	}
	return 8
}

func parseFPS(s string) float64 {
	if s == "" || s == "0/0" {
		return 0
	}
	num, den, ok := strings.Cut(s, "/")
	if !ok {
		v, _ := strconv.ParseFloat(s, 64)
		return v
	}
	n, err1 := strconv.ParseFloat(num, 64)
	d, err2 := strconv.ParseFloat(den, 64)
	if err1 != nil || err2 != nil || d <= 0 {
		return 0
	}
	return n / d
}

func BytesPer(pixFmt string) int {
	switch pixFmt {
	case "gray":
		return 1
	case "rgb24":
		return 3
	case "rgba":
		return 4
	default:
		return 0
	}
}

func InputArgs(input string, clip Range) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error"}
	if clip.Start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(clip.Start, 'f', 6, 64))
	}
	args = append(args, "-i", input)
	if clip.End > clip.Start {
		args = append(args, "-t", strconv.FormatFloat(clip.Duration(), 'f', 6, 64))
	}
	return args
}

func GrabFrame(ctx context.Context, input string, at float64, vf string, w, h int, pixFmt string) ([]byte, error) {
	args := InputArgs(input, Range{Start: at})
	args = append(args, "-an", "-sn", "-dn")
	if vf != "" {
		args = append(args, "-vf", vf)
	}
	args = append(args, "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", pixFmt, "pipe:1")
	out, err := output(ctx, FFmpegFor(ctx), args...)
	if err != nil {
		return nil, fmt.Errorf("ffmpeg grab: %w", err)
	}
	if want := w * h * BytesPer(pixFmt); want <= 0 || len(out) != want {
		return nil, fmt.Errorf("ffmpeg grab: got %d bytes, want %d", len(out), want)
	}
	return out, nil
}

func terminateProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	if cmd.Cancel != nil {
		if err := cmd.Cancel(); err == nil || errors.Is(err, os.ErrProcessDone) {
			return nil
		}
	}
	return cmd.Process.Kill()
}

// FrameReader owns one FFmpeg process and its stdout pipe.
type FrameReader struct {
	ctx      context.Context
	cmd      *exec.Cmd
	out      io.ReadCloser
	size     int
	errBuf   *bytes.Buffer
	once     sync.Once
	closeErr error
}

func NewFrameReader(ctx context.Context, input string, clip Range, vf string, w, h int, pixFmt string) (*FrameReader, error) {
	if w <= 0 || h <= 0 || BytesPer(pixFmt) == 0 {
		return nil, fmt.Errorf("ffmpeg decode: invalid frame geometry or pixel format")
	}
	args := InputArgs(input, clip)
	args = append(args, "-an", "-sn", "-dn")
	if vf != "" {
		args = append(args, "-vf", vf)
	}
	args = append(args, "-f", "rawvideo", "-pix_fmt", pixFmt, "pipe:1")
	cmd := command(ctx, FFmpegFor(ctx), args...)
	errBuf := &bytes.Buffer{}
	cmd.Stderr = errBuf
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("ffmpeg start: %w", err)
	}
	return &FrameReader{ctx: ctx, cmd: cmd, out: out, size: w * h * BytesPer(pixFmt), errBuf: errBuf}, nil
}

func (r *FrameReader) FrameSize() int { return r.size }

func (r *FrameReader) Next(buf []byte) (bool, error) {
	if err := r.ctx.Err(); err != nil {
		return false, err
	}
	if len(buf) < r.size {
		return false, fmt.Errorf("ffmpeg decode: destination has %d bytes, need %d", len(buf), r.size)
	}
	n, err := io.ReadFull(r.out, buf[:r.size])
	if err == io.EOF {
		return false, nil
	}
	if err == io.ErrUnexpectedEOF {
		return false, fmt.Errorf("ffmpeg: truncated frame (%d/%d bytes): %s", n, r.size, strings.TrimSpace(r.errBuf.String()))
	}
	if err != nil {
		if r.ctx.Err() != nil {
			return false, r.ctx.Err()
		}
		return false, err
	}
	return true, nil
}

func (r *FrameReader) Close() error {
	r.once.Do(func() {
		_ = r.out.Close()
		if r.ctx.Err() != nil && r.cmd.Process != nil {
			_ = terminateProcessTree(r.cmd)
		}
		err := r.cmd.Wait()
		if r.ctx.Err() != nil {
			r.closeErr = r.ctx.Err()
		} else if err != nil {
			r.closeErr = fmt.Errorf("ffmpeg decode: %v: %s", err, strings.TrimSpace(r.errBuf.String()))
		}
	})
	return r.closeErr
}

// Encoder owns an FFmpeg process whose stdin accepts raw frames.
type Encoder struct {
	ctx      context.Context
	cmd      *exec.Cmd
	in       io.WriteCloser
	errBuf   *bytes.Buffer
	once     sync.Once
	err      error
	mu       sync.Mutex
	finished bool
}

func NewEncoder(ctx context.Context, args []string) (*Encoder, error) {
	cmd := command(ctx, FFmpegFor(ctx), args...)
	errBuf := &bytes.Buffer{}
	cmd.Stderr = errBuf
	cmd.Stdout = io.Discard
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("ffmpeg start: %w", err)
	}
	return &Encoder{ctx: ctx, cmd: cmd, in: in, errBuf: errBuf}, nil
}

func (e *Encoder) Write(p []byte) (int, error) {
	if err := e.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := e.in.Write(p)
	if err != nil && e.ctx.Err() != nil {
		return n, e.ctx.Err()
	}
	return n, err
}

func (e *Encoder) Close() error {
	e.once.Do(func() {
		closeErr := e.in.Close()
		waitErr := e.cmd.Wait()
		if e.ctx.Err() != nil {
			e.err = e.ctx.Err()
		} else if closeErr != nil {
			e.err = closeErr
		} else if waitErr != nil {
			e.err = fmt.Errorf("ffmpeg encode: %v: %s", waitErr, strings.TrimSpace(e.errBuf.String()))
		}
		e.mu.Lock()
		e.finished = true
		e.mu.Unlock()
	})
	return e.err
}

func (e *Encoder) Abort() {
	e.mu.Lock()
	finished := e.finished
	e.mu.Unlock()
	if finished {
		return
	}
	_ = e.in.Close()
	_ = terminateProcessTree(e.cmd)
}

func Run(ctx context.Context, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := command(ctx, FFmpegFor(ctx), args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdout = io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ffmpeg: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func output(ctx context.Context, name string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := command(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if _, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return nil, err
	}
	return out, nil
}

// SceneCuts returns timestamps relative to the requested range. PTS is reset
// before scoring so event frame numbers and repair decoding share one origin.
func SceneCuts(ctx context.Context, input string, clip Range, threshold float64) ([]float64, error) {
	vf := fmt.Sprintf("setpts=PTS-STARTPTS,select='gt(scene,%g)',metadata=print:file=-", threshold)
	args := InputArgs(input, clip)
	args = append(args, "-an", "-sn", "-dn", "-vf", vf, "-f", "null", "-")
	cmd := command(ctx, FFmpegFor(ctx), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ffmpeg scene: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var cuts []float64
	lastPTS := -1.0
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "lavfi.scene_score=") {
			if lastPTS >= 0 {
				cuts = append(cuts, lastPTS)
			}
			continue
		}
		if i := strings.Index(line, "pts_time:"); i >= 0 {
			fields := strings.Fields(line[i+len("pts_time:"):])
			if len(fields) > 0 {
				if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
					lastPTS = v
				}
			}
		}
	}
	return cuts, nil
}

// SHA256 fingerprints the actual bytes, not only path/mtime, and observes
// cancellation between reads.
func SHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ValidateOutput checks stream shape, subtitle removal, duration and complete
// decodability. Audio presence must match the source contract.
func ValidateOutput(ctx context.Context, path string, wantDuration float64, wantAudio bool) (*MediaInfo, error) {
	info, err := Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	if info.SubtitleStreams != 0 {
		return nil, fmt.Errorf("output validation: %d subtitle streams remain", info.SubtitleStreams)
	}
	if info.HasAudio != wantAudio {
		return nil, fmt.Errorf("output validation: audio presence=%v, want %v", info.HasAudio, wantAudio)
	}
	tolerance := 0.25
	if info.FPS > 0 && 2/info.FPS > tolerance {
		tolerance = 2 / info.FPS
	}
	if wantDuration > 0 && (info.Duration < wantDuration-tolerance || info.Duration > wantDuration+tolerance) {
		return nil, fmt.Errorf("output validation: duration %.3f, want %.3f", info.Duration, wantDuration)
	}
	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-i", path,
		"-map", "0:v:0", "-map", "0:a?", "-sn", "-dn", "-f", "null", "-"}
	if err := Run(ctx, args...); err != nil {
		return nil, fmt.Errorf("output validation decode: %w", err)
	}
	return info, nil
}
