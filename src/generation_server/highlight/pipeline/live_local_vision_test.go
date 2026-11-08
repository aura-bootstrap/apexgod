package pipeline

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/analysis"
	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/scoring"
)

const (
	liveVisionOptInEnv   = "FENGSHEN_TEST_LOCAL_VISION_OPT_IN"
	liveVisionBaseURLEnv = "FENGSHEN_TEST_LOCAL_VISION_BASE_URL"
	liveVisionModelEnv   = "FENGSHEN_TEST_LOCAL_VISION_MODEL"
	liveVisionImageEnv   = "FENGSHEN_TEST_LOCAL_VISION_JPEG"
)

type liveVisionHarness struct {
	client  *scoring.LocalVisionClient
	image   string
	timeout time.Duration
}

func newLiveVisionHarness(t *testing.T) *liveVisionHarness {
	t.Helper()
	if strings.TrimSpace(os.Getenv(liveVisionOptInEnv)) != "1" {
		t.Skipf("SKIP: 真实本地多模态测试未显式启用；设置 %s=1 并配置 loopback URL/model/JPEG 后才会访问模型", liveVisionOptInEnv)
	}
	values := make(map[string]string, 3)
	missing := []string{}
	for _, name := range []string{liveVisionBaseURLEnv, liveVisionModelEnv, liveVisionImageEnv} {
		values[name] = strings.TrimSpace(os.Getenv(name))
		if values[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		t.Skipf("SKIP: 真实本地多模态配置不完整（缺少 %s）；不会访问网络、读取真实 Key 或启动/下载模型", strings.Join(missing, ", "))
	}
	info, err := os.Stat(values[liveVisionImageEnv])
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("真实视觉 JPEG 不可读: %v", err)
	}
	timeout := scoring.DefaultTimeoutSec
	if raw := strings.TrimSpace(os.Getenv("FENGSHEN_TEST_LOCAL_VISION_TIMEOUT_SEC")); raw != "" {
		timeout, err = strconv.Atoi(raw)
		if err != nil || timeout < 1 || timeout > scoring.MaxTimeoutSec {
			t.Fatalf("FENGSHEN_TEST_LOCAL_VISION_TIMEOUT_SEC 必须是 1..%d 的整数", scoring.MaxTimeoutSec)
		}
	}
	client, err := scoring.NewLocalVisionClient(scoring.LocalVisionConfig{
		BaseURL: values[liveVisionBaseURLEnv], Model: values[liveVisionModelEnv], TimeoutSec: timeout,
		MaxRetries: 0, APIKey: "",
	})
	if err != nil {
		t.Fatalf("真实本地多模态仅允许有效 loopback 配置: %v", err)
	}
	t.Logf("真实视觉模型元数据: model=%q quantization=%q runtime=%q jpeg_bytes=%d timeout=%ds",
		values[liveVisionModelEnv], strings.TrimSpace(os.Getenv("FENGSHEN_TEST_LOCAL_VISION_QUANTIZATION")),
		strings.TrimSpace(os.Getenv("FENGSHEN_TEST_LOCAL_VISION_RUNTIME")), info.Size(), timeout)
	return &liveVisionHarness{client: client, image: values[liveVisionImageEnv], timeout: time.Duration(timeout) * time.Second}
}

type liveVisionMedia struct {
	image string
}

func (m liveVisionMedia) Duration(context.Context, string) (float64, error) { return 8, nil }
func (m liveVisionMedia) SceneBoundaries(context.Context, string, float64) ([]float64, error) {
	return []float64{0, 8}, nil
}
func (m liveVisionMedia) ContactSheet(_ context.Context, request media.SheetRequest) error {
	data, err := os.ReadFile(m.image)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(request.OutputPath), 0o700); err != nil {
		return err
	}
	return os.WriteFile(request.OutputPath, data, 0o600)
}
func (m liveVisionMedia) ExportClip(context.Context, media.ExportRequest) error {
	return errors.New("真实视觉协议测试不导出媒体")
}

func liveVisionCandidate() analysis.AudioCandidate {
	return analysis.AudioCandidate{
		Segment: domain.CandidateSegment{EpisodeNumber: 1, StartSec: 0, EndSec: 8, SourceSignals: []string{"live_vision_fixture"}},
		EligibleUnits: []domain.SpeechUnit{
			{ID: "U00001", StartSec: 0.5, EndSec: 3, Text: "你终于回来了。", AlignmentReliable: true},
			{ID: "U00002", StartSec: 4, EndSec: 7, Text: "这次不要再离开。", AlignmentReliable: true},
		},
	}
}

