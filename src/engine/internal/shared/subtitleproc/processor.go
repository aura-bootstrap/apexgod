package subtitleproc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitlefont"
	"fengshen-slicer/engine/internal/shared/subtitlerender"
	"fengshen-slicer/engine/internal/shared/subtitletext"
)

type Mode string

const (
	ModeOff      Mode = "off"
	ModeRemove   Mode = "remove"
	ModeRemaster Mode = "remaster"
)

type Config struct {
	Mode      Mode
	Detection DetectionConfig
	Text      TextConfig
	Style     StyleConfig
	Output    OutputConfig
}

type DetectionConfig struct {
	InpaintMode    string  `json:"inpaint_mode"`
	OCRModel       string  `json:"ocr_model"`
	BandStart      float64 `json:"band_start"`
	SceneThreshold float64 `json:"scene_threshold"`
	CloseGap       int     `json:"close_gap"`
	EdgePad        int     `json:"edge_pad"`
	Motion         bool    `json:"motion"`
	Alpha          bool    `json:"alpha"`
	Grain          bool    `json:"grain"`
}

type TextConfig struct {
	Conversion string `json:"conversion"`
	Rewrite    bool   `json:"rewrite"`
}

type StyleConfig struct {
	OverrideFont bool   `json:"override_font"`
	FontFile     string `json:"font_file"`
	FontSize     int    `json:"font_size"`
	// AutoFitFontSize 开启后按画面尺寸自动适配字号（等价 font_size=0），无需手动选择。
	AutoFitFontSize bool `json:"auto_fit_font_size"`
	MaxLines        int  `json:"max_lines"`
	BottomMargin    int  `json:"bottom_margin"`
	Outline         int  `json:"outline"`
	Shadow          int  `json:"shadow"`
}

type OutputConfig struct {
	WriteSRT bool `json:"write_srt"`
	WriteASS bool `json:"write_ass"`
	BurnIn   bool `json:"burn_in"`
	Verify   bool `json:"verify"`
	CRF      int  `json:"crf"`
}

type CleanRequest struct {
	Input        string
	Output       string
	SourceStart  float64
	SourceEnd    float64
	ContextStart float64
	ContextEnd   float64
	WorkDir      string
}

type CleanOptions struct {
	InpaintMode    string
	OCRModel       string
	BandStart      float64
	SceneThreshold float64
	CloseGap       int
	EdgePad        int
	Motion         bool
	Alpha          bool
	Grain          bool
	CRF            int
	Verify         bool
}

type CleanReport struct {
	Frames           int      `json:"frames"`
	TextFrames       int      `json:"text_frames"`
	ResidueFrames    int      `json:"residue_frames"`
	ResidueBoxes     int      `json:"residue_boxes"`
	Events           int      `json:"events,omitempty"`
	RepairedFrames   int      `json:"repaired_frames,omitempty"`
	MeanCoverage     float64  `json:"mean_coverage,omitempty"`
	ResidualRisk     []string `json:"residual_risk,omitempty"`
	AlgorithmVersion string   `json:"algorithm_version,omitempty"`
	Engine           string   `json:"engine,omitempty"`
	OutputDuration   float64  `json:"output_duration,omitempty"`
}

type Cleaner interface {
	Remove(context.Context, CleanRequest, CleanOptions, func(float64)) (CleanReport, error)
}

type CueProvider interface {
	Cues(context.Context, string, subtitlecue.CompositionPlan, string) ([]subtitlecue.Cue, error)
}

type ModelEvidence struct {
	Operation         string `json:"operation"`
	SessionID         string `json:"session_id,omitempty"`
	JobID             string `json:"job_id,omitempty"`
	Receipt           string `json:"receipt,omitempty"`
	BindingRevision   uint64 `json:"binding_revision,omitempty"`
	BindingSHA256     string `json:"binding_sha256,omitempty"`
	ComponentID       string `json:"component_id,omitempty"`
	ComponentVersion  string `json:"component_version,omitempty"`
	ComponentRevision string `json:"component_revision,omitempty"`
	ComponentProtocol string `json:"component_protocol,omitempty"`
}

