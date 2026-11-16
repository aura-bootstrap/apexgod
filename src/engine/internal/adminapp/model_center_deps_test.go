package adminapp

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdminModelCenterDeps(t *testing.T) {
	for _, mode := range []string{"traditional", "ai"} {
		var calls atomic.Int32
		entered := make(chan struct{})
		release := make(chan struct{})
		env := Env{Edition: EditionAdmin, ModelCenter: func(ctx context.Context) (Snapshot, error) {
			calls.Add(1)
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return Snapshot{}, nil
		}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/deps/check", strings.NewReader(`{"mode":"`+mode+`"}`))
		done := make(chan struct{})
		go func() { serveModelCenterDeps(w, r, env); close(done) }()
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("snapshot never started")
		}
		close(release)
		<-done
		body := w.Body.String()
		if calls.Load() != 1 || strings.Count(body, "event: dep-result") != 5 || strings.Count(body, "event: done") != 1 {
			t.Fatalf("calls=%d %s", calls.Load(), body)
		}
		for _, id := range []string{"engine", "modelcenter", "modelcomponents", "modelweights", "session"} {
			if strings.Count(body, `"id":"`+id+`"`) != 1 {
				t.Fatal(body)
			}
		}
		if !strings.HasSuffix(body, "event: done\ndata: {}\n\n") {
			t.Fatal(body)
		}
	}
}

