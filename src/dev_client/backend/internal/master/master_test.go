package master

import (
	"strings"
	"testing"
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
