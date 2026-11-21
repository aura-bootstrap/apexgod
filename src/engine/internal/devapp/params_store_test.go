package devapp

// 本地参数库门面:当前参数取最新历史、锁定线路由(阈值最小者胜)、快照缺失回退、
// 逐字节去重、损坏 payload 如实报错。全程零远端。

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/paramlock"
)

// paramsPayload 完整七域 payload,用 target_duration_sec 区分不同版本便于断言取到了哪一份。
func paramsPayload(t *testing.T, targetSec float64) string {
	t.Helper()
	cfg := configfixture.FullConfig()
	cfg.Master.Assembly.TargetDurationSec = targetSec
	raw, err := config.MarshalParams(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func paramsPayloadWithExtraClip(t *testing.T, targetSec float64) string {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(paramsPayload(t, targetSec)), &object); err != nil {
		t.Fatal(err)
	}
	master := object["master"].(map[string]any)
	clip := map[string]any{}
	for _, key := range []string{"cropping", "bookends", "transition"} {
		clip[key] = master[key]
		delete(master, key)
	}
	for _, group := range []string{"shot_alignment", "bad_frame_avoidance"} {
		for key, value := range master[group].(map[string]any) {
			clip[key] = value
		}
		delete(master, group)
	}
	object["clip"] = clip
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func newParamsTestServer(t *testing.T) *server {
	t.Helper()
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	return s
}

func TestCurrentParamsStartsFromDefault(t *testing.T) {
	for _, name := range []string{"无任务库", "空历史"} {
		t.Run(name, func(t *testing.T) {
			var s *server
			if name == "空历史" {
				s = newParamsTestServer(t)
			} else {
				s = &server{hub: newEventHub()}
			}
			c, v, err := s.currentParams()
			if err != nil || v != 0 {
				t.Fatalf("无历史应以默认起步 version=0: %d %v", v, err)
			}
			if c.SecretEmpty() {
				t.Fatal("空参数库应回退管理版完整默认,不得返回空核")
			}
			if c.Master.Assembly.TargetDurationSec != 900 || !c.Encoding.AutomaticEncoding.Enabled ||
				!c.Overlay.TopBand.Enabled || c.Master.Cropping.Mode != "shuffle" {
				t.Fatal("默认参数未对齐管理版")
			}
		})
	}
}

func TestCurrentParamsReadsLatestVersion(t *testing.T) {
	s := newParamsTestServer(t)
	if _, err := s.saveParams([]byte(paramsPayload(t, 900))); err != nil {
		t.Fatal(err)
	}
	v2, err := s.saveParams([]byte(paramsPayload(t, 600)))
	if err != nil || v2 != 2 {
		t.Fatalf("第二次保存应得 v2: %d %v", v2, err)
	}
	c, v, err := s.currentParams()
	if err != nil || v != 2 {
		t.Fatalf("当前参数应是最新版本: %d %v", v, err)
	}
	if c.Master.Assembly.TargetDurationSec != 600 {
		t.Fatalf("应取 v2 的取值: %v", c.Master.Assembly.TargetDurationSec)
	}
}

func TestCurrentParamsRejectsExtraClipWithoutMigration(t *testing.T) {
	s := newParamsTestServer(t)
	historical := paramsPayloadWithExtraClip(t, 900)
	if _, err := s.taskDB.AddConfigHistory(historical); err != nil {
		t.Fatal(err)
	}
	c, v, err := s.currentParams()
	if err == nil || c != nil || v != 1 {
		t.Fatalf("旧 clip 不得迁入当前参数: v=%d config=%+v err=%v", v, c, err)
	}
	stored, ok, err := s.taskDB.GetConfigHistory(1)
	if err != nil || !ok || stored != historical {
		t.Fatalf("读取不得改写物理历史: ok=%v err=%v", ok, err)
	}
}

func TestSaveParamsTreatsExtraClipAsDistinctPayload(t *testing.T) {
	s := newParamsTestServer(t)
	historical := paramsPayloadWithExtraClip(t, 900)
	if _, err := s.taskDB.AddConfigHistory(historical); err != nil {
		t.Fatal(err)
	}
	v, err := s.saveParams([]byte(paramsPayload(t, 900)))
	if err != nil || v != 2 {
		t.Fatalf("clip 与 master 不得判为迁移等值: v=%d err=%v", v, err)
	}
	stored, ok, err := s.taskDB.GetConfigHistory(1)
	if err != nil || !ok || stored != historical {
		t.Fatal("追加当前配置不得改写历史 payload")
	}
}

// 损坏 payload 必须如实报错,不静默降级到默认(否则出片参数悄悄变了)。
func TestCurrentParamsRejectsCorruptPayload(t *testing.T) {
	s := newParamsTestServer(t)
	// 形状校验只看键与对象层级,标量类型错要等到严格解码才暴露
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsPayload(t, 900)), &object); err != nil {
		t.Fatal(err)
	}
	var master map[string]json.RawMessage
	if err := json.Unmarshal(object["master"], &master); err != nil {
		t.Fatal(err)
	}
	var assembly map[string]json.RawMessage
	if err := json.Unmarshal(master["assembly"], &assembly); err != nil {
		t.Fatal(err)
	}
	assembly["target_duration_sec"] = json.RawMessage(`"abc"`)
	master["assembly"], _ = json.Marshal(assembly)
	object["master"], _ = json.Marshal(master)
	badType, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, payload, want string }{
		{"形状不符", `{"master":1}`, "不符合当前 Schema"},
		{"域不完整", `{}`, "不符合当前 Schema"},
		{"非法 JSON", `{"master":`, "不符合当前 Schema"},
		{"标量类型错", string(badType), "解析失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.taskDB.AddConfigHistory(tc.payload); err != nil {
				t.Fatal(err)
			}
			_, _, err := s.currentParams()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应报 %q,得 %v", tc.want, err)
			}
		})
	}
}

