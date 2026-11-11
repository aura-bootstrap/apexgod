package cardkey

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const v3TestCard = "AAAA-BBBB-CCCC-DDDD"

func v3TestKey() []byte { return []byte("0123456789abcdef0123456789abcdef") }

func v3ConfigObject() map[string]any {
	return map[string]any{
		"contract_version": 2,
		"client": map[string]any{
			"ui": map[string]any{
				"prompt_placeholder": "描述 V3 切片",
				"auto_download":      false,
			},
		},
		"resolutions":                []any{"480p", "768P", "1080p", "2K"},
		"templates":                  []any{"template-1"},
		"resolution_credits":         map[string]any{"480p": 1, "768P": 1, "1080p": 2, "2K": 2},
		"duration_seconds":           map[string]any{"min": 4, "max": 30, "default": 8},
		"allowed_ratios":             []any{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"},
		"allowed_output_resolutions": []any{"original", "720P", "1080P", "2K", "4K"},
		"default_output_resolution":  "original",
	}
}

func verifyV3Envelope(env *envelope, identity *DeviceIdentity, wantTaskInfo json.RawMessage) error {
	if env.Action != "verify-task" {
		return fmt.Errorf("action=%q", env.Action)
	}
	if !bytes.Equal(env.TaskInfo, wantTaskInfo) {
		return fmt.Errorf("task_info=%s want %s", env.TaskInfo, wantTaskInfo)
	}
	if env.Auth.CardKey != v3TestCard || env.Auth.MachineHash != identity.DeviceID {
		return fmt.Errorf("授权身份字段不匹配")
	}
	publicKey, err := base64.StdEncoding.DecodeString(identity.PublicKey)
	if err != nil {
		return err
	}
	signature, err := base64.StdEncoding.DecodeString(env.Auth.DeviceSignature)
	if err != nil {
		return err
	}
	message := DeviceTranscript(env.Action, env.Auth.CardKey, env.Auth.MachineHash, env.Auth.DeviceID, env.Auth.HardwareFingerprints, env.Auth.TS, env.Auth.Nonce, env.TaskInfo)
	if !ed25519.Verify(ed25519.PublicKey(publicKey), message, signature) {
		return fmt.Errorf("设备签名未绑定实际 task_info")
	}
	return nil
}

func TestV3TaskInfoVersion(t *testing.T) {
	got, err := V3TaskInfo(" 3.11.11 ")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"config_track":"v3","ver":"3.11.11","contract_version":2}`
	if string(got) != want {
		t.Fatalf("task_info=%s want %s", got, want)
	}
	conditional, err := V3TaskInfoAt("3.11.11", 7)
	if err != nil || string(conditional) != `{"config_track":"v3","ver":"3.11.11","contract_version":2,"base_param_version":7}` {
		t.Fatalf("条件 task_info=%s err=%v", conditional, err)
	}
	for _, version := range []string{"", "v3.0.0", "2.14.4", "3.0", "3.0.0+1", "3.a.0", "4.0.0"} {
		if _, err := V3TaskInfo(version); err == nil {
			t.Fatalf("版本 %q 应拒绝", version)
		}
	}
}

func TestGuardFetchV3BindsSignedTaskInfoAndSuccessfulNonce(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	wantTaskInfo, err := V3TaskInfo("3.11.11")
	if err != nil {
		t.Fatal(err)
	}
	key := v3TestKey()
	attempts := 0
	verified := 0
	nonces := map[string]bool{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var env envelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Errorf("解码信封: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := verifyV3Envelope(&env, identity, wantTaskInfo); err != nil {
			t.Errorf("校验 V3 信封: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		verified++
		nonces[env.Auth.Nonce] = true
		if attempts == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		pack := packForTest(t, key, v3ConfigObject(), V3ParamAAD(env.Auth.CardKey, env.Auth.Nonce, 4))
		json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "config_track": "v3", "contract_version": 2,
			"param_version": 4, "param_pack": pack,
		})
	}))
	defer srv.Close()

	kf, err := NewKeyFile(v3TestCard, identity.DeviceID, key, 1, 999, 7)
	if err != nil {
		t.Fatal(err)
	}
	kf.DeviceVersion = deviceIdentityVersion
	kf.DeviceID = identity.DeviceID
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	guard := &Guard{
		ExeDir:       dir,
		Client:       &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}},
		HardwareFunc: testHardware,
	}
	config, ref, err := guard.FetchV3(context.Background(), "3.11.11")
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || verified != 2 || len(nonces) != 2 {
		t.Fatalf("重试应使用两个已验签 nonce: attempts=%d verified=%d nonces=%d", attempts, verified, len(nonces))
	}
	if config.ContractVersion != 2 || config.Client.UI.PromptPlaceholder != "描述 V3 切片" || config.Client.UI.AutoDownload {
		t.Fatalf("V3 配置解包错误: %+v", config)
	}
	if len(config.Templates) != 1 || config.Templates[0] != "template-1" {
		t.Fatalf("V3 模板索引投影解包错误: %+v", config.Templates)
	}
	if ref.Track != "v3" || ref.ParamVersion != 4 || ref.ContractVersion != 2 {
		t.Fatalf("ConfigRef 错误: %+v", ref)
	}
	stored, err := LoadKeyFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ParamVersion != 7 {
		t.Fatalf("V3 不得覆盖 V2 本地参数版本: %d", stored.ParamVersion)
	}
}

func TestV3ConfigCacheConditionalRefreshAndOfflineFallback(t *testing.T) {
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
	version := int64(4)
	calls := 0
	offline := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if offline {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var env envelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var taskInfo struct {
			BaseParamVersion int64 `json:"base_param_version"`
		}
		if err := json.Unmarshal(env.TaskInfo, &taskInfo); err != nil {
			t.Error(err)
		}
		response := map[string]any{
			"ok": true, "config_track": "v3", "contract_version": 2, "param_version": version,
		}
		if taskInfo.BaseParamVersion != version {
			response["param_pack"] = packForTest(t, key, v3ConfigObject(), V3ParamAAD(env.Auth.CardKey, env.Auth.Nonce, version))
		}
		json.NewEncoder(w).Encode(response)
	}))
	defer srv.Close()
	guard := &Guard{
		ExeDir: dir, Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}, HardwareFunc: testHardware,
	}
	cachePath := filepath.Join(dir, "cache", "config.json")
	cache := OpenV3ConfigCache(guard, cachePath)
	config, ref, err := cache.Get(context.Background(), "3.11.11", false)
	if err != nil || config == nil || ref.ParamVersion != 4 || calls != 1 {
		t.Fatalf("无缓存时应联网完整获取: config=%+v ref=%+v calls=%d err=%v", config, ref, calls, err)
	}
	config, ref, err = cache.FetchV3(context.Background(), "3.11.11")
	if err != nil || config == nil || ref.ParamVersion != 4 || calls != 2 {
		t.Fatalf("同版本应复用缓存: config=%+v ref=%+v calls=%d err=%v", config, ref, calls, err)
	}
	version = 5
	_, ref, err = cache.FetchV3(context.Background(), "3.11.11")
	if err != nil || ref.ParamVersion != 5 || calls != 3 {
		t.Fatalf("版本变化应下载新包: ref=%+v calls=%d err=%v", ref, calls, err)
	}
	offline = true
	config, ref, err = cache.FetchV3(context.Background(), "3.11.11")
	if err != nil || config == nil || ref.ParamVersion != 5 {
		t.Fatalf("刷新失败应回退最后有效配置: config=%+v ref=%+v err=%v", config, ref, err)
	}
	reopened := OpenV3ConfigCache(guard, cachePath)
	_, ref, err = reopened.Get(context.Background(), "3.11.11", false)
	if err != nil || ref.ParamVersion != 5 {
		t.Fatalf("重启后应读取持久缓存: ref=%+v err=%v", ref, err)
	}
}

func TestV3LegacyCacheLoadsOfflineWithGenerationDefaults(t *testing.T) {
	legacy := v3ConfigObject()
	for _, key := range []string{"resolution_credits", "duration_seconds", "allowed_ratios", "allowed_output_resolutions", "default_output_resolution"} {
		delete(legacy, key)
	}
	raw, err := json.Marshal(map[string]any{
		"config":     legacy,
		"config_ref": &V3ConfigRef{Track: V3ConfigTrack, ParamVersion: 7, ContractVersion: V3ContractVersion},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cache := OpenV3ConfigCache(nil, path)
	config, ref, err := cache.Get(context.Background(), "3.1.0", false)
	if err != nil || config == nil || ref.ParamVersion != 7 {
		t.Fatalf("旧缓存应可离线迁移: config=%+v ref=%+v err=%v", config, ref, err)
	}
	if config.ResolutionCredits["2K"] != 2 || config.DurationSeconds.Default != 8 ||
		config.DefaultOutputResolution != "original" || len(config.AllowedOutputResolutions) != 5 {
		t.Fatalf("旧缓存生成配置默认值错误: %+v", config)
	}
}

func TestV3ErrorHints(t *testing.T) {
	if got := Hint(ErrV3ServerUpgrade); got != "服务器需升级以支持 V3 ["+codeLocalV3ServerUpgrade+"]" {
		t.Fatalf("旧服务器提示错误: %q", got)
	}
	if got := Hint(fmt.Errorf("解包: %w", ErrV3Config)); got != "V3 配置校验失败,请升级软件或联系发行方 ["+codeLocalV3Config+"]" {
		t.Fatalf("V3 配置提示错误: %q", got)
	}
}

func TestFetchV3RejectsInvalidResponse(t *testing.T) {
	identity := vectorIdentity(t)
	fingerprints, _ := testHardware()
	tests := []struct {
		name        string
		mutate      func(map[string]any)
		legacyPack  bool
		wantUpgrade bool
	}{
		{name: "旧服务器", legacyPack: true, wantUpgrade: true, mutate: func(response map[string]any) {
			delete(response, "config_track")
			delete(response, "contract_version")
		}},
		{name: "跨轨响应", mutate: func(response map[string]any) { response["config_track"] = "v2" }},
		{name: "缺少合同版本", mutate: func(response map[string]any) { delete(response, "contract_version") }},
		{name: "不支持合同版本", mutate: func(response map[string]any) { response["contract_version"] = 1 }},
		{name: "参数版本为零", mutate: func(response map[string]any) { response["param_version"] = 0 }},
		{name: "缺少参数包", mutate: func(response map[string]any) { delete(response, "param_pack") }},
		{name: "参数包版本错误", mutate: func(response map[string]any) { response["param_pack"].(*ParamPack).V = 2 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key := v3TestKey()
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var env envelope
				json.NewDecoder(r.Body).Decode(&env)
				pack := packForTest(t, key, v3ConfigObject(), V3ParamAAD(env.Auth.CardKey, env.Auth.Nonce, 2))
				response := map[string]any{
					"ok": true, "config_track": "v3", "contract_version": 2,
					"param_version": 2, "param_pack": pack,
				}
				if tc.legacyPack {
					response["param_pack"] = packForTest(t, key, v3ConfigObject(), ParamAAD(env.Auth.CardKey, env.Auth.Nonce, 2))
				}
				tc.mutate(response)
				json.NewEncoder(w).Encode(response)
			}))
			defer srv.Close()
			client := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}
			_, err := client.fetchV3ParamsDevice(context.Background(), v3TestCard, identity.DeviceID, "3.0.0", 0, identity, fingerprints)
			if err == nil {
				t.Fatal("非法响应应失败")
			}
			if tc.wantUpgrade && !errors.Is(err, ErrV3ServerUpgrade) {
				t.Fatalf("旧服务器应明确提示升级: %v", err)
			}
			if !tc.wantUpgrade && !errors.Is(err, ErrV3Config) {
				t.Fatalf("应为 V3 配置响应错误: %v", err)
			}
		})
	}
}

func TestUnpackV3ConfigDomainSeparationAndTampering(t *testing.T) {
	key := v3TestKey()
	const nonce = "nonce-v3"
	const version = int64(3)
	pack := packForTest(t, key, v3ConfigObject(), V3ParamAAD(v3TestCard, nonce, version))
	config, err := unpackV3Config(key, pack, v3TestCard, nonce, version)
	if err != nil || config.Client.UI.AutoDownload {
		t.Fatalf("合法 V3 包应保留 false: %+v err=%v", config, err)
	}
	legacyPack := packForTest(t, key, v3ConfigObject(), ParamAAD(v3TestCard, nonce, version))
	if _, err := unpackV3Config(key, legacyPack, v3TestCard, nonce, version); !errors.Is(err, ErrV3Config) {
		t.Fatalf("V2 AAD 密文不得被 V3 接受: %v", err)
	}
	for _, tc := range []struct {
		name    string
		card    string
		nonce   string
		version int64
		key     []byte
	}{
		{name: "授权码", card: "XXXX-XXXX-XXXX-XXXX", nonce: nonce, version: version, key: key},
		{name: "nonce", card: v3TestCard, nonce: "other", version: version, key: key},
		{name: "版本", card: v3TestCard, nonce: nonce, version: version + 1, key: key},
		{name: "密钥", card: v3TestCard, nonce: nonce, version: version, key: []byte("99999999999999999999999999999999")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := unpackV3Config(tc.key, pack, tc.card, tc.nonce, tc.version); !errors.Is(err, ErrV3Config) {
				t.Fatalf("AAD/密钥失配应失败: %v", err)
			}
		})
	}
	tampered := *pack
	raw, err := base64.StdEncoding.DecodeString(pack.CT)
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 0xff
	tampered.CT = base64.StdEncoding.EncodeToString(raw)
	if _, err := unpackV3Config(key, &tampered, v3TestCard, nonce, version); !errors.Is(err, ErrV3Config) {
		t.Fatalf("篡改密文应失败: %v", err)
	}
	wrongVersion := *pack
	wrongVersion.V = 2
	if _, err := unpackV3Config(key, &wrongVersion, v3TestCard, nonce, version); !errors.Is(err, ErrV3Config) {
		t.Fatalf("错误参数包版本应失败: %v", err)
	}
}

func TestUnpackV3ConfigStrictClientOnlySchema(t *testing.T) {
	key := v3TestKey()
	const nonce = "nonce-schema"
	const version = int64(1)
	aad := V3ParamAAD(v3TestCard, nonce, version)
	tests := []struct {
		name    string
		payload any
	}{
		{name: "null", payload: nil},
		{name: "数组", payload: []any{}},
		{name: "空对象", payload: map[string]any{}},
		{name: "合同版本缺失", payload: map[string]any{"client": v3ConfigObject()["client"]}},
		{name: "合同版本不支持", payload: map[string]any{"contract_version": 1, "client": v3ConfigObject()["client"]}},
		{name: "合同版本类型", payload: map[string]any{"contract_version": "1", "client": v3ConfigObject()["client"]}},
		{name: "server 泄漏", payload: map[string]any{"contract_version": 2, "client": v3ConfigObject()["client"], "server": map[string]any{"provider": "minimax-h3"}}},
		{name: "上游 token 泄漏", payload: map[string]any{"contract_version": 2, "client": v3ConfigObject()["client"], "upstream_token": "sk-live-canary"}},
		{name: "认证头泄漏", payload: map[string]any{"contract_version": 2, "client": map[string]any{"ui": map[string]any{"prompt_placeholder": "x", "auto_download": true, "headers": map[string]any{"Authorization": "Bearer sk-live-canary"}}}}},
		{name: "未知字段", payload: map[string]any{"contract_version": 2, "client": v3ConfigObject()["client"], "future_field": true}},
		{name: "client 缺失", payload: map[string]any{"contract_version": 2}},
		{name: "ui 缺失", payload: map[string]any{"contract_version": 2, "client": map[string]any{}}},
		{name: "提示语缺失", payload: map[string]any{"contract_version": 2, "client": map[string]any{"ui": map[string]any{"auto_download": true}}}},
		{name: "自动下载缺失", payload: map[string]any{"contract_version": 2, "client": map[string]any{"ui": map[string]any{"prompt_placeholder": "x"}}}},
		{name: "自动下载类型", payload: map[string]any{"contract_version": 2, "client": map[string]any{"ui": map[string]any{"prompt_placeholder": "x", "auto_download": "true"}}}},
		{name: "提示语超长", payload: map[string]any{"contract_version": 2, "client": map[string]any{"ui": map[string]any{"prompt_placeholder": strings.Repeat("界", 1500), "auto_download": true}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pack := packForTest(t, key, tc.payload, aad)
			_, err := unpackV3Config(key, pack, v3TestCard, nonce, version)
			if !errors.Is(err, ErrV3Config) {
				t.Fatalf("非法 client-only schema 应拒绝: %v", err)
			}
			if strings.Contains(err.Error(), "sk-live-canary") {
				t.Fatalf("错误不得回显秘密值: %v", err)
			}
		})
	}
	for _, raw := range [][]byte{[]byte("{"), []byte("{} {}"), []byte("null null")} {
		pack := packRawForTest(t, key, raw, aad)
		if _, err := unpackV3Config(key, pack, v3TestCard, nonce, version); !errors.Is(err, ErrV3Config) {
			t.Fatalf("非法 JSON %q 应拒绝: %v", raw, err)
		}
	}
}

func TestUnpackV3ConfigRejectsInvalidGenerationConfig(t *testing.T) {
	key := v3TestKey()
	const nonce = "nonce-generation"
	const version = int64(1)
	aad := V3ParamAAD(v3TestCard, nonce, version)
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "credits 缺失", mutate: func(payload map[string]any) { delete(payload, "resolution_credits") }},
		{name: "时长缺失", mutate: func(payload map[string]any) { delete(payload, "duration_seconds") }},
		{name: "比例缺失", mutate: func(payload map[string]any) { delete(payload, "allowed_ratios") }},
		{name: "成品选项缺失", mutate: func(payload map[string]any) { delete(payload, "allowed_output_resolutions") }},
		{name: "默认成品缺失", mutate: func(payload map[string]any) { delete(payload, "default_output_resolution") }},
		{name: "credit 非正数", mutate: func(payload map[string]any) {
			payload["resolution_credits"].(map[string]any)["2K"] = 0
		}},
		{name: "credit 分辨率未知", mutate: func(payload map[string]any) {
			payload["resolution_credits"].(map[string]any)["4K"] = 4
		}},
		{name: "开放分辨率缺少 credit", mutate: func(payload map[string]any) {
			delete(payload["resolution_credits"].(map[string]any), "2K")
		}},
		{name: "时长下限非法", mutate: func(payload map[string]any) {
			payload["duration_seconds"] = map[string]any{"min": 3, "max": 15, "default": 8}
		}},
		{name: "时长上限非法", mutate: func(payload map[string]any) {
			payload["duration_seconds"] = map[string]any{"min": 4, "max": 31, "default": 8}
		}},
		{name: "默认时长越界", mutate: func(payload map[string]any) {
			payload["duration_seconds"] = map[string]any{"min": 4, "max": 15, "default": 16}
		}},
		{name: "比例不支持", mutate: func(payload map[string]any) { payload["allowed_ratios"] = []any{"2:1"} }},
		{name: "比例重复", mutate: func(payload map[string]any) { payload["allowed_ratios"] = []any{"16:9", "16:9"} }},
		{name: "成品选项为空", mutate: func(payload map[string]any) { payload["allowed_output_resolutions"] = []any{} }},
		{name: "成品选项不支持", mutate: func(payload map[string]any) { payload["allowed_output_resolutions"] = []any{"8K"} }},
		{name: "默认成品未开放", mutate: func(payload map[string]any) {
			payload["allowed_output_resolutions"] = []any{"720P"}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload := v3ConfigObject()
			tc.mutate(payload)
			pack := packForTest(t, key, payload, aad)
			if _, err := unpackV3Config(key, pack, v3TestCard, nonce, version); !errors.Is(err, ErrV3Config) {
				t.Fatalf("非法生成配置应拒绝: %v", err)
			}
		})
	}
}

func TestUnpackV3ConfigRejectsInvalidTemplates(t *testing.T) {
	key := v3TestKey()
	const nonce = "nonce-templates"
	const version = int64(1)
	aad := V3ParamAAD(v3TestCard, nonce, version)
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "templates 缺失", mutate: func(payload map[string]any) { delete(payload, "templates") }},
		{name: "templates null", mutate: func(payload map[string]any) { payload["templates"] = nil }},
		{name: "模板 ID 非法", mutate: func(payload map[string]any) {
			payload["templates"].([]any)[0] = "bad id"
		}},
		{name: "模板 ID 为空", mutate: func(payload map[string]any) {
			payload["templates"].([]any)[0] = ""
		}},
		{name: "模板 ID 超长", mutate: func(payload map[string]any) {
			payload["templates"].([]any)[0] = strings.Repeat("t", 65)
		}},
		{name: "模板 ID 类型", mutate: func(payload map[string]any) {
			payload["templates"].([]any)[0] = 1
		}},
		{name: "模板 ID 重复", mutate: func(payload map[string]any) {
			templates := payload["templates"].([]any)
			payload["templates"] = append(templates, templates[0])
		}},
		{name: "完整模板不得下发", mutate: func(payload map[string]any) {
			payload["templates"].([]any)[0] = map[string]any{"id": "template-1", "version": 1}
		}},
		{name: "模板秘密泄漏", mutate: func(payload map[string]any) {
			payload["templates"].([]any)[0] = map[string]any{"secret_arn": "sk-live-canary"}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload := v3ConfigObject()
			tc.mutate(payload)
			pack := packForTest(t, key, payload, aad)
			_, err := unpackV3Config(key, pack, v3TestCard, nonce, version)
			if !errors.Is(err, ErrV3Config) {
				t.Fatalf("非法模板应拒绝: %v", err)
			}
			if strings.Contains(err.Error(), "sk-live-canary") {
				t.Fatalf("错误不得回显秘密值: %v", err)
			}
		})
	}
}
