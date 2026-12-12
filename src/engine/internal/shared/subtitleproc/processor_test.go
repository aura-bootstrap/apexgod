package subtitleproc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitlefont"
	"fengshen-slicer/engine/internal/shared/subtitlerender"
	"fengshen-slicer/engine/internal/shared/subtitletext"
)

type fakeCleaner struct{ calls atomic.Int32 }

func (f *fakeCleaner) Remove(_ context.Context, req CleanRequest, _ CleanOptions, _ func(float64)) (CleanReport, error) {
	f.calls.Add(1)
	return CleanReport{Frames: 100, TextFrames: 40, ResidueFrames: 1}, os.WriteFile(req.Output, []byte("clean"), 0o600)
}

type identifiedCleaner struct {
	fakeCleaner
	identity string
}

func (c *identifiedCleaner) SubtitleResourceIdentity() string { return c.identity }

type fakeCues struct{ calls atomic.Int32 }

func (f *fakeCues) Cues(context.Context, string, subtitlecue.CompositionPlan, string) ([]subtitlecue.Cue, error) {
	f.calls.Add(1)
	return nil, errors.New("不应调用")
}

type fakeRewriter struct{ calls atomic.Int32 }

func (f *fakeRewriter) Rewrite(context.Context, []subtitlecue.Cue) ([]string, error) {
	f.calls.Add(1)
	return nil, errors.New("中心微改失败")
}

type rewriterFunc func([]subtitlecue.Cue) ([]string, error)

func (f rewriterFunc) Rewrite(_ context.Context, cues []subtitlecue.Cue) ([]string, error) {
	return f(cues)
}

type processorRunner struct{ duration float64 }

func (f processorRunner) Run(_ context.Context, args []string, log string) error {
	if args[len(args)-1] == "-filters" {
		return os.WriteFile(log, []byte(" ... ass V->V render"), 0o600)
	}
	return os.WriteFile(args[len(args)-1], []byte("burned"), 0o600)
}
func (f processorRunner) Output(context.Context, []string) ([]byte, error) {
	return []byte(" ... ass V->V render"), nil
}

func (f processorRunner) ProbeDuration(context.Context, string) (float64, error) {
	return f.duration, nil
}

type missingLibASSRunner struct{ processorRunner }

func (missingLibASSRunner) Output(context.Context, []string) ([]byte, error) {
	return []byte(" ... scale V->V render"), nil
}