type evidenceProvider interface {
	Evidence() ModelEvidence
}

type resourceIdentityProvider interface {
	SubtitleResourceIdentity() string
}

type Processor struct {
	Cache              *Cache
	Cleaner            Cleaner
	Cues               CueProvider
	Rewriter           subtitletext.Rewriter
	FontSourceManifest string
	RuntimeManifest    string
	FontsDir           string
	ResourceRevision   string
	BurnRunner         subtitlerender.FFmpegRunner
}

type Request struct {
	VersionID  string
	Plan       subtitlecue.CompositionPlan
	Config     Config
	SourceCues []subtitlecue.Cue
	Width      int
	Height     int
	WorkDir    string
	Reserved   []subtitlefont.ReservedArea
}

type SourceMedia struct {
	PlanIndex   int     `json:"plan_index"`
	InputPath   string  `json:"input_path"`
	Path        string  `json:"path"`
	SourceStart float64 `json:"source_start"`
	SourceEnd   float64 `json:"source_end"`
	CacheKey    string  `json:"cache_key"`
	CacheHit    bool    `json:"cache_hit"`
}

type Prepared struct {
	Request Request
	Sources []SourceMedia
	Reports []CleanReport
}

type CueEvidence struct {
	ID         string             `json:"id"`
	SourceText string             `json:"source_text"`
	FinalText  string             `json:"final_text"`
	Origin     subtitlecue.Origin `json:"origin"`
	Start      float64            `json:"start"`
	End        float64            `json:"end"`
}

type OutputReport struct {
	SHA256           string  `json:"sha256"`
	Bytes            int64   `json:"bytes"`
	BurnIn           bool    `json:"burn_in"`
	VerifyRequested  bool    `json:"verify_requested"`
	Duration         float64 `json:"duration,omitempty"`
	ExpectedDuration float64 `json:"expected_duration,omitempty"`
	DurationVerified bool    `json:"duration_verified"`
}

type Report struct {
	Schema            int             `json:"schema"`
	VersionID         string          `json:"version_id"`
	Mode              Mode            `json:"mode"`
	Conversion        string          `json:"conversion,omitempty"`
	Rewrite           bool            `json:"rewrite"`
	CueCount          int             `json:"cue_count"`
	Sources           []SourceMedia   `json:"sources,omitempty"`
	Cleaning          []CleanReport   `json:"cleaning,omitempty"`
	Cues              []CueEvidence   `json:"cues,omitempty"`
	Models            []ModelEvidence `json:"models,omitempty"`
	FontID            string          `json:"font_id,omitempty"`
	FontFamily        string          `json:"font_family,omitempty"`
	FontSHA256        string          `json:"font_sha256,omitempty"`
	ResourceRevision  string          `json:"resource_revision,omitempty"`
	ComponentRevision string          `json:"component_revision,omitempty"`
	Output            OutputReport    `json:"output"`
	Warnings          []string        `json:"warnings,omitempty"`
}

type Result struct {
	VideoPath  string
	SRTPath    string
	ASSPath    string
	ReportPath string
	Report     Report
}

func resourceIdentity(value any) string {
	if identified, ok := value.(resourceIdentityProvider); ok {
		return identified.SubtitleResourceIdentity()
	}
	return ""
}

func (p *Processor) cleanerRevision() string {
	if versioned, ok := p.Cleaner.(interface{ AlgorithmVersion() string }); ok && versioned.AlgorithmVersion() != "" {
		return versioned.AlgorithmVersion()
	}
	return AlgorithmVersion
}

