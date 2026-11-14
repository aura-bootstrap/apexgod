package devapp

// 配置 PUT 可选乐观锁(base_version)回归:冲突拒写并回传当前合成配置、
// 命中即保存并回传新版本、非法基线 400、不带基线的旧路径逐字不变。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
)

func (s *server) configReqTarget(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	s.routes().ServeHTTP(rec, req)
	return rec
}

type conflictBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	CurrentVersion int64           `json:"current_version"`
	Config         json.RawMessage `json:"config"`
}

func decodeConflict(t *testing.T, rec *httptest.ResponseRecorder) conflictBody {
	t.Helper()
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409: %d %s", rec.Code, rec.Body)
	}
	var got conflictBody
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error.Code != "config_version_conflict" {
		t.Fatalf("错误码应为 config_version_conflict: %s", rec.Body)
	}
	return got
}

// 基线落后:拒写,回传当前版本与完整合成配置;参数库与投影都不得被触碰。
func TestConfigPutBaseVersionConflictRejectsWrite(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	seed := fullConfigBody(t, func(c *config.Config) {
		c.Project = "甲"
		c.Master.Assembly.TargetDurationSec = 900
	})
	if rec := s.configReq(t, "PUT", seed); rec.Code != 200 {
		t.Fatalf("种子 PUT: %d %s", rec.Code, rec.Body)
	}
	before, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	rec := s.configReqTarget(t, "PUT", "/api/config?base_version=0",
		fullConfigBody(t, func(c *config.Config) {
			c.Project = "乙"
			c.Master.Assembly.TargetDurationSec = 1200
		}))
	got := decodeConflict(t, rec)
	if got.CurrentVersion != 1 {
		t.Fatalf("current_version 应为 1: %d", got.CurrentVersion)
	}
	if got.Error.Message == "" {
		t.Fatal("冲突须带可读提示")
	}
	if err := config.RequireFullSchema(got.Config); err != nil {
		t.Fatalf("冲突回传的配置须是完整七域合成视图: %v", err)
	}
	var cur config.Config
	if err := config.DecodeStrict(got.Config, &cur); err != nil {
		t.Fatal(err)
	}
	if cur.Project != "甲" || cur.Master.Assembly.TargetDurationSec != 900 {
		t.Fatalf("应回传他人已落盘值而非请求体: project=%s target=%v",
			cur.Project, cur.Master.Assembly.TargetDurationSec)
	}
	if v, _ := s.taskDB.LatestConfigVersion(); v != 1 {
		t.Fatalf("冲突不得追加参数版本: %d", v)
	}
	after, err := os.ReadFile(s.cfgPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("冲突不得改写本地投影: %v", err)
	}
}

