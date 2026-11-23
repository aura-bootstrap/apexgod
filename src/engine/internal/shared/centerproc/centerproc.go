// Package centerproc 按渠道拉起独立模型中心:客户端只共用中心二进制,进程不共用。
// 中心带 --channel/--state-dir 启动;user PID 落配置根 pids/model-center.pid,
// dev/admin 保留配置根带渠道后缀文件。引擎退出经 Job 连中心带 shim/组件整树回收。
package centerproc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"fengshen-slicer/engine/modelclient"
)

// ResolveBin 共享二进制落点:env 覆盖 > assets runtime_bins > exeDir 旁(便携)。
func ResolveBin(runtimeBinDir, exeDir string) (string, error) {
	if v := os.Getenv("FENGSHEN_MODEL_CENTER_BIN"); v != "" {
		return v, nil
	}
	for _, dir := range []string{runtimeBinDir, exeDir} {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, "model-center", "fengshen-model-center.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("center_binary_missing")
}

type Supervisor struct {
	cmd  *exec.Cmd
	job  jobHandle
	logs []*os.File
}

// Start 拉起该端中心并登记生命周期;失败不阻断引擎(模型功能降级,UI 可见不可用)。
func Start(ch, configRoot, runtimeBinDir, exeDir string) (*Supervisor, error) {
	bin, err := ResolveBin(runtimeBinDir, exeDir)
	if err != nil {
		return nil, err
	}
	installRoot := filepath.Dir(filepath.Dir(bin))
	logDir := filepath.Join(configRoot, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil, err
	}
	out, err := os.Create(filepath.Join(logDir, "model-center-"+ch+".out.log"))
	if err != nil {
		return nil, err
	}
	errLog, err := os.Create(filepath.Join(logDir, "model-center-"+ch+".err.log"))
	if err != nil {
		out.Close()
		return nil, err
	}
	cmd := exec.Command(bin,
		"--listen", fmt.Sprintf("127.0.0.1:%d", modelclient.ChannelPort(ch)),
		"--state-dir", configRoot,
		"--channel", ch,
		"--root", installRoot,
		"--root-kind", "installed",
		"--install-root", installRoot,
	)
	cmd.Stdout = out
	cmd.Stderr = errLog
	if err := cmd.Start(); err != nil {
		out.Close()
		errLog.Close()
		return nil, err
	}
	job, err := adoptJob(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		out.Close()
		errLog.Close()
		return nil, err
	}
	return &Supervisor{cmd: cmd, job: job, logs: []*os.File{out, errLog}}, nil
}

// PID 中心主进程 pid,供 PID 检查机制比对端口归属与自有进程判定。
func (s *Supervisor) PID() int {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// Close 引擎退出时回收中心整树(Job KILL_ON_CLOSE),并关日志。
func (s *Supervisor) Close() {
	s.job.close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_, _ = s.cmd.Process.Wait()
	}
	for _, f := range s.logs {
		_ = f.Close()
	}
}