func (p *Processor) cacheResourceRevision(req Request) (string, error) {
	base := p.ResourceRevision
	if base == "" {
		base = "builtin"
	}
	removeIdentity := ""
	if req.Config.Detection.InpaintMode != "" {
		removeIdentity = resourceIdentity(p.Cleaner)
		if removeIdentity == "" {
			return "", errors.New("subtitle_remove_failed: 字幕中心资源身份缺失")
		}
	}
	if req.Config.Mode != ModeRemaster {
		if removeIdentity == "" {
			return base, nil
		}
		raw, err := json.Marshal(struct {
			Base   string `json:"base"`
			Remove string `json:"remove"`
		}{base, removeIdentity})
		if err != nil {
			return "", err
		}
		digest := sha256.Sum256(raw)
		return "subtitle-resources-v2:" + hex.EncodeToString(digest[:]), nil
	}
	identity := struct {
		Base     string      `json:"base"`
		ASR      string      `json:"asr"`
		Rewrite  string      `json:"rewrite"`
		Remove   *string     `json:"remove,omitempty"`
		Text     TextConfig  `json:"text"`
		Style    StyleConfig `json:"style"`
		FontID   string      `json:"font_id"`
		FontSHA  string      `json:"font_sha256"`
		FontFile string      `json:"font_family"`
	}{Base: base, Text: req.Config.Text, Style: req.Config.Style}
	if removeIdentity != "" {
		identity.Remove = &removeIdentity
	}
	if len(req.SourceCues) == 0 {
		identity.ASR = resourceIdentity(p.Cues)
	}
	if req.Config.Text.Rewrite {
		identity.Rewrite = resourceIdentity(p.Rewriter)
	}
	fontID := req.Config.Style.FontFile
	if fontID == "" || !req.Config.Style.OverrideFont {
		fontID = "SourceHanSansCN-Regular.otf"
	}
	var fontAsset subtitlefont.Asset
	var err error
	if p.FontsDir != "" {
		fontAsset, err = subtitlefont.Resolve(p.FontSourceManifest, p.FontsDir, fontID)
	} else {
		fontAsset, err = subtitlefont.ResolveInstalled(p.RuntimeManifest, p.FontSourceManifest, fontID)
	}
	if err != nil {
		return "", withStage("subtitle_font_unavailable", StageRender, err)
	}
	identity.FontID, identity.FontSHA, identity.FontFile = fontAsset.ID, fontAsset.SHA256, fontAsset.Family
	raw, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "subtitle-resources-v2:" + hex.EncodeToString(digest[:]), nil
}

