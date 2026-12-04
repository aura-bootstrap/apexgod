package userapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/user/engine"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

// highlightSubtitleOfflineCleaner replaces only subtitle detection/repair. Cue
// routing, timeline mapping, text processing, font layout and publication remain
// the production implementations, so these tests need no media installation.
type highlightSubtitleOfflineCleaner struct{ calls atomic.Int32 }

func (c *highlightSubtitleOfflineCleaner) Remove(_ context.Context, request subtitleproc.CleanRequest, _ subtitleproc.CleanOptions, progress func(float64)) (subtitleproc.CleanReport, error) {
	c.calls.Add(1)
	if progress != nil {
		progress(1)
	}
	return subtitleproc.CleanReport{Frames: 48, TextFrames: 12, ResidueFrames: 0}, os.WriteFile(request.Output, []byte("cleaned-source"), 0o600)
}

type highlightSubtitleTranscripts map[string]domain.Transcript

func (r highlightSubtitleTranscripts) SubtitleTranscript(path string) (domain.Transcript, bool) {
	transcript, found := r[path]
	return transcript, found
}

// highlightSubtitleOfflineQueue is a deterministic SourceSubmitter for the
// stream adapter. It executes the same per-source remaster boundary as the
// production fixed/dynamic queues and records each independently published set.
type highlightSubtitleOfflineQueue struct {
	options   engine.SubtitleOptions
	processor *subtitleproc.Processor
	workDir   string
	outputDir string
	results   map[int]subtitleproc.Result
	sources   map[int]engine.SourceVersion
}

func (q *highlightSubtitleOfflineQueue) Submit(ctx context.Context, source engine.SourceVersion) error {
	if q.options.PrepareSubtitleSource != nil {
		prepared, err := q.options.PrepareSubtitleSource(ctx, source)
		if err != nil {
			return err
		}
		source = prepared
	}
	q.sources[source.Seq] = source
	duration := source.Duration
	if duration <= 0 {
		duration = source.SourceEnd - source.SourceStart
	}
	versionID := fmt.Sprintf("version-%d", source.Seq)
	plan := subtitlecue.CompositionPlan{VersionID: versionID, Duration: duration, Segments: []subtitlecue.SourceSegment{{
		SourcePath: source.Path, SourceStart: 0, SourceEnd: duration, OutputStart: 0, OutputEnd: duration, Speed: 1,
	}}}
	prepared, err := q.processor.Prepare(ctx, subtitleproc.Request{
		VersionID: versionID, Plan: plan, SourceCues: source.SourceCues, Width: 320, Height: 240, WorkDir: q.workDir,
		Config: subtitleproc.Config{
			Mode:      subtitleproc.ModeRemaster,
			Detection: subtitleproc.DetectionConfig{BandStart: .58, SceneThreshold: .35, CloseGap: 24, EdgePad: 2},
			Text:      subtitleproc.TextConfig{Conversion: "none"},
			Style:     subtitleproc.StyleConfig{OverrideFont: true, FontFile: "SourceHanSansCN-Regular.otf", FontSize: 32, MaxLines: 2, BottomMargin: 24, Outline: 2, Shadow: 1},
			Output:    subtitleproc.OutputConfig{WriteSRT: true, WriteASS: true, CRF: 28},
		},
	})
	if err != nil {
		return err
	}
	composed := filepath.Join(q.workDir, fmt.Sprintf("composed-%d.mp4", source.Seq))
	if err := os.WriteFile(composed, []byte(fmt.Sprintf("composed-version-%d", source.Seq)), 0o600); err != nil {
		return err
	}
	result, err := q.processor.Finish(ctx, prepared, composed, filepath.Join(q.outputDir, versionID+".mp4"))
	if err != nil {
		return err
	}
	q.results[source.Seq] = result
	return nil
}

func (q *highlightSubtitleOfflineQueue) CloseAndWait(context.Context) error { return nil }

