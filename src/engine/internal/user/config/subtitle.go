package config

import (
	"math"
	"strings"
)

var subtitleCoreShape = map[string]any{
	"processing": map[string]any{"mode": nil},
	"detection": map[string]any{
		"band_start": nil, "scene_threshold": nil, "close_gap": nil, "edge_pad": nil,
		"motion": nil, "alpha": nil, "grain": nil,
	},
	"text": map[string]any{"conversion": nil, "rewrite": nil},
	"style": map[string]any{
		"override_font": nil, "font_file": nil, "font_size": nil, "max_lines": nil,
		"bottom_margin": nil, "outline": nil, "shadow": nil,
	},
	"output": map[string]any{
		"write_srt": nil, "write_ass": nil, "burn_in": nil, "verify": nil, "crf": nil,
	},
}

var subtitleLocalShape = map[string]any{
	"processing": optionalShape(map[string]any{"mode": nil}),
	"text":       optionalShape(map[string]any{"conversion": nil, "rewrite": nil}),
	"style":      optionalShape(map[string]any{"override_font": nil, "font_file": nil}),
}

// SubtitleCfg 是 design.md 定义的唯一顶层 subtitle 配置域。
type SubtitleCfg struct {
	Processing SubtitleProcessingCfg `json:"processing"`
	Detection  SubtitleDetectionCfg  `json:"detection"`
	Text       SubtitleTextCfg       `json:"text"`
	Style      SubtitleStyleCfg      `json:"style"`
	Output     SubtitleOutputCfg     `json:"output"`
}

type SubtitleProcessingCfg struct {
	Mode string `json:"mode"`
}

type SubtitleDetectionCfg struct {
	BandStart      float64 `json:"band_start"`
	SceneThreshold float64 `json:"scene_threshold"`
	CloseGap       int     `json:"close_gap"`
	EdgePad        int     `json:"edge_pad"`
	Motion         bool    `json:"motion"`
	Alpha          bool    `json:"alpha"`
	Grain          bool    `json:"grain"`
}

type SubtitleTextCfg struct {
	Conversion string `json:"conversion"`
	Rewrite    bool   `json:"rewrite"`
}

type SubtitleStyleCfg struct {
	OverrideFont bool   `json:"override_font"`
	FontFile     string `json:"font_file"`
	FontSize     int    `json:"font_size"`
	MaxLines     int    `json:"max_lines"`
	BottomMargin int    `json:"bottom_margin"`
	Outline      int    `json:"outline"`
	Shadow       int    `json:"shadow"`
}

type SubtitleOutputCfg struct {
	WriteSRT bool `json:"write_srt"`
	WriteASS bool `json:"write_ass"`
	BurnIn   bool `json:"burn_in"`
	Verify   bool `json:"verify"`
	CRF      int  `json:"crf"`
}

func DefaultSubtitle() SubtitleCfg {
	return SubtitleCfg{
		Processing: SubtitleProcessingCfg{Mode: "off"},
		Detection: SubtitleDetectionCfg{
			BandStart: 0.58, SceneThreshold: 0.35, CloseGap: 24, EdgePad: 2,
			Motion: true, Alpha: true, Grain: true,
		},
		Text: SubtitleTextCfg{Conversion: "none"},
		Style: SubtitleStyleCfg{
			FontFile: "SourceHanSansCN-Regular.otf", MaxLines: 2,
			BottomMargin: 48, Outline: 2, Shadow: 1,
		},
		Output: SubtitleOutputCfg{WriteSRT: true, WriteASS: true, BurnIn: true, Verify: true, CRF: 17},
	}
}

// SubtitleOverlay 与完整配置共用 subtitle 路径，仅以指针表达本地稀疏覆盖。
// detection、output 和高级 style 字段有意不在此类型中，任务快照不能冻结它们。
type SubtitleOverlay struct {
	// Mode 仅供旧请求读取；当前投影只写 Processing.Mode。
	Mode       *string                    `json:"mode,omitempty"`
	Processing *SubtitleProcessingOverlay `json:"processing,omitempty"`
	Text       *SubtitleTextOverlay       `json:"text,omitempty"`
	Style      *SubtitleStyleOverlay      `json:"style,omitempty"`
}

