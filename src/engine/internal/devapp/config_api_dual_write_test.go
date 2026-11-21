package devapp

// 配置 API 双落点回归:GET 合成视图 round-trip、PUT 先参数库后投影、
// 仅本地字段/字节相同不追加版本、参数库写失败不改投影、粘贴合并语义与错误文案不变。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
)

func newConfigAPITestServer(t *testing.T, withDB bool) *server {
	t.Helper()
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	if withDB {
		s.initTaskDB()
		t.Cleanup(func() { s.taskDB.Close() })
	}
	return s
}

func (s *server) configReq(t *testing.T, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, "/api/config", nil)
	} else {
		req = httptest.NewRequest(method, "/api/config", strings.NewReader(body))
	}
	s.routes().ServeHTTP(rec, req)
	return rec
}

func fullConfigBody(t *testing.T, mutate func(*config.Config)) string {
	t.Helper()
	cfg := configfixture.FullConfig()
	if mutate != nil {
		mutate(cfg)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// GET 是完整七域合成视图;PUT 后 GET 逐字段拿回提交值,而磁盘只留投影。
func TestConfigGetComposedRoundTrip(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	body := fullConfigBody(t, func(c *config.Config) {
		c.Project = "round-trip"
		c.Master.Assembly.TargetDurationSec = 900
		c.Dedup.DisplayMatrix.ZeroKeyValues = true
	})
	if rec := s.configReq(t, "PUT", body); rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	rec := s.configReq(t, "GET", "")
	if rec.Code != 200 {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body)
	}
	var got config.Config
	if err := config.DecodeStrict(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Project != "round-trip" || got.Master.Assembly.TargetDurationSec != 900 ||
		!got.Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatalf("GET 应拿回提交值: project=%s target=%v matrix=%v",
			got.Project, got.Master.Assembly.TargetDurationSec, got.Dedup.DisplayMatrix.ZeroKeyValues)
	}
	if got.CoreEmpty() {
		t.Fatal("GET 不应是零核心(配置页要就地编辑全部参数)")
	}
	// 磁盘只有本地投影,秘方域绝不落 config.json
	disk, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(disk, &top); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"clip", "dedup", "encoding", "spec", "concurrency"} {
		if _, ok := top[secret]; ok {
			t.Fatalf("config.json 不得含秘方域 %s: %s", secret, disk)
		}
	}
	if !strings.Contains(string(disk), "round-trip") {
		t.Fatalf("本地标量应落投影: %s", disk)
	}
	// 参数库存的是完整七域
	payload, ok, err := s.taskDB.GetConfigHistory(1)
	if err != nil || !ok {
		t.Fatalf("取参数版本: %v", err)
	}
	if err := config.RequireFullSchema([]byte(payload)); err != nil {
		t.Fatalf("参数库应是完整七域: %v", err)
	}
	if !strings.Contains(payload, `"target_duration_sec":900`) {
		t.Fatalf("秘方域取值应落参数库: %s", payload)
	}
}

// 本地标量也在七域 payload 里(历史快照须是完整配置,沿用 V2 口径),
// 所以改 project 同样追加版本;去重只认逐字节相同,不认"只改了本地字段"。
func TestConfigPutLocalScalarChangeAppendsVersion(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	if rec := s.configReq(t, "PUT", fullConfigBody(t, nil)); rec.Code != 200 {
		t.Fatalf("首次 PUT: %d %s", rec.Code, rec.Body)
	}
	for i, project := range []string{"甲", "乙"} {
		rec := s.configReq(t, "PUT", `{"project":"`+project+`"}`)
		if rec.Code != 200 {
			t.Fatalf("局部 PUT: %d %s", rec.Code, rec.Body)
		}
		if v, _ := s.taskDB.LatestConfigVersion(); v != int64(i+2) {
			t.Fatalf("第 %d 次改本地标量应追加到 v%d: %d", i+1, i+2, v)
		}
	}
	// 投影确实跟着变了
	local, _, err := config.LoadLocalWithReport(s.cfgPath)
	if err != nil || local.Project != "乙" {
		t.Fatalf("投影应更新到最新提交值: %+v %v", local, err)
	}
}

