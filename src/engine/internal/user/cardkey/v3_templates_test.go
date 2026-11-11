package cardkey

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestV3TemplateCacheFetchesOnceAndPersists(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := v3TestKey()
	kf, err := NewKeyFile(v3TestCard, identity.DeviceID, key, 1, 999, 7)
	if err != nil {
		t.Fatal(err)
	}
	kf.DeviceVersion = deviceIdentityVersion
	kf.DeviceID = identity.DeviceID
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}

	summaryCalls := 0
	detailCalls := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env envelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var task struct {
			TemplateQuery string `json:"template_query"`
			TemplateID    string `json:"template_id"`
		}
		if err := json.Unmarshal(env.TaskInfo, &task); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantTaskInfo, err := V3TemplateTaskInfo("3.11.11", task.TemplateQuery, task.TemplateID, 0)
		if err != nil || verifyV3Envelope(&env, identity, wantTaskInfo) != nil {
			t.Errorf("模板查询签名无效: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var payload map[string]any
		switch task.TemplateQuery {
		case "summaries":
			summaryCalls++
			payload = map[string]any{"contract_version": 2, "templates": []any{
				map[string]any{"id": "template-1", "version": 3, "name": "正脸模板"},
			}}
		case "detail":
			detailCalls++
			if task.TemplateID != "template-1" {
				t.Errorf("详情 ID=%q", task.TemplateID)
			}
			payload = map[string]any{"contract_version": 2, "template": map[string]any{
				"id": "template-1", "version": 3, "name": "正脸模板",
				"visual_requirement": "原始画面", "camera_requirement": "原始运镜", "dialogue_text": "原始台词",
			}}
		default:
			t.Errorf("未知模板查询 %q", task.TemplateQuery)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		pack := packForTest(t, key, payload, V3ParamAAD(env.Auth.CardKey, env.Auth.Nonce, 4))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "config_track": "v3", "contract_version": 2,
			"param_version": 4, "param_pack": pack,
		})
	}))
	defer srv.Close()
	guard := &Guard{
		ExeDir: dir, Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}, HardwareFunc: testHardware,
	}
	config := &V3Config{ContractVersion: 2, Templates: []string{"template-1"}}
	ref := &V3ConfigRef{Track: "v3", ParamVersion: 4, ContractVersion: 2}
	path := filepath.Join(dir, "cache", "templates.json")
	cache := OpenV3TemplateCache(guard, path)
	for range 2 {
		summaries, err := cache.Summaries(context.Background(), "3.11.11", config, ref)
		if err != nil || len(summaries) != 1 || summaries[0].Name != "正脸模板" {
			t.Fatalf("摘要读取失败: %+v err=%v", summaries, err)
		}
	}
	for range 2 {
		detail, err := cache.Detail(context.Background(), "3.11.11", "template-1", ref)
		if err != nil || detail.CameraRequirement != "原始运镜" {
			t.Fatalf("详情读取失败: %+v err=%v", detail, err)
		}
	}
	if summaryCalls != 1 || detailCalls != 1 {
		t.Fatalf("同配置版本重复联网: summaries=%d details=%d", summaryCalls, detailCalls)
	}

	reopened := OpenV3TemplateCache(guard, path)
	if _, err := reopened.Summaries(context.Background(), "3.11.11", config, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Detail(context.Background(), "3.11.11", "template-1", ref); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Detail(context.Background(), "3.11.11", "foreign", ref); err == nil {
		t.Fatal("配置外模板 ID 不得读取详情")
	}
	if summaryCalls != 1 || detailCalls != 1 {
		t.Fatalf("持久缓存未生效: summaries=%d details=%d", summaryCalls, detailCalls)
	}
}

func TestV3TemplateCacheDropsDetailsOutsideSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "templates.json")
	stored := v3TemplateCacheFile{
		ParamVersion: 4,
		Summaries:    []V3TemplateSummary{{ID: "template-1", Version: 3, Name: "正脸模板"}},
		Details: []V3TextTemplate{
			{ID: "template-1", Version: 3, Name: "正脸模板", VisualRequirement: "画面", CameraRequirement: "运镜", DialogueText: "台词"},
			{ID: "foreign", Version: 1, Name: "外来模板", VisualRequirement: "画面", CameraRequirement: "运镜", DialogueText: "台词"},
		},
	}
	raw, err := json.Marshal(stored)
	if err != nil || os.WriteFile(path, raw, 0o600) != nil {
		t.Fatalf("写入缓存失败: %v", err)
	}
	cache := OpenV3TemplateCache(nil, path)
	ref := &V3ConfigRef{Track: "v3", ParamVersion: 4, ContractVersion: 2}
	if detail, err := cache.Detail(context.Background(), "3.11.11", "template-1", ref); err != nil || detail.Name != "正脸模板" {
		t.Fatalf("摘要内磁盘详情应可用: %+v err=%v", detail, err)
	}
	if _, err := cache.Detail(context.Background(), "3.11.11", "foreign", ref); err == nil {
		t.Fatal("摘要外磁盘详情不得绕过配置 ID 校验")
	}
}
