package main

// 任务 9.6:授权闸门(409/排队拦截)与假 Verifier 三态挂钩测试。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/internal/build"
	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/store"
)

// 带授权闸门的测试 server:fake cardserver 按脚本应答 verify;exeDir 落一张 cardkey.json。
func newGatedServer(t *testing.T, verifyResp map[string]any) *server {
	t.Helper()
	// 测试等同内部构建:允许 http httptest(checkServer 的 https 闸只卡 user 发布版);
	// 用 Cleanup 恢复,不影响同包 TestHubNormalize 对 user flavor 的断言
	oldFlavor := build.Flavor
	build.Flavor = "internal"
	t.Cleanup(func() { build.Flavor = oldFlavor })
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/admin/") {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(verifyResp)
	}))
	t.Cleanup(srv.Close)

	// cardkey.json(machine_hash 与 fake 服务端期望一致即可,fake 不校验)
	pk := []byte("0123456789abcdef0123456789abcdef")
	kf, err := cardkey.NewKeyFile("AAAA-BBBB-CCCC-DDDD", "mh-test", pk, time.Now().Unix(), time.Now().Unix()+86400, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := cardkey.SaveKeyFile(root, kf); err != nil {
		t.Fatal(err)
	}

	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	s.runner = ffmpeg.NewRunner(filepath.Join(root, "bin"))
	s.guard = &cardkey.Guard{
		ExeDir: root,
		Client: &cardkey.Client{BaseURL: srv.URL, Sleep: func(time.Duration) {}},
		// 注入机器码采集:与落盘的 mh-test 一致(否则机器指纹闸判定变更而擦除)
		MachineIDFunc: func() (string, bool, error) { return "mh-test", false, nil },
		HardwareFunc: func() ([]cardkey.HardwareFingerprint, error) {
			return []cardkey.HardwareFingerprint{{Type: cardkey.HardwareSMBIOSUUID, Hash: strings.Repeat("A", 64)}}, nil
		},
	}
	return s
}

// 闸门:verify 拒(封禁)→ handleTaskRun 409 + 中文提示;排队调度同路径拦截(标失败)
func TestAuthGate(t *testing.T) {
	s := newGatedServer(t, map[string]any{"ok": false, "code": "CARD_BANNED", "message": "已封禁"})
	s.ffPhase = ffReady // ffmpeg 就绪,排除 ff 闸门干扰

	wd := filepath.Join(s.exeDir, "workspace", "tasks", "1")
	os.MkdirAll(wd, 0o755)
	id, err := s.taskDB.CreateTask(&store.Task{
		Name: "t", SrcDir: filepath.Join(s.exeDir, "素材"), EpisodeRegex: `^第(\d+)集\.mp4$`,
		OutName: "a-{seq}.mp4", Target: 1, ParamsJSON: "{}", WorkDir: wd,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 直接运行 → 409 + 封禁中文提示
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks/"+itoa(id)+"/run", nil))
	if rec.Code != 409 {
		t.Fatalf("封禁应 409, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "封禁") {
		t.Fatalf("应含中文提示: %s", rec.Body.String())
	}

	// 排队调度同闸门:调度即失败(不留在队列)
	s.taskDB.SetStatus(id, store.TaskQueued)
	s.startNextQueued()
	tk, _ := s.taskDB.GetTask(id)
	if tk.Status != store.TaskFailed {
		t.Fatalf("排队任务过闸门失败应标 failed: %s", tk.Status)
	}
}

// 未激活(无 cardkey.json)→ 409 提示激活
func TestAuthGateNotActivated(t *testing.T) {
	oldFlavor := build.Flavor
	build.Flavor = "internal" // 允许 http 假地址过 checkServer
	t.Cleanup(func() { build.Flavor = oldFlavor })
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	s.runner = ffmpeg.NewRunner(filepath.Join(root, "bin"))
	s.ffPhase = ffReady
	// guard 指向假地址即可:未激活在本地 keyfile 处就拒,不发请求
	s.guard = &cardkey.Guard{ExeDir: root,
		Client: &cardkey.Client{BaseURL: "http://127.0.0.1:1", Sleep: func(time.Duration) {}}}

	wd := filepath.Join(root, "workspace", "tasks", "1")
	os.MkdirAll(wd, 0o755)
	id, _ := s.taskDB.CreateTask(&store.Task{
		Name: "t", SrcDir: src, EpisodeRegex: `^第(\d+)集\.mp4$`,
		OutName: "a-{seq}.mp4", Target: 1, ParamsJSON: "{}", WorkDir: wd,
	})
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks/"+itoa(id)+"/run", nil))
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "激活") {
		t.Fatalf("未激活应 409 且提示激活: %d %s", rec.Code, rec.Body.String())
	}
}

func itoa(v int64) string {
	return strings.TrimSpace(jsonNumber(v))
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