func newHighlightSubtitleOfflineProcessor(t *testing.T, root string) (*subtitleproc.Processor, *highlightSubtitleOfflineCleaner) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位字幕测试字体")
	}
	fontName := "SourceHanSansCN-Regular.otf"
	fontData, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "assets", "fonts", fontName))
	if err != nil {
		t.Fatalf("读取仓库字幕字体失败: %v", err)
	}
	fontsDir := filepath.Join(root, "fonts")
	if err := os.MkdirAll(fontsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fontsDir, fontName), fontData, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(fontsDir, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"fonts":[{"id":"SourceHanSansCN-Regular.otf","file":"SourceHanSansCN-Regular.otf","family":"Source Han Sans CN"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cache, err := subtitleproc.NewCache(filepath.Join(root, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	cleaner := &highlightSubtitleOfflineCleaner{}
	return &subtitleproc.Processor{
		Cache: cache, Cleaner: cleaner, FontSourceManifest: manifest, FontsDir: fontsDir, ResourceRevision: "offline-test",
	}, cleaner
}

func newHighlightSubtitleOfflineCenter(t *testing.T, workDir string) (*replaceableSubtitleCenter, *subtitleCenterTestBackend, *subtitleCenterTestPreparer) {
	t.Helper()
	backend := &subtitleCenterTestBackend{}
	preparer := &subtitleCenterTestPreparer{}
	plan := subtitleCenterPlan{Transcribe: newSubtitleCenterTestBinding("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol)}
	adapter, err := newReplaceableSubtitleCenter(&subtitleCenterState{sessionID: "offline-subtitles", plan: plan, backend: backend}, preparer, workDir)
	if err != nil {
		t.Fatal(err)
	}
	return adapter, backend, preparer
}

func newSubtitleCenterTestBinding(scene, component, protocol string) highlightclient.Binding {
	return highlightclient.Binding{Binding: integration.ExecutionBindingRef{Scene: scene, Revision: 1, SHA256: strings.Repeat("ab", 32)}, Component: integration.ExecutionComponentRef{ID: component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: protocol}}
}

func assertHighlightSubtitleOfflineResult(t *testing.T, result subtitleproc.Result, versionID, text string, origin subtitlecue.Origin, start, end float64) subtitleproc.Report {
	t.Helper()
	base := strings.TrimSuffix(result.VideoPath, filepath.Ext(result.VideoPath))
	if result.SRTPath != base+".srt" || result.ASSPath != base+".ass" || result.ReportPath != base+".subtitle-report.json" {
		t.Fatalf("最终成片与字幕产物不同组: %+v", result)
	}
	parsed, err := subtitlecue.ParseSRT(result.SRTPath)
	if err != nil || len(parsed) != 1 || parsed[0].FinalText != text || parsed[0].Start != start || parsed[0].End != end {
		t.Fatalf("SRT 回读错误: cues=%+v err=%v", parsed, err)
	}
	ass, err := os.ReadFile(result.ASSPath)
	if err != nil || !strings.Contains(string(ass), text) || !strings.Contains(string(ass), "Dialogue:") {
		t.Fatalf("ASS 回读错误: %s (%v)", ass, err)
	}
	data, err := os.ReadFile(result.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var report subtitleproc.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.VersionID != versionID || report.Mode != subtitleproc.ModeRemaster || report.CueCount != 1 || len(report.Cues) != 1 ||
		report.Cues[0].FinalText != text || report.Cues[0].Origin != origin || report.Cues[0].Start != start || report.Cues[0].End != end ||
		report.Output.SHA256 == "" || report.Output.Bytes == 0 || result.Report.Digest() != report.Digest() {
		t.Fatalf("报告与成片/cue 不一致: %+v", report)
	}
	return report
}

func TestHighlightSubtitleFixedAndDynamicQueuesPublishRemasterArtifacts(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		for _, sourceKind := range []string{"sidecar", "transcript", "missing_timing"} {
			t.Run(fmt.Sprintf("dynamic=%t/source=%s", dynamic, sourceKind), func(t *testing.T) {
				root := t.TempDir()
				workDir, outputDir := filepath.Join(root, "work"), filepath.Join(root, "out")
				if err := os.MkdirAll(workDir, 0o700); err != nil {
					t.Fatal(err)
				}
				original := filepath.Join(root, "episode.mp4")
				raw := filepath.Join(workDir, "raw-1.mp4")
				for path, data := range map[string]string{original: "episode", raw: "raw"} {
					if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				adapter, backend, preparer := newHighlightSubtitleOfflineCenter(t, workDir)
				options := adapter.options()
				wantText, wantOrigin, wantStart, wantEnd := "字幕", subtitlecue.OriginCenterASR, 0.0, 2.0
				transcript := domain.Transcript{Source: "analysis", Items: []domain.TranscriptItem{{Text: "缺少时间"}}}
				switch sourceKind {
				case "sidecar":
					wantText, wantOrigin, wantStart, wantEnd = "旁路台词", subtitlecue.OriginSidecar, .25, 1.5
					if err := os.WriteFile(strings.TrimSuffix(original, ".mp4")+".srt", []byte("1\n00:00:10,250 --> 00:00:11,500\n旁路台词\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				case "transcript":
					wantText, wantOrigin, wantStart, wantEnd = "整集转写", subtitlecue.OriginHighlightTranscript, .25, 1.5
					transcript.Items[0] = domain.TranscriptItem{StartSec: 10.25, EndSec: 11.5, Text: wantText}
				}
				options.Transcripts = highlightSubtitleTranscripts{original: transcript}
				processor, cleaner := newHighlightSubtitleOfflineProcessor(t, root)
				processor.Cues = options.Cues
				processor.Rewriter = options.Rewriter
				queue := &highlightSubtitleOfflineQueue{options: options, processor: processor, workDir: workDir, outputDir: outputDir, results: map[int]subtitleproc.Result{}, sources: map[int]engine.SourceVersion{}}
				if dynamic {
					stream := engine.NewStreamOutputAdapterWithSubtitles(queue, workDir, options)
					if err := stream.Submit(context.Background(), catalog.Selected{Seq: 1, HighlightID: "h1", SourcePath: original, StartSec: 10, EndSec: 12, RawRelativePath: "raw-1.mp4"}); err != nil {
						t.Fatal(err)
					}
				} else if err := queue.Submit(context.Background(), options.AttachSource(engine.SourceVersion{Seq: 1, HighlightID: "h1", Path: raw, Duration: 2, SourcePath: original, SourceStart: 10, SourceEnd: 12})); err != nil {
					t.Fatal(err)
				}
				if err := queue.CloseAndWait(context.Background()); err != nil {
					t.Fatal(err)
				}
				result := queue.results[1]
				assertHighlightSubtitleOfflineResult(t, result, "version-1", wantText, wantOrigin, wantStart, wantEnd)
				wantASR := 0
				if sourceKind == "missing_timing" {
					wantASR = 1
					if len(preparer.requests) != 1 || preparer.requests[0].SourceVideoPath != filepath.Join(workDir, "composed-1.mp4") || preparer.requests[0].SourceStart != 0 || preparer.requests[0].SourceEnd != 2 {
						t.Fatalf("缺时间戳未对最终成片 0..duration 补转写: %+v", preparer.requests)
					}
				}
				if backend.count() != wantASR || cleaner.calls.Load() != 1 {
					t.Fatalf("来源优先级/清理次数错误: ASR=%d want=%d clean=%d", backend.count(), wantASR, cleaner.calls.Load())
				}
			})
		}
	}
}

func TestHighlightSubtitleVersionsShareCleanCacheButNotCues(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(workDir, "raw.mp4")
	if err := os.WriteFile(raw, []byte("same-source"), 0o600); err != nil {
		t.Fatal(err)
	}
	processor, cleaner := newHighlightSubtitleOfflineProcessor(t, root)
	queue := &highlightSubtitleOfflineQueue{processor: processor, workDir: workDir, outputDir: filepath.Join(root, "out"), results: map[int]subtitleproc.Result{}, sources: map[int]engine.SourceVersion{}}
	for seq, item := range []struct {
		text       string
		start, end float64
	}{{"第一版台词", .25, 1.25}, {"第二版台词", .75, 1.75}} {
		source := engine.SourceVersion{Seq: seq + 1, Path: raw, Duration: 2, SourceCues: []subtitlecue.Cue{{
			ID: fmt.Sprintf("v%d-cue", seq+1), SourcePath: raw, SourceStart: item.start, SourceEnd: item.end, Start: item.start, End: item.end,
			SourceText: item.text, FinalText: item.text, Origin: subtitlecue.OriginSidecar,
		}}}
		if err := queue.Submit(context.Background(), source); err != nil {
			t.Fatal(err)
		}
	}
	first := assertHighlightSubtitleOfflineResult(t, queue.results[1], "version-1", "第一版台词", subtitlecue.OriginSidecar, .25, 1.25)
	second := assertHighlightSubtitleOfflineResult(t, queue.results[2], "version-2", "第二版台词", subtitlecue.OriginSidecar, .75, 1.75)
	if cleaner.calls.Load() != 1 || len(first.Sources) != 1 || len(second.Sources) != 1 || first.Sources[0].CacheHit || !second.Sources[0].CacheHit || first.Sources[0].CacheKey != second.Sources[0].CacheKey {
		t.Fatalf("相同源区间未只清理一次: calls=%d first=%+v second=%+v", cleaner.calls.Load(), first.Sources, second.Sources)
	}
	if queue.results[1].VideoPath == queue.results[2].VideoPath || queue.results[1].SRTPath == queue.results[2].SRTPath {
		t.Fatal("多版本共享了最终产物路径")
	}
	if first.Cues[0].ID != "v1-cue" || second.Cues[0].ID != "v2-cue" || first.Cues[0].ID == second.Cues[0].ID {
		t.Fatalf("多版本 cue 身份不独立: first=%+v second=%+v", first.Cues, second.Cues)
	}
}

type highlightSubtitleRewriteReceipts struct {
	mu         sync.Mutex
	snapshots  []integration.RuntimeSnapshot
	completion *integration.RuntimeCompletion
	beforeAck  bool
}

func (r *highlightSubtitleRewriteReceipts) record(snapshot integration.RuntimeSnapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.snapshots = append(r.snapshots, snapshot)
	return nil
}

func TestHighlightSubtitleRewritePublishesReceiptAndAck(t *testing.T) {
	center := modelcentertest.New(modelcentertest.Options{Handler: func(request modelcentertest.Request) modelcentertest.Response {
		if request.Scene != integration.SceneSubtitleRewrite || request.Body.Rewrite == nil || len(request.Body.Rewrite.Cues) != 1 {
			return modelcentertest.Response{Code: "center_request_invalid"}
		}
		cue := request.Body.Rewrite.Cues[0]
		return modelcentertest.Response{Rewrite: &integration.RuntimeRewriteResult{Items: []integration.RuntimeRewriteItem{{ID: cue.ID, Text: cue.Text + "！"}}}}
	}})
	t.Cleanup(center.Close)
	shared, err := integration.New(center.URL)
	if err != nil {
		t.Fatal(err)
	}
	binding := integration.ExecutionBindingRef{Scene: integration.SceneSubtitleRewrite, Revision: 1, SHA256: strings.Repeat("a", 64)}
	component := integration.ExecutionComponentRef{ID: "llama-runtime", Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: integration.SubtitleRewriteProtocol}
	session, err := shared.OpenRuntimeSession(context.Background(), "highlight-subtitle-offline", []string{integration.SceneSubtitleRewrite}, []integration.ExecutionBindingRef{binding})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shared.CloseRuntimeSession(context.Background(), session) })
	runtimeClient := integration.NewRuntimeClient(shared)
	t.Cleanup(runtimeClient.CloseIdleConnections)
	receipts := &highlightSubtitleRewriteReceipts{}
	rewriter := &subtitleproc.CenterRewriter{Rewriter: &integration.Rewriter{
		Runtime: runtimeClient, Session: session, Binding: binding, Component: component, Record: receipts.record,
		Complete: func(completion integration.RuntimeCompletion) error {
			if err := completion.Validate(); err != nil {
				return err
			}
			snapshot, _, found := center.Snapshot(completion.Snapshot.RequestID)
			receipts.mu.Lock()
			receipts.completion = &completion
			receipts.beforeAck = found && snapshot.State == "succeeded" && !snapshot.Acknowledged
			receipts.mu.Unlock()
			return nil
		},
		Reject: func(integration.RuntimeSnapshot, string) error { return nil },
	}}
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(workDir, "raw.mp4")
	if err := os.WriteFile(raw, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	processor, _ := newHighlightSubtitleOfflineProcessor(t, root)
	processor.Rewriter = rewriter
	request := subtitlecue.CompositionPlan{VersionID: "rewrite", Duration: 2, Segments: []subtitlecue.SourceSegment{{SourcePath: raw, SourceStart: 0, SourceEnd: 2, OutputStart: 0, OutputEnd: 2, Speed: 1}}}
	prepared, err := processor.Prepare(context.Background(), subtitleproc.Request{
		VersionID: "rewrite", Plan: request, Width: 320, Height: 240, WorkDir: workDir,
		SourceCues: []subtitlecue.Cue{{ID: "rewrite-cue", SourcePath: raw, SourceStart: .25, SourceEnd: 1.25, Start: .25, End: 1.25, SourceText: "原始台词。", FinalText: "原始台词。", Origin: subtitlecue.OriginSidecar}},
		Config:     subtitleproc.Config{Mode: subtitleproc.ModeRemaster, Detection: subtitleproc.DetectionConfig{BandStart: .58, SceneThreshold: .35, CloseGap: 24, EdgePad: 2}, Text: subtitleproc.TextConfig{Conversion: "none", Rewrite: true}, Style: subtitleproc.StyleConfig{OverrideFont: true, FontFile: "SourceHanSansCN-Regular.otf", FontSize: 32, MaxLines: 2, BottomMargin: 24, Outline: 2, Shadow: 1}, Output: subtitleproc.OutputConfig{WriteSRT: true, WriteASS: true, CRF: 28}},
	})
	if err != nil {
		t.Fatal(err)
	}
	composed := filepath.Join(workDir, "composed.mp4")
	if err := os.WriteFile(composed, []byte("composed"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := processor.Finish(context.Background(), prepared, composed, filepath.Join(root, "out", "rewrite.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	report := assertHighlightSubtitleOfflineResult(t, result, "rewrite", "原始台词。！", subtitlecue.OriginSidecar, .25, 1.25)
	if !report.Rewrite || len(report.Models) != 1 || report.Models[0].Operation != "rewrite" || report.Models[0].SessionID == "" || report.Models[0].JobID == "" || report.Models[0].Receipt == "" {
		t.Fatalf("微改模型证据缺失: %+v", report.Models)
	}
	requests := center.Requests()
	if len(requests) != 1 || requests[0].Body.Rewrite == nil {
		t.Fatalf("微改未经假中心 submit: %+v", requests)
	}
	snapshot, _, found := center.Snapshot(requests[0].RequestID)
	receipts.mu.Lock()
	defer receipts.mu.Unlock()
	if !found || snapshot.State != "succeeded" || !snapshot.Acknowledged || receipts.completion == nil || !receipts.beforeAck || len(receipts.snapshots) < 3 {
		t.Fatalf("submit/receipt/ack 生命周期不完整: snapshot=%+v completion=%v beforeAck=%v records=%d", snapshot, receipts.completion != nil, receipts.beforeAck, len(receipts.snapshots))
	}
}