func (p *Processor) Prepare(ctx context.Context, req Request) (result *Prepared, returnErr error) {
	defer func() { returnErr = withStage("subtitle_clean_failed", StageRepair, returnErr) }()
	if req.Config.Mode == ModeOff || req.Config.Mode == "" {
		return &Prepared{Request: req}, nil
	}
	if req.Config.Mode != ModeRemove && req.Config.Mode != ModeRemaster {
		return nil, fmt.Errorf("未知字幕模式 %q", req.Config.Mode)
	}
	if p == nil || p.Cache == nil || p.Cleaner == nil {
		return nil, errors.New("字幕清理器或缓存未配置")
	}
	if len(req.Plan.Segments) == 0 || req.Plan.Duration <= 0 {
		return nil, errors.New("字幕清理缺少有效成片计划")
	}
	resourceRevision, err := p.cacheResourceRevision(req)
	if err != nil {
		return nil, err
	}
	algorithm := p.cleanerRevision()
	prepared := &Prepared{Request: req, Sources: make([]SourceMedia, len(req.Plan.Segments)), Reports: make([]CleanReport, len(req.Plan.Segments))}
	inputHashes := make(map[string]string)
	for i, segment := range req.Plan.Segments {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		input := segment.SourcePath
		if input == "" {
			return nil, fmt.Errorf("第 %d 段清理源路径为空", i+1)
		}
		inputSHA, hashed := inputHashes[input]
		if !hashed {
			digest, err := p.inputSHA(input)
			if err != nil {
				return nil, err
			}
			inputSHA = digest
			inputHashes[input] = inputSHA
		}
		_, metadata, err := NewCacheKey(CacheKey{
			InputSHA256: inputSHA, SourceStart: segment.SourceStart, SourceEnd: segment.SourceEnd,
			Configuration: struct {
				Detection DetectionConfig `json:"detection"`
				Output    OutputConfig    `json:"output"`
			}{req.Config.Detection, req.Config.Output},
			ResourceRevision: resourceRevision, Algorithm: algorithm,
		})
		if err != nil {
			return nil, err
		}
		source := SourceMedia{PlanIndex: i, InputPath: input, SourceStart: segment.SourceStart, SourceEnd: segment.SourceEnd, CacheKey: metadata.Key}
		path, cached, err := p.Cache.GetOrCompute(ctx, metadata, func(computeCtx context.Context, output string) (CleanReport, error) {
			padding := 0.5
			contextStart := segment.SourceStart - padding
			if contextStart < 0 {
				contextStart = 0
			}
			cleanRequest := CleanRequest{
				Input: input, Output: output, SourceStart: segment.SourceStart, SourceEnd: segment.SourceEnd,
				ContextStart: contextStart, ContextEnd: segment.SourceEnd + padding,
				WorkDir: filepath.Join(req.WorkDir, "subtitle-clean-"+metadata.Key),
			}
			cleanOptions := CleanOptions{
				InpaintMode: req.Config.Detection.InpaintMode, OCRModel: req.Config.Detection.OCRModel,
				BandStart: req.Config.Detection.BandStart, SceneThreshold: req.Config.Detection.SceneThreshold,
				CloseGap: req.Config.Detection.CloseGap, EdgePad: req.Config.Detection.EdgePad,
				Motion: req.Config.Detection.Motion, Alpha: req.Config.Detection.Alpha, Grain: req.Config.Detection.Grain,
				CRF: req.Config.Output.CRF, Verify: req.Config.Output.Verify,
			}
			if structured, ok := p.Cleaner.(interface {
				RemoveStructured(context.Context, CleanRequest, CleanOptions, func(Progress)) (CleanReport, error)
			}); ok {
				return structured.RemoveStructured(computeCtx, cleanRequest, cleanOptions, func(update Progress) {
					cleanProgress(computeCtx, update, i, len(req.Plan.Segments))
				})
			}
			return p.Cleaner.Remove(computeCtx, cleanRequest, cleanOptions, func(pct float64) {
				cleanProgress(computeCtx, Progress{StageID: StageRepair, Pct: pct}, i, len(req.Plan.Segments))
			})
		})
		if err != nil {
			return nil, withStage("subtitle_clean_failed", StageRepair, fmt.Errorf("第 %d 段去字幕失败: %w", i+1, err))
		}
		source.Path = path
		source.CacheHit = cached.cacheHit
		if cached.cacheHit {
			for _, stage := range []string{StageDetect, StageRepair} {
				cleanProgress(ctx, Progress{StageID: stage, Pct: 1, CacheHit: true}, i, len(req.Plan.Segments))
			}
		}
		prepared.Sources[i] = source
		if cached.Cleaning != nil {
			prepared.Reports[i] = *cached.Cleaning
		}
	}
	return prepared, nil
}

func (p *Processor) inputSHA(path string) (string, error) {
	// A path is not a content identity: resumed tasks and tests can replace a
	// source in place while preserving its name, size or coarse mtime. Always
	// hash the bytes used for this preparation instead of reusing a path cache.
	digest, err := FileSHA256(path)
	if err != nil {
		return "", fmt.Errorf("读取清理源摘要失败: %w", err)
	}
	return digest, nil
}

