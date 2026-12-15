package centerproc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"fengshen-slicer/engine/modelclient"
)

// TestHelperCenter 是真实子进程替身:写 pid(模拟中心 pidland)、按 env 端口监听,
// 供判活/镜像/端口归属链路真跑。非 helper 模式直接返回。
func TestHelperCenter(t *testing.T) {
	if os.Getenv("CENTERPROC_HELPER") != "1" {
		return
	}
	if pf := os.Getenv("CENTERPROC_HELPER_PIDFILE"); pf != "" {
		if err := os.MkdirAll(filepath.Dir(pf), 0o700); err != nil {
			os.Exit(3)
		}
		if err := os.WriteFile(pf, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
			os.Exit(3)
		}
	}
	if os.Getenv("CENTERPROC_HELPER_EXIT") == "1" {
		os.Exit(0)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("CENTERPROC_HELPER_PORT"))
	if err != nil {
		os.Exit(3)
	}
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			c.Close()
		}
	}()
	select {}
}

func helperCmd(t *testing.T, port int, pidfile string, exit bool) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=TestHelperCenter")
	cmd.Env = append(os.Environ(),
		"CENTERPROC_HELPER=1",
		"CENTERPROC_HELPER_PORT="+strconv.Itoa(port),
		"CENTERPROC_HELPER_PIDFILE="+pidfile,
		"CENTERPROC_HELPER_EXIT="+strconv.Itoa(boolInt(exit)),
	)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func killCleanup(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
}

// helperImage 把镜像核验名换成测试二进制,复用真实 QueryFullProcessImageName 链路。
func helperImage(t *testing.T) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := centerImageName
	centerImageName = filepath.Base(exe)
	t.Cleanup(func() { centerImageName = old })
}

func tcpProbe(port int) func(context.Context) error {
	return func(context.Context) error {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if err != nil {
			return err
		}
		return c.Close()
	}
}

func centerPIDPath(root, ch string) string {
	return NewManager(ch, root, "").pidPath()
}

func writePID(t *testing.T, root, ch string, pid int) {
	t.Helper()
	path := centerPIDPath(root, ch)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestManagerPIDPathByChannel(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct{ ch, want string }{
		{"user", filepath.Join(root, "pids", "model-center.pid")},
		{"dev", filepath.Join(root, "model-center-dev.pid")},
		{"admin", filepath.Join(root, "model-center-admin.pid")},
	} {
		if got := centerPIDPath(root, tc.ch); got != tc.want {
			t.Fatalf("%s pid path=%q want=%q", tc.ch, got, tc.want)
		}
	}
}

func TestEnsureIgnoresLegacyUserPID(t *testing.T) {
	helperImage(t)
	root := t.TempDir()
	legacyPath := filepath.Join(root, "model-center-user.pid")
	legacy := helperCmd(t, 0, legacyPath, false)
	if err := legacy.Start(); err != nil {
		t.Fatal(err)
	}
	killCleanup(t, legacy)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if pid, ok := readCenterPID(legacyPath); ok && pid == legacy.Process.Pid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("legacy helper never wrote its pid")
		}
		time.Sleep(20 * time.Millisecond)
	}

	port := freePort(t)
	m := NewManager("user", root, "")
	m.Port = port
	starts := 0
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		starts++
		cmd := helperCmd(t, port, m.pidPath(), false)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		killCleanup(t, cmd)
		return &Supervisor{cmd: cmd}, nil
	}
	if err := m.Ensure(context.Background(), tcpProbe(port)); err != nil {
		t.Fatalf("legacy user pid must not block relaunch: %v", err)
	}
	if starts != 1 {
		t.Fatalf("expected exactly one relaunch, got %d", starts)
	}
	if pid, ok := readCenterPID(m.pidPath()); !ok || pid != m.sup.PID() {
		t.Fatalf("new user pid not read from pids: pid=%d ok=%v", pid, ok)
	}
	m.Close()
}

func TestEnsureDeadPIDRelaunchesAndConfirmsPort(t *testing.T) {
	helperImage(t)
	root := t.TempDir()
	port := freePort(t)
	dead := helperCmd(t, 0, "", true)
	if err := dead.Start(); err != nil {
		t.Fatal(err)
	}
	_ = dead.Wait()
	writePID(t, root, "user", dead.Process.Pid)

	m := NewManager("user", root, "")
	m.Port = port
	starts := 0
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		starts++
		cmd := helperCmd(t, port, centerPIDPath(root, "user"), false)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		killCleanup(t, cmd)
		return &Supervisor{cmd: cmd}, nil
	}
	if err := m.Ensure(context.Background(), tcpProbe(port)); err != nil {
		t.Fatalf("ensure after dead pid: %v", err)
	}
	if starts != 1 {
		t.Fatalf("expected exactly one relaunch, got %d", starts)
	}
	if !ownsPort(m.sup.PID(), port) {
		t.Fatal("relaunched center does not own expected port")
	}
	m.Close()
}

