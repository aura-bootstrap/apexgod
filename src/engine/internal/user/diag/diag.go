package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/bits"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/fingerprint"
)

const (
	analysisSeconds = 30.0
	sampleFPS       = 2
	frameSize       = 32
)

type Report struct {
	LowFreq  LowFreqDist  `json:"low_freq"`
	Color    ColorDist    `json:"color"`
	Texture  TextureDist  `json:"texture"`
	Motion   MotionDist   `json:"motion"`
	Keyframe KeyframeDist `json:"keyframe"`
	FrameFP  FrameFP      `json:"frame_fp"`
}

type LowFreqDist struct {
	Distance  float64 `json:"distance"`
	Mean      float64 `json:"mean"`
	P50       float64 `json:"p50"`
	P95       float64 `json:"p95"`
	Max       int     `json:"max"`
	RatioLE10 float64 `json:"ratio_le_10"`
}

type ColorDist struct {
	Distance       float64 `json:"distance"`
	Histogram      float64 `json:"histogram_distance"`
	MeanRGB        float64 `json:"mean_rgb_distance"`
	StandardDevRGB float64 `json:"standard_deviation_rgb_distance"`
}

type TextureDist struct {
	Distance float64 `json:"distance"`
	LBP      float64 `json:"lbp_histogram_distance"`
}

type MotionDist struct {
	Distance                     float64 `json:"distance"`
	OpticalFlowHistogramDistance float64 `json:"optical_flow_histogram_distance"`
	OpticalFlowMeanDistance      float64 `json:"optical_flow_mean_distance"`
	ORBMatchRate                 float64 `json:"orb_match_rate"`
	MasterORBMatchRate           float64 `json:"master_orb_match_rate"`
	OutputORBMatchRate           float64 `json:"output_orb_match_rate"`
	ORBMatchRateDelta            float64 `json:"orb_match_rate_delta"`
}

type KeyframeDist struct {
	Distance        float64 `json:"distance"`
	MeanAbsPTS      float64 `json:"mean_absolute_pts_difference"`
	CountDifference int     `json:"count_difference"`
	MasterCount     int     `json:"master_count"`
	OutputCount     int     `json:"output_count"`
}

type BadInterval struct {
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	Duration float64 `json:"duration"`
}

type FrameFP struct {
	Distance float64         `json:"distance"`
	DupRatio float64         `json:"dup_ratio"`
	Black    SourceIntervals `json:"black"`
	Freeze   SourceIntervals `json:"freeze"`
}

type SourceIntervals struct {
	Master []BadInterval `json:"master"`
	Output []BadInterval `json:"output"`
}

type videoFeatures struct {
	Gray      [][]byte
	RGB       [][]byte
	PHashes   []uint64
	ColorHist []float64
	ColorMean [3]float64
	ColorStd  [3]float64
	LBPHist   []float64
	Motion    motionFeatures
	Keyframes []float64
	Black     []BadInterval
	Freeze    []BadInterval
}

type motionFeatures struct {
	OpticalFlowHistogram []float64
	OpticalFlowMean      float64
	ORBMatchRate         float64
}

type orbKeypoint struct {
	x, y     int
	response int
	angle    float64
}

type orbDescriptor struct {
	x, y int
	bits [2]uint64
}

type briefPair struct {
	x1, y1 int
	x2, y2 int
}

var fastCircle = [16][2]int{{0, -3}, {1, -3}, {2, -2}, {3, -1}, {3, 0}, {3, 1}, {2, 2}, {1, 3}, {0, 3}, {-1, 3}, {-2, 2}, {-3, 1}, {-3, 0}, {-3, -1}, {-2, -2}, {-1, -3}}
var briefPairs = makeBriefPairs()

func Compare(ctx context.Context, r *ffmpeg.Runner, masterPath, outPath string) (*Report, error) {
	if r == nil {
		return nil, fmt.Errorf("诊断初始化失败: ffmpeg runner 为空")
	}
	for _, item := range []struct{ stage, path string }{{"读取母带", masterPath}, {"读取输出", outPath}} {
		if _, err := os.Stat(item.path); err != nil {
			return nil, fmt.Errorf("%s文件 %q 失败: %w", item.stage, item.path, err)
		}
	}
	master, err := extractFeatures(ctx, r, masterPath)
	if err != nil {
		return nil, fmt.Errorf("分析母带 %q 失败: %w", masterPath, err)
	}
	output, err := extractFeatures(ctx, r, outPath)
	if err != nil {
		return nil, fmt.Errorf("分析输出 %q 失败: %w", outPath, err)
	}
	dupRatio, err := detectDupRatio(ctx, r, outPath)
	if err != nil {
		return nil, fmt.Errorf("检测输出重复帧 %q 失败: %w", outPath, err)
	}
	report := compareFeatures(master, output)
	report.FrameFP.DupRatio = dupRatio
	return &report, nil
}