func (p *Processor) Finish(ctx context.Context, prepared *Prepared, composedPath, outputVideo string) (returnResult Result, returnErr error) {
	defer func() { returnErr = withStage("subtitle_render_failed", StageRender, returnErr) }()
	if prepared == nil {
		return Result{}, errors.New("字幕处理上下文为空")
	}
	req := prepared.Request
	if req.Config.Mode == ModeOff || req.Config.Mode == "" {
		return Result{VideoPath: composedPath, Report: Report{Schema: 1, VersionID: req.VersionID, Mode: req.Config.Mode}}, nil
	}
	if req.Config.Mode == ModeRemove {
		return p.finishRemove(ctx, prepared, composedPath, outputVideo)
	}
	if req.Config.Mode != ModeRemaster {
		return Result{}, fmt.Errorf("未知字幕模式 %q", req.Config.Mode)
	}
	if p == nil {
		return Result{}, errors.New("字幕烧录器未配置")
	}
	if p.BurnRunner == nil && req.Config.Output.BurnIn {
		return Result{}, withStage("subtitle_dependency_missing", StageRender, errors.New("字幕烧录器未配置"))
	}
	sourceCues := append([]subtitlecue.Cue(nil), req.SourceCues...)
	mapped := make([]subtitlecue.Cue, 0)
	if len(sourceCues) == 0 {
		ReportProgress(ctx, Progress{StageID: StageTranscribe, Stage: "center_asr", Pct: -1})
		if p.Cues == nil {
			return Result{}, errors.New("重做字幕缺少 sidecar、转写或中心补转写来源")
		}
		var err error
		mapped, err = p.Cues.Cues(ctx, req.Plan.Segments[0].SourcePath, req.Plan, composedPath)
		if err != nil {
			return Result{}, withStage("subtitle_transcribe_failed", StageTranscribe, fmt.Errorf("获取台词失败: %w", err))
		}
	} else {
		var err error
		mapped, err = subtitlecue.MapPlan(sourceCues, req.Plan)
		if err != nil {
			return Result{}, withStage("subtitle_timeline_invalid", StageTranscribe, err)
		}
	}
	ReportProgress(ctx, Progress{StageID: StageTranscribe, Pct: 1, CuesDone: len(mapped), CuesTotal: len(mapped), CacheHit: len(req.SourceCues) > 0})
	if len(mapped) == 0 {
		return Result{}, withStage("subtitle_no_speech", StageTranscribe, errors.New("成片时间轴内没有可生成字幕的台词"))
	}
	ReportProgress(ctx, Progress{StageID: StageText, Pct: 0, CuesTotal: len(mapped)})
	processed, err := subtitletext.Process(ctx, mapped, req.Config.Text.Rewrite, subtitletext.Conversion(req.Config.Text.Conversion), p.Rewriter)
	if err != nil {
		code := "subtitle_text_failed"
		if req.Config.Text.Rewrite && errors.Is(err, subtitletext.ErrRewriteInvalid) {
			code = "subtitle_rewrite_invalid"
		}
		return Result{}, withStage(code, StageText, err)
	}
	ReportProgress(ctx, Progress{StageID: StageText, Pct: 1, CuesDone: len(processed), CuesTotal: len(processed)})
	fontID := req.Config.Style.FontFile
	if fontID == "" || !req.Config.Style.OverrideFont {
		fontID = "SourceHanSansCN-Regular.otf"
	}
	var fontAsset subtitlefont.Asset
	if p.FontsDir != "" {
		fontAsset, err = subtitlefont.Resolve(p.FontSourceManifest, p.FontsDir, fontID)
	} else {
		fontAsset, err = subtitlefont.ResolveInstalled(p.RuntimeManifest, p.FontSourceManifest, fontID)
	}
	if err != nil {
		return Result{}, withStage("subtitle_font_unavailable", StageRender, err)
	}
	texts := make([]string, len(processed))
	effectiveBottomMargin := req.Config.Style.BottomMargin
	style := subtitlefont.Style{
		FontID: fontID, FontSize: req.Config.Style.FontSize, MaxLines: req.Config.Style.MaxLines,
		BottomMargin: req.Config.Style.BottomMargin, Outline: req.Config.Style.Outline, Shadow: req.Config.Style.Shadow,
	}
	if req.Config.Style.AutoFitFontSize {
		style.FontSize = 0
	}
	ReportProgress(ctx, Progress{StageID: StageRender, Stage: "layout", Pct: 0, CuesTotal: len(processed)})
	for i, cue := range processed {
		layout, err := subtitlefont.LayoutSubtitle(fontAsset, cue.FinalText, req.Width, req.Height, style, req.Reserved)
		if err != nil {
			return Result{}, fmt.Errorf("cue %q 排版失败: %w", cue.ID, err)
		}
		processed[i].FinalText = strings.Join(layout.Lines, "\n")
		texts[i] = processed[i].FinalText
		effectiveBottomMargin = req.Height - layout.Bottom
		ReportProgress(ctx, Progress{StageID: StageRender, Stage: "layout", Pct: float64(i+1) / float64(len(processed)), CuesDone: i + 1, CuesTotal: len(processed)})
	}
	if err := subtitlefont.RequireGlyphs(fontAsset, texts); err != nil {
		return Result{}, withStage("subtitle_font_unavailable", StageRender, err)
	}
	// Stage beside the final group so hard-link publication never crosses
	// volumes when a task work directory and output directory differ.
	if err := os.MkdirAll(filepath.Dir(outputVideo), 0o700); err != nil {
		return Result{}, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(outputVideo), ".subtitle-publish-*")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	base := strings.TrimSuffix(filepath.Base(outputVideo), filepath.Ext(outputVideo))
	stageASS := filepath.Join(stage, base+".ass")
	cueStyle := subtitlecue.Style{
		OverrideFont: req.Config.Style.OverrideFont, FontFile: fontAsset.Family, Bold: fontAsset.Bold,
		FontSize: style.EffectiveSize(req.Width, req.Height), MaxLines: style.MaxLines,
		BottomMargin: effectiveBottomMargin, Outline: style.Outline, Shadow: style.Shadow,
		PlayResX: req.Width, PlayResY: req.Height,
	}
	if err := subtitlecue.WriteASS(stageASS, processed, cueStyle); err != nil {
		return Result{}, err
	}
	result := Result{Report: Report{
		Schema: 1, VersionID: req.VersionID, Mode: req.Config.Mode,
		Conversion: req.Config.Text.Conversion, Rewrite: req.Config.Text.Rewrite,
		Sources: prepared.Sources, Cleaning: prepared.Reports, FontID: fontAsset.ID, FontFamily: fontAsset.Family,
		FontSHA256: fontAsset.SHA256, ResourceRevision: p.ResourceRevision, ComponentRevision: p.cleanerRevision(),
	}}
	for _, cue := range processed {
		result.Report.Cues = append(result.Report.Cues, CueEvidence{ID: cue.ID, SourceText: cue.SourceText, FinalText: cue.FinalText, Origin: cue.Origin, Start: cue.Start, End: cue.End})
	}
	if provider, ok := p.Cues.(evidenceProvider); ok && len(req.SourceCues) == 0 {
		if evidence := provider.Evidence(); evidence.Operation != "" {
			result.Report.Models = append(result.Report.Models, evidence)
		}
	}
	if req.Config.Text.Rewrite {
		if provider, ok := p.Rewriter.(evidenceProvider); ok {
			if evidence := provider.Evidence(); evidence.Operation != "" {
				result.Report.Models = append(result.Report.Models, evidence)
			}
		}
	}
	stageVideo := filepath.Join(stage, base+filepath.Ext(outputVideo))
	if req.Config.Output.BurnIn {
		// The burn adapter exposes completion validation but no frame counter;
		// retain the established indeterminate signal instead of inventing ETA.
		ReportProgress(ctx, Progress{StageID: StageRender, Stage: "libass", Pct: -1})
		if err := subtitlerender.BurnSelected(ctx, p.BurnRunner, composedPath, stageASS, stageVideo, fontAsset.Path, req.Config.Output.CRF, req.Plan.Duration, stage); err != nil {
			code := "subtitle_render_failed"
			if errors.Is(err, subtitlerender.ErrDependencyMissing) {
				code = "subtitle_dependency_missing"
			}
			return Result{}, withStage(code, StageRender, err)
		}
		ReportProgress(ctx, Progress{StageID: StageRender, Stage: "libass", Pct: 1})
	} else {
		if err := copyFile(composedPath, stageVideo); err != nil {
			return Result{}, err
		}
	}
	result.Report.CueCount = len(result.Report.Cues)
	outputEvidence, err := p.inspectOutput(ctx, stageVideo, req)
	if err != nil {
		return Result{}, err
	}
	result.Report.Output = outputEvidence
	if req.Config.Output.WriteSRT {
		result.SRTPath = strings.TrimSuffix(outputVideo, filepath.Ext(outputVideo)) + ".srt"
	}
	if req.Config.Output.WriteASS {
		result.ASSPath = strings.TrimSuffix(outputVideo, filepath.Ext(outputVideo)) + ".ass"
	}
	result.ReportPath = strings.TrimSuffix(outputVideo, filepath.Ext(outputVideo)) + ".subtitle-report.json"
	result.VideoPath = outputVideo
	reportData, err := json.MarshalIndent(result.Report, "", "  ")
	if err != nil {
		return Result{}, err
	}
	stageReport := filepath.Join(stage, filepath.Base(result.ReportPath))
	if err := os.WriteFile(stageReport, reportData, 0o600); err != nil {
		return Result{}, err
	}
	publications := []publication{{stageVideo, outputVideo, true}}
	if result.SRTPath != "" {
		stageSRT := filepath.Join(stage, filepath.Base(result.SRTPath))
		if err := subtitlecue.WriteSRT(stageSRT, processed); err != nil {
			return Result{}, err
		}
		publications = append(publications, publication{stageSRT, result.SRTPath, true})
	}
	if result.ASSPath != "" {
		publications = append(publications, publication{stageASS, result.ASSPath, true})
	}
	publications = append(publications, publication{stageReport, result.ReportPath, true})
	if err := publishAll(publications); err != nil {
		return Result{}, withStage("subtitle_publish_failed", StageVerify, err)
	}
	ReportProgress(ctx, Progress{StageID: StageVerify, Pct: 1})
	return result, nil
}