func TestParamsForClientWithoutLock(t *testing.T) {
	s := newParamsTestServer(t)
	v, err := s.saveParams([]byte(paramsPayload(t, 900)))
	if err != nil {
		t.Fatal(err)
	}
	core, got, err := s.paramsForClient("2.12.16")
	if err != nil || got != v {
		t.Fatalf("无锁定线应取当前参数: %d %v", got, err)
	}
	if core.Master.Assembly.TargetDurationSec != 900 {
		t.Fatalf("核心域应来自当前参数: %v", core.Master.Assembly.TargetDurationSec)
	}
}

// 单条锁定线:阈值 ≥ 客户端版本即命中,取的是快照而非当前参数。
func TestParamsForClientSingleLock(t *testing.T) {
	s := newParamsTestServer(t)
	locked, err := s.taskDB.AddConfigHistory(paramsPayload(t, 300))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskDB.CreateParamLock(locked, "2.12.16", "local"); err != nil {
		t.Fatal(err)
	}
	// 当前参数随后改成别的值,锁定线必须仍返回旧快照
	if _, err := s.saveParams([]byte(paramsPayload(t, 900))); err != nil {
		t.Fatal(err)
	}
	for _, clientVer := range []string{"2.12.16", "2.12.15", "1.0.0", "0.0.0"} {
		core, v, err := s.paramsForClient(clientVer)
		if err != nil || v != locked {
			t.Fatalf("client=%s 应命中锁定快照 v%d: %d %v", clientVer, locked, v, err)
		}
		if core.Master.Assembly.TargetDurationSec != 300 {
			t.Fatalf("client=%s 应取快照取值: %v", clientVer, core.Master.Assembly.TargetDurationSec)
		}
	}
	// 阈值低于客户端版本:该线服务更老的客户端,本机走当前参数
	core, v, err := s.paramsForClient("2.12.17")
	if err != nil || v == locked {
		t.Fatalf("高于阈值应回落当前参数: %d %v", v, err)
	}
	if core.Master.Assembly.TargetDurationSec != 900 {
		t.Fatalf("应取当前参数取值: %v", core.Master.Assembly.TargetDurationSec)
	}
}

