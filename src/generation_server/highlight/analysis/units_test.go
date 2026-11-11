package analysis

import (
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func transcriptRows(rows ...[3]interface{}) domain.Transcript {
	items := make([]domain.TranscriptItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, domain.TranscriptItem{
			StartSec: row[0].(float64), EndSec: row[1].(float64), Text: row[2].(string),
		})
	}
	return domain.Transcript{Source: "subtitle:test", Items: items}
}

func TestSpeechUnitsMergeSubtitleLinesAndInternalPunctuation(t *testing.T) {
	units := BuildSpeechUnits(transcriptRows(
		[3]interface{}{1.0, 2.0, "如果你敢"},
		[3]interface{}{2.2, 3.5, "伤害她。"},
		[3]interface{}{4.0, 5.0, "后一句。"},
	))
	if len(units) != 2 || units[0].Text != "如果你敢伤害她。" || units[0].ID != "U00001" || units[1].ID != "U00002" {
		t.Fatalf("语句合并错误: %+v", units)
	}
	internal := BuildSpeechUnits(transcriptRows(
		[3]interface{}{1.0, 3.0, "你是谁？如果"},
		[3]interface{}{3.1, 5.0, "不说就走。"},
	))
	if len(internal) != 1 {
		t.Fatalf("句内标点被误切: %+v", internal)
	}
}

func TestSpeechUnitsSplitOnlyAtSentenceEndWithWords(t *testing.T) {
	transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
		StartSec: 1, EndSec: 5, Text: "你是谁？我是我。", Words: []domain.TranscriptWord{
			{StartSec: 1, EndSec: 2, Text: "你是谁？"},
			{StartSec: 2.1, EndSec: 5, Text: "我是我。"},
		},
	}}}
	if units := BuildSpeechUnits(transcript); len(units) != 2 {
		t.Fatalf("词级语句切分错误: %+v", units)
	}
}

func TestSpeechUnitsSplitAtMeasuredPausesInsideASRWords(t *testing.T) {
	transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
		StartSec: 0, EndSec: 31, Text: "甲乙丙丁戊己",
		Words: []domain.TranscriptWord{
			{StartSec: 0, EndSec: 2, Text: "甲"},
			{StartSec: 2, EndSec: 6, Text: "乙"},
			{StartSec: 6, EndSec: 20, Text: "丙"},
			{StartSec: 20, EndSec: 21, Text: "丁"},
			{StartSec: 21, EndSec: 30, Text: "戊"},
			{StartSec: 30, EndSec: 31, Text: "己"},
		},
	}}}
	pauses := []domain.AudioInterval{{StartSec: 6.2, EndSec: 12}, {StartSec: 21, EndSec: 22}}
	options := Options{StatementPauseSec: 0.6}
	units := BuildSpeechUnitsWithPauses(transcript, pauses, options)
	if len(units) != 3 {
		t.Fatalf("实测停顿未拆开超长 ASR 单元: %+v", units)
	}
	if units[0].EndSec != 20 || units[1].StartSec != 20 || units[1].EndSec != 21 || units[2].StartSec != 21 {
		t.Fatalf("停顿切分边界错误: %+v", units)
	}
	for index, unit := range units {
		if err := validateAudioTextSpeechUnit(unit, transcript.Source, 31, options); err != nil {
			t.Fatalf("切分后第 %d 个单元无效: %v: %+v", index, err, unit)
		}
	}

	short := BuildSpeechUnitsWithPauses(transcript, []domain.AudioInterval{{StartSec: 6.2, EndSec: 6.5}}, options)
	if len(short) != 1 || short[0].StartSec != 0 || short[0].EndSec != 31 {
		t.Fatalf("低于语句停顿阈值的实测停顿不应切分: %+v", short)
	}
}