func (p *Processor) finishRemove(ctx context.Context, prepared *Prepared, composedPath, outputVideo string) (returnResult Result, returnErr error) {
	defer func() { returnErr = withStage("subtitle_remove_failed", StageVerify, returnErr) }()
	req := prepared.Request
	// Stage beside the final group so hard-link publication never crosses
	// volumes when a task work directory and output directory differ.
	if err := os.MkdirAll(filepath.Dir(outputVideo), 0o700); err != nil {
		return Result{}, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(outputVideo), ".subtitle-publish-*")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	base := strings.TrimSuffix(filepath.Base(outputVideo), filepath.Ext(outputVideo))
	stageVideo := filepath.Join(stage, base+filepath.Ext(outputVideo))
	if err := copyFile(composedPath, stageVideo); err != nil {
		return Result{}, err
	}
	result := Result{
		VideoPath:  outputVideo,
		ReportPath: strings.TrimSuffix(outputVideo, filepath.Ext(outputVideo)) + ".subtitle-report.json",
		Report: Report{
			Schema: 1, VersionID: req.VersionID, Mode: req.Config.Mode,
			Conversion: req.Config.Text.Conversion, Rewrite: req.Config.Text.Rewrite,
			Sources: prepared.Sources, Cleaning: prepared.Reports, ResourceRevision: p.ResourceRevision,
			ComponentRevision: p.cleanerRevision(),
		},
	}
	outputEvidence, err := p.inspectOutput(ctx, stageVideo, req)
	if err != nil {
		return Result{}, err
	}
	result.Report.Output = outputEvidence
	reportData, err := json.MarshalIndent(result.Report, "", "  ")
	if err != nil {
		return Result{}, err
	}
	stageReport := filepath.Join(stage, filepath.Base(result.ReportPath))
	if err := os.WriteFile(stageReport, reportData, 0o600); err != nil {
		return Result{}, err
	}
	if err := publishAll([]publication{{stageVideo, outputVideo, true}, {stageReport, result.ReportPath, true}}); err != nil {
		return Result{}, withStage("subtitle_publish_failed", StageVerify, err)
	}
	ReportProgress(ctx, Progress{StageID: StageVerify, Pct: 1})
	return result, nil
}

