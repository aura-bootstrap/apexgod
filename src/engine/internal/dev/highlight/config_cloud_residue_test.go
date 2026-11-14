package highlight

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

// legacyCloudArchive 构造一份历史云端视觉档。云端身份只能来自旧文件:保存入口
// 经 convergeHighlightIdentity 恒收敛本地回环,新建/编辑都落不到云端(A6 解码兼容)。
func legacyCloudArchive(provider, baseURL, model string, vision bool) Config {
	config := legacyConfigDefaults()
	config.Version = 7
	config.Scoring = ScoringConfig{
		Provider: provider, BaseURL: baseURL, Model: model,
		TimeoutSec: DefaultTimeout, VisionEnabled: vision,
	}
	return config
}

func TestLegacyCloudArchivesDecodeForBothProviders(t *testing.T) {
	for _, test := range []struct {
		name     string
		provider string
		baseURL  string
		model    string
		vision   bool
	}{
		{name: "volcano vision", provider: ProviderVolcano, baseURL: VolcanoBaseURL, model: "doubao-vision-pro-32k", vision: true},
		{name: "deepseek text", provider: ProviderDeepSeek, baseURL: DeepSeekBaseURL, model: "deepseek-chat"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
			raw, err := json.Marshal(legacyCloudArchive(test.provider, test.baseURL, test.model, test.vision))
			if err != nil {
				t.Fatal(err)
			}
			seedManagerConfig(t, manager, raw)
			before := readManagerConfig(t, manager)
			loaded, _, err := manager.Load(ctx)
			if err != nil {
				t.Fatalf("历史云端档解码失败: %v", err)
			}
			if loaded.Scoring.Provider != test.provider || loaded.Scoring.BaseURL != test.baseURL ||
				loaded.Scoring.Model != test.model || loaded.Scoring.VisionEnabled != test.vision {
				t.Fatalf("历史云端身份被改写: %+v", loaded.Scoring)
			}
			if loaded.ModelExecution != string(domain.ModelExecutionCloud) || loaded.ScoreRoute != string(domain.ScoreRouteDirect) {
				t.Fatalf("历史云端路由被静默迁移: %q %q", loaded.ModelExecution, loaded.ScoreRoute)
			}
			if err := loaded.Validate(); err != nil {
				t.Fatalf("历史云端档必须仍然合法: %v", err)
			}
			if _, err := manager.Snapshot(ctx); err == nil || !strings.Contains(err.Error(), "旧视觉配置不能直接用于新任务") {
				t.Fatalf("历史云端档放行了新任务: %v", err)
			}
			if _, _, err := manager.Save(ctx, loaded, "sk-legacy"); err == nil || !strings.Contains(err.Error(), "新任务必须显式保存") {
				t.Fatalf("历史云端档被静默保存: %v", err)
			}
			if !bytes.Equal(before, readManagerConfig(t, manager)) {
				t.Fatal("拒绝路径改写了历史档")
			}
		})
	}
}

func TestNewCloudRouteCannotBePersisted(t *testing.T) {
	for _, provider := range []string{ProviderVolcano, ProviderDeepSeek} {
		t.Run(provider, func(t *testing.T) {
			ctx := context.Background()
			manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
			before := readManagerConfig(t, manager)
			incoming := DefaultConfig()
			incoming.ModelExecution = string(domain.ModelExecutionCloud)
			incoming.ScoreRoute = string(domain.ScoreRouteDirect)
			incoming.Scoring = ScoringConfig{
				Provider: provider, BaseURL: VolcanoBaseURL, Model: "ep-cloud",
				TimeoutSec: DefaultTimeout,
			}
			if _, _, err := manager.Save(ctx, incoming, "sk-cloud"); err == nil {
				t.Fatal("新建云路由被接受")
			}
			rejected, _, err := manager.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if rejected.Version != 0 || rejected.ModelExecution != string(domain.ModelExecutionLocal) ||
				rejected.ScoreRoute != string(domain.ScoreRouteLoopback) || rejected.Scoring.Provider != ProviderLocal {
				t.Fatalf("拒绝后落盘态被污染: %+v", rejected)
			}
			if !bytes.Equal(before, readManagerConfig(t, manager)) {
				t.Fatal("拒绝路径改写了配置")
			}
			// 独立设置入口是身份白名单:云端身份不在允许改写集内,落盘态恒为渠道本地常量。
			// API 层 highlightURLSaveAllowed 会先以 422 拒掉,这里是第二道兜底。
			independent, err := manager.SaveIndependentSettings(incoming)
			if err != nil {
				t.Fatalf("独立设置入口保存失败: %v", err)
			}
			if independent.ModelExecution != string(domain.ModelExecutionLocal) ||
				independent.ScoreRoute != string(domain.ScoreRouteLoopback) ||
				independent.Scoring.Provider != ProviderLocal {
				t.Fatalf("独立设置入口落盘了云端身份: %+v", independent)
			}
			loaded, _, err := manager.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if loaded.Version != independent.Version || loaded.ModelExecution != string(domain.ModelExecutionLocal) ||
				loaded.ScoreRoute != string(domain.ScoreRouteLoopback) || loaded.Scoring.Provider != ProviderLocal {
				t.Fatalf("独立设置入口落盘态与回读不一致: %+v", loaded)
			}
		})
	}
}