type SubtitleProcessingOverlay struct {
	Mode *string `json:"mode,omitempty"`
}

type SubtitleTextOverlay struct {
	Conversion *string `json:"conversion,omitempty"`
	Rewrite    *bool   `json:"rewrite,omitempty"`
}

type SubtitleStyleOverlay struct {
	OverrideFont *bool   `json:"override_font,omitempty"`
	FontFile     *string `json:"font_file,omitempty"`
}

type subtitleOverlayMask uint8

const (
	subtitleModeMask subtitleOverlayMask = 1 << iota
	subtitleConversionMask
	subtitleRewriteMask
	subtitleOverrideFontMask
	subtitleFontFileMask
)

const subtitleOverlayAll = subtitleModeMask | subtitleConversionMask | subtitleRewriteMask | subtitleOverrideFontMask | subtitleFontFileMask

// ApplySubtitleOverlay 应用显式出现的键；false 和空值不会因零值判断而丢失。
func (c *Config) ApplySubtitleOverlay(overlay *SubtitleOverlay) {
	if overlay == nil {
		return
	}
	mode := overlay.Mode
	if overlay.Processing != nil && overlay.Processing.Mode != nil {
		mode = overlay.Processing.Mode
	}
	if mode != nil {
		c.Subtitle.Processing.Mode = *mode
		c.subtitleOverlayMask |= subtitleModeMask
	}
	if overlay.Text != nil {
		if overlay.Text.Conversion != nil {
			c.Subtitle.Text.Conversion = *overlay.Text.Conversion
			c.subtitleOverlayMask |= subtitleConversionMask
		}
		if overlay.Text.Rewrite != nil {
			c.Subtitle.Text.Rewrite = *overlay.Text.Rewrite
			c.subtitleOverlayMask |= subtitleRewriteMask
		}
	}
	if overlay.Style != nil {
		if overlay.Style.OverrideFont != nil {
			c.Subtitle.Style.OverrideFont = *overlay.Style.OverrideFont
			c.subtitleOverlayMask |= subtitleOverrideFontMask
		}
		if overlay.Style.FontFile != nil {
			c.Subtitle.Style.FontFile = *overlay.Style.FontFile
			c.subtitleOverlayMask |= subtitleFontFileMask
		}
	}
}

func effectiveSubtitleOverlayMask(c *Config) subtitleOverlayMask {
	if c.subtitleOverlayMask != 0 {
		return c.subtitleOverlayMask
	}
	// 兼容代码内直接构造 Config 的调用方；JSON 解码与请求 Overlay 均记录真实键存在性。
	var mask subtitleOverlayMask
	if c.Subtitle.Processing.Mode != "" {
		mask |= subtitleModeMask
	}
	if c.Subtitle.Text.Conversion != "" {
		mask |= subtitleConversionMask
	}
	if c.Subtitle.Text.Rewrite {
		mask |= subtitleRewriteMask
	}
	if c.Subtitle.Style.OverrideFont {
		mask |= subtitleOverrideFontMask
	}
	if c.Subtitle.Style.FontFile != "" {
		mask |= subtitleFontFileMask
	}
	return mask
}

func subtitleOverlayProjection(c *Config) *SubtitleOverlay {
	mask := effectiveSubtitleOverlayMask(c)
	if mask == 0 {
		return nil
	}
	out := &SubtitleOverlay{}
	if mask&subtitleModeMask != 0 {
		value := c.Subtitle.Processing.Mode
		out.Processing = &SubtitleProcessingOverlay{Mode: &value}
	}
	if mask&(subtitleConversionMask|subtitleRewriteMask) != 0 {
		out.Text = &SubtitleTextOverlay{}
		if mask&subtitleConversionMask != 0 {
			value := c.Subtitle.Text.Conversion
			out.Text.Conversion = &value
		}
		if mask&subtitleRewriteMask != 0 {
			value := c.Subtitle.Text.Rewrite
			out.Text.Rewrite = &value
		}
	}
	if mask&(subtitleOverrideFontMask|subtitleFontFileMask) != 0 {
		out.Style = &SubtitleStyleOverlay{}
		if mask&subtitleOverrideFontMask != 0 {
			value := c.Subtitle.Style.OverrideFont
			out.Style.OverrideFont = &value
		}
		if mask&subtitleFontFileMask != 0 {
			value := c.Subtitle.Style.FontFile
			out.Style.FontFile = &value
		}
	}
	return out
}