func TestInvalidWordAlignmentPreservesEnvelopeAndRejectsReliability(t *testing.T) {
	transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{{
		StartSec: 1, EndSec: 5, Text: "你是谁？我是我。", Words: []domain.TranscriptWord{
			{StartSec: 1, EndSec: 2, Text: "你是谁？"},
		},
	}}}
	units := BuildSpeechUnits(transcript)
	if len(units) != 1 || units[0].EndSec != 5 || units[0].AlignmentReliable {
		t.Fatalf("异常词对齐证据丢失: %+v", units)
	}
	outside := transcript
	outside.Items = append([]domain.TranscriptItem(nil), transcript.Items...)
	outside.Items[0].Text = "第一词第二词。"
	outside.Items[0].Words = []domain.TranscriptWord{
		{StartSec: 0, EndSec: 2, Text: "第一词"}, {StartSec: 2, EndSec: 5, Text: "第二词。"},
	}
	units = BuildSpeechUnits(outside)
	if units[0].StartSec != 0 || units[0].AlignmentReliable {
		t.Fatalf("越界词包络未保留: %+v", units)
	}
}

func TestInvalidWordAlignmentDoesNotContaminateAdjacentUnits(t *testing.T) {
	probability := 0.9
	transcript := domain.Transcript{Source: "whisper-cli:test", Items: []domain.TranscriptItem{
		{StartSec: 0, EndSec: 1, Text: "前句", Words: []domain.TranscriptWord{{StartSec: 0, EndSec: 1, Text: "前句", Probability: &probability}}},
		{StartSec: 1, EndSec: 2, Text: "异常句", Words: []domain.TranscriptWord{{StartSec: 1, EndSec: 2}}},
		{StartSec: 2, EndSec: 3, Text: "后句", Words: []domain.TranscriptWord{{StartSec: 2, EndSec: 3, Text: "后句", Probability: &probability}}},
	}}
	units := BuildSpeechUnits(transcript)
	if len(units) != 3 {
		t.Fatalf("异常对齐未隔离: %+v", units)
	}
	for index, want := range []bool{true, false, true} {
		if units[index].AlignmentReliable != want {
			t.Fatalf("相邻语句可靠性被污染: %+v", units)
		}
	}
}

func TestASRWithoutWordsAndOverlappingSpeakers(t *testing.T) {
	asr := transcriptRows([3]interface{}{1.0, 5.0, "第一句。"})
	asr.Source = "whisper-cli:test"
	if units := BuildSpeechUnits(asr); units[0].AlignmentReliable {
		t.Fatal("无词级 ASR 被误认为可靠字幕")
	}
	overlapping := BuildSpeechUnits(transcriptRows(
		[3]interface{}{1.0, 5.0, "第一人。"},
		[3]interface{}{3.0, 4.0, "插话。"},
		[3]interface{}{4.5, 6.0, "继续。"},
	))
	if len(overlapping) != 1 || overlapping[0].EndSec != 6 {
		t.Fatalf("重叠对白被拆分: %+v", overlapping)
	}
}

func TestUnknownTranscriptSourceIsNotTrustedAsSubtitle(t *testing.T) {
	transcript := transcriptRows([3]interface{}{1.0, 2.0, "来源不明。"})
	transcript.Source = "unknown"
	units := BuildSpeechUnits(transcript)
	if len(units) != 1 || units[0].AlignmentReliable {
		t.Fatalf("未知来源被当作可信字幕: %+v", units)
	}
}

func TestEligibleAndContextUnitsAreSeparate(t *testing.T) {
	units := BuildSpeechUnits(transcriptRows(
		[3]interface{}{10.0, 20.0, "可选。"},
		[3]interface{}{31.0, 34.0, "只提供前后文。"},
	))
	candidate := domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 30}
	allowed := EligibleUnits(units, candidate, 60)
	context := ContextUnits(units, candidate)
	if len(allowed) != 1 || allowed[0].ID != "U00001" || len(context) != 2 {
		t.Fatalf("可选与上下文范围错误: allowed=%+v context=%+v", allowed, context)
	}
}
