// Package pidland 把服务进程 PID 落渠道配置根:正常共享模式同步写三渠道，
// user 使用 pids 子目录，dev/admin 保持配置根；显式 state-dir 保持隔离。
// 中心主进程、shim 会话与组件子进程共用，供停止脚本与重启检查判活。
package pidland

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Registry struct {
	roots   []string
	channel string
}

// New 解析落点根:explicit 时仅状态目录,否则三渠道配置根;home 解析失败回落状态目录。
// channel 非空表示按端独立进程:只落该端最终 PID 目录，user 额外进入 pids。
func New(stateDir string, explicit bool, channel string) *Registry {
	if explicit || channel != "" {
		return &Registry{roots: []string{channelPIDRoot(stateDir, channel)}, channel: channel}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return &Registry{roots: []string{stateDir}}
	}
	roots := make([]string, 0, 3)
	for _, ch := range []string{"user", "dev", "admin"} {
		root := filepath.Join(home, ".fengshen", "slicer", ch)
		roots = append(roots, channelPIDRoot(root, ch))
	}
	return &Registry{roots: roots}
}

func channelPIDRoot(configRoot, channel string) string {
	if channel == "user" {
		return filepath.Join(configRoot, "pids")
	}
	return configRoot
}

// CenterPIDName 中心主进程 PID 文件名:user 无渠道后缀，dev/admin 保持旧名，
// 共享旧模式沿用 model_center.pid。
func (r *Registry) CenterPIDName() string {
	if r.channel == "user" {
		return "model-center.pid"
	}
	if r.channel != "" {
		return "model-center-" + r.channel + ".pid"
	}
	return "model_center.pid"
}

// ShimPIDName shim 会话 PID 文件名:按端独立进程每端一个文件(内容判活防误删),
// 共享旧模式按会话区分。
func (r *Registry) ShimPIDName(mode string, pid int) string {
	if r.channel == "user" {
		return "model-shim.pid"
	}
	if r.channel != "" {
		return "model-shim-" + r.channel + ".pid"
	}
	return "shim-" + mode + "-" + strconv.Itoa(pid) + ".pid"
}

func (r *Registry) Roots() []string { return append([]string(nil), r.roots...) }

// FromRoots 直接用调用方解析好的落点根。shim 子进程不继承 USERPROFILE,无法自行
// 推导渠道根,由中心把确切根列表下发,保证组件 PID 与中心/shim 落同一处。
func FromRoots(roots []string) *Registry {
	return &Registry{roots: append([]string(nil), roots...)}
}

// Write 把 pid 写入各落点的 name 文件(父目录自动创建)。
func (r *Registry) Write(name string, pid int) error {
	var first error
	for _, root := range r.roots {
		if err := os.MkdirAll(root, 0o700); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Remove 删除各落点的 name,仅当内容仍是该 pid——重启竞态下不误删后继实例。
// 强杀不走这里,读取方必须自行判活。
func (r *Registry) Remove(name string, pid int) {
	for _, root := range r.roots {
		path := filepath.Join(root, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(raw)) != strconv.Itoa(pid) {
			continue
		}
		_ = os.Remove(path)
	}
}
