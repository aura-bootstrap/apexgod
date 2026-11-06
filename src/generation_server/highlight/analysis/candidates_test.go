package analysis

import (
	"math"
	"reflect"
	"testing"
	"testing/quick"
)

func TestBuildCandidatesFastCutsAndLongShot(t *testing.T) {
	fastBoundaries := make([]float64, 0, 37)
	for point := 0; point <= 180; point += 5 {
		fastBoundaries = append(fastBoundaries, float64(point))
	}
	fast, err := BuildCandidates(1, 180, fastBoundaries)
	if err != nil || len(fast) == 0 {
		t.Fatalf("快切候选生成失败: %v", err)
	}
	for _, candidate := range fast {
		length := candidate.EndSec - candidate.StartSec
		if length < 20 || length > 120 {
			t.Fatalf("候选时长越界: %+v", candidate)
		}
	}
	if fast[len(fast)-1].EndSec != 180 {
		t.Fatalf("未覆盖片尾: %+v", fast[len(fast)-1])
	}

	long, err := BuildCandidates(1, 300, []float64{0, 300})
	if err != nil || len(long) == 0 {
		t.Fatalf("长镜头候选生成失败: %v", err)
	}
	if long[len(long)-1].EndSec != 300 {
		t.Fatalf("长镜头片尾漏检: %+v", long)
	}
	foundContext := false
	windows, _ := BuildCandidates(1, 180, []float64{0, 180})
	for _, candidate := range windows {
		if candidate.StartSec <= 50 && candidate.EndSec >= 75 {
			foundContext = true
		}
	}
	if !foundContext {
		t.Fatal("候选未覆盖 60 秒边界两侧上下文")
	}
}

func TestBuildCandidatesRejectsShortAndInvalidVideos(t *testing.T) {
	for _, duration := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if _, err := BuildCandidates(1, duration, nil); err == nil {
			t.Fatalf("非法时长未拒绝: %v", duration)
		}
	}
	short, err := BuildCandidates(1, 19.99, []float64{0, 19.99})
	if err != nil || len(short) != 0 {
		t.Fatalf("短片不应产生候选: %+v, %v", short, err)
	}
}

func TestBuildFallbackBoundaries(t *testing.T) {
	got, err := BuildFallbackBoundaries(125)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []float64{0, 60, 120, 125}) {
		t.Fatalf("兜底边界错误: %v", got)
	}
}

func TestCandidateProperties(t *testing.T) {
	property := func(duration uint16, rawBoundaries []uint8) bool {
		seconds := float64(duration%601) + 0.01
		boundaries := make([]float64, len(rawBoundaries))
		for index, value := range rawBoundaries {
			boundaries[index] = float64(value) / 255 * seconds
		}
		candidates, err := BuildCandidates(1, seconds, boundaries)
		if err != nil {
			return false
		}
		previousStart := -20.0
		for _, candidate := range candidates {
			length := candidate.EndSec - candidate.StartSec
			if candidate.StartSec < previousStart || candidate.StartSec-previousStart < 20 && previousStart >= 0 ||
				!domainRange(candidate.StartSec, candidate.EndSec, seconds) || length < 20 || length > 120 {
				return false
			}
			previousStart = candidate.StartSec
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
}

func domainRange(start, end, duration float64) bool {
	return !math.IsNaN(start) && !math.IsNaN(end) && !math.IsInf(start, 0) && !math.IsInf(end, 0) &&
		0 <= start && start < end && end <= duration
}