func (p *Processor) inspectOutput(ctx context.Context, path string, req Request) (returnReport OutputReport, returnErr error) {
	defer func() { returnErr = withStage("subtitle_output_invalid", StageVerify, returnErr) }()
	if err := ctx.Err(); err != nil {
		return OutputReport{}, err
	}
	ReportProgress(ctx, Progress{StageID: StageVerify, Pct: 0})
	info, err := os.Stat(path)
	if err != nil || info.Size() <= 0 {
		return OutputReport{}, errors.New("subtitle_output_invalid: 字幕最终成片为空")
	}
	digest, err := FileSHA256(path)
	if err != nil {
		return OutputReport{}, fmt.Errorf("subtitle_output_invalid: 读取最终成片摘要失败: %w", err)
	}
	report := OutputReport{
		SHA256: digest, Bytes: info.Size(), BurnIn: req.Config.Output.BurnIn,
		VerifyRequested: req.Config.Output.Verify, ExpectedDuration: req.Plan.Duration,
	}
	if req.Config.Output.Verify {
		ReportProgress(ctx, Progress{StageID: StageVerify, Pct: -1})
		if p.BurnRunner == nil {
			return OutputReport{}, errors.New("subtitle_output_invalid: 输出复检缺少媒体探测器")
		}
		duration, err := p.BurnRunner.ProbeDuration(ctx, path)
		if err != nil {
			return OutputReport{}, fmt.Errorf("subtitle_output_invalid: 输出复检失败: %w", err)
		}
		report.Duration = duration
		if math.IsNaN(duration) || math.IsInf(duration, 0) || math.Abs(duration-req.Plan.Duration) > 0.25 {
			return OutputReport{}, fmt.Errorf("subtitle_output_invalid: 输出时长 %.3f 与计划 %.3f 不符", duration, req.Plan.Duration)
		}
		report.DurationVerified = true
	}
	return report, nil
}