func extractFeatures(ctx context.Context, r *ffmpeg.Runner, path string) (videoFeatures, error) {
	gray, err := fingerprint.ExtractRawFrames(ctx, r, path, 0, analysisSeconds, sampleFPS, frameSize, "gray")
	if err != nil {
		return videoFeatures{}, fmt.Errorf("抽取灰度帧: %w", err)
	}
	rgb, err := fingerprint.ExtractRawFrames(ctx, r, path, 0, analysisSeconds, sampleFPS, frameSize, "rgb24")
	if err != nil {
		return videoFeatures{}, fmt.Errorf("抽取 RGB 帧: %w", err)
	}
	keyframes, err := probeKeyframes(ctx, r, path)
	if err != nil {
		return videoFeatures{}, fmt.Errorf("探测关键帧: %w", err)
	}
	black, err := detectIntervals(ctx, r, path, "black")
	if err != nil {
		return videoFeatures{}, fmt.Errorf("检测黑帧: %w", err)
	}
	freeze, err := detectIntervals(ctx, r, path, "freeze")
	if err != nil {
		return videoFeatures{}, fmt.Errorf("检测静帧: %w", err)
	}
	features := buildFrameFeatures(gray, rgb)
	features.Keyframes = keyframes
	features.Black = black
	features.Freeze = freeze
	return features, nil
}

func buildFrameFeatures(gray, rgb [][]byte) videoFeatures {
	f := videoFeatures{Gray: gray, RGB: rgb, PHashes: make([]uint64, len(gray))}
	for i := range gray {
		f.PHashes[i] = fingerprint.PHash(gray[i])
	}
	f.ColorHist, f.ColorMean, f.ColorStd = colorFeatures(rgb)
	f.LBPHist = lbpHistogram(gray)
	f.Motion = extractMotion(gray)
	return f
}

func compareFeatures(master, output videoFeatures) Report {
	low := compareHashes(master.PHashes, output.PHashes)
	colorHist := histogramDistance(master.ColorHist, output.ColorHist)
	meanDist := vectorDistance(master.ColorMean[:], output.ColorMean[:], 255)
	stdDist := vectorDistance(master.ColorStd[:], output.ColorStd[:], 128)
	color := ColorDist{Histogram: colorHist, MeanRGB: meanDist, StandardDevRGB: stdDist}
	color.Distance = (colorHist + meanDist + stdDist) / 3
	textureDistance := histogramDistance(master.LBPHist, output.LBPHist)
	motionHist := histogramDistance(master.Motion.OpticalFlowHistogram, output.Motion.OpticalFlowHistogram)
	motionMean := math.Abs(master.Motion.OpticalFlowMean-output.Motion.OpticalFlowMean) / math.Sqrt(8)
	motionMatchDelta := math.Abs(master.Motion.ORBMatchRate - output.Motion.ORBMatchRate)
	motion := MotionDist{
		OpticalFlowHistogramDistance: motionHist,
		OpticalFlowMeanDistance:      motionMean,
		ORBMatchRate:                 pairedORBMatchRate(master.Gray, output.Gray),
		MasterORBMatchRate:           master.Motion.ORBMatchRate,
		OutputORBMatchRate:           output.Motion.ORBMatchRate,
		ORBMatchRateDelta:            motionMatchDelta,
	}
	motion.Distance = (motionHist + motionMean + motionMatchDelta) / 3
	keyframe := compareKeyframes(master.Keyframes, output.Keyframes)
	return Report{
		LowFreq:  low,
		Color:    color,
		Texture:  TextureDist{Distance: textureDistance, LBP: textureDistance},
		Motion:   motion,
		Keyframe: keyframe,
		FrameFP: FrameFP{
			Distance: frameFingerprintDistance(master.PHashes, output.PHashes),
			Black: SourceIntervals{
				Master: append([]BadInterval{}, master.Black...),
				Output: append([]BadInterval{}, output.Black...),
			},
			Freeze: SourceIntervals{
				Master: append([]BadInterval{}, master.Freeze...),
				Output: append([]BadInterval{}, output.Freeze...),
			},
		},
	}
}