func TestAdminModelCenterEvidence(t *testing.T) {
	now := time.Now().UTC()
	s := Snapshot{Schema: 1, Installed: true, Accessible: true, Identity: "confirmed", Health: "healthy", InstanceID: "instance", Build: "build", ObservedAt: now, InventoryID: "inventory", InventoryInstanceID: "instance", FinishedAt: now, Complete: true}
	for _, id := range []string{"model-center", "whisper-batch", "whisper-stream", "demucs-runner", "seedvc-runner", "haar-consumer", "llama-runtime"} {
		s.Components = append(s.Components, ComponentSummary{ID: id, Manifest: true, Platform: true, Files: true, Integrity: true, Startup: true, BuildBound: true, ProtocolDeclared: true, ProtocolVerified: true})
	}
	for _, id := range []string{"whisper-asr", "whisper-vad", "local-text", "local-vision", "demucs", "demucs-ft", "seed-vc", "seed-whisper", "campplus", "bigvgan", "haar-frontal", "haar-profile"} {
		s.Models = append(s.Models, ModelSummary{ID: id, Discovered: true, NonEmpty: true, CompositionComplete: true, DependenciesComplete: true})
	}
	for _, mode := range []string{ModeTraditional, ModeAI} {
		for _, id := range []string{IDModelCenter, IDModelComponents, IDModelWeights} {
			if res := projectModelCenter(id, mode, EditionAdmin, s, nil, now, false, false); res.Status != StatusPass {
				t.Fatal(res)
			}
		}
		partial := s
		partial.Models = append([]ModelSummary(nil), s.Models...)
		partial.Models[4].CompositionComplete = false
		if res := projectModelCenter(IDModelWeights, mode, EditionAdmin, partial, nil, now, false, false); res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	// 盘点是持久状态:陈旧完成时间不判过期;失效标志/缺失/未来时间才降级。
	old := s
	old.FinishedAt = now.Add(-24 * time.Hour)
	if res := projectModelCenter(IDModelWeights, ModeAI, EditionAdmin, old, nil, now, false, false); res.Status != StatusPass {
		t.Fatal(res)
	}
	for _, change := range []func(*Snapshot){func(s *Snapshot) { s.Complete = false }, func(s *Snapshot) { s.InventoryID = "" }, func(s *Snapshot) { s.Stale = true }, func(s *Snapshot) { s.FinishedAt = time.Time{} }, func(s *Snapshot) { s.FinishedAt = now.Add(time.Hour) }, func(s *Snapshot) { s.InventoryRevision++ }, func(s *Snapshot) { s.InventoryInstanceID = "old" }} {
		bad := s
		change(&bad)
		if res := projectModelCenter(IDModelWeights, ModeAI, EditionAdmin, bad, nil, now, false, false); res.Status != StatusDegraded {
			t.Fatal(res)
		}
	}
	bad := s
	bad.Components = append([]ComponentSummary(nil), s.Components...)
	bad.Components[0].Files = false
	if res := projectModelCenter(IDModelComponents, ModeAI, EditionAdmin, bad, nil, now, false, false); res.Status != StatusDegraded {
		t.Fatal(res)
	}
	// 入口测试/摘要/协议属未验证注记,不阻断交付门禁。
	bad = s
	bad.Components = append([]ComponentSummary(nil), s.Components...)
	bad.Components[0].Startup = false
	bad.Components[1].Integrity = false
	res := projectModelCenter(IDModelComponents, ModeAI, EditionAdmin, bad, nil, now, false, false)
	if res.Status != StatusPass || !strings.Contains(res.Detail, "不阻断") {
		t.Fatal(res)
	}
	// 流式协议注记区分「已声明未实测」与「未声明」,均不阻断。
	bad = s
	bad.Components = append([]ComponentSummary(nil), s.Components...)
	bad.Components[2].ProtocolVerified = false
	res = projectModelCenter(IDModelComponents, ModeAI, EditionAdmin, bad, nil, now, false, false)
	if res.Status != StatusPass || !strings.Contains(res.Detail, "流式协议已声明未实测，不阻断") {
		t.Fatal(res)
	}
	bad.Components[2].ProtocolDeclared = false
	res = projectModelCenter(IDModelComponents, ModeAI, EditionAdmin, bad, nil, now, false, false)
	if res.Status != StatusPass || !strings.Contains(res.Detail, "流式协议未声明，不阻断") {
		t.Fatal(res)
	}
	// demucs/seedvc 属可选扩展:缺席不阻断只读交付盘点。
	bad = s
	bad.Components = []ComponentSummary{s.Components[0], s.Components[1], s.Components[2], s.Components[5], s.Components[6]}
	res = projectModelCenter(IDModelComponents, ModeAI, EditionAdmin, bad, nil, now, false, false)
	if res.Status != StatusPass || !strings.Contains(res.Detail, "可选扩展未安装") {
		t.Fatal(res)
	}
	// llama-runtime 纳入只读交付盘点:缺席同样降级预警。
	bad = s
	bad.Components = append([]ComponentSummary(nil), s.Components[:6]...)
	res = projectModelCenter(IDModelComponents, ModeAI, EditionAdmin, bad, nil, now, false, false)
	if res.Status != StatusDegraded || !strings.Contains(res.Detail, "llama-runtime") {
		t.Fatal(res)
	}
}

func TestAdminModelCenterTimeout(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/deps/check", strings.NewReader(`{"mode":"ai"}`))
	start := time.Now()
	serveModelCenterDeps(w, r, Env{Edition: EditionAdmin, ModelCenter: func(ctx context.Context) (Snapshot, error) { <-ctx.Done(); return Snapshot{}, ctx.Err() }})
	if elapsed := time.Since(start); elapsed < 2900*time.Millisecond || elapsed > 4*time.Second {
		t.Fatal(elapsed)
	}
	if strings.Count(w.Body.String(), "event: dep-result") != 5 || strings.Count(w.Body.String(), "event: done") != 1 || !strings.Contains(w.Body.String(), "超时") {
		t.Fatal(w.Body.String())
	}
}

// 中心不可达诊断分流(admin 变体):连接外部中心不自动拉起,文案如实;未知错误不泄漏原文。
func TestAdminModelCenterReadFailureCodes(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"missing", fmt.Errorf("center_missing: 模型中心二进制未交付: %w", errors.New("center_binary_missing")), "中心二进制未交付；连接外部中心，不自动拉起"},
		{"unavailable", fmt.Errorf("center_unavailable: 模型中心未运行: %w", errors.New("dial tcp refused")), "中心未运行或不可达；连接外部中心，不自动拉起"},
		{"generic", errors.New("SECRET unknown"), "中心只读快照不可访问（未知/未检查）；连接外部中心，不自动拉起"},
		{"callback", errors.New("center_callback_missing"), "中心只读检查未接线（未知/未检查）"},
		{"cancelled", fmt.Errorf("center_start_cancelled: 已取消: %w", context.Canceled), "中心只读检查已取消（未检查）"},
		{"timeout", fmt.Errorf("center_start_timeout: 超时: %w", context.DeadlineExceeded), "中心只读检查超时（3秒）"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range []string{IDModelCenter, IDModelComponents, IDModelWeights} {
				res := projectModelCenter(id, ModeTraditional, EditionAdmin, Snapshot{}, tc.err, now, false, false)
				if res.Status != StatusDegraded || res.Detail != tc.want || strings.Contains(res.Detail, "SECRET") {
					t.Fatalf("%s: %+v", id, res)
				}
			}
		})
	}
}

func TestAdminSessionDeps(t *testing.T) {
	for _, tc := range []struct {
		name string
		read func() (bool, string)
		want string
	}{
		{"valid", func() (bool, string) { return true, "管理会话有效" }, StatusPass},
		{"absent", func() (bool, string) { return false, "无有效管理会话" }, StatusDegraded},
		{"unwired", nil, StatusDegraded},
	} {
		res := sessionResult(tc.read)
		if res.ID != IDSession || res.Status != tc.want {
			t.Fatalf("%s: %+v", tc.name, res)
		}
	}
}

func TestAdminModelCenterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	release := make(chan struct{})
	env := Env{Edition: EditionAdmin, ModelCenter: func(context.Context) (Snapshot, error) { close(entered); <-release; return Snapshot{}, nil }}
	r := httptest.NewRequest("POST", "/api/deps/check", strings.NewReader(`{"mode":"ai"}`)).WithContext(ctx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { serveModelCenterDeps(w, r, env); close(done) }()
	<-entered
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop waiting")
	}
	close(release)
	if strings.Contains(w.Body.String(), "event: done") || strings.Contains(w.Body.String(), `"id":"modelcenter"`) {
		t.Fatal(w.Body.String())
	}
}