// 基线命中:保存并回传新版本;用回传值续写成功,用旧值续写即冲突。
func TestConfigPutBaseVersionMatchReturnsVersion(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	// 空库基线 0
	rec := s.configReqTarget(t, "PUT", "/api/config?base_version=0", fullConfigBody(t, nil))
	if rec.Code != 200 {
		t.Fatalf("空库 base_version=0 应放行: %d %s", rec.Code, rec.Body)
	}
	var resp struct {
		Status  string `json:"status"`
		Version int64  `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "saved" || resp.Version != 1 {
		t.Fatalf("应回传 status=saved version=1: %s", rec.Body)
	}

	changed := fullConfigBody(t, func(c *config.Config) { c.Master.Assembly.TargetDurationSec = 1200 })
	rec = s.configReqTarget(t, "PUT", "/api/config?base_version=1", changed)
	if rec.Code != 200 {
		t.Fatalf("基线命中应保存: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Version != 2 {
		t.Fatalf("应推进到 v2: %s", rec.Body)
	}
	// 字节相同不追加版本,但基线仍须回传当前值
	rec = s.configReqTarget(t, "PUT", "/api/config?base_version=2", changed)
	if rec.Code != 200 {
		t.Fatalf("重复提交应放行: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Version != 2 {
		t.Fatalf("字节相同不应追加版本: %s", rec.Body)
	}
	// 陈旧基线
	got := decodeConflict(t, s.configReqTarget(t, "PUT", "/api/config?base_version=1", changed))
	if got.CurrentVersion != 2 {
		t.Fatalf("current_version 应为 2: %d", got.CurrentVersion)
	}
}

// 非法基线:400 且不落盘(不得静默当成无锁路径)。
func TestConfigPutBaseVersionInvalid(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	if rec := s.configReq(t, "PUT", fullConfigBody(t, nil)); rec.Code != 200 {
		t.Fatalf("种子 PUT: %d %s", rec.Code, rec.Body)
	}
	before, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"-1", "abc", "1.5", "9223372036854775808"} {
		t.Run(raw, func(t *testing.T) {
			rec := s.configReqTarget(t, "PUT", "/api/config?base_version="+raw,
				fullConfigBody(t, func(c *config.Config) { c.Project = "非法基线" }))
			if rec.Code != http.StatusBadRequest ||
				!strings.Contains(rec.Body.String(), "base_version 须为非负整数") {
				t.Fatalf("应 400 base_version 须为非负整数: %d %s", rec.Code, rec.Body)
			}
		})
	}
	if v, _ := s.taskDB.LatestConfigVersion(); v != 1 {
		t.Fatalf("非法基线不得追加版本: %d", v)
	}
	after, err := os.ReadFile(s.cfgPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("非法基线不得改写投影: %v", err)
	}
}

// 旧客户端不带 base_version:即便基线早已落后也照旧写入,响应仍含 status=saved,
// 既有错误文案与状态码逐字不变(纯新增,不污染 V2 wire)。
func TestConfigPutWithoutBaseVersionKeepsLegacyPath(t *testing.T) {
	s := newConfigAPITestServer(t, true)
	if rec := s.configReq(t, "PUT", fullConfigBody(t, nil)); rec.Code != 200 {
		t.Fatalf("种子 PUT: %d %s", rec.Code, rec.Body)
	}
	if rec := s.configReq(t, "PUT", `{"project":"旧客户端"}`); rec.Code != 200 {
		t.Fatalf("不带基线应照旧写入: %d %s", rec.Code, rec.Body)
	}
	var resp map[string]any
	rec := s.configReq(t, "PUT", `{"project":"再写"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["status"] != "saved" {
		t.Fatalf("旧字段 status 必须保留: %s", rec.Body)
	}
	if v, _ := s.taskDB.LatestConfigVersion(); v != 3 {
		t.Fatalf("不带基线仍逐次追加版本: %d", v)
	}
	// 带基线时旧错误优先级不变:非对象仍先报 400
	if rec := s.configReqTarget(t, "PUT", "/api/config?base_version=0", `[]`); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "配置须为 JSON 对象") {
		t.Fatalf("非对象错误文案不得被乐观锁改写: %d %s", rec.Code, rec.Body)
	}
	if rec := s.configReqTarget(t, "PUT", "/api/config?base_version=3",
		`{"concurrency":{"task_scheduling":{"worker_count":99}}}`); rec.Code != 422 ||
		!strings.Contains(rec.Body.String(), "concurrency.task_scheduling.worker_count") {
		t.Fatalf("校验失败仍应 422 且文案不变: %d %s", rec.Code, rec.Body)
	}
}

// 纯新增边界:乐观锁只作用于 /api/config。generation-config 与 highlight-config
// 各有自己的 Version/秘密修订语义,不得被 base_version 改写或误拒。
func TestConfigOptInLockScopedToConfigEndpoint(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	_, env := generationConfigGET(t, srv)
	body, err := json.Marshal(generationConfigEnvelope{Config: env.Config})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPut,
		"/api/generation-config?base_version=999", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("generation-config 不应参与配置乐观锁: %d %s", rec.Code, rec.Body)
	}
	var got generationConfigEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Config.Version != env.Config.Version+1 {
		t.Fatalf("generation-config 自有 Version 应照常自增: %d → %d",
			env.Config.Version, got.Config.Version)
	}

	hrec := httptest.NewRecorder()
	srv.routes().ServeHTTP(hrec, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	if hrec.Code != http.StatusOK {
		t.Fatalf("highlight GET: %d %s", hrec.Code, hrec.Body)
	}
	var henv highlightConfigEnvelope
	if err := json.Unmarshal(hrec.Body.Bytes(), &henv); err != nil {
		t.Fatal(err)
	}
	hbody, err := json.Marshal(highlightConfigEnvelope{Config: henv.Config})
	if err != nil {
		t.Fatal(err)
	}
	hput := httptest.NewRecorder()
	srv.routes().ServeHTTP(hput, httptest.NewRequest(http.MethodPut,
		"/api/highlight-config?base_version=999", bytes.NewReader(hbody)))
	if hput.Code == http.StatusConflict {
		t.Fatalf("highlight-config 不得被配置乐观锁误拒: %s", hput.Body)
	}
	if hput.Code != http.StatusOK {
		t.Fatalf("highlight PUT: %d %s", hput.Code, hput.Body)
	}
	var hgot highlightConfigEnvelope
	if err := json.Unmarshal(hput.Body.Bytes(), &hgot); err != nil {
		t.Fatal(err)
	}
	if hgot.Config.Version != henv.Config.Version+1 {
		t.Fatalf("highlight 自有 Version 应照常自增: %d → %d",
			henv.Config.Version, hgot.Config.Version)
	}
}

// 无任务库:基线恒 0,命中后仍按既有双写顺序在参数库处失败,投影不得领先。
func TestConfigPutBaseVersionWithoutTaskDB(t *testing.T) {
	s := newConfigAPITestServer(t, false)
	rec := s.configReqTarget(t, "PUT", "/api/config?base_version=0", fullConfigBody(t, nil))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "参数版本保存失败") {
		t.Fatalf("无库应仍在参数库处失败: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(s.cfgPath); !os.IsNotExist(err) {
		t.Fatalf("参数库写失败不得留下投影: %v", err)
	}
	got := decodeConflict(t, s.configReqTarget(t, "PUT", "/api/config?base_version=7",
		fullConfigBody(t, nil)))
	if got.CurrentVersion != 0 {
		t.Fatalf("无库当前版本应为 0: %d", got.CurrentVersion)
	}
	if err := config.RequireFullSchema(got.Config); err != nil {
		t.Fatalf("无库冲突也应回传完整默认七域: %v", err)
	}
}