func compareHashes(a, b []uint64) LowFreqDist {
	n := min(len(a), len(b))
	if n == 0 {
		if len(a) == len(b) {
			return LowFreqDist{RatioLE10: 1}
		}
		return LowFreqDist{Distance: 1}
	}
	distances := make([]int, n)
	var sum int
	var le10 int
	for i := 0; i < n; i++ {
		d := fingerprint.Hamming(a[i], b[i])
		distances[i] = d
		sum += d
		if d <= 10 {
			le10++
		}
	}
	sort.Ints(distances)
	mean := float64(sum) / float64(n)
	countPenalty := float64(absInt(len(a)-len(b))) / float64(max(len(a), len(b)))
	return LowFreqDist{
		Distance:  (mean/64 + countPenalty) / 2,
		Mean:      mean,
		P50:       percentileInts(distances, 0.50),
		P95:       percentileInts(distances, 0.95),
		Max:       distances[n-1],
		RatioLE10: float64(le10) / float64(n),
	}
}

func colorFeatures(frames [][]byte) ([]float64, [3]float64, [3]float64) {
	hist := make([]float64, 48)
	var mean, std [3]float64
	var count float64
	for _, frame := range frames {
		for i := 0; i+2 < len(frame); i += 3 {
			for c := 0; c < 3; c++ {
				v := float64(frame[i+c])
				mean[c] += v
				std[c] += v * v
				hist[c*16+int(frame[i+c])/16]++
			}
			count++
		}
	}
	if count == 0 {
		return hist, mean, std
	}
	for c := 0; c < 3; c++ {
		mean[c] /= count
		variance := std[c]/count - mean[c]*mean[c]
		std[c] = math.Sqrt(math.Max(0, variance))
	}
	for i := range hist {
		hist[i] /= count * 3
	}
	return hist, mean, std
}

func lbpHistogram(frames [][]byte) []float64 {
	hist := make([]float64, 256)
	var count float64
	for _, frame := range frames {
		if len(frame) < frameSize*frameSize {
			continue
		}
		for y := 1; y < frameSize-1; y++ {
			for x := 1; x < frameSize-1; x++ {
				center := frame[y*frameSize+x]
				indices := [8]int{(y-1)*frameSize + x - 1, (y-1)*frameSize + x, (y-1)*frameSize + x + 1, y*frameSize + x + 1, (y+1)*frameSize + x + 1, (y+1)*frameSize + x, (y+1)*frameSize + x - 1, y*frameSize + x - 1}
				var code byte
				for bit, index := range indices {
					if frame[index] >= center {
						code |= 1 << bit
					}
				}
				hist[int(code)]++
				count++
			}
		}
	}
	if count > 0 {
		for i := range hist {
			hist[i] /= count
		}
	}
	return hist
}

func extractMotion(frames [][]byte) motionFeatures {
	hist := make([]float64, 4)
	var flowSum float64
	var flowCount int
	var orbMatched, orbTotal int
	for i := 1; i < len(frames); i++ {
		prev, curr := frames[i-1], frames[i]
		magnitudes := blockFlowMagnitudes(prev, curr)
		for _, magnitude := range magnitudes {
			bin := min(int(math.Floor(magnitude)), len(hist)-1)
			hist[bin]++
			flowSum += magnitude
			flowCount++
		}
		matched, total := orbMatches(prev, curr)
		orbMatched += matched
		orbTotal += total
	}
	if flowCount > 0 {
		for i := range hist {
			hist[i] /= float64(flowCount)
		}
	}
	orbRate := 1.0
	if orbTotal > 0 {
		orbRate = float64(orbMatched) / float64(orbTotal)
	}
	flowMean := 0.0
	if flowCount > 0 {
		flowMean = flowSum / float64(flowCount)
	}
	return motionFeatures{OpticalFlowHistogram: hist, OpticalFlowMean: flowMean, ORBMatchRate: orbRate}
}

