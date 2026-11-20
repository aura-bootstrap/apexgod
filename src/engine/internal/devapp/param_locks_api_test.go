package devapp

// 锁定线 HTTP API:四端点正常路径、业务规则错误文案与状态码、只读快照、AI 模式 404。
// 文案与状态码逐条对齐管理版 /admin/params/locks(服务端 core/paramlock.go)。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/paramlock"
)

func newLockTestServer(t *testing.T) *server {
	t.Helper()
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	return s
}

func (s *server) lockReq(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	s.routes().ServeHTTP(rec, req)
	return rec
}

func TestConfigLocksCRUD(t *testing.T) {
	s := newLockTestServer(t)
	v1, err := s.taskDB.AddConfigHistory(`{"master":{"assembly":{"target_duration_sec":900}}}`)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.taskDB.AddConfigHistory(`{"master":{"assembly":{"target_duration_sec":600}}}`)
	if err != nil {
		t.Fatal(err)
	}

	// 空列表是 [] 而不是 null(前端直接 map)
	rec := s.lockReq(t, "GET", "/api/config/locks", "")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("空锁定线列表: %d %s", rec.Code, rec.Body)
	}

	rec = s.lockReq(t, "POST", "/api/config/locks", `{"version":`+itoa(v1)+`,"max_client_version":" 2.012.16 "}`)
	if rec.Code != 200 {
		t.Fatalf("锁定 v1: %d %s", rec.Code, rec.Body)
	}
	var entry paramlock.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.ID != 1 || entry.Version != v1 || entry.MaxClientVersion != "2.12.16" || entry.Actor != "local" || entry.CreatedAt == 0 {
		t.Fatalf("锁定线条目不符: %+v", entry)
	}

	// 详情 payload 是 JSON 对象(不是 base64),且与源历史逐字节相同
	rec = s.lockReq(t, "GET", "/api/config/locks/1", "")
	if rec.Code != 200 {
		t.Fatalf("取详情: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		paramlock.Entry
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Version != v1 || detail.Payload["master"] == nil {
		t.Fatalf("详情应带源版本与对象 payload: %s", rec.Body)
	}

	// 列表按阈值升序:再锁一个更小阈值的新版本
	rec = s.lockReq(t, "POST", "/api/config/locks", `{"version":`+itoa(v2)+`,"max_client_version":"1.0.0"}`)
	if rec.Code != 200 {
		t.Fatalf("锁定 v2: %d %s", rec.Code, rec.Body)
	}
	rec = s.lockReq(t, "GET", "/api/config/locks", "")
	var list []paramlock.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].MaxClientVersion != "1.0.0" || list[1].MaxClientVersion != "2.12.16" {
		t.Fatalf("列表应按阈值升序: %s", rec.Body)
	}

	// 解锁后详情 404,再解一次也报不存在
	if rec := s.lockReq(t, "POST", "/api/config/locks/1/delete", ""); rec.Code != 200 {
		t.Fatalf("解锁: %d %s", rec.Code, rec.Body)
	}
	if rec := s.lockReq(t, "GET", "/api/config/locks/1", ""); rec.Code != 404 ||
		!strings.Contains(rec.Body.String(), "锁定配置 1 不存在") {
		t.Fatalf("解锁后详情应 404: %d %s", rec.Code, rec.Body)
	}
	if rec := s.lockReq(t, "POST", "/api/config/locks/1/delete", ""); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "锁定配置 1 不存在") {
		t.Fatalf("重复解锁应 400: %d %s", rec.Code, rec.Body)
	}
	// 解锁只删线,不动不可变历史
	if _, ok, _ := s.taskDB.GetConfigHistory(v1); !ok {
		t.Fatal("解锁不应删除参数历史版本")
	}
}