// 多条锁定线:取阈值最小且 ≥ 客户端版本的那条(不是创建序,也不是字典序)。
func TestParamsForClientPicksSmallestThreshold(t *testing.T) {
	s := newParamsTestServer(t)
	// 故意乱序创建,且阈值版本序与字典序不一致(2.9.0 < 2.12.16)
	for _, tc := range []struct {
		threshold string
		target    float64
	}{
		{"2.12.16", 100},
		{"2.9.0", 200},
		{"3.0.0", 300},
	} {
		v, err := s.taskDB.AddConfigHistory(paramsPayload(t, tc.target))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.taskDB.CreateParamLock(v, tc.threshold, "local"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		clientVer string
		want      float64
	}{
		{"2.9.0", 200},
		{"2.10.0", 100},
		{"2.12.16", 100},
		{"2.12.17", 300},
		{"0.0.0", 200},
	} {
		core, _, err := s.paramsForClient(tc.clientVer)
		if err != nil {
			t.Fatalf("client=%s: %v", tc.clientVer, err)
		}
		if core.Master.Assembly.TargetDurationSec != tc.want {
			t.Fatalf("client=%s 应取 %v,得 %v", tc.clientVer, tc.want, core.Master.Assembly.TargetDurationSec)
		}
	}
}

// 上报缺失/空/非字符串版本一律按 0.0.0 处理,命中最小阈值线。
func TestParamsForClientUnknownVersion(t *testing.T) {
	s := newParamsTestServer(t)
	v, err := s.taskDB.AddConfigHistory(paramsPayload(t, 300))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskDB.CreateParamLock(v, "1.0.0", "local"); err != nil {
		t.Fatal(err)
	}
	for _, info := range []map[string]any{
		{},
		{"ver": ""},
		{"ver": "   "},
		{"ver": 123},
		{"ver": nil},
	} {
		raw, err := json.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		var back map[string]any
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		clientVer := paramlock.ClientVersionFrom(back)
		if clientVer != "0.0.0" {
			t.Fatalf("缺失版本应规范化为 0.0.0: %q (info=%v)", clientVer, info)
		}
		core, got, err := s.paramsForClient(clientVer)
		if err != nil || got != v || core.Master.Assembly.TargetDurationSec != 300 {
			t.Fatalf("未知版本应命中最小阈值线: %d %v", got, err)
		}
	}
}

// 索引在而快照行已被并发解锁删掉:回退当前参数,不报错不中断任务。
func TestParamsForClientSnapshotMissingFallsBack(t *testing.T) {
	s := newParamsTestServer(t)
	locked, err := s.taskDB.AddConfigHistory(paramsPayload(t, 300))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskDB.CreateParamLock(locked, "2.0.0", "local"); err != nil {
		t.Fatal(err)
	}
	current, err := s.saveParams([]byte(paramsPayload(t, 900)))
	if err != nil {
		t.Fatal(err)
	}
	// 直接删快照行,模拟 List 与 Get 之间的并发解锁
	raw, err := sql.Open("sqlite", filepath.Join(s.exeDir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`DELETE FROM param_locks WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	core, v, err := s.paramsForClient("1.0.0")
	if err != nil {
		t.Fatalf("快照缺失不应报错: %v", err)
	}
	if v != current || core.Master.Assembly.TargetDurationSec != 900 {
		t.Fatalf("应回退当前参数 v%d: %d", current, v)
	}
}

func TestSaveParamsByteDedup(t *testing.T) {
	s := newParamsTestServer(t)
	payload := paramsPayload(t, 900)
	v1, err := s.saveParams([]byte(payload))
	if err != nil || v1 != 1 {
		t.Fatalf("首次保存: %d %v", v1, err)
	}
	// 逐字节相同:不追加版本,返回既有版本号
	v2, err := s.saveParams([]byte(payload))
	if err != nil || v2 != v1 {
		t.Fatalf("相同 payload 应复用 v%d: %d %v", v1, v2, err)
	}
	if latest, _ := s.taskDB.LatestConfigVersion(); latest != 1 {
		t.Fatalf("不应追加版本: %d", latest)
	}
	// 取值变化才追加新版本
	v3, err := s.saveParams([]byte(paramsPayload(t, 600)))
	if err != nil || v3 != 2 {
		t.Fatalf("取值变化应追加 v2: %d %v", v3, err)
	}
}

func TestSaveParamsWithoutDB(t *testing.T) {
	s := &server{hub: newEventHub()}
	if _, err := s.saveParams([]byte(`{}`)); err == nil ||
		!strings.Contains(err.Error(), "任务库不可用") {
		t.Fatalf("无任务库应如实报错: %v", err)
	}
}
