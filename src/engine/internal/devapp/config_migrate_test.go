package devapp

// 旧全量 config.json 的启动迁移:先 seeding 参数库再改写磁盘,备份原文件;
// 二次启动幂等;任一步失败保留原文件、记非致命告警、不阻断引擎。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/engine"
)

// legacyFullConfigBytes 旧开发版落盘形态:完整七域 + 任务级标量 + env(含已下线的 ffmpeg_url)。
func legacyFullConfigBytes(t *testing.T) []byte {
	t.Helper()
	cfg := configfixture.FullConfig()
	cfg.OutName = "捕蟹王-{seq:03d}.mp4"
	cfg.Env.Font = "msyh.ttc"
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	var master map[string]any
	if err := json.Unmarshal(object["master"], &master); err != nil {
		t.Fatal(err)
	}
	clip := map[string]any{}
	for _, key := range []string{"cropping", "bookends", "transition", "shuffle_align_shot", "scene_threshold", "avoid_bad_frames", "black_min_dur", "black_pix_th", "freeze_min_dur", "seg_black_budget"} {
		clip[key] = master[key]
		delete(master, key)
	}
	object["master"], _ = json.Marshal(master)
	object["clip"], _ = json.Marshal(clip)
	var env map[string]any
	if err := json.Unmarshal(object["env"], &env); err != nil {
		t.Fatal(err)
	}
	env["ffmpeg_url"] = "https://example.invalid/ffmpeg.zip"
	envRaw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	object["env"] = envRaw
	out, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func newMigrateTestServer(t *testing.T, withDB bool) (*server, string) {
	t.Helper()
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	if withDB {
		s.initTaskDB()
		t.Cleanup(func() { s.taskDB.Close() })
	}
	return s, root
}

func subscribeLogs(s *server) chan engine.Event {
	events := make(chan engine.Event, 64)
	s.hub.mu.Lock()
	s.hub.clients[events] = struct{}{}
	s.hub.mu.Unlock()
	return events
}

func drainLogs(events chan engine.Event) []string {
	var out []string
	for {
		select {
		case ev := <-events:
			out = append(out, ev.Msg)
		default:
			return out
		}
	}
}

func backupsOf(t *testing.T, cfgPath string) []string {
	t.Helper()
	matches, err := filepath.Glob(cfgPath + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func TestMigrateLegacyFullSeedsParamsAndWritesProjection(t *testing.T) {
	s, _ := newMigrateTestServer(t, true)
	legacy := legacyFullConfigBytes(t)
	if err := os.WriteFile(s.cfgPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	events := subscribeLogs(s)

	s.migrateLocalConfigAtStartup()

	// 备份原文件逐字节保留
	baks := backupsOf(t, s.cfgPath)
	if len(baks) != 1 {
		t.Fatalf("应产生一份备份,得 %v", baks)
	}
	got, err := os.ReadFile(baks[0])
	if err != nil || string(got) != string(legacy) {
		t.Fatalf("备份应逐字节等于原文件: %v", err)
	}
	// 参数库 seeding 出 v1,且不含已下线的 env.ffmpeg_url
	v, err := s.taskDB.LatestConfigVersion()
	if err != nil || v != 1 {
		t.Fatalf("应 seeding 出 v1: %d %v", v, err)
	}
	payload, ok, err := s.taskDB.GetConfigHistory(1)
	if err != nil || !ok {
		t.Fatalf("取 seeding 版本: %v", err)
	}
	if strings.Contains(payload, "ffmpeg_url") {
		t.Fatal("seeding 参数不应保留已下线的 env.ffmpeg_url")
	}
	if err := config.RequireFullSchema([]byte(payload)); err != nil {
		t.Fatalf("seeding 参数应是完整七域: %v", err)
	}
	// 磁盘只剩本地投影:秘方域取值不得出现
	disk, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.LooksLikeLegacyFull(disk) {
		t.Fatal("迁移后磁盘不应仍是旧全量形态")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(disk, &top); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"clip", "dedup", "encoding", "spec", "concurrency"} {
		if _, exists := top[secret]; exists {
			t.Fatalf("投影不得含秘方域 %s: %s", secret, disk)
		}
	}
	if !strings.Contains(string(disk), "捕蟹王-{seq:03d}.mp4") {
		t.Fatalf("投影应保留任务级标量: %s", disk)
	}
	// 合成视图仍拿得回完整参数
	composed, err := s.composedConfig()
	if err != nil {
		t.Fatal(err)
	}
	if composed.CoreEmpty() {
		t.Fatal("迁移后合成视图不应是零核心")
	}
	if logs := drainLogs(events); len(logs) == 0 || !strings.Contains(logs[len(logs)-1], "seeding 为版本 v1") {
		t.Fatalf("应记迁移成功日志: %v", logs)
	}
}

func TestMigrateLegacyFullIsIdempotent(t *testing.T) {
	s, _ := newMigrateTestServer(t, true)
	if err := os.WriteFile(s.cfgPath, legacyFullConfigBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	s.migrateLocalConfigAtStartup()
	firstBaks := backupsOf(t, s.cfgPath)
	afterFirst, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	s.migrateLocalConfigAtStartup()

	if v, _ := s.taskDB.LatestConfigVersion(); v != 1 {
		t.Fatalf("二次启动不应追加版本: %d", v)
	}
	if baks := backupsOf(t, s.cfgPath); len(baks) != len(firstBaks) {
		t.Fatalf("二次启动不应再备份: %v", baks)
	}
	afterSecond, err := os.ReadFile(s.cfgPath)
	if err != nil || string(afterFirst) != string(afterSecond) {
		t.Fatalf("二次启动不应改写投影: %v", err)
	}
}

// 参数库已有历史且内容与旧文件不同:迁移补记为新版本(不覆盖既有历史)。
func TestMigrateLegacyFullAppendsWhenHistoryDiffers(t *testing.T) {
	s, _ := newMigrateTestServer(t, true)
	if _, err := s.taskDB.AddConfigHistory(`{"older":true}`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.cfgPath, legacyFullConfigBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	s.migrateLocalConfigAtStartup()
	if v, _ := s.taskDB.LatestConfigVersion(); v != 2 {
		t.Fatalf("内容不同应补记为 v2: %d", v)
	}
	if payload, ok, _ := s.taskDB.GetConfigHistory(1); !ok || payload != `{"older":true}` {
		t.Fatalf("既有历史不应被改写: %q", payload)
	}
}

// 参数库逐字节相同则不追加版本(与 PUT 同一去重口径)。
func TestMigrateLegacyFullSkipsIdenticalParams(t *testing.T) {
	s, _ := newMigrateTestServer(t, true)
	legacy := legacyFullConfigBytes(t)
	_, params, err := config.SplitLegacyFull(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskDB.AddConfigHistory(string(params)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.cfgPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	s.migrateLocalConfigAtStartup()
	if v, _ := s.taskDB.LatestConfigVersion(); v != 1 {
		t.Fatalf("参数逐字节相同不应追加版本: %d", v)
	}
	// 仍然要备份并改写投影(磁盘形态迁移与参数去重是两件事)
	if len(backupsOf(t, s.cfgPath)) != 1 {
		t.Fatal("仍应备份原文件")
	}
	disk, _ := os.ReadFile(s.cfgPath)
	if config.LooksLikeLegacyFull(disk) {
		t.Fatal("仍应改写为投影")
	}
}

func TestMigrateKeepsOriginalOnFailure(t *testing.T) {
	legacy := legacyFullConfigBytes(t)
	// 形态判定只看七域是否齐全,所以把 master 换成非对象:仍认作旧全量,但拆分校验必失败
	var object map[string]json.RawMessage
	if err := json.Unmarshal(legacy, &object); err != nil {
		t.Fatal(err)
	}
	object["master"] = json.RawMessage(`123`)
	badShape, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		withDB bool
		body   []byte
		want   string
	}{
		{"参数库不可用", false, legacy, "参数库不可写"},
		{"旧全量但拆不开", true, badShape, "旧配置迁移失败,保留原文件并按默认本地配置运行: master 须为对象"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newMigrateTestServer(t, tc.withDB)
			if err := os.WriteFile(s.cfgPath, tc.body, 0o600); err != nil {
				t.Fatal(err)
			}
			events := subscribeLogs(s)
			s.migrateLocalConfigAtStartup()

			got, err := os.ReadFile(s.cfgPath)
			if err != nil || string(got) != string(tc.body) {
				t.Fatalf("失败必须保留原文件: %v", err)
			}
			if len(backupsOf(t, s.cfgPath)) != 0 {
				t.Fatal("失败不应留下备份")
			}
			if tc.withDB {
				if v, _ := s.taskDB.LatestConfigVersion(); v != 0 {
					t.Fatalf("失败不应 seeding 版本: %d", v)
				}
			}
			logs := strings.Join(drainLogs(events), "\n")
			if !strings.Contains(logs, tc.want) {
				t.Fatalf("应记非致命告警含 %q: %s", tc.want, logs)
			}
		})
	}
}

// 已是投影 / 文件不存在:迁移不做任何事(不备份、不写库)。
func TestMigrateSkipsNonLegacy(t *testing.T) {
	for _, name := range []string{"投影", "缺失"} {
		t.Run(name, func(t *testing.T) {
			s, _ := newMigrateTestServer(t, true)
			if name == "投影" {
				if err := config.SaveLocal(s.cfgPath, config.DefaultLocal()); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(s.cfgPath)
			events := subscribeLogs(s)
			s.migrateLocalConfigAtStartup()
			after, _ := os.ReadFile(s.cfgPath)
			if string(before) != string(after) {
				t.Fatal("非旧全量不应改写文件")
			}
			if len(backupsOf(t, s.cfgPath)) != 0 {
				t.Fatal("非旧全量不应备份")
			}
			if v, _ := s.taskDB.LatestConfigVersion(); v != 0 {
				t.Fatalf("非旧全量不应 seeding: %d", v)
			}
			if logs := drainLogs(events); len(logs) != 0 {
				t.Fatalf("非旧全量不应记日志: %v", logs)
			}
		})
	}
}
