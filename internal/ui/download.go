package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/ffmpeg"
)

// encodeExtras 编码与环境页的 ffmpeg 状态与下载控件。
func (a *App) encodeExtras() []fyne.CanvasObject {
	a.ffLbl = widget.NewLabel("")
	a.refreshFFStatus()
	dlBtn := widget.NewButton("下载 ffmpeg…", func() { a.showDownloadDialog() })
	return []fyne.CanvasObject{container.NewHBox(a.ffLbl, dlBtn)}
}

func (a *App) refreshFFStatus() {
	if a.ffLbl == nil {
		return
	}
	if err := a.runner.Exist(); err != nil {
		a.ffLbl.SetText("✗ ffmpeg 未就绪（" + err.Error() + "）")
	} else {
		a.ffLbl.SetText("✓ ffmpeg 就绪（" + a.binDir + "）")
	}
}

func (a *App) showDownloadDialog() {
	names := make([]string, len(config.FFmpegBuilds))
	for i, b := range config.FFmpegBuilds {
		names[i] = b.Name
	}
	sel := widget.NewSelect(names, nil)
	sel.SetSelectedIndex(0)
	bar := widget.NewProgressBar()
	lbl := widget.NewLabel("选择构建后点击开始")
	var startBtn, retryBtn *widget.Button
	var dlg dialog.Dialog

	start := func() {
		idx := sel.SelectedIndex()
		if idx < 0 {
			idx = 0
		}
		b := config.FFmpegBuilds[idx]
		lbl.SetText("下载中… " + b.Name)
		startBtn.Disable()
		retryBtn.Hide()
		ctx := context.Background()
		go func() {
			err := a.downloadFFmpeg(ctx, b.URL, func(pct float64) {
				fyne.Do(func() { bar.SetValue(pct) })
			})
			fyne.Do(func() {
				if err != nil {
					lbl.SetText("✗ 失败: " + err.Error())
					retryBtn.Show()
					startBtn.Enable()
					return
				}
				lbl.SetText("✓ 下载完成，自检通过")
				a.refreshFFStatus()
				time.AfterFunc(1200*time.Millisecond, func() {
					fyne.Do(func() { dlg.Hide() })
				})
			})
		}()
	}
	startBtn = widget.NewButton("开始下载", start)
	retryBtn = widget.NewButton("重试", start)
	retryBtn.Hide()
	content := container.NewVBox(
		widget.NewLabel("选择 ffmpeg 构建（注意驱动要求）："),
		sel, bar, lbl,
		container.NewHBox(startBtn, retryBtn),
	)
	dlg = dialog.NewCustom("下载 ffmpeg", "关闭", content, a.win)
	dlg.Resize(fyne.NewSize(520, 260))
	dlg.Show()
}

func (a *App) downloadFFmpeg(ctx context.Context, url string, cb func(pct float64)) error {
	tmpZip := filepath.Join(a.binDir, "ffmpeg-download.zip")
	dl := &ffmpeg.Downloader{Proxy: a.cfg.Env.Proxy}
	if err := dl.Download(ctx, url, tmpZip, cb); err != nil {
		return err
	}
	defer os.Remove(tmpZip)
	if err := ffmpeg.ExtractFFmpeg(tmpZip, a.binDir); err != nil {
		return fmt.Errorf("解压失败: %v", err)
	}
	if err := a.runner.Exist(); err != nil {
		return fmt.Errorf("自检失败: %v", err)
	}
	if !strings.HasSuffix(url, ".zip") {
		return fmt.Errorf("未知构建格式")
	}
	return nil
}
