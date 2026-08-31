package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/ffmpeg"
)

var categories = []string{"项目", "拼接与重叠", "裁剪", "去重参数", "颜色与文案", "编码与环境", "运行"}

// App 界面主控。
type App struct {
	cfg     *config.Config
	cfgPath string
	exeDir  string
	binDir  string
	runner  *ffmpeg.Runner
	win     fyne.Window

	content *fyne.Container
	entries map[string]fyne.Widget
	status  *widget.Label

	// 运行状态
	runMu     sync.Mutex
	running   bool
	cancel    context.CancelFunc
	startBtn  *widget.Button
	stopBtn   *widget.Button
	totalBar  *widget.ProgressBar
	totalLbl  *widget.Label
	taskBox   *fyne.Container
	taskBars  map[int]*widget.ProgressBar
	logWidget *widget.Entry
	logLines  []string
	logMu     sync.Mutex
	scanLbl   *widget.Label
	ffLbl     *widget.Label
}

// NewApp 创建界面（cfgPath 为 config.json 路径）。
func NewApp(win fyne.Window, cfg *config.Config, cfgPath, exeDir string) *App {
	a := &App{
		cfg: cfg, cfgPath: cfgPath, exeDir: exeDir,
		binDir:   exeDir + `\bin`,
		win:      win,
		entries:  map[string]fyne.Widget{},
		taskBars: map[int]*widget.ProgressBar{},
	}
	a.runner = ffmpeg.NewRunner(a.binDir)

	nav := widget.NewList(
		func() int { return len(categories) },
		func() fyne.CanvasObject { return widget.NewLabel("分类") },
		func(i widget.ListItemID, o fyne.CanvasObject) { o.(*widget.Label).SetText(categories[i]) },
	)
	a.content = container.NewStack()
	nav.OnSelected = func(i widget.ListItemID) { a.show(categories[i]) }
	nav.Select(0)

	a.status = widget.NewLabel("就绪")
	bottom := container.NewHBox(a.status)

	split := container.NewHSplit(nav, a.content)
	split.SetOffset(0.18)
	a.win.SetContent(container.NewBorder(nil, bottom, nil, nil, split))
	return a
}

func (a *App) setStatus(msg string) { a.status.SetText(msg) }

func (a *App) show(cat string) {
	var page fyne.CanvasObject
	if cat == "运行" {
		page = a.buildRunPage()
	} else {
		page = a.buildFormPage(cat)
	}
	a.content.Objects = []fyne.CanvasObject{page}
	a.content.Refresh()
}

func (a *App) buildFormPage(cat string) fyne.CanvasObject {
	var items []*widget.FormItem
	for _, fd := range fieldDefs() {
		if fd.Cat != cat {
			continue
		}
		val, err := getField(a.cfg, fd.Key)
		if err != nil {
			val = ""
		}
		items = append(items, widget.NewFormItem(fd.Label, a.makeFieldWidget(fd, val)))
	}
	form := widget.NewForm(items...)

	saveBtn := widget.NewButton("保存", func() { a.save() })
	resetBtn := widget.NewButton("重置", func() { a.reload() })

	var extra []fyne.CanvasObject
	if cat == "项目" {
		extra = append(extra, a.projectExtras()...)
	}
	if cat == "编码与环境" {
		extra = append(extra, a.encodeExtras()...)
	}

	box := container.NewVBox(extra...)
	box.Add(form)
	box.Add(container.NewHBox(saveBtn, resetBtn))
	return container.NewVScroll(box)
}

func (a *App) makeFieldWidget(fd FieldDef, val string) fyne.CanvasObject {
	key := fd.Key
	onChange := func(s string) {
		if err := setField(a.cfg, key, s); err != nil {
			a.setStatus("⚠ " + err.Error())
			return
		}
		a.setStatus("已修改（未保存）")
	}
	switch fd.Kind {
	case "select":
		s := widget.NewSelect(fd.Options, func(v string) { onChange(v) })
		s.SetSelected(val)
		a.entries[key] = s
		return s
	case "multiline":
		e := widget.NewMultiLineEntry()
		e.SetText(val)
		e.OnChanged = onChange
		e.Wrapping = fyne.TextWrapOff
		a.entries[key] = e
		return e
	default:
		e := widget.NewEntry()
		e.SetText(val)
		e.OnChanged = onChange
		a.entries[key] = e
		return e
	}
}

func (a *App) projectExtras() []fyne.CanvasObject {
	browseBtn := widget.NewButton("浏览素材目录…", func() {
		dialog.NewFolderOpen(func(uri fyne.ListableURI, err error) {
			if err != nil || uri == nil {
				return
			}
			if e, ok := a.entries["src_dir"].(*widget.Entry); ok {
				e.SetText(uri.Path())
				setField(a.cfg, "src_dir", uri.Path())
			}
		}, a.win).Show()
	})
	a.scanLbl = widget.NewLabel("")
	scanBtn := widget.NewButton("扫描剧集", func() { a.scanEpisodes() })
	return []fyne.CanvasObject{container.NewHBox(browseBtn, scanBtn), a.scanLbl}
}

func (a *App) scanEpisodes() {
	go func() {
		eps, err := scanEpisodes(a.cfg)
		fyne.Do(func() {
			if err != nil {
				a.scanLbl.SetText("扫描失败: " + err.Error())
				return
			}
			if len(eps) == 0 {
				a.scanLbl.SetText("未匹配到剧集文件")
				return
			}
			a.scanLbl.SetText(fmt.Sprintf("匹配到 %d 集（第%d集 ~ 第%d集）", len(eps), eps[0], eps[len(eps)-1]))
		})
	}()
}

func (a *App) save() {
	errs := a.cfg.Validate()
	if len(errs) > 0 {
		var msgs []string
		for _, e := range errs {
			msgs = append(msgs, e.Error())
		}
		a.setStatus("校验失败: " + strings.Join(msgs, "；"))
		dialog.ShowError(fmt.Errorf("%s", strings.Join(msgs, "\n")), a.win)
		return
	}
	if err := a.cfg.Save(a.cfgPath); err != nil {
		a.setStatus("保存失败: " + err.Error())
		return
	}
	a.setStatus("已保存 " + a.cfgPath)
}

func (a *App) reload() {
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		a.setStatus("读取失败（使用当前配置）: " + err.Error())
		return
	}
	a.cfg = cfg
	// 重建当前页以刷新所有控件
	a.content.Objects = nil
	a.setStatus("已重新加载")
}