func TestEnsureAliveHealthyNeverRestarts(t *testing.T) {
	helperImage(t)
	root := t.TempDir()
	port := freePort(t)
	cmd := helperCmd(t, port, centerPIDPath(root, "user"), false)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killCleanup(t, cmd)
	deadline := time.Now().Add(3 * time.Second)
	for !ownsPort(cmd.Process.Pid, port) {
		if time.Now().After(deadline) {
			t.Fatal("helper never bound port")
		}
		time.Sleep(50 * time.Millisecond)
	}

	m := NewManager("user", root, "")
	m.Port = port
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		t.Error("healthy center must not be restarted")
		return nil, errors.New("unexpected start")
	}
	if err := m.Ensure(context.Background(), tcpProbe(port)); err != nil {
		t.Fatalf("ensure healthy: %v", err)
	}
}

func TestEnsurePortSquatterReportsConflictWithoutRestart(t *testing.T) {
	helperImage(t)
	root := t.TempDir()
	port := freePort(t)
	squatter := helperCmd(t, port, "", false)
	if err := squatter.Start(); err != nil {
		t.Fatal(err)
	}
	killCleanup(t, squatter)
	idle := helperCmd(t, 0, centerPIDPath(root, "user"), false)
	if err := idle.Start(); err != nil {
		t.Fatal(err)
	}
	killCleanup(t, idle)
	deadline := time.Now().Add(3 * time.Second)
	for !ownsPort(squatter.Process.Pid, port) {
		if time.Now().After(deadline) {
			t.Fatal("squatter never bound port")
		}
		time.Sleep(50 * time.Millisecond)
	}

	m := NewManager("user", root, "")
	m.Port = port
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		t.Error("port squatter must not trigger restart or blind connect")
		return nil, errors.New("unexpected start")
	}
	err := m.Ensure(context.Background(), func(context.Context) error { return errors.New("down") })
	if err == nil || err.Error() != "center_port_conflict" {
		t.Fatalf("expected center_port_conflict, got %v", err)
	}
}

func TestEnsureRelaunchFailFastOnChildExit(t *testing.T) {
	helperImage(t)
	root := t.TempDir()
	port := freePort(t)
	writePID(t, root, "user", 4000000)

	m := NewManager("user", root, "")
	m.Port = port
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		cmd := helperCmd(t, port, "", true)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return &Supervisor{cmd: cmd}, nil
	}
	start := time.Now()
	err := m.Ensure(context.Background(), tcpProbe(port))
	if err == nil || err.Error() != "center_start_failed" {
		t.Fatalf("expected center_start_failed, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("fail-fast did not trigger on child exit")
	}
	m.Close()
}

// 探测成功但端口占用者非受信中心映像(改名实验二进制/无关服务):拒绝盲连,
// 归因 center_identity_mismatch,不得重启也不得当作健康中心放行。
func TestEnsureProbeSuccessRejectsForeignImage(t *testing.T) {
	root := t.TempDir()
	port := freePort(t)
	squatter := helperCmd(t, port, "", false)
	if err := squatter.Start(); err != nil {
		t.Fatal(err)
	}
	killCleanup(t, squatter)
	deadline := time.Now().Add(3 * time.Second)
	for !ownsPort(squatter.Process.Pid, port) {
		if time.Now().After(deadline) {
			t.Fatal("squatter never bound port")
		}
		time.Sleep(50 * time.Millisecond)
	}

	m := NewManager("user", root, "")
	m.Port = port
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		t.Error("foreign image on healthy probe must not trigger restart")
		return nil, errors.New("unexpected start")
	}
	err := m.Ensure(context.Background(), tcpProbe(port))
	if err == nil || err.Error() != "center_identity_mismatch" {
		t.Fatalf("expected center_identity_mismatch, got %v", err)
	}
}

// env 显式外部中心地址:启动期不拉起本地中心,正式端口不被占用。
func TestManagerStartSkipsWhenExternalURL(t *testing.T) {
	t.Setenv(modelclient.BaseURLEnv, "http://127.0.0.1:18222")
	m := NewManager("dev", t.TempDir(), "")
	starts := 0
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		starts++
		return nil, errors.New("unexpected start")
	}
	if err := m.Start(); err != nil {
		t.Fatalf("external url start: %v", err)
	}
	if starts != 0 {
		t.Fatalf("external url must not spawn local center, starts=%d", starts)
	}
	if m.StartErr() != nil {
		t.Fatalf("skipped start must not leave error: %v", m.StartErr())
	}
}

func TestEnsureEnvOverrideRetriesWithoutRestart(t *testing.T) {
	t.Setenv(modelclient.BaseURLEnv, "http://127.0.0.1:9")
	root := t.TempDir()
	m := NewManager("dev", root, "")
	m.StartFn = func(ch, configRoot, runtimeBinDir string) (*Supervisor, error) {
		t.Error("env-managed address must not be restarted")
		return nil, errors.New("unexpected start")
	}
	calls := 0
	err := m.Ensure(context.Background(), func(context.Context) error {
		calls++
		if calls < 3 {
			return errors.New("transient")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("env retry: %v", err)
	}
}

func TestReadCenterPIDRejectsGarbage(t *testing.T) {
	root := t.TempDir()
	path := centerPIDPath(root, "user")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"", "abc", "-5", "0"} {
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := readCenterPID(path); ok {
			t.Fatalf("garbage pid accepted: %q", raw)
		}
	}
	if err := os.WriteFile(path, []byte(" 4242 \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pid, ok := readCenterPID(path); !ok || pid != 4242 {
		t.Fatalf("valid pid rejected: %d %v", pid, ok)
	}
}
