package ui

import (
	_ "embed"

	"fyne.io/fyne/v2"
)

//go:embed assets/icon.png
var iconPNG []byte

// Icon 应用图标（嵌入资源）。
func Icon() fyne.Resource {
	return fyne.NewStaticResource("icon.png", iconPNG)
}