func blockFlowMagnitudes(prev, curr []byte) []float64 {
	if len(prev) < frameSize*frameSize || len(curr) < frameSize*frameSize {
		return nil
	}
	const patchRadius = 1
	const searchRadius = 2
	magnitudes := make([]float64, 0, 49)
	for y := patchRadius + searchRadius; y < frameSize-patchRadius-searchRadius; y += 4 {
		for x := patchRadius + searchRadius; x < frameSize-patchRadius-searchRadius; x += 4 {
			bestSAD := math.MaxInt
			bestDX, bestDY := 0, 0
			for dy := -searchRadius; dy <= searchRadius; dy++ {
				for dx := -searchRadius; dx <= searchRadius; dx++ {
					sad := 0
					for py := -patchRadius; py <= patchRadius; py++ {
						for px := -patchRadius; px <= patchRadius; px++ {
							a := prev[(y+py)*frameSize+x+px]
							b := curr[(y+dy+py)*frameSize+x+dx+px]
							sad += absInt(int(a) - int(b))
						}
					}
					if sad < bestSAD || sad == bestSAD && flowTieBreak(dx, dy, bestDX, bestDY) {
						bestSAD, bestDX, bestDY = sad, dx, dy
					}
				}
			}
			magnitudes = append(magnitudes, math.Hypot(float64(bestDX), float64(bestDY)))
		}
	}
	return magnitudes
}

func flowTieBreak(dx, dy, bestDX, bestDY int) bool {
	magnitude := dx*dx + dy*dy
	bestMagnitude := bestDX*bestDX + bestDY*bestDY
	if magnitude != bestMagnitude {
		return magnitude < bestMagnitude
	}
	if dy != bestDY {
		return dy < bestDY
	}
	return dx < bestDX
}

func orbMatches(a, b []byte) (int, int) {
	aDescriptors := orbDescriptors(a)
	bDescriptors := orbDescriptors(b)
	if len(aDescriptors) == 0 {
		return 0, 0
	}
	if len(bDescriptors) == 0 {
		return 0, len(aDescriptors)
	}
	matched := 0
	for _, descriptor := range aDescriptors {
		best, second := 129, 129
		for _, candidate := range bDescriptors {
			distance := bits.OnesCount64(descriptor.bits[0]^candidate.bits[0]) + bits.OnesCount64(descriptor.bits[1]^candidate.bits[1])
			if distance < best {
				second, best = best, distance
			} else if distance < second {
				second = distance
			}
		}
		if best <= 40 && (best == 0 || second == 129 || best*5 < second*4) {
			matched++
		}
	}
	return matched, len(aDescriptors)
}

func pairedORBMatchRate(a, b [][]byte) float64 {
	n := min(len(a), len(b))
	if n == 0 {
		if len(a) == len(b) {
			return 1
		}
		return 0
	}
	matched, total := 0, 0
	for i := 0; i < n; i++ {
		m, t := orbMatches(a[i], b[i])
		matched += m
		total += t
	}
	if total == 0 {
		return 1
	}
	return float64(matched) / float64(total)
}

func orbDescriptors(frame []byte) []orbDescriptor {
	keypoints := fastKeypoints(frame, 64)
	descriptors := make([]orbDescriptor, 0, len(keypoints))
	for _, keypoint := range keypoints {
		cosine, sine := math.Cos(keypoint.angle), math.Sin(keypoint.angle)
		descriptor := orbDescriptor{x: keypoint.x, y: keypoint.y}
		for i, pair := range briefPairs {
			x1 := keypoint.x + int(math.Round(float64(pair.x1)*cosine-float64(pair.y1)*sine))
			y1 := keypoint.y + int(math.Round(float64(pair.x1)*sine+float64(pair.y1)*cosine))
			x2 := keypoint.x + int(math.Round(float64(pair.x2)*cosine-float64(pair.y2)*sine))
			y2 := keypoint.y + int(math.Round(float64(pair.x2)*sine+float64(pair.y2)*cosine))
			if frame[y1*frameSize+x1] < frame[y2*frameSize+x2] {
				descriptor.bits[i/64] |= uint64(1) << (i % 64)
			}
		}
		descriptors = append(descriptors, descriptor)
	}
	return descriptors
}

