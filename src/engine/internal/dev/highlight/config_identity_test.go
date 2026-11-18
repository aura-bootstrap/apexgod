package highlight

import (
	"context"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

// 执行身份是代码常量:请求携带非中心路由时保存入口恒收敛 center,落盘态与
// 回读态都不得出现 local/cloud/loopback/direct/highlight_api。
func TestNonCenterIdentityIsConvergedOnSave(t *testing.T) {
	for _, identity := range []struct{ execution, route string }{
		{"center", "loopback"},
		{"local", "center"},
		{"cloud", "direct"},
		{"cloud", "highlight_api"},
		{"", ""},
	} {
		t.Run(identity.execution+"/"+identity.route, func(t *testing.T) {
			ctx := context.Background()
			manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
			incoming := localTestConfig()
			incoming.ModelExecution, incoming.ScoreRoute = identity.execution, identity.route
			if err := incoming.Validate(); err == nil {
				t.Fatalf("非中心身份可表达: %+v", identity)
			}
			saved, _, err := manager.Save(ctx, incoming, "")
			if err != nil {
				t.Fatalf("保存入口未收敛身份: %v", err)
			}
			if saved.ModelExecution != string(domain.ModelExecutionCenter) || saved.ScoreRoute != string(domain.ModelExecutionCenter) {
				t.Fatalf("落盘了非中心身份: %q %q", saved.ModelExecution, saved.ScoreRoute)
			}
			loaded, _, err := manager.Load(ctx)
			if err != nil || loaded.ModelExecution != string(domain.ModelExecutionCenter) || loaded.ScoreRoute != string(domain.ModelExecutionCenter) {
				t.Fatalf("回读态与落盘态不一致: %+v err=%v", loaded, err)
			}
		})
	}
}

// 独立设置入口是非路由项白名单:执行身份不在允许改写集内,请求自带云端路由
// 一律被丢弃;本机媒体与调参仍按白名单生效。
func TestIndependentSettingsNeverAdoptsNonCenterIdentity(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	saved, _, err := manager.Save(ctx, localTestConfig(), "")
	if err != nil {
		t.Fatal(err)
	}
	incoming := saved
	incoming.Local.SceneThreshold = 0.42
	incoming.HighlightAnalysisCfg.Window.CandidateTargetSec = 14
	incoming.ModelExecution, incoming.ScoreRoute = "cloud", "direct"
	out, err := manager.SaveIndependentSettings(incoming)
	if err != nil {
		t.Fatalf("独立设置入口保存失败: %v", err)
	}
	if out.Local.SceneThreshold != 0.42 || out.HighlightAnalysisCfg.Window.CandidateTargetSec != 14 {
		t.Fatalf("独立设置入口丢弃了白名单内的调参: %+v", out)
	}
	if out.ModelExecution != string(domain.ModelExecutionCenter) || out.ScoreRoute != string(domain.ModelExecutionCenter) {
		t.Fatalf("独立设置入口改写了执行身份: %q %q", out.ModelExecution, out.ScoreRoute)
	}
	loaded, _, err := manager.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Local != out.Local || loaded.HighlightAnalysisCfg != out.HighlightAnalysisCfg || loaded.ModelExecution != string(domain.ModelExecutionCenter) || loaded.ScoreRoute != string(domain.ModelExecutionCenter) {
		t.Fatalf("回读态与落盘态不一致: %+v", loaded)
	}
}