func mergeSubtitleOverlay(local *Config, core SubtitleCfg) SubtitleCfg {
	if core == (SubtitleCfg{}) {
		core = DefaultSubtitle()
	}
	merged := &Config{Subtitle: core}
	merged.ApplySubtitleOverlay(subtitleOverlayProjection(local))
	return merged.Subtitle
}

func subtitleLocalOnly(s SubtitleCfg) SubtitleCfg {
	return SubtitleCfg{
		Processing: s.Processing,
		Text:       s.Text,
		Style:      SubtitleStyleCfg{OverrideFont: s.Style.OverrideFont, FontFile: s.Style.FontFile},
	}
}

func subtitleServerOnly(s SubtitleCfg) SubtitleCfg {
	s.Processing = SubtitleProcessingCfg{}
	s.Text = SubtitleTextCfg{}
	s.Style.OverrideFont = false
	s.Style.FontFile = ""
	return s
}

func validateSubtitleConfig(s SubtitleCfg, complete bool) []FieldError {
	var es []FieldError
	add := func(field, msg string) { es = append(es, FieldError{Field: field, Msg: msg}) }
	if s.Processing.Mode != "off" && s.Processing.Mode != "remove" && s.Processing.Mode != "remaster" {
		add("subtitle.processing.mode", "只能是 off、remove 或 remaster")
	}
	if s.Text.Conversion != "none" && s.Text.Conversion != "s2t" && s.Text.Conversion != "t2s" {
		add("subtitle.text.conversion", "只能是 none、s2t 或 t2s")
	}
	if !validSubtitleFontID(s.Style.FontFile) {
		add("subtitle.style.font_file", "须为字体清单中的稳定文件 ID，不能是路径")
	}
	if !complete {
		return es
	}
	finite := func(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
	if !finite(s.Detection.BandStart) || s.Detection.BandStart < 0.50 || s.Detection.BandStart >= 1 {
		add("subtitle.detection.band_start", "须为 0.50（含）到 1（不含）之间的有限数")
	}
	if !finite(s.Detection.SceneThreshold) || s.Detection.SceneThreshold < 0 || s.Detection.SceneThreshold > 1 {
		add("subtitle.detection.scene_threshold", "须为 0..1 之间的有限数")
	}
	for _, item := range []struct {
		field string
		value int
	}{
		{"subtitle.detection.close_gap", s.Detection.CloseGap},
		{"subtitle.detection.edge_pad", s.Detection.EdgePad},
		{"subtitle.style.font_size", s.Style.FontSize},
		{"subtitle.style.bottom_margin", s.Style.BottomMargin},
		{"subtitle.style.outline", s.Style.Outline},
		{"subtitle.style.shadow", s.Style.Shadow},
	} {
		if item.value < 0 {
			add(item.field, "不能为负数")
		}
	}
	if s.Style.MaxLines != 1 && s.Style.MaxLines != 2 {
		add("subtitle.style.max_lines", "只能是 1 或 2")
	}
	if s.Output.CRF < 0 || s.Output.CRF > 51 {
		add("subtitle.output.crf", "须为 0..51 的整数")
	}
	if s.Processing.Mode == "remaster" && (!s.Output.WriteSRT || !s.Output.WriteASS || !s.Output.BurnIn) {
		add("subtitle.output", "remaster 模式要求 write_srt、write_ass、burn_in 全部开启")
	}
	return es
}

func validSubtitleFontID(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && value != "." && value != ".." &&
		!strings.ContainsAny(value, `/\\`) && !strings.Contains(value, "..")
}