// 七域逐字节相同:重复提交同一份完整快照不追加版本。
func TestConfigPutIdenticalParamsAddsNoVersion(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	body := fullConfigBody(t, nil)
	for range 3 {
		if rec := s.configReq(t, "PUT", body); rec.Code != 200 {
			t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
		}
	}
	if v, _ := s.taskDB.LatestConfigVersion(); v != 1 {
		t.Fatalf("字节相同不应追加版本: %d", v)
	}
	// 改一个秘方域取值才追加
	changed := fullConfigBody(t, func(c *config.Config) { c.Master.Assembly.TargetDurationSec = 1200 })
	if rec := s.configReq(t, "PUT", changed); rec.Code != 200 {
		t.Fatalf("PUT changed: %d %s", rec.Code, rec.Body)
	}
	if v, _ := s.taskDB.LatestConfigVersion(); v != 2 {
		t.Fatalf("取值变化应追加 v2: %d", v)
	}
}

// 参数库写失败:500 且 config.json 逐字节保持原样(投影不得领先参数库)。
func TestConfigPutParamsWriteFailureKeepsProjection(t *testing.T) {
	s := newConfigAPITestServer(t, false) // 无任务库 → saveParams 必失败
	before := fullConfigBody(t, func(c *config.Config) { c.Project = "原值" })
	var cfg config.Config
	if err := json.Unmarshal([]byte(before), &cfg); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveLocal(s.cfgPath, &cfg); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	rec := s.configReq(t, "PUT", `{"project":"新值"}`)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "参数版本保存失败") {
		t.Fatalf("应 500 参数版本保存失败: %d %s", rec.Code, rec.Body)
	}
	after, err := os.ReadFile(s.cfgPath)
	if err != nil || string(after) != string(original) {
		t.Fatalf("参数库写失败不得改写投影: %v", err)
	}
}

// 粘贴合并语义与错误文案逐字不变:局部更新以合成视图为底、未提交字段保留;
// 未知字段/不完整快照/非法档位各自的文案与状态码不动。
func TestConfigPutPasteMergeSemanticsUnchanged(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	base := fullConfigBody(t, func(c *config.Config) {
		c.Project = "底"
		c.Master.Assembly.TargetDurationSec = 900
	})
	if rec := s.configReq(t, "PUT", base); rec.Code != 200 {
		t.Fatalf("base PUT: %d %s", rec.Code, rec.Body)
	}
	// 局部更新只覆盖提交字段,未提交的秘方域取值保留
	if rec := s.configReq(t, "PUT", `{"project":"改"}`); rec.Code != 200 {
		t.Fatalf("partial PUT: %d %s", rec.Code, rec.Body)
	}
	rec := s.configReq(t, "GET", "")
	var got config.Config
	if err := config.DecodeStrict(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Project != "改" || got.Master.Assembly.TargetDurationSec != 900 {
		t.Fatalf("局部更新应保留未提交字段: project=%s target=%v", got.Project, got.Master.Assembly.TargetDurationSec)
	}

	for _, tc := range []struct {
		name, body string
		code       int
		want       string
	}{
		{"非对象", `[]`, 400, "配置须为 JSON 对象"},
		{"未知字段", `{"not_a_field":1}`, 400, "JSON 解析失败"},
		{"快照不完整", `{"master":{},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{}}`, 400, "配置快照不完整"},
		{"非法档位", `{"concurrency":{"task_scheduling":{"worker_count":99}}}`, 422, "concurrency.task_scheduling.worker_count"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := s.configReq(t, "PUT", tc.body)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("code=%d body=%s; want %d 含 %q", rec.Code, rec.Body, tc.code, tc.want)
			}
		})
	}
}

// 参数库损坏:GET 不阻断配置页,回退内置默认并记非致命告警。
func TestConfigGetFallsBackToDefaultOnCorruptParams(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	if _, err := s.taskDB.AddConfigHistory(`{"master":1}`); err != nil {
		t.Fatal(err)
	}
	events := subscribeLogs(s)
	rec := s.configReq(t, "GET", "")
	if rec.Code != 200 {
		t.Fatalf("损坏参数库不应阻断配置页: %d %s", rec.Code, rec.Body)
	}
	var got config.Config
	if err := config.DecodeStrict(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SecretEmpty() {
		t.Fatal("应回退管理版完整默认,不得返回空核")
	}
	if got.Master.Assembly.TargetDurationSec != 900 || !got.Encoding.AutomaticEncoding.Enabled ||
		!got.Overlay.TopBand.Enabled || got.Master.Cropping.Mode != "shuffle" {
		t.Fatal("回退默认未对齐管理版")
	}
	logs := strings.Join(drainLogs(events), "\n")
	if !strings.Contains(logs, "本地参数库读取失败,配置页按内置默认参数展示") {
		t.Fatalf("应记非致命告警: %s", logs)
	}
}