func fastKeypoints(frame []byte, limit int) []orbKeypoint {
	if len(frame) < frameSize*frameSize {
		return nil
	}
	const threshold = 18
	candidates := make([]orbKeypoint, 0)
	for y := 7; y < frameSize-7; y++ {
		for x := 7; x < frameSize-7; x++ {
			center := int(frame[y*frameSize+x])
			values := [16]int{}
			for i, offset := range fastCircle {
				values[i] = int(frame[(y+offset[1])*frameSize+x+offset[0]])
			}
			response := fastResponse(values, center, threshold)
			if response > 0 {
				candidates = append(candidates, orbKeypoint{x: x, y: y, response: response, angle: keypointAngle(frame, x, y)})
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].response != candidates[j].response {
			return candidates[i].response > candidates[j].response
		}
		if candidates[i].y != candidates[j].y {
			return candidates[i].y < candidates[j].y
		}
		return candidates[i].x < candidates[j].x
	})
	selected := make([]orbKeypoint, 0, min(limit, len(candidates)))
	for _, candidate := range candidates {
		suppressed := false
		for _, existing := range selected {
			if absInt(candidate.x-existing.x) <= 2 && absInt(candidate.y-existing.y) <= 2 {
				suppressed = true
				break
			}
		}
		if !suppressed {
			selected = append(selected, candidate)
			if len(selected) == limit {
				break
			}
		}
	}
	return selected
}

func fastResponse(values [16]int, center, threshold int) int {
	best := 0
	for _, polarity := range []int{1, -1} {
		run, response := 0, 0
		for i := 0; i < 24; i++ {
			difference := polarity * (values[i%16] - center)
			if difference > threshold {
				run++
				response += difference - threshold
				if run >= 9 && response > best {
					best = response
				}
			} else {
				run, response = 0, 0
			}
		}
	}
	return best
}

func keypointAngle(frame []byte, x, y int) float64 {
	var momentX, momentY float64
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			value := float64(frame[(y+dy)*frameSize+x+dx])
			momentX += float64(dx) * value
			momentY += float64(dy) * value
		}
	}
	return math.Atan2(momentY, momentX)
}

func makeBriefPairs() [128]briefPair {
	var pairs [128]briefPair
	state := uint32(0x6d2b79f5)
	nextOffset := func() int {
		state = state*1664525 + 1013904223
		return int((state>>24)%9) - 4
	}
	for i := range pairs {
		for {
			pair := briefPair{x1: nextOffset(), y1: nextOffset(), x2: nextOffset(), y2: nextOffset()}
			if pair.x1 != pair.x2 || pair.y1 != pair.y2 {
				pairs[i] = pair
				break
			}
		}
	}
	return pairs
}

func frameFingerprintDistance(a, b []uint64) float64 {
	n := min(len(a), len(b))
	maxCount := max(len(a), len(b))
	if maxCount == 0 {
		return 0
	}
	var sum int
	for i := 0; i < n; i++ {
		sum += bits.OnesCount64(a[i] ^ b[i])
	}
	return (float64(sum)/64 + float64(maxCount-n)) / float64(maxCount)
}

func compareKeyframes(a, b []float64) KeyframeDist {
	n := min(len(a), len(b))
	var sum float64
	for i := 0; i < n; i++ {
		sum += math.Abs(a[i] - b[i])
	}
	mean := 0.0
	if n > 0 {
		mean = sum / float64(n)
	}
	countDiff := absInt(len(a) - len(b))
	maxCount := max(len(a), len(b))
	distance := 0.0
	if maxCount > 0 {
		distance = (math.Min(mean/analysisSeconds, 1) + float64(countDiff)/float64(maxCount)) / 2
	}
	return KeyframeDist{Distance: distance, MeanAbsPTS: mean, CountDifference: countDiff, MasterCount: len(a), OutputCount: len(b)}
}

func probeKeyframes(ctx context.Context, r *ffmpeg.Runner, path string) ([]float64, error) {
	args := []string{"-v", "error", "-read_intervals", "%+30", "-select_streams", "v:0", "-skip_frame", "nokey", "-show_frames", "-show_entries", "frame=best_effort_timestamp_time,pts_time", "-of", "json", path}
	out, err := ffmpeg.HiddenCommand(ctx, r.FFprobe, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ffprobe I 帧 PTS 失败: %v %.200s", err, out)
	}
	return parseKeyframes(out)
}