// 云 scorer 分支不是死代码:它是历史档续跑的唯一入口。删除它会破坏 A6 解码兼容,
// 因此这里正面钉住「legacy 云端快照仍可构造 scorer」,防止被当作云残留清理掉。
func TestLegacyCloudSnapshotStillBuildsScorer(t *testing.T) {
	for _, test := range []struct {
		name     string
		provider string
		baseURL  string
		model    string
		vision   bool
	}{
		{name: "volcano vision", provider: ProviderVolcano, baseURL: VolcanoBaseURL, model: "doubao-vision-pro-32k", vision: true},
		{name: "deepseek text", provider: ProviderDeepSeek, baseURL: DeepSeekBaseURL, model: "deepseek-chat"},
	} {
		t.Run(test.name, func(t *testing.T) {
			archive := legacyCloudArchive(test.provider, test.baseURL, test.model, test.vision)
			if err := archive.Validate(); err != nil {
				t.Fatalf("历史云端档校验失败: %v", err)
			}
			scorer, err := NewScorer(archive, []byte("sk-legacy"))
			if err != nil || scorer == nil {
				t.Fatalf("历史云端快照无法续跑: scorer=%v err=%v", scorer, err)
			}
		})
	}
}

// scoring 校验收敛:local 必回环;非 local 的 http 也只允许回环,远端一律 HTTPS。
// 远端 HTTPS 仍合法只是为历史档解码兼容(A6),创建路径另有门禁拦死。
func TestScoringValidationConvergesLocalOnly(t *testing.T) {
	for _, test := range []struct {
		name    string
		scoring ScoringConfig
		valid   bool
	}{
		{"local loopback", ScoringConfig{Provider: ProviderLocal, BaseURL: LocalBaseURL, Model: "qwen2.5:3b", TimeoutSec: DefaultTimeout}, true},
		{"local remote https", ScoringConfig{Provider: ProviderLocal, BaseURL: "https://example.com/v1", Model: "qwen2.5:3b", TimeoutSec: DefaultTimeout}, false},
		{"local remote http", ScoringConfig{Provider: ProviderLocal, BaseURL: "http://example.com/v1", Model: "qwen2.5:3b", TimeoutSec: DefaultTimeout}, false},
		{"local vision", ScoringConfig{Provider: ProviderLocal, BaseURL: LocalBaseURL, Model: "qwen2.5:3b", TimeoutSec: DefaultTimeout, VisionEnabled: true}, false},
		{"volcano remote https", ScoringConfig{Provider: ProviderVolcano, BaseURL: VolcanoBaseURL, Model: "ep-x", TimeoutSec: DefaultTimeout}, true},
		{"volcano remote http", ScoringConfig{Provider: ProviderVolcano, BaseURL: "http://example.com/v1", Model: "ep-x", TimeoutSec: DefaultTimeout}, false},
		{"volcano loopback http", ScoringConfig{Provider: ProviderVolcano, BaseURL: LocalBaseURL, Model: "ep-x", TimeoutSec: DefaultTimeout}, true},
		{"deepseek remote https", ScoringConfig{Provider: ProviderDeepSeek, BaseURL: DeepSeekBaseURL, Model: "deepseek-chat", TimeoutSec: DefaultTimeout}, true},
		{"deepseek vision", ScoringConfig{Provider: ProviderDeepSeek, BaseURL: DeepSeekBaseURL, Model: "deepseek-chat", TimeoutSec: DefaultTimeout, VisionEnabled: true}, false},
		{"unknown provider", ScoringConfig{Provider: "openai", BaseURL: LocalBaseURL, Model: "ep-x", TimeoutSec: DefaultTimeout}, false},
		{"credentialed url", ScoringConfig{Provider: ProviderLocal, BaseURL: "http://user:pass@127.0.0.1:11434/v1", Model: "qwen2.5:3b", TimeoutSec: DefaultTimeout}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.scoring.Validate()
			if test.valid && err != nil {
				t.Fatalf("合法 scoring 被拒: %v", err)
			}
			if !test.valid && err == nil {
				t.Fatalf("非法 scoring 被放行: %+v", test.scoring)
			}
		})
	}
}

// 独立设置入口是非路由项白名单:scoring 与执行身份都不在允许改写集内,
// 请求自带云端 provider/endpoint 一律被丢弃,落盘态恒为渠道本地常量。
func TestIndependentSettingsNeverAdoptsScoring(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	saved, _, err := manager.Save(ctx, localTestConfig(), "")
	if err != nil {
		t.Fatal(err)
	}
	incoming := saved
	incoming.Scoring = ScoringConfig{
		Provider: ProviderVolcano, BaseURL: VolcanoBaseURL, Model: "ep-injected",
		TimeoutSec: DefaultTimeout, VisionEnabled: true,
	}
	incoming.ModelExecution = string(domain.ModelExecutionCloud)
	incoming.ScoreRoute = string(domain.ScoreRouteDirect)
	out, err := manager.SaveIndependentSettings(incoming)
	if err != nil {
		t.Fatalf("独立设置入口保存失败: %v", err)
	}
	if out.Scoring != saved.Scoring {
		t.Fatalf("独立设置入口改写了 scoring:\n got=%+v\nwant=%+v", out.Scoring, saved.Scoring)
	}
	if out.ModelExecution != string(domain.ModelExecutionLocal) || out.ScoreRoute != string(domain.ScoreRouteLoopback) {
		t.Fatalf("独立设置入口改写了执行身份: %q %q", out.ModelExecution, out.ScoreRoute)
	}
	loaded, _, err := manager.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Scoring != saved.Scoring || loaded.ModelExecution != string(domain.ModelExecutionLocal) {
		t.Fatalf("回读态与落盘态不一致: %+v", loaded)
	}
}
