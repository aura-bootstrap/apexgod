package diag

import (
	"math"
	"reflect"
	"testing"
)

func TestSelfComparisonFromFeatures(t *testing.T) {
	gray := [][]byte{patternFrame(0), patternFrame(7), patternFrame(19)}
	rgb := make([][]byte, len(gray))
	for i, frame := range gray {
		rgb[i] = grayToRGB(frame)
	}
	features := buildFrameFeatures(gray, rgb)
	features.Keyframes = []float64{0, 1.5, 3}
	features.Black = []BadInterval{{Start: 2, End: 3, Duration: 1}}
	features.Freeze = []BadInterval{{Start: 4, End: 5.5, Duration: 1.5}}

	report := compareFeatures(features, features)
	for name, distance := range map[string]float64{
		"LowFreq":  report.LowFreq.Distance,
		"Color":    report.Color.Distance,
		"Texture":  report.Texture.Distance,
		"Motion":   report.Motion.Distance,
		"Keyframe": report.Keyframe.Distance,
		"FrameFP":  report.FrameFP.Distance,
	} {
		if distance != 0 {
			t.Fatalf("%s self distance = %v, want 0", name, distance)
		}
	}
	if report.LowFreq.Mean != 0 || report.LowFreq.P50 != 0 || report.LowFreq.P95 != 0 || report.LowFreq.Max != 0 || report.LowFreq.RatioLE10 != 1 {
		t.Fatalf("unexpected self pHash statistics: %+v", report.LowFreq)
	}
	if report.Motion.ORBMatchRate != 1 {
		t.Fatalf("self ORB match rate = %v, want 1", report.Motion.ORBMatchRate)
	}
	if report.Motion.ORBMatchRateDelta != 0 {
		t.Fatalf("self ORB match rate delta = %v, want 0", report.Motion.ORBMatchRateDelta)
	}
	empty := compareFeatures(videoFeatures{}, videoFeatures{})
	if empty.FrameFP.Black.Master == nil || empty.FrameFP.Black.Output == nil ||
		empty.FrameFP.Freeze.Master == nil || empty.FrameFP.Freeze.Output == nil {
		t.Fatal("empty bad intervals must serialize as arrays")
	}
}

func TestOpticalFlowDetectsOnePixelTranslation(t *testing.T) {
	frame := texturedFrame(3)
	translated := translateFrame(frame, 1, 0)
	motion := extractMotion([][]byte{frame, translated})
	if motion.OpticalFlowMean <= 0 {
		t.Fatalf("optical flow mean = %v, want > 0", motion.OpticalFlowMean)
	}
	if motion.OpticalFlowHistogram[1] == 0 {
		t.Fatalf("optical flow histogram = %v, want one-pixel motion", motion.OpticalFlowHistogram)
	}
}

func TestORBMatchingSelfAndDifferentFrames(t *testing.T) {
	frame := texturedFrame(5)
	selfMatched, selfTotal := orbMatches(frame, frame)
	if selfTotal == 0 || selfMatched == 0 {
		t.Fatalf("ORB self match = %d/%d, want detected matching features", selfMatched, selfTotal)
	}
	selfRate := float64(selfMatched) / float64(selfTotal)

	different := texturedFrame(91)
	differentMatched, differentTotal := orbMatches(frame, different)
	differentRate := 0.0
	if differentTotal > 0 {
		differentRate = float64(differentMatched) / float64(differentTotal)
	}
	if differentRate >= selfRate {
		t.Fatalf("different-frame ORB rate = %v, self rate = %v, want lower", differentRate, selfRate)
	}
}

func TestParseBlackIntervalsClosedAndOpen(t *testing.T) {
	log := "[blackdetect] black_start:1.25 black_end:2.75 black_duration:1.5\n" +
		"[blackdetect] black_start:8.0\nframe= 250 time=00:00:10.00 bitrate=N/A"
	got := parseIntervals(log, "black", parseStreamEnd(log))
	want := []BadInterval{{Start: 1.25, End: 2.75, Duration: 1.5}, {Start: 8, End: 10, Duration: 2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("black intervals = %#v, want %#v", got, want)
	}
}

func TestParseFreezeIntervalsClosedAndOpen(t *testing.T) {
	log := "[freezedetect] freeze_start: 0.96\n[freezedetect] freeze_duration: 2.08\n[freezedetect] freeze_end: 3.04\n" +
		"[freezedetect] freeze_start: 6.5\nframe= 225 time=00:00:09.00 bitrate=N/A"
	got := parseIntervals(log, "freeze", parseStreamEnd(log))
	want := []BadInterval{{Start: 0.96, End: 3.04, Duration: 2.08}, {Start: 6.5, End: 9, Duration: 2.5}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("freeze intervals = %#v, want %#v", got, want)
	}
}

func TestParseKeyframes(t *testing.T) {
	data := []byte(`{"frames":[{"best_effort_timestamp_time":"0.000000","pts_time":"9"},{"best_effort_timestamp_time":"N/A","pts_time":"2.500000"},{"pts_time":"5.000000"}]}`)
	got, err := parseKeyframes(data)
	if err != nil {
		t.Fatal(err)
	}
	want := []float64{0, 2.5, 5}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keyframes = %#v, want %#v", got, want)
	}
}

func TestParseDupRatio(t *testing.T) {
	log := "[Parsed_mpdecimate_0] keep pts:0\n[Parsed_mpdecimate_0] drop pts:1\n[Parsed_mpdecimate_0] drop pts:2\n[Parsed_mpdecimate_0] keep pts:3"
	got, err := parseDupRatio(log)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got-0.5) > 1e-12 {
		t.Fatalf("dup ratio = %v, want 0.5", got)
	}
}

func TestFrameFingerprintDistanceIncludesFrameCount(t *testing.T) {
	if got := frameFingerprintDistance([]uint64{1, 2}, []uint64{1}); got != 0.5 {
		t.Fatalf("frame fingerprint distance = %v, want 0.5", got)
	}
}

func patternFrame(offset byte) []byte {
	frame := make([]byte, frameSize*frameSize)
	for y := 0; y < frameSize; y++ {
		for x := 0; x < frameSize; x++ {
			frame[y*frameSize+x] = byte((x*9 + y*5 + int(offset)) % 256)
		}
	}
	return frame
}

func texturedFrame(seed uint32) []byte {
	frame := make([]byte, frameSize*frameSize)
	state := seed*747796405 + 2891336453
	for y := 0; y < frameSize; y++ {
		for x := 0; x < frameSize; x++ {
			state = state*1664525 + 1013904223
			checker := uint32(0)
			if (x/3+y/3)%2 == 0 {
				checker = 96
			}
			frame[y*frameSize+x] = byte((state>>24 + checker) & 0xff)
		}
	}
	return frame
}

func translateFrame(frame []byte, dx, dy int) []byte {
	translated := make([]byte, len(frame))
	for y := 0; y < frameSize; y++ {
		for x := 0; x < frameSize; x++ {
			sourceX, sourceY := x-dx, y-dy
			if sourceX >= 0 && sourceX < frameSize && sourceY >= 0 && sourceY < frameSize {
				translated[y*frameSize+x] = frame[sourceY*frameSize+sourceX]
			}
		}
	}
	return translated
}

func grayToRGB(gray []byte) []byte {
	rgb := make([]byte, len(gray)*3)
	for i, value := range gray {
		rgb[i*3] = value
		rgb[i*3+1] = value / 2
		rgb[i*3+2] = 255 - value
	}
	return rgb
}
