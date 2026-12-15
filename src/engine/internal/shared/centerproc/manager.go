package centerproc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/engine/modelclient"
)

// Manager 持有该端中心 Supervisor,按 PID 检查机制重建连接(2026-11-16 拍板):
// 连接失败先查 pid 进程;缺失/死亡则重启+延时确认;确认存活后通过 pid 核验
// 监听端口归属再连接,不盲连固定端口。被动 status/deps 投影不经此路径。
type Manager struct {
	ch            string
	configRoot    string
	runtimeBinDir string

	// Port 期望监听端口(默认渠道端口);StartFn 拉起接缝,测试可替换。
	Port    int
	StartFn func(ch, configRoot, runtimeBinDir string) (*Supervisor, error)

	mu       sync.Mutex
	sup      *Supervisor
	startErr error
}

func NewManager(ch, configRoot, runtimeBinDir string) *Manager {
	return &Manager{
		ch: ch, configRoot: configRoot, runtimeBinDir: runtimeBinDir,
		Port:    modelclient.ChannelPort(ch),
		StartFn: Start,
	}
}

// Start 启动期拉起;失败留痕不阻断引擎(模型功能降级,UI 可见不可用)。
// 显式外部中心地址(env)由运营方/调试脚本托管:不拉起本地中心,避免在正式
// 端口多起一个用不到的进程并与同端安装版争端口。Ensure 同语义:只探测不重启。
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sup != nil {
		return nil
	}
	if strings.TrimSpace(os.Getenv(modelclient.BaseURLEnv)) != "" {
		return nil
	}
	m.sup, m.startErr = m.StartFn(m.ch, m.configRoot, m.runtimeBinDir)
	return m.startErr
}

// StartErr 启动期拉起失败留痕,deps 投影据此归因「未交付」等根因。
func (m *Manager) StartErr() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.startErr
}

// Close 引擎退出时回收中心整树。
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sup != nil {
		m.sup.Close()
		m.sup = nil
	}
}

func (m *Manager) pidPath() string {
	if m.ch == "user" {
		return filepath.Join(m.configRoot, "pids", "model-center.pid")
	}
	return filepath.Join(m.configRoot, "model-center-"+m.ch+".pid")
}

func readCenterPID(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

const (
	aliveWait = 8 * time.Second
	readyWait = 20 * time.Second
	tick      = 500 * time.Millisecond
)

// Ensure 确认中心可达:probe 为调用方按配置地址做的健康探测。
// 探测成功直接返回;失败进入 PID 链——活 pid 等待就绪并核验端口归属,
// 死 pid/残留 pid 重启+延时确认+pid 查端口。env 显式指定地址时地址由
// 运营方管理,只延时重试不重启。
func (m *Manager) Ensure(ctx context.Context, probe func(context.Context) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if probe(ctx) == nil {
		// 探测成功不等于身份可信:端口可能被改名实验二进制或无关服务占用,
		// 盲连会把后续协议错误报成笼统「身份未确认」。占用者非受信中心映像时
		// 拒绝并归因身份不匹配。env 地址由运营方管理保持信任;受信映像但 pid
		// 不匹配的手动中心(run.bat 独立实例)维持兼容,由能力协议校验兜底。
		if strings.TrimSpace(os.Getenv(modelclient.BaseURLEnv)) == "" {
			if owner, taken := portOwner(m.Port); taken && !centerImage(owner) {
				return errors.New("center_identity_mismatch")
			}
		}
		return nil
	}
	if strings.TrimSpace(os.Getenv(modelclient.BaseURLEnv)) != "" {
		return m.poll(ctx, aliveWait, func() bool { return probe(ctx) == nil })
	}
	pid, ok := readCenterPID(m.pidPath())
	alive := ok && processAlive(pid) && centerImage(pid)
	if alive {
		err := m.poll(ctx, aliveWait, func() bool {
			return ownsPort(pid, m.Port) && probe(ctx) == nil
		})
		if err == nil {
			return nil
		}
		if owner, taken := portOwner(m.Port); taken && owner != pid {
			return errors.New("center_port_conflict")
		}
		if !m.owned(pid) {
			return errors.New("center_unavailable")
		}
		// 自有中心挂死:整树回收后重拉。
	}
	return m.relaunch(ctx, probe)
}

func (m *Manager) owned(pid int) bool {
	return m.sup != nil && m.sup.PID() == pid
}

func (m *Manager) poll(ctx context.Context, wait time.Duration, ok func() bool) error {
	deadline := time.Now().Add(wait)
	for {
		if ok() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return errors.New("center_unavailable")
		}
		time.Sleep(tick)
	}
}

func (m *Manager) relaunch(ctx context.Context, probe func(context.Context) error) error {
	if m.sup != nil {
		m.sup.Close()
		m.sup = nil
	}
	sup, err := m.StartFn(m.ch, m.configRoot, m.runtimeBinDir)
	m.startErr = err
	if err != nil {
		return err
	}
	m.sup = sup
	pid := sup.PID()
	deadline := time.Now().Add(readyWait)
	for {
		if ownsPort(pid, m.Port) && probe(ctx) == nil {
			return nil
		}
		if !processAlive(pid) || !centerImage(pid) {
			return errors.New("center_start_failed")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return errors.New("center_start_timeout")
		}
		time.Sleep(tick)
	}
}
