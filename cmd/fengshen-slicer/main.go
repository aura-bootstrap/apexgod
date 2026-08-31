package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/ui"
)

func main() {
	headless := flag.Bool("headless", false, "无界面运行（调试用）")
	target := flag.Int("target", 0, "覆盖生成目标数")
	flag.Parse()

	exe, _ := os.Executable()
	exeDir, _ := filepath.Abs(filepath.Dir(exe))
	// 相对路径（config.json/output/workspace）统一锚定到 exe 所在目录，保证便携语义
	os.Chdir(exeDir)
	cfgPath := filepath.Join(exeDir, "config.json")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Println("配置读取失败（使用默认配置）:", err)
	}
	if *target > 0 {
		cfg.VersionsPerProcess = *target
	}

	if *headless {
		r := ffmpeg.NewRunner(filepath.Join(exeDir, "bin"))
		if err := r.Exist(); err != nil {
			fmt.Println("ffmpeg 未就绪:", err)
			os.Exit(1)
		}
		events := make(chan engine.Event, 256)
		go func() {
			for ev := range events {
				if ev.Type == engine.EvTaskProgress {
					continue
				}
				fmt.Printf("[%s] %s\n", ev.Ts.Format("15:04:05"), ev.Msg)
			}
		}()
		workDir := filepath.Join(exeDir, "workspace")
		if err := engine.Run(context.Background(), cfg, r, workDir, events); err != nil {
			fmt.Println("运行失败:", err)
			os.Exit(1)
		}
		return
	}

	unlock, err := acquireLock(filepath.Join(exeDir, "app.lock"))
	if err != nil {
		fmt.Println("已有实例在运行")
		os.Exit(1)
	}
	defer unlock()

	a := app.NewWithID("com.fengshen.slicer")
	a.Settings().SetTheme(ui.NewCNTheme(cfg.Env.Font))
	w := a.NewWindow("峰神引擎-切片生成器")
	w.SetIcon(ui.Icon())
	ui.NewApp(w, cfg, cfgPath, exeDir)
	w.Resize(fyne.NewSize(1280, 860))
	w.ShowAndRun()
}