type publication struct {
	from, to string
	required bool
}

type PublicationConflictError struct{ Path string }

func (e *PublicationConflictError) Error() string {
	return fmt.Sprintf("字幕产物已存在: %s", e.Path)
}
func (e *PublicationConflictError) Unwrap() error { return os.ErrExist }

func publishAll(items []publication) error {
	return publishAllWithLink(items, os.Link)
}

func publishAllWithLink(items []publication, link func(string, string) error) error {
	for _, item := range items {
		if _, err := os.Lstat(item.to); err == nil {
			return &PublicationConflictError{Path: item.to}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	published := make([]string, 0, len(items))
	for _, item := range items {
		if err := os.MkdirAll(filepath.Dir(item.to), 0o700); err != nil {
			rollback(published)
			return err
		}
		if err := link(item.from, item.to); err != nil {
			rollback(published)
			if errors.Is(err, os.ErrExist) {
				return &PublicationConflictError{Path: item.to}
			}
			return err
		}
		published = append(published, item.to)
	}
	return nil
}

func rollback(paths []string) {
	for i := len(paths) - 1; i >= 0; i-- {
		_ = os.Remove(paths[i])
	}
}

func copyFile(from, to string) (returnErr error) {
	input, err := os.Open(from)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || info.Size() == 0 {
		return errors.New("字幕中间成片为空")
	}
	output, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := output.Close(); returnErr == nil {
			returnErr = closeErr
		}
		if returnErr != nil {
			_ = os.Remove(to)
		}
	}()
	written, err := io.Copy(output, input)
	if err != nil {
		return err
	}
	if written != info.Size() {
		return io.ErrShortWrite
	}
	return output.Sync()
}

func (r Report) Digest() string {
	data, _ := json.Marshal(r)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