func parseKeyframes(data []byte) ([]float64, error) {
	var payload struct {
		Frames []struct {
			Best string `json:"best_effort_timestamp_time"`
			PTS  string `json:"pts_time"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("解析 ffprobe I 帧 JSON: %w", err)
	}
	pts := make([]float64, 0, len(payload.Frames))
	for _, frame := range payload.Frames {
		value := frame.Best
		if value == "" || value == "N/A" {
			value = frame.PTS
		}
		if value == "" || value == "N/A" {
			continue
		}
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return nil, fmt.Errorf("解析 I 帧 PTS %q: %w", value, err)
		}
		pts = append(pts, v)
	}
	return pts, nil
}

var durationTimeRE = regexp.MustCompile(`time=\s*([0-9:.]+)`)
var intervalTokenRE = regexp.MustCompile(`(black_start|black_end|freeze_start|freeze_end)[:=]\s*(-?[0-9.]+)`)

func detectIntervals(ctx context.Context, r *ffmpeg.Runner, path, kind string) ([]BadInterval, error) {
	filter := "blackdetect=d=0.1:pix_th=0.10"
	if kind == "freeze" {
		filter = "freezedetect=n=-60dB:d=1.0"
	}
	args := []string{"-hide_banner", "-t", "30", "-i", path, "-an", "-vf", filter, "-f", "null", "-"}
	out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, ffmpeg.ThreadArgs(ctx, args)...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg %sdetect 失败: %v %.200s", kind, err, out)
	}
	return parseIntervals(string(out), kind, parseStreamEnd(string(out))), nil
}

func parseIntervals(log, kind string, streamEnd float64) []BadInterval {
	prefix := kind + "_"
	matches := intervalTokenRE.FindAllStringSubmatch(log, -1)
	intervals := make([]BadInterval, 0)
	open := math.NaN()
	for _, match := range matches {
		if !strings.HasPrefix(match[1], prefix) {
			continue
		}
		value, err := strconv.ParseFloat(match[2], 64)
		if err != nil {
			continue
		}
		if strings.HasSuffix(match[1], "start") {
			if !math.IsNaN(open) {
				intervals = append(intervals, makeInterval(open, value))
			}
			open = value
		} else if !math.IsNaN(open) {
			intervals = append(intervals, makeInterval(open, value))
			open = math.NaN()
		}
	}
	if !math.IsNaN(open) {
		end := math.Max(open, streamEnd)
		intervals = append(intervals, makeInterval(open, end))
	}
	return intervals
}

func makeInterval(start, end float64) BadInterval {
	if end < start {
		end = start
	}
	return BadInterval{Start: start, End: end, Duration: end - start}
}

func parseStreamEnd(log string) float64 {
	matches := durationTimeRE.FindAllStringSubmatch(log, -1)
	if len(matches) == 0 {
		return 0
	}
	parts := strings.Split(matches[len(matches)-1][1], ":")
	if len(parts) != 3 {
		return 0
	}
	hours, _ := strconv.ParseFloat(parts[0], 64)
	minutes, _ := strconv.ParseFloat(parts[1], 64)
	seconds, _ := strconv.ParseFloat(parts[2], 64)
	return hours*3600 + minutes*60 + seconds
}

var mpdecimateRE = regexp.MustCompile(`(?m)Parsed_mpdecimate[^\r\n]*\b(keep|drop)\b`)

func detectDupRatio(ctx context.Context, r *ffmpeg.Runner, path string) (float64, error) {
	args := []string{"-hide_banner", "-loglevel", "debug", "-t", "30", "-i", path, "-an", "-vf", "mpdecimate", "-f", "null", "-"}
	out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, ffmpeg.ThreadArgs(ctx, args)...).CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("ffmpeg mpdecimate 失败: %v %.200s", err, out)
	}
	return parseDupRatio(string(out))
}

func parseDupRatio(log string) (float64, error) {
	matches := mpdecimateRE.FindAllStringSubmatch(log, -1)
	if len(matches) == 0 {
		return 0, fmt.Errorf("mpdecimate 日志中没有帧判定")
	}
	dropped := 0
	for _, match := range matches {
		if match[1] == "drop" {
			dropped++
		}
	}
	return float64(dropped) / float64(len(matches)), nil
}

func histogramDistance(a, b []float64) float64 {
	n := max(len(a), len(b))
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		var av, bv float64
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		sum += math.Abs(av - bv)
	}
	return sum / 2
}

func vectorDistance(a, b []float64, scale float64) float64 {
	n := min(len(a), len(b))
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		sum += math.Abs(a[i]-b[i]) / scale
	}
	return sum / float64(n)
}

func percentileInts(sorted []int, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	index := int(math.Ceil(p*float64(len(sorted)))) - 1
	index = max(0, min(index, len(sorted)-1))
	return float64(sorted[index])
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
