package devapp

// 开发版本地模型/Provider 配置读写 API 回归(T4.08/T4.09):GET 掩码密钥、PUT 整包写并
// 自增版本、空密钥保留原值、非法配置 422 不落盘,且写后引擎 Guard 立即读到新版(改即生效,
// 无缓存陈旧)。全程本地、零远端。

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"fengshen-slicer/engine/internal/dev/cardkey"
)

func generationConfigGET(t *testing.T, srv *server) (*httptest.ResponseRecorder, generationConfigEnvelope) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/generation-config", nil))
	var env generationConfigEnvelope
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode GET body: %v (%s)", err, rec.Body.String())
		}
	}
	return rec, env
}

func generationConfigPUT(t *testing.T, srv *server, config cardkey.LocalGenerationConfig) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(generationConfigEnvelope{Config: config})
	if err != nil {
		t.Fatalf("marshal PUT body: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/generation-config", bytes.NewReader(body))
	srv.routes().ServeHTTP(rec, req)
	return rec
}

func TestGenerationConfigGETReturnsMaskedDefault(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	rec, env := generationConfigGET(t, srv)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	if env.Config.Version != 1 {
		t.Fatalf("fresh default version=%d want 1", env.Config.Version)
	}
	if env.APIKeySet {
		t.Fatal("fresh install must report api_key_set=false")
	}
	if env.Config.Provider.APIKey != "" {
		t.Fatalf("GET must never echo api_key, got %q", env.Config.Provider.APIKey)
	}
	if _, err := os.Stat(cardkey.LocalGenerationConfigPath(srv.cfgRoot())); err != nil {
		t.Fatalf("first GET should materialize default config file: %v", err)
	}
}

func TestGenerationConfigPUTRoundTripMasksKeyButStoresVerbatim(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	_, base := generationConfigGET(t, srv)
	cfg := base.Config
	cfg.Provider = cardkey.LocalProviderConfig{
		Endpoint: "http://127.0.0.1:18093", Model: "minimax-h3", APIKey: "sk-secret",
	}
	rec := generationConfigPUT(t, srv, cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	var put generationConfigEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &put); err != nil {
		t.Fatalf("decode PUT body: %v", err)
	}
	if !put.APIKeySet {
		t.Fatal("configured key must report api_key_set=true")
	}
	if put.Config.Provider.APIKey != "" {
		t.Fatalf("PUT response must mask api_key, got %q", put.Config.Provider.APIKey)
	}
	if put.Config.Version != 2 {
		t.Fatalf("PUT should bump version to 2, got %d", put.Config.Version)
	}
	// 磁盘存明文(开发者可就地手编),掩码只发生在 HTTP 回显层。
	disk, err := cardkey.LoadLocalGenerationConfig(srv.cfgRoot())
	if err != nil {
		t.Fatalf("reload disk config: %v", err)
	}
	if disk.Provider.APIKey != "sk-secret" {
		t.Fatalf("disk must store api_key verbatim, got %q", disk.Provider.APIKey)
	}
	if disk.Provider.Endpoint != "http://127.0.0.1:18093" {
		t.Fatalf("disk endpoint=%q", disk.Provider.Endpoint)
	}
	// 再次 GET 仍掩码。
	if _, env := generationConfigGET(t, srv); !env.APIKeySet || env.Config.Provider.APIKey != "" {
		t.Fatalf("subsequent GET must stay masked: set=%v key=%q", env.APIKeySet, env.Config.Provider.APIKey)
	}
}

func TestGenerationConfigPUTEmptyKeyPreservesExisting(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	_, base := generationConfigGET(t, srv)
	withKey := base.Config
	withKey.Provider = cardkey.LocalProviderConfig{Endpoint: "http://127.0.0.1:18093", Model: "m1", APIKey: "sk-secret"}
	if rec := generationConfigPUT(t, srv, withKey); rec.Code != http.StatusOK {
		t.Fatalf("seed PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 未改密钥(空)但改端点:密钥须保留,端点须更新,版本再自增。
	update := base.Config
	update.Provider = cardkey.LocalProviderConfig{Endpoint: "http://127.0.0.1:19999", Model: "m2", APIKey: ""}
	if rec := generationConfigPUT(t, srv, update); rec.Code != http.StatusOK {
		t.Fatalf("update PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	disk, err := cardkey.LoadLocalGenerationConfig(srv.cfgRoot())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if disk.Provider.APIKey != "sk-secret" {
		t.Fatalf("empty api_key must preserve existing, got %q", disk.Provider.APIKey)
	}
	if disk.Provider.Endpoint != "http://127.0.0.1:19999" || disk.Provider.Model != "m2" {
		t.Fatalf("endpoint/model not updated: %+v", disk.Provider)
	}
	if disk.Version != 3 {
		t.Fatalf("version should bump twice to 3, got %d", disk.Version)
	}
}

func TestGenerationConfigPUTRejectsInvalidWithoutTouchingDisk(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	_, base := generationConfigGET(t, srv)
	bad := base.Config
	bad.Resolutions = []string{"8K"}
	rec := generationConfigPUT(t, srv, bad)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid config want 422 got %d body=%s", rec.Code, rec.Body.String())
	}
	disk, err := cardkey.LoadLocalGenerationConfig(srv.cfgRoot())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if disk.Version != 1 || len(disk.Resolutions) != 4 {
		t.Fatalf("rejected PUT must not mutate disk: version=%d resolutions=%v", disk.Version, disk.Resolutions)
	}
}

func TestGenerationConfigChangeTakesEffectImmediately(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	ctx := context.Background()
	// 未配置端点:模型/Provider 就绪判据报未就绪(不回退远端)。
	if err := srv.localModelConfigReady(ctx); err == nil {
		t.Fatal("model config should be not-ready before provider endpoint is set")
	}
	_, base := generationConfigGET(t, srv)
	cfg := base.Config
	cfg.Provider = cardkey.LocalProviderConfig{Endpoint: "http://127.0.0.1:18093", Model: "minimax-h3", APIKey: "sk-secret"}
	if rec := generationConfigPUT(t, srv, cfg); rec.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 写后就绪判据立即转绿。
	if err := srv.localModelConfigReady(ctx); err != nil {
		t.Fatalf("model config should be ready after endpoint set: %v", err)
	}
	// 引擎 Guard 每次直读本地文件:改即生效,无缓存陈旧。
	_, ref, err := srv.v3Guard.FetchV3(ctx, "3.4.0")
	if err != nil {
		t.Fatalf("guard FetchV3: %v", err)
	}
	if ref.ParamVersion != 2 {
		t.Fatalf("guard should see bumped version 2 immediately, got %d", ref.ParamVersion)
	}
	// 再改一次:版本继续自增,Guard 立刻读到。
	again := base.Config
	again.Provider = cardkey.LocalProviderConfig{Endpoint: "http://127.0.0.1:18093", Model: "m3", APIKey: "sk-secret"}
	if rec := generationConfigPUT(t, srv, again); rec.Code != http.StatusOK {
		t.Fatalf("second PUT status=%d body=%s", rec.Code, rec.Body.String())
	}
	_, ref2, err := srv.v3Guard.FetchV3(ctx, "3.4.0")
	if err != nil {
		t.Fatalf("guard FetchV3 after second change: %v", err)
	}
	if ref2.ParamVersion != 3 {
		t.Fatalf("guard should see version 3 after second change, got %d", ref2.ParamVersion)
	}
}