func testProcessor(t *testing.T, mode Mode) (*Processor, Request, string, *fakeCleaner, *fakeCues, *fakeRewriter) {
	t.Helper()
	dir := t.TempDir()
	fontData, err := os.ReadFile(`C:\Windows\Fonts\msyh.ttc`)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "font.ttc"), fontData, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"fonts":[{"id":"font.ttc","file":"font.ttc"}]}`
	manifestPath := filepath.Join(dir, "fonts.json")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "source.mp4")
	if err := os.WriteFile(input, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache, err := NewCache(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	cleaner := &fakeCleaner{}
	provider := &fakeCues{}
	rewriter := &fakeRewriter{}
	processor := &Processor{
		Cache: cache, Cleaner: cleaner, Cues: provider, Rewriter: rewriter,
		FontSourceManifest: manifestPath, FontsDir: dir, ResourceRevision: "test-assets", BurnRunner: processorRunner{duration: 4},
	}
	req := Request{
		VersionID: "1", Width: 640, Height: 360, WorkDir: dir,
		Plan: subtitlecue.CompositionPlan{VersionID: "1", Duration: 4, Segments: []subtitlecue.SourceSegment{{
			SourcePath: input, SourceStart: 0, SourceEnd: 4, OutputStart: 0, OutputEnd: 4, Speed: 1, FPS: 25,
		}}},
		SourceCues: []subtitlecue.Cue{{ID: "1", SourceStart: 0.5, SourceEnd: 2, Start: 0.5, End: 2, SourceText: "简体台词", FinalText: "简体台词", Origin: subtitlecue.OriginSidecar}},
		Config: Config{
			Mode:      mode,
			Detection: DetectionConfig{BandStart: .58, SceneThreshold: .35, CloseGap: 24, EdgePad: 2, Motion: true, Alpha: true, Grain: true},
			Text:      TextConfig{Conversion: "s2t"},
			Style:     StyleConfig{OverrideFont: true, FontFile: "font.ttc", FontSize: 32, MaxLines: 2, BottomMargin: 24, Outline: 2, Shadow: 1},
			Output:    OutputConfig{WriteSRT: true, WriteASS: true, BurnIn: true, Verify: true, CRF: 17},
		},
	}
	composed := filepath.Join(dir, "composed.mp4")
	if err := os.WriteFile(composed, []byte("composed"), 0o600); err != nil {
		t.Fatal(err)
	}
	return processor, req, composed, cleaner, provider, rewriter
}

func TestProcessorRemasterPublishesConsistentArtifacts(t *testing.T) {
	processor, req, composed, cleaner, provider, rewriter := testProcessor(t, ModeRemaster)
	req.Reserved = []subtitlefont.ReservedArea{{Top: 300, Bottom: 360}}
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "final.mp4")
	result, err := processor.Finish(context.Background(), prepared, composed, output)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{result.VideoPath, result.SRTPath, result.ASSPath, result.ReportPath} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Fatalf("产物缺失 %s: %v", path, err)
		}
	}
	srt, _ := os.ReadFile(result.SRTPath)
	ass, _ := os.ReadFile(result.ASSPath)
	if !strings.Contains(string(srt), "簡體臺詞") && !strings.Contains(string(srt), "簡體台詞") {
		t.Fatalf("SRT 未完成简繁转换: %s", srt)
	}
	if !strings.Contains(string(ass), strings.TrimSpace(strings.Split(string(srt), "\n")[3])) {
		t.Fatal("SRT 与 ASS 最终文本不一致")
	}
	parsedSRT, err := subtitlecue.ParseSRT(result.SRTPath)
	if err != nil || len(parsedSRT) != 1 {
		t.Fatalf("SRT 无法回读: %+v %v", parsedSRT, err)
	}
	if parsedSRT[0].Start != .52 || parsedSRT[0].End != 2 || !strings.Contains(string(ass), "Dialogue: 0,0:00:00.52,0:00:02.00,") {
		t.Fatalf("SRT/ASS 与最终 cue 时间不一致: srt=%+v\nass=%s", parsedSRT, ass)
	}
	if !strings.Contains(string(ass), ",2,48,48,68,1\n") {
		t.Fatalf("ASS 未应用保留区底部边距: %s", ass)
	}
	var report Report
	data, _ := os.ReadFile(result.ReportPath)
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Cues) != 1 || report.Cues[0].SourceText != "简体台词" || report.FontID != "font.ttc" || report.Cleaning[0].ResidueFrames != 1 {
		t.Fatalf("报告证据不完整: %+v", report)
	}
	if !strings.Contains(string(ass), "Style: Subtitle,"+report.FontFamily+",") {
		t.Fatalf("ASS 未使用逻辑字体解析出的 family %q: %s", report.FontFamily, ass)
	}
	if report.Conversion != "s2t" || report.Rewrite || report.CueCount != 1 || report.ComponentRevision != AlgorithmVersion ||
		!report.Output.DurationVerified || report.Output.SHA256 == "" || report.Output.Bytes == 0 {
		t.Fatalf("报告缺少转换/数量/组件/输出复检证据: %+v", report)
	}
	if cleaner.calls.Load() != 1 || provider.calls.Load() != 0 || rewriter.calls.Load() != 0 {
		t.Fatalf("禁用能力仍被调用: clean=%d cues=%d rewrite=%d", cleaner.calls.Load(), provider.calls.Load(), rewriter.calls.Load())
	}
}

func TestProcessorResumeRejectsSamePathContentChange(t *testing.T) {
	processor, req, _, cleaner, _, _ := testProcessor(t, ModeRemove)
	first, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the path and byte length stable: content, not pathname/mtime, is the
	// resume identity.
	if err := os.WriteFile(req.Plan.Segments[0].SourcePath, []byte("CHANGE"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Sources[0].CacheKey == second.Sources[0].CacheKey || second.Sources[0].CacheHit {
		t.Fatalf("同路径内容变化错误复用缓存: first=%+v second=%+v", first.Sources[0], second.Sources[0])
	}
	if cleaner.calls.Load() != 2 {
		t.Fatalf("同路径内容变化未重新清理: %d", cleaner.calls.Load())
	}
}

type versionedFakeCleaner struct {
	fakeCleaner
	version string
}

func (f *versionedFakeCleaner) AlgorithmVersion() string { return f.version }

func TestProcessorAlgorithmVersionInvalidatesResumeCache(t *testing.T) {
	processor, req, _, _, _, _ := testProcessor(t, ModeRemove)
	cleaner := &versionedFakeCleaner{version: "algorithm-a"}
	processor.Cleaner = cleaner
	first, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	cleaner.version = "algorithm-b"
	second, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Sources[0].CacheKey == second.Sources[0].CacheKey || cleaner.calls.Load() != 2 {
		t.Fatalf("算法版本变化未失效: first=%s second=%s calls=%d", first.Sources[0].CacheKey, second.Sources[0].CacheKey, cleaner.calls.Load())
	}
}

func TestProcessorCacheHitRetainsCleaningReport(t *testing.T) {
	processor, req, _, cleaner, _, _ := testProcessor(t, ModeRemove)
	first, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	secondRequest := req
	secondRequest.VersionID = "2"
	secondRequest.Plan.VersionID = "2"
	second, err := processor.Prepare(context.Background(), secondRequest)
	if err != nil {
		t.Fatal(err)
	}
	if cleaner.calls.Load() != 1 || !second.Sources[0].CacheHit || second.Reports[0].TextFrames != first.Reports[0].TextFrames {
		t.Fatalf("缓存或报告复用失败: first=%+v second=%+v", first.Reports, second.Reports)
	}
}

type processorResumeSnapshot struct {
	Request          Request `json:"request"`
	ResourceRevision string  `json:"resource_revision"`
	ModelIdentity    string  `json:"model_identity"`
}

func TestProcessorResumeRebuildsFromFrozenDiskSnapshot(t *testing.T) {
	for _, test := range []struct {
		name    string
		wantHit bool
		mutate  func(*testing.T, *processorResumeSnapshot)
	}{
		{name: "same_identity", wantHit: true},
		{name: "input_content", mutate: func(t *testing.T, snapshot *processorResumeSnapshot) {
			t.Helper()
			if err := os.WriteFile(snapshot.Request.Plan.Segments[0].SourcePath, []byte("CHANGED"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "subtitle_config", mutate: func(_ *testing.T, snapshot *processorResumeSnapshot) {
			snapshot.Request.Config.Detection.SceneThreshold += 0.05
		}},
		{name: "inpaint_model", mutate: func(_ *testing.T, snapshot *processorResumeSnapshot) {
			snapshot.Request.Config.Detection.InpaintMode = "lama"
		}},
		{name: "ocr_model", mutate: func(_ *testing.T, snapshot *processorResumeSnapshot) {
			snapshot.Request.Config.Detection.OCRModel = "PP_OCRv5_MOBILE"
		}},
		{name: "model_identity", mutate: func(_ *testing.T, snapshot *processorResumeSnapshot) {
			snapshot.ModelIdentity = "binding-b/component-b"
		}},
		{name: "resource_identity", mutate: func(_ *testing.T, snapshot *processorResumeSnapshot) {
			snapshot.ResourceRevision = "test-assets-v2"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture, req, _, _, _, _ := testProcessor(t, ModeRemaster)
			req.Config.Text.Rewrite = true
			root := req.WorkDir
			cacheRoot := filepath.Join(root, "cache")
			manifestPath, fontsDir := fixture.FontSourceManifest, fixture.FontsDir
			baseline := processorResumeSnapshot{Request: req, ResourceRevision: fixture.ResourceRevision, ModelIdentity: "binding-a/component-a"}
			writeSnapshot := func(path string, snapshot processorResumeSnapshot) {
				t.Helper()
				raw, err := json.Marshal(snapshot)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			run := func(path string) (*Prepared, *identifiedCleaner, processorResumeSnapshot) {
				t.Helper()
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var snapshot processorResumeSnapshot
				if err := json.Unmarshal(raw, &snapshot); err != nil {
					t.Fatal(err)
				}
				cache, err := NewCache(cacheRoot)
				if err != nil {
					t.Fatal(err)
				}
				cleaner := &identifiedCleaner{identity: "binding-a/component-a"}
				processor := &Processor{
					Cache: cache, Cleaner: cleaner, Cues: &fakeCues{},
					Rewriter:           &identifiedRewriter{identity: snapshot.ModelIdentity},
					FontSourceManifest: manifestPath, FontsDir: fontsDir,
					ResourceRevision: snapshot.ResourceRevision, BurnRunner: processorRunner{duration: 4},
				}
				prepared, err := processor.Prepare(context.Background(), snapshot.Request)
				if err != nil {
					t.Fatal(err)
				}
				if prepared.Request.Config != snapshot.Request.Config {
					t.Fatalf("冻结字幕配置没有完整恢复: got=%+v want=%+v", prepared.Request.Config, snapshot.Request.Config)
				}
				return prepared, cleaner, snapshot
			}

			baselinePath := filepath.Join(root, "frozen.json")
			writeSnapshot(baselinePath, baseline)
			first, firstCleaner, _ := run(baselinePath)
			if len(first.Sources) != 1 || len(first.Reports) != 1 || first.Sources[0].CacheHit || firstCleaner.calls.Load() != 1 {
				t.Fatalf("首次计算没有提交预期磁盘产物: sources=%+v reports=%+v calls=%d", first.Sources, first.Reports, firstCleaner.calls.Load())
			}
			if info, err := os.Stat(first.Sources[0].Path); err != nil || info.Size() == 0 {
				t.Fatalf("清理缓存没有持久化到磁盘: %v", err)
			}

			raw, err := os.ReadFile(baselinePath)
			if err != nil {
				t.Fatal(err)
			}
			var changedSnapshot processorResumeSnapshot
			if err := json.Unmarshal(raw, &changedSnapshot); err != nil {
				t.Fatal(err)
			}
			if test.mutate != nil {
				test.mutate(t, &changedSnapshot)
			}
			changedPath := filepath.Join(root, "frozen-next.json")
			writeSnapshot(changedPath, changedSnapshot)
			second, secondCleaner, restored := run(changedPath)
			if len(second.Sources) != 1 || len(second.Reports) != 1 {
				t.Fatalf("重建结果缺少来源或清理报告: %+v", second)
			}
			if second.Sources[0].CacheHit != test.wantHit {
				t.Fatalf("跨实例缓存命中=%t want=%t", second.Sources[0].CacheHit, test.wantHit)
			}
			wantCalls := int32(1)
			if test.wantHit {
				wantCalls = 0
				if second.Sources[0].CacheKey != first.Sources[0].CacheKey || second.Reports[0].Frames != first.Reports[0].Frames ||
					second.Reports[0].TextFrames != first.Reports[0].TextFrames || second.Reports[0].ResidueFrames != first.Reports[0].ResidueFrames {
					t.Fatalf("相同身份没有复用磁盘缓存及清理报告: first=%+v second=%+v", first, second)
				}
			} else if second.Sources[0].CacheKey == first.Sources[0].CacheKey {
				t.Fatalf("身份变化后缓存键未改变: %s", second.Sources[0].CacheKey)
			}
			if secondCleaner.calls.Load() != wantCalls {
				t.Fatalf("重建后的真实清理调用=%d want=%d", secondCleaner.calls.Load(), wantCalls)
			}
			if restored.ModelIdentity != changedSnapshot.ModelIdentity || restored.ResourceRevision != changedSnapshot.ResourceRevision {
				t.Fatalf("模型或资源身份没有从冻结快照恢复: got=%+v want=%+v", restored, changedSnapshot)
			}
		})
	}
}

func TestProcessorRemoveMakesZeroTextCalls(t *testing.T) {
	processor, req, composed, cleaner, provider, rewriter := testProcessor(t, ModeRemove)
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	result, err := processor.Finish(context.Background(), prepared, composed, filepath.Join(t.TempDir(), "out.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if result.SRTPath != "" || result.ASSPath != "" {
		t.Fatalf("remove 不应生成文本产物: %+v", result)
	}
	for _, path := range []string{result.VideoPath, result.ReportPath} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Fatalf("remove 产物缺失 %s: %v", path, err)
		}
	}
	data, err := os.ReadFile(result.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Mode != ModeRemove || len(report.Cleaning) != 1 || report.Cleaning[0].ResidueFrames != 1 {
		t.Fatalf("remove 清理证据缺失: %+v", report)
	}
	if cleaner.calls.Load() != 1 || provider.calls.Load() != 0 || rewriter.calls.Load() != 0 {
		t.Fatal("remove 模式发生文本或模型调用")
	}
}

func TestProcessorRewriteFailurePublishesNothing(t *testing.T) {
	processor, req, composed, _, _, rewriter := testProcessor(t, ModeRemaster)
	req.Config.Text.Rewrite = true
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "final.mp4")
	_, err = processor.Finish(context.Background(), prepared, composed, output)
	if err == nil {
		t.Fatal("微改失败被静默忽略")
	}
	var stageErr *StageError
	if !errors.As(err, &stageErr) || stageErr.Code != "subtitle_text_failed" || stageErr.StageID != StageText {
		t.Fatalf("文本错误缺少稳定阶段诊断: %v", err)
	}
	if rewriter.calls.Load() != 1 {
		t.Fatal("未走中心微改适配器")
	}
	for _, path := range []string{output, strings.TrimSuffix(output, ".mp4") + ".srt", strings.TrimSuffix(output, ".mp4") + ".ass"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("失败后发布产物 %s", path)
		}
	}
}

func TestProcessorLocalRewriteInvalidHasStableSafeError(t *testing.T) {
	processor, req, composed, _, _, _ := testProcessor(t, ModeRemaster)
	const source = "绝密台词有 120034 个代币"
	const rewritten = "泄露台词有 990099 个代币"
	req.Config.Text.Rewrite = true
	req.SourceCues[0].SourceText = source
	req.SourceCues[0].FinalText = source
	processor.Rewriter = rewriterFunc(func([]subtitlecue.Cue) ([]string, error) {
		return []string{rewritten}, nil
	})
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_, err = processor.Finish(context.Background(), prepared, composed, filepath.Join(t.TempDir(), "final.mp4"))
	var stageErr *StageError
	if !errors.As(err, &stageErr) || stageErr.Code != "subtitle_rewrite_invalid" || stageErr.StageID != StageText {
		t.Fatalf("本地微改校验错误码不稳定: %v", err)
	}
	if !errors.Is(err, subtitletext.ErrRewriteInvalid) {
		t.Fatalf("本地校验哨兵丢失: %v", err)
	}
	data, marshalErr := json.Marshal(err)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	for _, output := range []string{err.Error(), string(data)} {
		if strings.Contains(output, source) || strings.Contains(output, rewritten) ||
			strings.Contains(output, "120034") || strings.Contains(output, "990099") {
			t.Fatalf("微改诊断泄露台词或保护字段: %s", output)
		}
	}
}

func TestProcessorFinishFontFailureIsNotGenericRenderFailure(t *testing.T) {
	processor, req, composed, _, _, _ := testProcessor(t, ModeRemaster)
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(processor.FontsDir, "font.ttc")); err != nil {
		t.Fatal(err)
	}
	_, err = processor.Finish(context.Background(), prepared, composed, filepath.Join(t.TempDir(), "final.mp4"))
	var stageErr *StageError
	if !errors.As(err, &stageErr) || stageErr.Code != "subtitle_font_unavailable" || stageErr.StageID != StageRender {
		t.Fatalf("字体不可用被错误兜底: %v", err)
	}
}

func TestProcessorMissingLibASSHasStableDependencyError(t *testing.T) {
	processor, req, composed, _, _, _ := testProcessor(t, ModeRemaster)
	processor.BurnRunner = missingLibASSRunner{processorRunner{duration: 4}}
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_, err = processor.Finish(context.Background(), prepared, composed, filepath.Join(t.TempDir(), "final.mp4"))
	var stageErr *StageError
	if !errors.As(err, &stageErr) || stageErr.Code != "subtitle_dependency_missing" || stageErr.StageID != StageRender {
		t.Fatalf("libass 依赖缺失被错误兜底: %v", err)
	}
	if !errors.Is(err, subtitlerender.ErrDependencyMissing) {
		t.Fatalf("依赖缺失哨兵丢失: %v", err)
	}
}

func TestProcessorPublicationConflictRollsBack(t *testing.T) {
	processor, req, composed, _, _, _ := testProcessor(t, ModeRemaster)
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "final.mp4")
	ass := strings.TrimSuffix(output, ".mp4") + ".ass"
	if err := os.WriteFile(ass, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := processor.Finish(context.Background(), prepared, composed, output); err == nil {
		t.Fatal("产物冲突未失败")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("冲突后视频未回滚")
	}
	data, _ := os.ReadFile(ass)
	if string(data) != "existing" {
		t.Fatal("已有产物被覆盖")
	}
}

func TestPublicationMidFailureRollsBackAndPreservesOldGroup(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, "stage")
	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	newItems := make([]publication, 4)
	oldPaths := make([]string, 4)
	oldBytes := make([][]byte, 4)
	for i, ext := range []string{".mp4", ".srt", ".ass", ".subtitle-report.json"} {
		from := filepath.Join(stage, "new"+ext)
		if err := os.WriteFile(from, []byte("new-"+ext), 0o600); err != nil {
			t.Fatal(err)
		}
		newItems[i] = publication{from: from, to: filepath.Join(dir, "new"+ext), required: true}
		oldPaths[i] = filepath.Join(dir, "old"+ext)
		oldBytes[i] = []byte("old-" + ext)
		if err := os.WriteFile(oldPaths[i], oldBytes[i], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	injected := errors.New("injected third link failure")
	calls := 0
	err := publishAllWithLink(newItems, func(from, to string) error {
		calls++
		if calls == 3 {
			return injected
		}
		return os.Link(from, to)
	})
	if !errors.Is(err, injected) || calls != 3 {
		t.Fatalf("未进入第三次发布故障: calls=%d err=%v", calls, err)
	}
	for _, item := range newItems {
		if _, err := os.Lstat(item.to); !os.IsNotExist(err) {
			t.Fatalf("中途失败后残留新产物 %s", item.to)
		}
	}
	for i, path := range oldPaths {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != string(oldBytes[i]) {
			t.Fatalf("旧整组产物被改写 %s: %q %v", path, data, err)
		}
	}
}

type structuredProgressCleaner struct{ calls atomic.Int32 }

func (f *structuredProgressCleaner) Remove(_ context.Context, req CleanRequest, _ CleanOptions, _ func(float64)) (CleanReport, error) {
	return CleanReport{}, os.WriteFile(req.Output, []byte("clean"), 0o600)
}

func (f *structuredProgressCleaner) RemoveStructured(_ context.Context, req CleanRequest, _ CleanOptions, progress func(Progress)) (CleanReport, error) {
	f.calls.Add(1)
	progress(Progress{StageID: StageDetect, Stage: "detect", Pct: .5, FramesDone: 5, FramesTotal: 10})
	progress(Progress{StageID: StageRepair, Stage: "events", Pct: 1, EventsDone: 2, EventsTotal: 2})
	return CleanReport{Frames: 10, TextFrames: 5, Events: 2}, os.WriteFile(req.Output, []byte("clean"), 0o600)
}

func TestProcessorEmitsStructuredStagesAndRealCounters(t *testing.T) {
	processor, req, composed, _, _, _ := testProcessor(t, ModeRemaster)
	cleaner := &structuredProgressCleaner{}
	processor.Cleaner = cleaner
	var updates []Progress
	ctx := WithProgress(context.Background(), func(update Progress) { updates = append(updates, update) })
	prepared, err := processor.Prepare(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := processor.Finish(ctx, prepared, composed, filepath.Join(t.TempDir(), "out.mp4")); err != nil {
		t.Fatal(err)
	}
	if len(updates) < 10 {
		t.Fatalf("阶段进度不足: %+v", updates)
	}
	if updates[0].StageID != StageDetect || updates[0].FramesDone != 5 || updates[0].FramesTotal != 10 || updates[0].Pct != .075 || updates[0].StagePct != .5 {
		t.Fatalf("检测帧进度被压缩或错配: %+v", updates[0])
	}
	if updates[1].StageID != StageRepair || updates[1].EventsDone != 2 || updates[1].EventsTotal != 2 {
		t.Fatalf("修复事件进度丢失: %+v", updates[1])
	}
	seen := make(map[string]bool)
	pseudoRender, verified := false, false
	firstStage := -1
	for index, update := range updates {
		seen[update.StageID] = true
		stage, ok := StageIndex(update.StageID)
		if !ok || stage < firstStage {
			t.Fatalf("阶段顺序回退: %+v", updates)
		}
		if stage > firstStage {
			firstStage = stage
		}
		if index < len(updates)-1 && update.Pct >= 1 {
			t.Fatalf("发布完成前出现总 100%%: %+v", updates)
		}
		if update.StageID == StageRender && update.Stage == "libass" && update.Pct == -1 {
			pseudoRender = true
		}
		if update.StageID == StageVerify && update.Pct == 1 {
			verified = true
		}
	}
	for _, stage := range []string{StageTranscribe, StageText, StageRender, StageVerify} {
		if !seen[stage] {
			t.Errorf("缺少阶段 %s: %+v", stage, updates)
		}
	}
	if !pseudoRender || !verified {
		t.Fatalf("烧录伪进度或输出复检完成信号缺失: %+v", updates)
	}
}

func TestProcessorMultiSegmentAndVersionProgressAggregation(t *testing.T) {
	processor, req, composed, _, _, _ := testProcessor(t, ModeRemaster)
	cleaner := &structuredProgressCleaner{}
	processor.Cleaner = cleaner
	req.Plan.Segments = []subtitlecue.SourceSegment{
		{SourcePath: req.Plan.Segments[0].SourcePath, SourceStart: 0, SourceEnd: 2, OutputStart: 0, OutputEnd: 2, Speed: 1, FPS: 25},
		{SourcePath: req.Plan.Segments[0].SourcePath, SourceStart: 2, SourceEnd: 4, OutputStart: 2, OutputEnd: 4, Speed: 1, FPS: 25},
	}
	for _, versionID := range []string{"1", "2"} {
		req.VersionID, req.Plan.VersionID = versionID, versionID
		var updates []Progress
		ctx := WithProgress(context.Background(), func(update Progress) { updates = append(updates, update) })
		prepared, err := processor.Prepare(ctx, req)
		if err != nil {
			t.Fatalf("version %s Prepare: %v", versionID, err)
		}
		if len(updates) != 4 {
			t.Fatalf("version %s cleaning updates=%+v, want two stages for each of two segments", versionID, updates)
		}
		want := []float64{.0375, .225, .2625, .45}
		if versionID == "2" {
			want = []float64{.075, .225, .30, .45}
		}
		for i, update := range updates {
			if update.Pct < want[i]-1e-9 || update.Pct > want[i]+1e-9 ||
				update.SegmentIndex != i/2 || update.SegmentCount != 2 {
				t.Errorf("version %s cleaning update %d=%+v, want pct=%v", versionID, i, update, want[i])
			}
			if versionID == "2" && !update.CacheHit {
				t.Errorf("version 2 cleaning update %d did not preserve cache identity: %+v", i, update)
			}
		}
		if _, err := processor.Finish(ctx, prepared, composed, filepath.Join(t.TempDir(), "out.mp4")); err != nil {
			t.Fatalf("version %s Finish: %v", versionID, err)
		}
		seen := make(map[string]bool)
		last, pseudo, transcribeCues, textCues, layoutCues := 0.0, 0, false, false, false
		for i, update := range updates {
			seen[update.StageID] = true
			if update.Pct == -1 {
				pseudo++
				continue
			}
			if update.Pct < last-1e-9 {
				t.Fatalf("version %s total progress regressed at %d: %+v", versionID, i, updates)
			}
			last = update.Pct
			if i < len(updates)-1 && update.Pct >= 1 {
				t.Fatalf("version %s reached 100%% before final publication: %+v", versionID, updates)
			}
			if update.StageID == StageTranscribe && update.CuesDone == 1 && update.CuesTotal == 1 {
				transcribeCues = true
			}
			if update.StageID == StageText && update.CuesDone == 1 && update.CuesTotal == 1 {
				textCues = true
			}
			if update.StageID == StageRender && update.Stage == "layout" && update.CuesDone == 1 && update.CuesTotal == 1 {
				layoutCues = true
			}
		}
		for _, stage := range StageOrder() {
			if !seen[stage] {
				t.Errorf("version %s missing stage %s: %+v", versionID, stage, updates)
			}
		}
		if last != 1 || pseudo == 0 || !transcribeCues || !textCues || !layoutCues {
			t.Fatalf("version %s incomplete aggregate last=%v pseudo=%d transcribe=%v text=%v layout=%v", versionID, last, pseudo, transcribeCues, textCues, layoutCues)
		}
	}
	if calls := cleaner.calls.Load(); calls != 2 {
		t.Fatalf("two versions recomputed shared segments: calls=%d, want 2", calls)
	}
}

func TestCoreCleanerRealFFmpegStructuredProgress(t *testing.T) {
	binDir := os.Getenv("FENGSHEN_TEST_FFMPEG_DIR")
	if binDir == "" {
		t.Skip("set FENGSHEN_TEST_FFMPEG_DIR to run real CoreCleaner progress")
	}
	ffmpeg, ffprobe := filepath.Join(binDir, "ffmpeg.exe"), filepath.Join(binDir, "ffprobe.exe")
	for _, path := range []string{ffmpeg, ffprobe} {
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("required real media binary %s: %v", path, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	input := filepath.Join(dir, "input.mp4")
	var filters strings.Builder
	for i := 0; i < 5; i++ {
		x := 50 + i*13
		fmt.Fprintf(&filters, "drawbox=x=%d:y=77:w=12:h=18:color=black:t=fill,", x-2)
		fmt.Fprintf(&filters, "drawbox=x=%d:y=79:w=2:h=14:color=white:t=fill,", x)
		fmt.Fprintf(&filters, "drawbox=x=%d:y=79:w=2:h=14:color=white:t=fill,", x+6)
		fmt.Fprintf(&filters, "drawbox=x=%d:y=85:w=8:h=2:color=white:t=fill", x)
		if i < 4 {
			filters.WriteByte(',')
		}
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x120:rate=10:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=44100:duration=2",
		"-vf", filters.String(), "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast",
		"-c:a", "aac", "-shortest", input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate real subtitle fixture: %v: %s", err, output)
	}
	cleaner := CoreCleaner{FFmpeg: ffmpeg, FFprobe: ffprobe}
	var updates []Progress
	report, err := cleaner.RemoveStructured(ctx, CleanRequest{
		Input: input, Output: filepath.Join(dir, "clean.mp4"), SourceStart: .3, SourceEnd: 1.7,
		ContextStart: .05, ContextEnd: 1.95, WorkDir: dir,
	}, CleanOptions{BandStart: .58, SceneThreshold: .35, CloseGap: 2, EdgePad: 1, CRF: 23, Verify: true}, func(update Progress) {
		updates = append(updates, update)
	})
	if err != nil {
		t.Fatalf("real CoreCleaner: %v", err)
	}
	if report.Events == 0 || report.RepairedFrames == 0 || report.Frames == 0 || report.TextFrames == 0 {
		t.Fatalf("real fixture did not execute detection and repair: %+v", report)
	}
	var detectFinal, repairFinal, complete *Progress
	for i := range updates {
		update := &updates[i]
		if update.Pct < 0 || update.Pct > 1 || update.StagePct != update.Pct {
			t.Errorf("normalized structured percentage update %d=%+v", i, update)
		}
		switch update.Stage {
		case "detect":
			if update.StageID != StageDetect {
				t.Errorf("detect stage ID=%q", update.StageID)
			}
			detectFinal = update
		case "repair":
			if update.StageID != StageRepair {
				t.Errorf("repair stage ID=%q", update.StageID)
			}
			repairFinal = update
		case "complete":
			complete = update
		}
	}
	if detectFinal == nil || detectFinal.FramesDone != report.Frames || detectFinal.FramesTotal != report.Frames || detectFinal.Pct != 1 {
		t.Fatalf("real detection counters=%+v report=%+v", detectFinal, report)
	}
	if repairFinal == nil || repairFinal.FramesDone != report.Frames || repairFinal.FramesTotal != report.Frames ||
		repairFinal.EventsDone != report.Events || repairFinal.EventsTotal != report.Events || repairFinal.Pct != 1 {
		t.Fatalf("real repair counters=%+v report=%+v", repairFinal, report)
	}
	if complete == nil || complete.FramesDone != report.Frames || complete.EventsDone != report.Events || complete.EventsTotal != report.Events {
		t.Fatalf("real completion counters=%+v report=%+v", complete, report)
	}
}

func TestProcessorOffHasNoSideEffects(t *testing.T) {
	processor, req, _, cleaner, provider, rewriter := testProcessor(t, ModeOff)
	prepared, err := processor.Prepare(context.Background(), req)
	if err != nil || len(prepared.Sources) != 0 {
		t.Fatalf("off 快路径错误: %v", err)
	}
	if cleaner.calls.Load() != 0 || provider.calls.Load() != 0 || rewriter.calls.Load() != 0 {
		t.Fatal("off 模式触发工作")
	}
}

func TestSubtitleStageOrderContract(t *testing.T) {
	want := "subtitle_detect,subtitle_repair,subtitle_transcribe,subtitle_text,subtitle_render,subtitle_verify"
	if got := strings.Join(StageOrder(), ","); got != want {
		t.Fatalf("阶段顺序=%s want=%s", got, want)
	}
	for index, stage := range StageOrder() {
		if got, ok := StageIndex(stage); !ok || got != index {
			t.Fatalf("StageIndex(%s)=%d,%v", stage, got, ok)
		}
	}
}

type identifiedRewriter struct {
	identity      string
	identityCalls atomic.Int32
}

func (r *identifiedRewriter) SubtitleResourceIdentity() string {
	r.identityCalls.Add(1)
	return r.identity
}

func (r *identifiedRewriter) Rewrite(_ context.Context, cues []subtitlecue.Cue) ([]string, error) {
	result := make([]string, len(cues))
	for i := range cues {
		result[i] = cues[i].FinalText
	}
	return result, nil
}

func TestProcessorResourceIdentityInvalidatesCacheWithoutOffModelCalls(t *testing.T) {
	processor, req, _, cleaner, _, _ := testProcessor(t, ModeRemaster)
	identity := &identifiedRewriter{identity: "binding-a/component-a"}
	processor.Rewriter = identity
	req.Config.Text.Rewrite = true
	first, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if cleaner.calls.Load() != 1 || !second.Sources[0].CacheHit || first.Sources[0].CacheKey != second.Sources[0].CacheKey {
		t.Fatalf("同身份未命中: first=%+v second=%+v calls=%d", first.Sources[0], second.Sources[0], cleaner.calls.Load())
	}
	identity.identity = "binding-b/component-a"
	changed, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if cleaner.calls.Load() != 2 || changed.Sources[0].CacheHit || changed.Sources[0].CacheKey == first.Sources[0].CacheKey {
		t.Fatalf("模型身份变化未失效: %+v calls=%d", changed.Sources[0], cleaner.calls.Load())
	}
	manifest := `{"fonts":[{"id":"font.ttc","file":"font.ttc"},{"id":"other.ttc","file":"font.ttc"}]}`
	if err := os.WriteFile(processor.FontSourceManifest, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	req.Config.Style.FontFile = "other.ttc"
	fontChanged, err := processor.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if cleaner.calls.Load() != 3 || fontChanged.Sources[0].CacheKey == changed.Sources[0].CacheKey {
		t.Fatalf("字体身份变化未失效: %+v calls=%d", fontChanged.Sources[0], cleaner.calls.Load())
	}
	before := identity.identityCalls.Load()
	req.Config.Mode = ModeRemove
	if _, err := processor.Prepare(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	req.Config.Mode = ModeOff
	if _, err := processor.Prepare(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if identity.identityCalls.Load() != before {
		t.Fatal("remove/off 读取了模型资源身份")
	}
}

func TestStageErrorRedactsJSONCredentialsWithoutManglingOrdinaryText(t *testing.T) {
	input := `{"token":"json-token","secret":"json-secret","password":"json password","key":"json-key","cardkey":"card-value","development.key":"dev-value","TOKEN":"escaped-\"-value","api_key":314159,"normal":"keep"}`
	err := withStage("subtitle_text_failed", StageText, errors.New(input))
	data, marshalErr := json.Marshal(err)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	for _, output := range []string{err.Error(), string(data)} {
		for _, secret := range []string{"json-token", "json-secret", "json password", "json-key", "card-value", "dev-value", `escaped-\"-value`, "314159"} {
			if strings.Contains(output, secret) {
				t.Fatalf("JSON 诊断泄露凭据 %q: %s", secret, output)
			}
		}
		if !strings.Contains(output, `"normal":"keep"`) && !strings.Contains(output, `\"normal\":\"keep\"`) {
			t.Fatalf("JSON 脱敏误删普通字段: %s", output)
		}
	}

	ordinary := `{"monkey":"banana","keyboard":"plain","tokenized":"keep","development.keynote":"unchanged","message":"the token is not assigned"} monkey=banana passwordless=plain`
	if got := sanitizedStageMessage(errors.New(ordinary)); got != ordinary {
		t.Fatalf("普通文本被误脱敏:\ngot  %s\nwant %s", got, ordinary)
	}
}