func TestConfigLockDetailReturnsRawHistoricalPayload(t *testing.T) {
	s := newLockTestServer(t)
	historical := paramsPayloadWithExtraClip(t, 900)
	version, err := s.taskDB.AddConfigHistory(historical)
	if err != nil {
		t.Fatal(err)
	}
	if rec := s.lockReq(t, "POST", "/api/config/locks", `{"version":`+itoa(version)+`,"max_client_version":"2.12.16"}`); rec.Code != 200 {
		t.Fatalf("锁定历史版本: %d %s", rec.Code, rec.Body)
	}
	rec := s.lockReq(t, "GET", "/api/config/locks/1", "")
	if rec.Code != 200 {
		t.Fatalf("锁详情: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		Payload map[string]json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(detail.Payload)
	if err != nil || string(encoded) != historical {
		t.Fatalf("锁详情必须原样返回历史 payload: %s", rec.Body)
	}
	_, stored, found, err := s.taskDB.GetParamLock(1)
	if err != nil || !found || stored != historical {
		t.Fatal("锁详情读取不得改写物理快照")
	}
}

func TestConfigLockCreateRules(t *testing.T) {
	s := newLockTestServer(t)
	v1, err := s.taskDB.AddConfigHistory(`{}`)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := s.taskDB.AddConfigHistory(`{"n":2}`)
	if err != nil {
		t.Fatal(err)
	}
	// 阈值重复要越过"版本须递增"才触发,所以另取一个更大的版本
	v3, err := s.taskDB.AddConfigHistory(`{"n":3}`)
	if err != nil {
		t.Fatal(err)
	}
	if rec := s.lockReq(t, "POST", "/api/config/locks", `{"version":`+itoa(v2)+`,"max_client_version":"2.0.0"}`); rec.Code != 200 {
		t.Fatalf("首条锁定: %d %s", rec.Code, rec.Body)
	}

	for _, tc := range []struct {
		name, body string
		code       int
		want       string
	}{
		{"阈值必填", `{"version":1,"max_client_version":""}`, 400, "客户端版本阈值必填"},
		{"阈值段数", `{"version":1,"max_client_version":"1.2.3.4.5"}`, 400, "客户端版本阈值最多 4 段"},
		{"阈值非数字", `{"version":1,"max_client_version":"2.12.x"}`, 400, "客户端版本阈值须为点分非负整数(如 2.12.16)"},
		{"阈值负数", `{"version":1,"max_client_version":"2.-1"}`, 400, "客户端版本阈值须为点分非负整数(如 2.12.16)"},
		{"版本须指定", `{"version":0,"max_client_version":"3.0.0"}`, 400, "须指定要锁定的参数版本"},
		{"版本不存在", `{"version":999,"max_client_version":"3.0.0"}`, 400, "历史版本 999 不存在"},
		{"版本须递增", `{"version":` + itoa(v1) + `,"max_client_version":"3.0.0"}`, 400, "不得小于等于已锁定的版本:已有锁定线取自 v2"},
		{"阈值重复", `{"version":` + itoa(v3) + `,"max_client_version":" 2.0.0 "}`, 409, "已有锁定配置服务客户端 ≤ 2.0.0,请先删除它或改用其他阈值"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := s.lockReq(t, "POST", "/api/config/locks", tc.body)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("code=%d body=%s; want %d 含 %q", rec.Code, rec.Body, tc.code, tc.want)
			}
		})
	}
}

func TestConfigLockIDValidation(t *testing.T) {
	s := newLockTestServer(t)
	for _, path := range []string{"/api/config/locks/abc", "/api/config/locks/0", "/api/config/locks/-1"} {
		rec := s.lockReq(t, "GET", path, "")
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "锁定配置 ID 须为正整数: ") {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		rec = s.lockReq(t, "POST", path+"/delete", "")
		if rec.Code != 400 {
			t.Fatalf("%s/delete: %d %s", path, rec.Code, rec.Body)
		}
	}
}

// 锁定线只读:没有编辑/回滚端点,快照也不随后续参数保存变化。
func TestConfigLockSnapshotIsReadOnly(t *testing.T) {
	s := newLockTestServer(t)
	v, err := s.taskDB.AddConfigHistory(`{"locked":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if rec := s.lockReq(t, "POST", "/api/config/locks", `{"version":`+itoa(v)+`,"max_client_version":"1.0.0"}`); rec.Code != 200 {
		t.Fatalf("锁定: %d %s", rec.Code, rec.Body)
	}
	for _, method := range []string{"PUT", "POST"} {
		rec := s.lockReq(t, method, "/api/config/locks/1", `{"version":9}`)
		if rec.Code != 404 && rec.Code != 405 {
			t.Fatalf("%s 锁定线应不可编辑: %d", method, rec.Code)
		}
	}
	// 后续再保存参数不影响已锁快照
	if _, err := s.taskDB.AddConfigHistory(`{"locked":false}`); err != nil {
		t.Fatal(err)
	}
	_, payload, ok, err := s.taskDB.GetParamLock(1)
	if err != nil || !ok || payload != `{"locked":true}` {
		t.Fatalf("快照应不可变: %q ok=%v err=%v", payload, ok, err)
	}
}

// AI 模式:四条锁定线路由与传统模式其他 V2 端点一样 404。
func TestConfigLocksGatedInAIMode(t *testing.T) {
	s := newLockTestServer(t)
	s.setMode(modeAI)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/config/locks", ""},
		{"POST", "/api/config/locks", `{"version":1,"max_client_version":"1.0.0"}`},
		{"GET", "/api/config/locks/1", ""},
		{"POST", "/api/config/locks/1/delete", ""},
	} {
		if rec := s.lockReq(t, tc.method, tc.path, tc.body); rec.Code != 404 {
			t.Fatalf("AI 模式 %s %s 应 404,得 %d", tc.method, tc.path, rec.Code)
		}
	}
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}
