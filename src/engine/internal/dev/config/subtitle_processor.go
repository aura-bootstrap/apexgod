package config

import "fengshen-slicer/engine/internal/shared/subtitleproc"

func (s SubtitleCfg) ProcessorConfig() subtitleproc.Config {
	return subtitleproc.Config{
		Mode: subtitleproc.Mode(s.Processing.Mode),
		Detection: subtitleproc.DetectionConfig{
			InpaintMode: s.Detection.InpaintMode, OCRModel: s.Detection.OCRModel,
			BandStart: s.Detection.BandStart, SceneThreshold: s.Detection.SceneThreshold,
			CloseGap: s.Detection.CloseGap, EdgePad: s.Detection.EdgePad,
			Motion: s.Detection.Motion, Alpha: s.Detection.Alpha, Grain: s.Detection.Grain,
		},
		Text: subtitleproc.TextConfig{Conversion: s.Text.Conversion, Rewrite: s.Text.Rewrite},
		Style: subtitleproc.StyleConfig{
			OverrideFont: s.Style.OverrideFont, FontFile: s.Style.FontFile, FontSize: s.Style.FontSize,
			AutoFitFontSize: s.Style.AutoFitFontSize,
			MaxLines: s.Style.MaxLines, BottomMargin: s.Style.BottomMargin, Outline: s.Style.Outline, Shadow: s.Style.Shadow,
		},
		Output: subtitleproc.OutputConfig{
			WriteSRT: s.Output.WriteSRT, WriteASS: s.Output.WriteASS, BurnIn: s.Output.BurnIn,
			Verify: s.Output.Verify, CRF: s.Output.CRF,
		},
	}
}
