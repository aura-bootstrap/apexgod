package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"fengshen-slicer/internal/engine"
)

func (a *App) workDir() string {
	root := a.cfg.Env.TempRoot
	if root == "" {
		root = "workspace"
	}
	if len(root) > 1 && (root[1] == ':' || strings.HasPrefix(root, `\\`)) {
		return root
	}
	return a.exeDir + `\` + root
}

func (a *App) buildRunPage() fyne.CanvasObject {
	var items []*widget.FormItem
	for _, fd := range fieldDefs() {
		if fd.Cat != "运行" {
			continue
		}
		val, _ := getField(a.cfg, fd.Key)
		items = append(items, widget.NewFormItem(fd.Label, a.makeFieldWidget(fd, val)))
	}
	form := widget.NewForm(items...)

	a.startBtn = widget.NewButton("开始", func() { a.start() })
	a.stopBtn = widget.NewButton("停止", func() { a.stop() })
	a.stopBtn.Disable()
	a.totalBar = widget.NewProgressBar()
	a.totalLbl = widget.NewLabel("未开始")
	a.taskBox = container.NewVBox()
	a.logWidget = widget.NewMultiLineEntry()
	a.logWidget.Disable()
	a.logWidget.Wrapping = fyne.TextWrapOff
	a.logWidget.SetMinRowsVisible(12)

	return container.NewVScroll(container.NewVBox(
		form,
		container.NewHBox(a.startBtn, a.stopBtn),
		widget.NewLabel("总进度"),
		a.totalBar,
		a.totalLbl,
		widget.NewLabel("任务进度"),
		a.taskBox,
		widget.NewLabel("日志"),
		a.logWidget,
	))
}

func (a *App) appendLog(msg string) {
	a.logMu.Lock()
	a.logLines = append(a.logLines, fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg))
	if len(a.logLines) > 500 {
		a.logLines = a.logLines[len(a.logLines)-500:]
	}
	text := strings.Join(a.logLines, "\n")
	a.logMu.Unlock()
	a.logWidget.SetText(text)
	a.logWidget.CursorRow = strings.Count(text, "\n")
	a.logWidget.Refresh()
}

func (a *App) start() {
	a.runMu.Lock()
	if a.running {
		a.runMu.Unlock()
		return
	}
	a.running = true
	a.runMu.Unlock()

	if err := a.runner.Exist(); err != nil {
		a.appendLog("ffmpeg 未就绪: " + err.Error() + "（请到「编码与环境」页下载）")
		a.runMu.Lock()
		a.running = false
		a.runMu.Unlock()
		return
	}
	errs := a.cfg.Validate()
	if len(errs) > 0 {
		var msgs []string
		for _, e := range errs {
			msgs = append(msgs, e.Error())
		}
		a.appendLog("配置校验失败: " + strings.Join(msgs, "；"))
		a.runMu.Lock()
		a.running = false
		a.runMu.Unlock()
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.startBtn.Disable()
	a.stopBtn.Enable()
	a.totalBar.SetValue(0)
	a.totalLbl.SetText("运行中")
	a.taskBars = map[int]*widget.ProgressBar{}
	a.taskBox.Objects = nil
	a.taskBox.Refresh()
	a.appendLog("==== 开始生成 ====")

	events := make(chan engine.Event, 256)
	go a.consumeEvents(events, lenOfPending(a.cfg.VersionsPerProcess))
	go func() {
		err := engine.Run(ctx, a.cfg, a.runner, a.workDir(), events)
		if err != nil {
			events <- engine.Event{Type: engine.EvError, Msg: err.Error()}
		}
	}()
}

func lenOfPending(n int) int { return n }

func (a *App) stop() {
	if a.cancel != nil {
		a.appendLog("停止中（不再领取新任务，终止进行中的编码）")
		a.cancel()
	}
}

func (a *App) consumeEvents(events chan engine.Event, total int) {
	doneCnt := 0
	for ev := range events {
		e := ev
		fyne.Do(func() {
			switch e.Type {
			case engine.EvLog:
				a.appendLog(e.Msg)
			case engine.EvStage:
				a.appendLog("== " + e.Msg + " ==")
				a.totalLbl.SetText(e.Msg)
				a.totalBar.SetValue(0)
			case engine.EvStageProgress:
				// 出片前各阶段（探测/重叠/母带）的进度落在总进度条上；
				// 出片阶段该事件不再发出，进度条由 EvTaskDone 按完成数推进
				a.totalBar.SetValue(e.Pct)
			case engine.EvTaskStart:
				bar := widget.NewProgressBar()
				a.taskBars[e.TaskID] = bar
				a.taskBox.Add(container.NewVBox(widget.NewLabel(fmt.Sprintf("版本 %d", e.TaskID)), bar))
				a.taskBox.Refresh()
			case engine.EvTaskProgress:
				if bar, ok := a.taskBars[e.TaskID]; ok {
					bar.SetValue(e.Pct)
				}
			case engine.EvTaskDone:
				doneCnt++
				if bar, ok := a.taskBars[e.TaskID]; ok {
					bar.SetValue(1)
				}
				a.appendLog(fmt.Sprintf("版本 %d: %s", e.TaskID, e.Msg))
				if total > 0 {
					a.totalBar.SetValue(float64(doneCnt) / float64(total))
					a.totalLbl.SetText(fmt.Sprintf("出片 %d/%d", doneCnt, total))
				}
			case engine.EvError:
				a.appendLog("错误: " + e.Msg)
				a.finishRun()
			case engine.EvAllDone:
				a.appendLog("==== " + e.Msg + " ====")
				a.finishRun()
			}
		})
		if e.Type == engine.EvAllDone || e.Type == engine.EvError {
			return // engine 不关闭通道，处理完终态即退出，防 goroutine 泄漏
		}
	}
}

func (a *App) finishRun() {
	a.runMu.Lock()
	a.running = false
	a.runMu.Unlock()
	a.cancel = nil
	a.startBtn.Enable()
	a.stopBtn.Disable()
}