func liveVisionOptions() Options {
	return Options{
		TaskID: "live-local-vision-opt-in", LocalVisionAvailable: true,
		MinHighlightScore: scoring.DefaultMinHighlightScore, MinCompletenessScore: scoring.DefaultMinCompletenessScore,
		Analysis: analysis.Options{MaxEventDurationSec: 8},
	}
}

func TestLiveLocalVisionDialogueMerge(t *testing.T) {
	harness := newLiveVisionHarness(t)
	candidate := liveVisionCandidate()
	ctx, cancel := context.WithTimeout(context.Background(), harness.timeout)
	defer cancel()
	events, ok := reviewLocalVisionCandidate(ctx, domain.Episode{EpisodeNumber: 1, VideoPath: harness.image}, t.TempDir(), candidate, 0, liveVisionOptions(), Dependencies{
		LocalVision: harness.client, Media: liveVisionMedia{image: harness.image},
	}, false)
	if !ok {
		t.Fatal("真实本地视觉请求失败；不得回落云端或文本模型")
	}
	merged := false
	for index, event := range events {
		if event == nil || scoring.ValidateEvent(event) != nil || !event.IncludeInCompilation ||
			event.StartUnitID == nil || event.EndUnitID == nil || *event.StartUnitID != "U00001" || *event.EndUnitID != "U00002" ||
			event.HighlightScore < scoring.DefaultMinHighlightScore || event.CompletenessScore < scoring.DefaultMinCompletenessScore {
			continue
		}
		textEvent := &scoring.RawEvent{
			HighlightScore: 0.9, CompletenessScore: 0.95, StartUnitID: event.StartUnitID, EndUnitID: event.EndUnitID,
		}
		score, ok := mergeLocalVisionScore(textEvent, events, index)
		want := 0.8*textEvent.HighlightScore + 0.2*event.VisualScore
		if !ok || math.Abs(score-want) > 1e-12 || score < scoring.DefaultMinHighlightScore {
			t.Fatalf("真实视觉分数合并无效: score=%g want=%g ok=%t", score, want, ok)
		}
		merged = true
		t.Logf("真实视觉合并通过: event=%d visual_score=%.3f final_score=%.3f", index, event.VisualScore, score)
		break
	}
	if !merged {
		t.Fatal("真实视觉响应没有满足连续语句 ID、双门槛和合并规则的入选事件")
	}
}

func TestLiveLocalVisionPureVisualGate(t *testing.T) {
	harness := newLiveVisionHarness(t)
	candidate := liveVisionCandidate()
	candidate.EligibleUnits = []domain.SpeechUnit{}
	candidate.VisualOnly = true
	evidence := &domain.NoSpeechEvidence{Backend: "live_vision_fixture_v1", Reliable: true}
	transcript := domain.Transcript{Source: "whisper-cli:live-fixture", ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
	episodeAudio := audio.AudioAnalysis{DurationSec: 8, NoSpeechEvidence: evidence}
	ctx, cancel := context.WithTimeout(context.Background(), harness.timeout)
	defer cancel()
	result := evaluateLocalVisionOnlyCandidate(ctx, domain.Episode{EpisodeNumber: 1, VideoPath: harness.image}, t.TempDir(), transcript, candidate, episodeAudio, 0, liveVisionOptions(), Dependencies{
		LocalVision: harness.client, Media: liveVisionMedia{image: harness.image},
	})
	if result.evaluation.Failure != "" || len(result.evaluation.Highlights) == 0 {
		t.Fatalf("真实纯视觉事件未通过无语音证据、双门槛和安全边界: %+v diagnostics=%v", result.evaluation, result.diagnostics)
	}
	for _, highlight := range result.evaluation.Highlights {
		if highlight.StartSec < candidate.Segment.StartSec || highlight.EndSec > candidate.Segment.EndSec || highlight.EndSec <= highlight.StartSec {
			t.Fatalf("真实纯视觉切点越过候选安全边界: %+v", highlight)
		}
		t.Logf("真实纯视觉门禁通过: start=%.3f end=%.3f score=%.3f", highlight.StartSec, highlight.EndSec, highlight.FinalScore)
	}
}
