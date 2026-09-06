package master

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
