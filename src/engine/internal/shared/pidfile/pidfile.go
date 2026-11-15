// Package pidfile 把服务进程 PID 落渠道配置根(~/.fengshen/slicer/<channel>),
// 供停止脚本与重启检查读取。UI 直接拉起的引擎不经启动脚本,故由进程自己登记。
package pidfile

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Write 把当前进程 PID 写入 path(父目录自动创建)。
func Write(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
}

// Remove 删除 pid 文件,仅当内容仍是本进程 PID——重启竞态下不误删后继实例。
// 强杀不走这里,读取方必须自行判活。
func Remove(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if strings.TrimSpace(string(raw)) != strconv.Itoa(os.Getpid()) {
		return
	}
	_ = os.Remove(path)
}
