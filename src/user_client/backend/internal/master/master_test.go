package master

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/internal/ffmpeg"
)

func TestListEscaping(t *testing.T) {
	// 单引号转义规则：' → '\''
	p := `W:\proj\it's\seg_001.mp4`
	esc := strings.ReplaceAll(ffpath(p), `'`, `'\''`)
	line := "file '" + esc + "'"
	if !strings.Contains(line, `it'\''s`) {
		t.Fatalf("escape wrong: %s", line)
	}
	if strings.Contains(ffpath(p), `\`) {
		t.Fatal("ffpath should use forward slashes")
	}
}

func TestMinDurRule(t *testing.T) {
	// 裁剪下限规则（window=target_max；full=head_trim_max+1）：此处仅校验算术
	windowMin := 900.0
	fullMin := 1.5 + 1
	if fullMin != 2.5 {
		t.Fatalf("fullMin = %v", fullMin)
	}
	if windowMin <= fullMin {
		t.Fatal("sanity")
	}
}

// 删除语义:自定义母版校验不合格只报错、文件必须还在(用户原片);
// 拼接产物不合格则清理(防 Build 缓存复用坏母带)。无 ffprobe 时 ProbeDuration 必失败。
func TestValidateExternalKeepsUserFile(t *testing.T) {
	dir := t.TempDir()
	r := ffmpeg.NewRunner(filepath.Join(dir, "bin"))
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("不是视频"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	ext := mk("用户母版.mp4")
	if err := ValidateExternal(context.Background(), r, ext, 2.5); err == nil {
		t.Fatal("坏母版应校验失败")
	}
	if _, err := os.Stat(ext); err != nil {
		t.Fatalf("ValidateExternal 绝不删除用户文件: %v", err)
	}

	built := mk("master.mp4")
	if err := ValidateMaster(context.Background(), r, built, 2.5); err == nil {
		t.Fatal("坏拼接产物应校验失败")
	}
	if _, err := os.Stat(built); !os.IsNotExist(err) {
		t.Fatal("ValidateMaster 应删除不合格的拼接产物")
	}
}

func TestAVOffsetFix(t *testing.T) {
	// 正常 AAC 起始偏移(0.02~0.05s)不纠偏
	if _, ok := avOffsetFix(0, 0.046, true); ok {
		t.Fatal("0.046s 起始差应视为正常,不纠偏")
	}
	// 音频偏晚 1.476s:纠偏量原样返回
	d, ok := avOffsetFix(0, 1.476, true)
	if !ok || d != 1.476 {
		t.Fatalf("音频偏晚应纠偏: d=%v ok=%v", d, ok)
	}
	// 音频偏早(负向):纠偏量为负
	d, ok = avOffsetFix(0.5, 0, true)
	if !ok || d != -0.5 {
		t.Fatalf("音频偏早应纠偏: d=%v ok=%v", d, ok)
	}
	// 无音轨不纠偏
	if _, ok := avOffsetFix(0, 9, false); ok {
		t.Fatal("无音轨不应纠偏")
	}
}

func TestSegmentInputArgs(t *testing.T) {
	eq := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v want %v", got, want)
			}
		}
	}
	// 无纠偏+无裁头:单输入直给
	eq(segmentInputArgs(`W:\a\ep1.mp4`, 0, 0, false), "-i", "W:/a/ep1.mp4")
	// 无纠偏+裁头:单 -ss
	eq(segmentInputArgs("ep.mp4", 1.25, 0, false), "-ss", "1.25", "-i", "ep.mp4")
	// 纠偏:双 -ss 双输入,音频在 trim+delta 处裁
	eq(segmentInputArgs("ep.mp4", 2, 1.476, true),
		"-ss", "2.00", "-i", "ep.mp4", "-ss", "3.48", "-i", "ep.mp4")
	// 负向纠偏导致音频 seek<0 时钳 0
	eq(segmentInputArgs("ep.mp4", 0.1, -0.5, true),
		"-ss", "0.10", "-i", "ep.mp4", "-ss", "0.00", "-i", "ep.mp4")
}

// 12.2/12.3:真实母带单轮扫描出镜头边界,按时间升序、score 超阈值、耗时可观测。
func TestAnalyzeShots(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	r := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\src\user_client\backend\bin`)
	ctx := context.Background()
	t0 := time.Now()
	a, err := Analyze(ctx, r, master, 0.3)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	cost := time.Since(t0)
	t.Logf("shots=%d cost=%.2fs", len(a.Shots), cost.Seconds())
	if len(a.Shots) == 0 {
		t.Fatal("clip45 应检出镜头边界")
	}
	prev := 0.0
	for i, s := range a.Shots {
		if s.T <= 0 || s.T > 45.3 {
			t.Fatalf("shot %d T=%v 越出母带时长", i, s.T)
		}
		if s.T < prev {
			t.Fatalf("shot %d T=%v 非升序(前一个 %v)", i, s.T, prev)
		}
		if s.Score <= 0.3 {
			t.Fatalf("shot %d score=%v 未超阈值", i, s.Score)
		}
		prev = s.T
	}
	// 高阈值单调性:阈值越高边界越少
	a2, err := Analyze(ctx, r, master, 0.6)
	if err != nil {
		t.Fatalf("Analyze(0.6): %v", err)
	}
	if len(a2.Shots) > len(a.Shots) {
		t.Fatalf("阈值 0.6 边界 %d 多于阈值 0.3 的 %d", len(a2.Shots), len(a.Shots))
	}
}
