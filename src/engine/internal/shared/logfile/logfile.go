// Package logfile 本地滚动日志:exeDir/logs/app.log,超 4MB 滚动为
// app-YYYYMMDD-HHMMSS.log(最多留 10 个),全部行脱敏后落盘。
//
// 脱敏规则(requirements 13.4):
//   - 授权码 XXXX-XXXX-XXXX-XXXX → 前4后4(XXXX-****-****-XXXX)
//   - 机器码等 64 位 hex(源头 ToUpper,故大小写都要认)→ 前8 + …
//   - 任意 ≥40 字符的 base64 串(param_key/参数包 iv/ct/tag)→ [b64]
//
// user flavor 不写 debug 行(引擎 emit 已在源头丢弃,此处双保险);
// internal flavor(build.IsInternal)保留 debug。
package logfile

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"fengshen-slicer/engine/internal/shared/build"
)

const keepFiles = 10 // 滚动历史最多留 10 个

// maxSize 单文件上限(var 供测试调小)。
var maxSize int64 = 4 << 20

var (
	reCardKey   = regexp.MustCompile(`\b([A-Z0-9]{4})-[A-Z0-9]{4}-[A-Z0-9]{4}-([A-Z0-9]{4})\b`)
	reHash      = regexp.MustCompile(`\b([0-9a-fA-F]{8})[0-9a-fA-F]{56}\b`)
	reB64       = regexp.MustCompile(`[A-Za-z0-9+/_-]{40,}={0,2}`)
	reURLSecret = regexp.MustCompile(`(?i)([?&](?:signature|sig|token|access_token|job_access_token|x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature)=)[^&\s"'}]+`)
)

// Sanitize 单行脱敏(顺序敏感:先 hex hash 再 base64,hash 串也是 base64 字符集)。
func Sanitize(s string) string {
	s = reCardKey.ReplaceAllString(s, "$1-****-****-$2")
	s = reHash.ReplaceAllString(s, "$1…")
	s = reURLSecret.ReplaceAllString(s, "$1[redacted]")
	s = reB64.ReplaceAllString(s, "[b64]")
	return s
}

// Logger 滚动日志文件(写失败静默降级,绝不影响引擎)。
type Logger struct {
	mu   sync.Mutex
	dir  string
	f    *os.File
	size int64
}

// Open 打开(或创建)exeDir/logs/app.log;目录创建失败返回 error(调用方降级)。
func Open(exeDir string) (*Logger, error) {
	dir := filepath.Join(exeDir, "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	l := &Logger{dir: dir}
	if err := l.openLocked(); err != nil {
		return nil, err
	}
	l.prune()
	return l, nil
}

func (l *Logger) openLocked() error {
	f, err := os.OpenFile(filepath.Join(l.dir, "app.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	st, _ := f.Stat()
	l.f = f
	if st != nil {
		l.size = st.Size()
	}
	return nil
}

// Write 写一行日志(level 为空按 info);user flavor 丢 debug 行。
func (l *Logger) Write(level, msg string) {
	if level == "" {
		level = "info"
	}
	if level == "debug" && !build.IsInternal() {
		return
	}
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), level, Sanitize(msg))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return
	}
	if l.size > maxSize {
		l.rotateLocked()
	}
	if n, err := l.f.WriteString(line); err == nil {
		l.size += int64(n)
	}
}

// rotateLocked 关闭当前文件并改名为带时间戳的历史文件,重开新 app.log。
func (l *Logger) rotateLocked() {
	l.f.Close()
	stamp := time.Now().Format("20060102-150405")
	os.Rename(filepath.Join(l.dir, "app.log"), filepath.Join(l.dir, "app-"+stamp+".log"))
	l.size = 0
	if err := l.openLocked(); err != nil {
		l.f = nil // 重开失败则静默丢行,不影响引擎
	}
	l.prune()
}

// prune 历史滚动文件只留最新 keepFiles 个。
func (l *Logger) prune() {
	ents, err := os.ReadDir(l.dir)
	if err != nil {
		return
	}
	var olds []string
	for _, e := range ents {
		name := e.Name()
		if len(name) > 5 && name[:4] == "app-" && filepath.Ext(name) == ".log" {
			olds = append(olds, name)
		}
	}
	sort.Strings(olds) // 时间戳命名,字典序=时间序
	for i := 0; i < len(olds)-keepFiles; i++ {
		os.Remove(filepath.Join(l.dir, olds[i]))
	}
}

func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}
