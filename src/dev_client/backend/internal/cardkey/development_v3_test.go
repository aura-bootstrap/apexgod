package cardkey

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDevelopmentGuardFetchesConfigAndSignsWithoutCard(t *testing.T) {
	dir := t.TempDir()
	key := v3TestKey()
	guard, err := NewDevelopmentGuard(dir, base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var env envelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if env.Action != "development-v3" || env.Auth.CardKey != "" || env.Auth.MachineHash != "" || env.Auth.DeviceSignature != "" {
			t.Errorf("开发信封混入用户卡密字段: %+v", env)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		expected := developmentV3Proof(key, env.Auth.DevelopmentID, env.Auth.TS, env.Auth.Nonce, env.TaskInfo)
		if !hmac.Equal([]byte(expected), []byte(env.Auth.DevelopmentSignature)) {
			t.Error("开发签名不匹配")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		paramKey := developmentV3ParamKey(key, env.Auth.DevelopmentID)
		pack := packForTest(t, paramKey, v3ConfigObject(), V3ParamAAD(env.Auth.DevelopmentID, env.Auth.Nonce, 4))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "config_track": "v3", "contract_version": 2,
			"param_version": 4, "param_pack": pack,
		})
	}))
	defer server.Close()
	guard.Client = &Client{BaseURL: server.URL, HTTP: server.Client(), Sleep: func(time.Duration) {}}

	config, ref, err := guard.FetchV3(context.Background(), "3.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || config.Client.UI.PromptPlaceholder != "描述 V3 切片" || ref.ParamVersion != 4 {
		t.Fatalf("开发配置下载异常: attempts=%d config=%+v ref=%+v", attempts, config, ref)
	}
	if _, err := os.Stat(filepath.Join(dir, "cardkey.json")); !os.IsNotExist(err) {
		t.Fatalf("开发版不得创建卡密文件: %v", err)
	}

	first, err := guard.GenerationEnvelope(context.Background(), "3.3.0", ref)
	if err != nil {
		t.Fatal(err)
	}
	second, err := guard.GenerationEnvelope(context.Background(), "3.3.0", ref)
	if err != nil {
		t.Fatal(err)
	}
	var a, b envelope
	if err := json.Unmarshal(first, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second, &b); err != nil {
		t.Fatal(err)
	}
	if a.Action != "development-v3" || a.Auth.Nonce == b.Auth.Nonce || a.Auth.DevelopmentSignature == b.Auth.DevelopmentSignature ||
		a.Auth.CardKey != "" || a.Auth.MachineHash != "" || attempts != 1 {
		t.Fatalf("开发 generation 信封异常: first=%+v second=%+v attempts=%d", a, b, attempts)
	}
	for _, env := range []envelope{a, b} {
		expected := developmentV3Proof(key, env.Auth.DevelopmentID, env.Auth.TS, env.Auth.Nonce, env.TaskInfo)
		if !hmac.Equal([]byte(expected), []byte(env.Auth.DevelopmentSignature)) {
			t.Fatal("generation 开发签名未绑定原始 task_info")
		}
	}
}

func TestDevelopmentGuardRequiresInjectedCredential(t *testing.T) {
	guard, err := NewDevelopmentGuard(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	guard.Client = &Client{BaseURL: "https://billing.invalid"}
	if _, _, err := guard.FetchV3(context.Background(), "3.3.0"); err == nil {
		t.Fatal("缺少开发凭证时不得退化为匿名配置下载")
	}
	if _, err := NewDevelopmentGuard(t.TempDir(), "short"); err == nil {
		t.Fatal("非法开发凭证必须在启动时拒绝")
	}
}
