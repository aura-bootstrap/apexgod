package analysis

import (
	"fmt"
	"math"
	"testing"
	"testing/quick"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestResolveDialogueRangePaddingAndSourceBounds(t *testing.T) {
	units := BuildSpeechUnits(transcriptRows(
		[3]interface{}{8.0, 9.95, "前句。"},
		[3]interface{}{10.0, 20.0, "目标句。"},
		[3]interface{}{20.05, 22.0, "后句。"},
	))
	start, end, err := ResolveDialogueRange(units, units[1:2], "U00002", "U00002", 30)
	if err != nil {
		t.Fatal(err)
	}
	if start < 9.95 || start > 10 || end < 20 || end > 20.05 {
		t.Fatalf("余量侵入相邻语音: %f-%f", start, end)
	}
	all := BuildSpeechUnits(transcriptRows([3]interface{}{0.0, 30.0, "全片。"}))
	start, end, err = ResolveDialogueRange(all, all, "U00001", "U00001", 30)
	if err != nil || start != 0 || end != 30 {
		t.Fatalf("源视频边界错误: %f-%f %v", start, end, err)
	}
}

func TestResolveDialogueRangeRejectsUnsafeSelections(t *testing.T) {
	base := BuildSpeechUnits(transcriptRows(
		[3]interface{}{1.0, 3.0, "一句。"},
		[3]interface{}{4.0, 6.0, "二句。"},
		[3]interface{}{31.0, 34.0, "上下文。"},
	))
	tests := []struct {
		name       string
		units      []domain.SpeechUnit
		allowed    []domain.SpeechUnit
		start, end string
		duration   float64
	}{
		{name: "逆序", units: base, allowed: base[:2], start: "U00002", end: "U00001", duration: 40},
		{name: "未知ID", units: base, allowed: base, start: "U99999", end: "U99999", duration: 40},
		{name: "上下文ID", units: base, allowed: base[:2], start: "U00003", end: "U00003", duration: 40},
		{name: "中间不可选", units: base, allowed: []domain.SpeechUnit{base[0], base[2]}, start: "U00001", end: "U00003", duration: 40},
		{name: "超出视频", units: base, allowed: base[:2], start: "U00001", end: "U00002", duration: 5},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := ResolveDialogueRange(test.units, test.allowed, test.start, test.end, test.duration); err == nil {
				t.Fatal("不安全选择未拒绝")
			}
		})
	}

	unreliable := append([]domain.SpeechUnit(nil), base[:1]...)
	unreliable[0].AlignmentReliable = false
	if _, _, err := ResolveDialogueRange(unreliable, unreliable, "U00001", "U00001", 40); err == nil {
		t.Fatal("不可靠对齐未拒绝")
	}
	tooLong := BuildSpeechUnits(transcriptRows([3]interface{}{10.0, 150.0, "超长。"}))
	if _, _, err := ResolveDialogueRange(tooLong, tooLong, "U00001", "U00001", 160); err == nil {
		t.Fatal("超长片段未拒绝")
	}
}

func TestResolveDialogueRangeProperties(t *testing.T) {
	property := func(raw []uint8, first, span uint8) bool {
		count := len(raw) % 12
		if count == 0 {
			return true
		}
		units := make([]domain.SpeechUnit, 0, count)
		cursor := 0.0
		for index := 0; index < count; index++ {
			cursor += float64(raw[index]%10) / 10
			start := cursor
			cursor += 0.1 + float64(raw[index]%7)/10
			units = append(units, domain.SpeechUnit{
				ID: fmt.Sprintf("U%05d", index+1), StartSec: start, EndSec: cursor,
				Text: "完整。", AlignmentReliable: true,
			})
		}
		firstIndex := int(first) % len(units)
		lastIndex := firstIndex + int(span)%(len(units)-firstIndex)
		duration := cursor + 1
		start, end, err := ResolveDialogueRange(units, units, units[firstIndex].ID, units[lastIndex].ID, duration)
		if err != nil {
			return true
		}
		if start < 0 || end <= start || end > duration || end-start > MaxClipSec {
			return false
		}
		if firstIndex > 0 && start < units[firstIndex-1].EndSec {
			return false
		}
		if lastIndex+1 < len(units) && end > units[lastIndex+1].StartSec {
			return false
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
}

func TestResolveDialogueRangeConfidenceThresholds(t *testing.T) {
	probability := func(value float64) *float64 { return &value }
	unit := domain.SpeechUnit{
		ID: "U00001", StartSec: 10, EndSec: 20, Text: "一句。", AlignmentReliable: true,
		Words: []domain.TranscriptWord{
			{StartSec: 10, EndSec: 15, Text: "一", Probability: probability(0.34)},
			{StartSec: 15, EndSec: 20, Text: "句。", Probability: probability(0.9)},
		},
	}
	if _, _, err := ResolveDialogueRange([]domain.SpeechUnit{unit}, []domain.SpeechUnit{unit}, "U00001", "U00001", 30); err == nil {
		t.Fatal("低置信度首词未拒绝")
	}
	unit.Words[0].Probability = probability(0.4)
	unit.Words[1].Probability = probability(0.4)
	if _, _, err := ResolveDialogueRange([]domain.SpeechUnit{unit}, []domain.SpeechUnit{unit}, "U00001", "U00001", 30); err == nil {
		t.Fatal("低平均置信度未拒绝")
	}
	unit.Words[0].Probability = probability(math.NaN())
	if _, _, err := ResolveDialogueRange([]domain.SpeechUnit{unit}, []domain.SpeechUnit{unit}, "U00001", "U00001", 30); err == nil {
		t.Fatal("NaN 置信度未拒绝")
	}
}
