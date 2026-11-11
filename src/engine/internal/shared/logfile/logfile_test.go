package logfile

// 任务 10.6:脱敏断言 + debug 丢弃 + 滚动。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/shared/build"
)

func TestSanitize(t *testing.T) {
	cases := []struct{ in, want string }{
		// 授权码前4后4
		{"激活授权码 ABCD-EFGH-JKLM-NPQR 成功", "激活授权码 ABCD-****-****-NPQR 成功"},
		// 机器码(SHA-256 hex)前8
		{"mh=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef 校验通过", "mh=01234567… 校验通过"},
		// 机器码源头 ToUpper,大写同样要命中 reHash 而非被 reB64 吞成 [b64]
		{"device=" + strings.Repeat("F70E111122223333", 4) + " 已绑定", "device=F70E1111… 已绑定"},
		// param_key / 参数包 base64 段整体抹掉
		{"key=" + strings.Repeat("aB1+", 12) + "== 落盘", "key=[b64] 落盘"},
		{"key=" + strings.Repeat("aB1-_", 10) + " 落盘", "key=[b64] 落盘"},
		{"download=https://cdn.hailuoai.com/v.mp4?signature=http-secret&part=1&X-Amz-Credential=credential-value",
			"download=https://cdn.hailuoai.com/v.mp4?signature=[redacted]&part=1&X-Amz-Credential=[redacted]"},
		// 普通文本不动
		{"版本 3 成功 (12.5MB)", "版本 3 成功 (12.5MB)"},
	}
	for _, c := range cases {
		if got := Sanitize(c.in); got != c.want {
			t.Errorf("Sanitize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// 敏感串全文 grep 断言:脱敏后不得残留完整授权码/完整 hash(含大写机器码)/长 base64
	upperMachine := strings.Repeat("F70E111122223333", 4)
	dirty := "授权码 WXYZ-2345-BCDF-GHJK,hash=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa,dev=" +
		upperMachine + ",pk=" + strings.Repeat("Zz9/", 11) + "="
	out := Sanitize(dirty)
	for _, bad := range []string{"WXYZ-2345-BCDF-GHJK", strings.Repeat("a", 64), upperMachine, strings.Repeat("Zz9/", 11)} {
		if strings.Contains(out, bad) {
			t.Errorf("脱敏后仍含敏感串 %q: %s", bad, out)
		}
	}
	if !strings.Contains(out, "dev=F70E1111…") {
		t.Errorf("大写机器码应命中 reHash 保留前8: %s", out)
	}
}

func TestWriteDropsDebugInUserFlavor(t *testing.T) {
	dir := t.TempDir()
	lf, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	lf.Write("debug", "内部诊断行")
	lf.Write("info", "普通信息行")
	lf.Close()
	data, _ := os.ReadFile(filepath.Join(dir, "logs", "app.log"))
	s := string(data)
	if strings.Contains(s, "内部诊断行") {
		t.Fatalf("user flavor 不应写 debug 行: %s", s)
	}
	if !strings.Contains(s, "[info] 普通信息行") {
		t.Fatalf("应写 info 行: %s", s)
	}

	// internal flavor 保留 debug
	old := build.Flavor
	build.Flavor = "internal"
	defer func() { build.Flavor = old }()
	lf2, _ := Open(dir)
	lf2.Write("debug", "内部诊断行")
	lf2.Close()
	data, _ = os.ReadFile(filepath.Join(dir, "logs", "app.log"))
	if !strings.Contains(string(data), "[debug] 内部诊断行") {
		t.Fatalf("internal flavor 应写 debug 行: %s", string(data))
	}
}

func TestRotation(t *testing.T) {
	old := maxSize
	maxSize = 128 // 调小触发滚动
	defer func() { maxSize = old }()

	dir := t.TempDir()
	lf, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	for i := 0; i < 10; i++ {
		lf.Write("info", strings.Repeat("x", 40))
	}
	lf.Close()
	ents, _ := os.ReadDir(filepath.Join(dir, "logs"))
	var appLog, rolled bool
	for _, e := range ents {
		if e.Name() == "app.log" {
			appLog = true
		}
		if strings.HasPrefix(e.Name(), "app-") {
			rolled = true
		}
	}
	if !appLog || !rolled {
		t.Fatalf("应滚动出 app-*.log 并重开 app.log: %v", ents)
	}
}