func TestStageErrorStableCodeStageAndExactSafeSerialization(t *testing.T) {
	inner := &StageError{Code: "subtitle_text_failed", StageID: StageText, Err: errors.New(`中心改写失败: {"access_token":"top-secret","normal":"保留"} api_key=another-secret`)}
	wrapped := withStage("subtitle_render_failed", StageRender, inner)
	if wrapped != inner {
		t.Fatalf("outer stage replaced stable inner diagnosis: %T %v", wrapped, wrapped)
	}
	data, err := json.Marshal(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 3 || payload["code"] != "subtitle_text_failed" || payload["stageId"] != StageText {
		t.Fatalf("unstable structured stage error: %s", data)
	}
	message, ok := payload["message"].(string)
	if !ok || !strings.Contains(message, "中心改写失败") || !strings.Contains(message, `"normal":"保留"`) {
		t.Fatalf("diagnostic message lost safe context: %s", data)
	}
	for _, output := range []string{wrapped.Error(), string(data)} {
		if strings.Contains(output, "top-secret") || strings.Contains(output, "another-secret") {
			t.Fatalf("structured stage error leaked credentials: %s", output)
		}
	}
}

func TestStageErrorSerializationRedactsCredentials(t *testing.T) {
	err := withStage("subtitle_text_failed", StageText, errors.New("token=abc123 key=plain-key authorization: key456 Bearer secret-value"))
	if strings.Contains(err.Error(), "abc123") || strings.Contains(err.Error(), "plain-key") || strings.Contains(err.Error(), "key456") || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("错误字符串泄露凭据: %s", err)
	}
	data, marshalErr := json.Marshal(err)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if strings.Contains(string(data), "abc123") || strings.Contains(string(data), "plain-key") || strings.Contains(string(data), "key456") || strings.Contains(string(data), "secret-value") ||
		!strings.Contains(string(data), `"stageId":"subtitle_text"`) {
		t.Fatalf("结构化错误不安全或缺阶段: %s", data)
	}
	var stageErr *StageError
	if !errors.As(err, &stageErr) || stageErr.Code != "subtitle_text_failed" {
		t.Fatalf("稳定错误码丢失: %v", err)
	}
}
