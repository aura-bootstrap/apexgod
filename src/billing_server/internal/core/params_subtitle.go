package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

const subtitleDomainKey = "subtitle"

var subtitleRootFields = map[string]bool{
	"processing": true, "detection": true, "text": true, "style": true, "output": true,
}

type subtitleParams struct {
	Processing struct {
		Mode string `json:"mode"`
	} `json:"processing"`
	Detection struct {
		InpaintMode    string  `json:"inpaint_mode"`
		OCRModel       string  `json:"ocr_model"`
		BandStart      float64 `json:"band_start"`
		SceneThreshold float64 `json:"scene_threshold"`
		CloseGap       int     `json:"close_gap"`
		EdgePad        int     `json:"edge_pad"`
		Motion         bool    `json:"motion"`
		Alpha          bool    `json:"alpha"`
		Grain          bool    `json:"grain"`
	} `json:"detection"`
	Text struct {
		Conversion string `json:"conversion"`
		Rewrite    bool   `json:"rewrite"`
	} `json:"text"`
	Style struct {
		OverrideFont bool   `json:"override_font"`
		FontFile     string `json:"font_file"`
		FontSize     int    `json:"font_size"`
		// AutoFitFontSize 开启后按画面尺寸自动适配字号（等价 font_size=0），无需手动选择。
		AutoFitFontSize bool `json:"auto_fit_font_size"`
		MaxLines        int  `json:"max_lines"`
		BottomMargin    int  `json:"bottom_margin"`
		Outline         int  `json:"outline"`
		Shadow          int  `json:"shadow"`
	} `json:"style"`
	Output struct {
		WriteSRT bool `json:"write_srt"`
		WriteASS bool `json:"write_ass"`
		BurnIn   bool `json:"burn_in"`
		Verify   bool `json:"verify"`
		CRF      int  `json:"crf"`
	} `json:"output"`
}

// completeSubtitleDomain 只服务当前配置写入/补全。历史详情和版本锁定直接读取
// 原始 payload，不经过此门禁，因此旧 Schema 的字节、canonical hash 与 AAD 不变。
func completeSubtitleDomain(payload map[string]any) error {
	raw, present := payload[subtitleDomainKey]
	if !present || raw == nil {
		return fmt.Errorf("subtitle 域必填")
	}
	domain, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("subtitle 须为 JSON 对象")
	}
	for name := range domain {
		if !subtitleRootFields[name] {
			return fmt.Errorf("subtitle 域含未知字段: %s", name)
		}
	}
	encoded, err := json.Marshal(domain)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	var cfg subtitleParams
	if err := decoder.Decode(&cfg); err != nil {
		return fmt.Errorf("subtitle Schema 无效: %w", err)
	}
	return validateSubtitleParams(cfg)
}

func validateSubtitleParams(cfg subtitleParams) error {
	if cfg.Processing.Mode != "off" && cfg.Processing.Mode != "remove" && cfg.Processing.Mode != "remaster" {
		return fmt.Errorf("subtitle.processing.mode 只能是 off、remove 或 remaster")
	}
	switch cfg.Detection.InpaintMode {
	case "sttn-auto", "sttn-det", "lama", "propainter", "opencv":
	default:
		return fmt.Errorf("subtitle.detection.inpaint_mode 只能是 sttn-auto、sttn-det、lama、propainter 或 opencv")
	}
	if cfg.Detection.OCRModel != "PP_OCRv5_MOBILE" && cfg.Detection.OCRModel != "PP_OCRv5_SERVER" {
		return fmt.Errorf("subtitle.detection.ocr_model 只能是 PP_OCRv5_MOBILE 或 PP_OCRv5_SERVER")
	}
	if cfg.Text.Conversion != "none" && cfg.Text.Conversion != "s2t" && cfg.Text.Conversion != "t2s" {
		return fmt.Errorf("subtitle.text.conversion 只能是 none、s2t 或 t2s")
	}
	if !validSubtitleParamsFontID(cfg.Style.FontFile) {
		return fmt.Errorf("subtitle.style.font_file 须为字体清单稳定 ID，不能是路径")
	}
	finite := func(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
	if !finite(cfg.Detection.BandStart) || cfg.Detection.BandStart < 0.50 || cfg.Detection.BandStart >= 1 {
		return fmt.Errorf("subtitle.detection.band_start 须在 0.50（含）到 1（不含）之间")
	}
	if !finite(cfg.Detection.SceneThreshold) || cfg.Detection.SceneThreshold < 0 || cfg.Detection.SceneThreshold > 1 {
		return fmt.Errorf("subtitle.detection.scene_threshold 须在 0..1 之间")
	}
	for _, item := range []struct {
		path  string
		value int
	}{
		{"subtitle.detection.close_gap", cfg.Detection.CloseGap},
		{"subtitle.detection.edge_pad", cfg.Detection.EdgePad},
		{"subtitle.style.font_size", cfg.Style.FontSize},
		{"subtitle.style.bottom_margin", cfg.Style.BottomMargin},
		{"subtitle.style.outline", cfg.Style.Outline},
		{"subtitle.style.shadow", cfg.Style.Shadow},
	} {
		if item.value < 0 {
			return fmt.Errorf("%s 不能为负数", item.path)
		}
	}
	if cfg.Style.MaxLines < 1 || cfg.Style.MaxLines > 2 {
		return fmt.Errorf("subtitle.style.max_lines 须为 1 或 2")
	}
	if cfg.Output.CRF < 0 || cfg.Output.CRF > 51 {
		return fmt.Errorf("subtitle.output.crf 须在 0..51 之间")
	}
	if cfg.Processing.Mode == "remaster" && (!cfg.Output.WriteSRT || !cfg.Output.WriteASS || !cfg.Output.BurnIn) {
		return fmt.Errorf("subtitle.processing.mode=remaster 要求 write_srt、write_ass、burn_in 全部开启")
	}
	return nil
}

func validSubtitleParamsFontID(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && value != "." && value != ".." &&
		!strings.ContainsAny(value, `/\\`) && !strings.Contains(value, "..")
}
