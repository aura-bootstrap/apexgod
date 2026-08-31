package ui

import (
	"os"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"

	"fengshen-slicer/internal/textimg"
)

// cnTheme 中文字体主题：从系统字体文件（支持 TTC）加载。
type cnTheme struct {
	fyne.Theme
	regular fyne.Resource
}

// NewCNTheme 创建中文字体主题（字体路径支持 TTC）。
func NewCNTheme(fontPath string) fyne.Theme {
	return newCNTheme(fontPath)
}

func newCNTheme(fontPath string) fyne.Theme {
	t := &cnTheme{Theme: theme.DefaultTheme()}
	data, err := os.ReadFile(fontPath)
	if err == nil && len(data) >= 4 && string(data[:4]) == "ttcf" {
		data, err = textimg.ExtractTTF(data, 0)
	}
	if err == nil && len(data) > 0 {
		t.regular = fyne.NewStaticResource("cn-font", data)
	}
	return t
}

func (t *cnTheme) Font(style fyne.TextStyle) fyne.Resource {
	if t.regular != nil {
		return t.regular
	}
	return t.Theme.Font(style)
}
