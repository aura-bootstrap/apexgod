package devapp

// 开发版传统任务的中心音色契约回归:与用户版 center_timbre_task_test.go 同构,
// 区别只在授权判据(development.key 本地绑定)与参数来源(本地参数库)。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	highlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
)

const devStandardCenterBody = `{"model_execution":"center","src_dir":"episodes","episode_regex":"^(.*)$","target":3}`

func timbreCapabilities() integration.RuntimeCapabilities {
	caps := integration.RuntimeCapabilities{Schema: 1}
	for _, p := range []struct{ scene, id, protocol string }{
		{"timbre.separate", "demucs-runner", integration.DemucsCLIProtocol},
		{"timbre.convert", "seedvc-runner", integration.SeedVCCLIProtocol},
	} {
		caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{
			Scene: p.scene, State: integration.CapabilityAvailable,
			Binding:   &integration.ExecutionBindingRef{Scene: p.scene, Revision: 7, SHA256: strings.Repeat("ab", 32)},
			Component: &integration.ExecutionComponentRef{ID: p.id, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: p.protocol},
		})
	}
	return caps
}

// newTimbreTestServer 传统中心音色夹具:任务库可用 + 本地授权已绑。
func newTimbreTestServer(t *testing.T, withAuth bool) *server {
	t.Helper()
	s := newHighlightTestServer(t)
	if withAuth {
		grantLocalAuthForTest(t, s, filepath.Join(s.exeDir, "v3"))
	}
	return s
}

type devTimbreVerifier struct {
	core *config.CoreProfile
}

func (v *devTimbreVerifier) Fetch(context.Context, json.RawMessage) (*config.CoreProfile, int64, error) {
	return v.core, 1, nil
}
func (*devTimbreVerifier) Check(context.Context) error { return nil }

func timbreJournalFixture(scene string) mediaclient.Receipt {
	component := map[string]string{"timbre.separate": "demucs-runner", "timbre.convert": "seedvc-runner"}[scene]
	b := mediaclient.Binding{
		Binding:   integration.ExecutionBindingRef{Scene: scene, Revision: 1, SHA256: strings.Repeat("a", 64)},
		Component: integration.ExecutionComponentRef{ID: component, Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: "test/v1"},
	}
	r := mediaclient.Receipt{TaskID: "1", SessionID: "session", RequestID: "request", Binding: b, Body: integration.RuntimeBody{Component: b.Component}}
	switch scene {
	case "timbre.separate":
		r.Body.Separate = &integration.RuntimeAssetInput{AssetID: "asset"}
	case "timbre.convert":
		r.Body.Convert = &integration.RuntimeConvertInput{AssetID: "asset", ReferenceAssetID: "reference"}
	}
	return r
}

func timbreJournalSnapshot(r mediaclient.Receipt, state integration.RuntimeState, cursor uint64) mediaclient.Receipt {
	// 与 integration.RuntimeClient.Submit 的冻结信封一致,不是 HTTP 信封。
	raw, _ := json.Marshal(struct {
		Binding integration.ExecutionBindingRef
		Body    integration.RuntimeBody
	}{r.Binding.Binding, r.Body})
	sum := sha256.Sum256(raw)
	r.Snapshot = &integration.RuntimeSnapshot{
		ID: "job-" + r.RequestID, TaskID: r.TaskID, SessionID: r.SessionID, RequestID: r.RequestID,
		Binding: r.Binding.Binding, BodySHA256: hex.EncodeToString(sum[:]), State: state, Cursor: cursor,
		CreatedAt: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
	}
	if state.Terminal() {
		r.Snapshot.FinishedAt = r.Snapshot.CreatedAt.Add(time.Second)
	}
	return r
}

func TestDevStandardCenterCreateProductionEntry(t *testing.T) {
	for _, mode := range []string{"", "standard"} {
		for _, selection := range []domain.CenterTimbreConfig{{}, {Separate: true}, {Separate: true, Convert: true}} {
			s := newTimbreTestServer(t, true)
			cfg := config.DefaultLocal()
			cfg.Overlay.Title.TopEnabled = true
			raw, err := config.MarshalLocal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(s.cfgPath, raw, 0600); err != nil {
				t.Fatal(err)
			}
			reads, capsReads := 0, 0
			s.centerTimbreReader = func(_ context.Context, info json.RawMessage) (domain.CenterTimbreConfig, error) {
				reads++
				var m map[string]any
				if json.Unmarshal(info, &m) != nil || m["band"] != true || m["target"] != float64(3) ||
					m["task_mode"] != nil || m["model_execution"] != nil || m["task_id"] != nil {
					t.Errorf("传统任务授权口径: %s", info)
				}
				return selection, nil
			}
			caps := timbreCapabilities()
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { capsReads++; return caps, nil }
			body := strings.Replace(devStandardCenterBody, `{`, `{"task_mode":"`+mode+`",`, 1)
			w := centerAPIRequest(s.routes(), "POST", "/api/tasks", body)
			if w.Code != 201 {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			tasks, _ := s.taskDB.ListTasks(0)
			timbreRaw, err := config.CenterTimbreFromTask(tasks[0].ParamsJSON)
			if err != nil || timbreRaw == nil {
				t.Fatalf("中心音色域缺失: %v", err)
			}
			frozen, err := highlight.DecodeFrozenCenterTimbre(timbreRaw)
			if err != nil || frozen.Separate != selection.Separate || frozen.Convert != selection.Convert || reads != 1 {
				t.Fatalf("frozen=%+v reads=%d err=%v", frozen, reads, err)
			}
			wantCaps := 0
			if selection.Separate {
				wantCaps = 1
			}
			if capsReads != wantCaps {
				t.Fatal("纯 DSP 任务连了中心能力面")
			}
			if _, err := cfgFromTask(&tasks[0]); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(tasks[0].ParamsJSON, "highlight_center_execution") || strings.Contains(tasks[0].ParamsJSON, `"highlight_execution"`) {
				t.Fatal("执行域互斥被破坏")
			}
			if len(frozen.Bindings) > 0 {
				before := frozen.Bindings[0].Binding
				caps.Capabilities[0].Binding.Revision++
				againRaw, _ := config.CenterTimbreFromTask(tasks[0].ParamsJSON)
				again, derr := highlight.DecodeFrozenCenterTimbre(againRaw)
				if derr != nil || again.Bindings[0].Binding != before {
					t.Fatal("绑定未被冻结")
				}
			}
		}
	}
}

func TestDevStandardCenterRejectBeforeWrites(t *testing.T) {
	for _, kind := range []string{"unauthorized", "fetch", "missing", "duplicate", "state", "binding", "component", "protocol", "schema", "convert_without_separate"} {
		t.Run(kind, func(t *testing.T) {
			s := newTimbreTestServer(t, kind != "unauthorized")
			selection := domain.CenterTimbreConfig{Separate: true, Convert: true}
			caps := timbreCapabilities()
			s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
				if kind == "fetch" {
					return selection, errors.New("denied")
				}
				return selection, nil
			}
			switch kind {
			case "missing":
				caps.Capabilities = caps.Capabilities[:1]
			case "duplicate":
				caps.Capabilities = append(caps.Capabilities, caps.Capabilities[0])
			case "state":
				caps.Capabilities[0].State = integration.CapabilityFailed
			case "binding":
				caps.Capabilities[0].Binding.Scene = "timbre.convert"
			case "component":
				caps.Capabilities[0].Component.ID = "seedvc-runner"
			case "protocol":
				caps.Capabilities[0].Component.Protocol = "wrong/v1"
			case "schema":
				caps.Schema = 2
			case "convert_without_separate":
				selection.Separate = false
			}
			s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
			w := centerAPIRequest(s.routes(), "POST", "/api/tasks", devStandardCenterBody)
			if w.Code < 400 {
				t.Fatalf("admitted %s", kind)
			}
			assertCenterNoWrites(t, s)
		})
	}
}

// 传统任务的中心契约只接受执行位置:导出字段是高光专属,未知/重复/尾随 JSON 一律
// 在解码阶段拒绝,且不得触发任何授权或能力读取。
func TestDevStandardCenterStrictRequest(t *testing.T) {
	for _, extra := range []string{
		`, "export_duration_sec":37`,
		`, "export_policy_ref":{"kind":"highlight_export","version":7,"sha256":"` + strings.Repeat("a", 64) + `"}`,
		`, "export_policy_ref":null`,
		`, "unknown":1`,
		`, "name":null`,
		`, "target":3`,
		`, "model_execution":"cloud"`,
	} {
		s := newTimbreTestServer(t, true)
		s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
			t.Error("非法请求触发了授权读取")
			return domain.CenterTimbreConfig{}, nil
		}
		body := strings.TrimSuffix(devStandardCenterBody, "}") + extra + "}"
		w := centerAPIRequest(s.routes(), "POST", "/api/tasks", body)
		if w.Code < 400 {
			t.Fatalf("accepted %s -> %d %s", body, w.Code, w.Body.String())
		}
		assertCenterNoWrites(t, s)
	}
	s := newTimbreTestServer(t, true)
	w := centerAPIRequest(s.routes(), "POST", "/api/tasks", devStandardCenterBody+" {}")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	assertCenterNoWrites(t, s)
}

// 未显式请求中心执行的传统任务不得携带音色域,也不得触发授权/能力读取。
func TestDevStandardWithoutCenterRequestStaysLegacy(t *testing.T) {
	s := newTimbreTestServer(t, true)
	s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
		t.Error("未请求中心执行却读取了音色参数")
		return domain.CenterTimbreConfig{}, nil
	}
	body := `{"src_dir":"episodes","episode_regex":"^(.*)$","target":3}`
	w := centerAPIRequest(s.routes(), "POST", "/api/tasks", body)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	tasks, _ := s.taskDB.ListTasks(0)
	if raw, err := config.CenterTimbreFromTask(tasks[0].ParamsJSON); err != nil || raw != nil {
		t.Fatalf("传统任务被误挂中心音色域: %v", err)
	}
}

func TestDevStandardCenterSnapshotRoundTripAndExclusion(t *testing.T) {
	cfg := config.DefaultLocal()
	raw, err := config.MarshalLocal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = config.WithTaskMode(raw, string(store.TaskModeStandard))
	if err != nil {
		t.Fatal(err)
	}
	tk := &store.Task{Mode: store.TaskModeStandard, ParamsJSON: string(raw)}
	before, err := cfgFromTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	frozen := highlight.FrozenCenterTimbre{Schema: 1, Bindings: []highlight.CenterExecutionBinding{}}
	encoded, err := highlight.MarshalFrozenCenterTimbre(frozen)
	if err != nil {
		t.Fatal(err)
	}
	withTimbre, err := config.WithCenterTimbre(raw, encoded)
	if err != nil {
		t.Fatal(err)
	}
	tk.ParamsJSON = string(withTimbre)
	after, err := cfgFromTask(tk)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("挂音色域改写了本地投影: %v", err)
	}
	// 逐字节重复冻结幂等,不修复不重写。
	again, err := config.WithCenterTimbre(withTimbre, encoded)
	if err != nil || string(again) != string(withTimbre) {
		t.Fatalf("重复冻结不幂等: %v", err)
	}
	for _, mixed := range []string{`"highlight":{}`, `"highlight_center_execution":{}`} {
		if _, err := config.WithCenterTimbre([]byte(`{`+mixed+`}`), encoded); err == nil {
			t.Fatalf("混域被接受: %s", mixed)
		}
	}
	if _, err := config.WithCenterTimbre([]byte(`{"task_mode":"highlight"}`), encoded); err == nil {
		t.Fatal("高光模式被接受")
	}
	for _, bad := range []string{`null`, `{}`, `{"schema":1,"separate":false,"convert":true,"bindings":[]}`} {
		if _, err := highlight.DecodeFrozenCenterTimbre([]byte(bad)); err == nil {
			t.Fatalf("非法音色契约被接受: %s", bad)
		}
	}
}

func TestDevStandardCenterRunConfigurationGateAndZeroize(t *testing.T) {
	snapshot := highlight.FrozenCenterTimbre{Schema: 1, Bindings: []highlight.CenterExecutionBinding{}}
	core := configfixture.FullCoreProfile()
	core.Dedup.AudioTimbre.Enabled = true
	core.Dedup.AudioTimbre.StemSeparation.Enabled = true
	cfg := config.DefaultLocal()
	verifier := &localParamsVerifier{check: func(context.Context) error { return nil }, core: core, version: 1}
	s := &server{}
	err := s.runCenterTimbreTask(context.Background(), &store.Task{ID: 1, WorkDir: filepath.Join(t.TempDir(), "absent")}, cfg, verifier, nil, nil, snapshot)
	if err == nil || err.Error() != "center_timbre_configuration_changed" || !reflect.DeepEqual(*core, config.CoreProfile{}) || verifier.core != nil {
		t.Fatalf("err=%v zeroized=%v", err, reflect.DeepEqual(*core, config.CoreProfile{}))
	}
	if err := s.runCenterTimbreTask(context.Background(), &store.Task{}, cfg, nil, nil, nil, snapshot); err == nil {
		t.Fatal("未授权运行被接受")
	}
}

func TestDevStandardCenterJournalIndependentAndUnresolvedBarrier(t *testing.T) {
	snapshot, freezeErr := freezeCenterTimbre(domain.CenterTimbreConfig{Separate: true}, timbreCapabilities())
	if freezeErr != nil {
		t.Fatal(freezeErr)
	}
	work := t.TempDir()
	j, err := openCenterTimbreJournal(work, "1", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(j.path) != "center_timbre_jobs.json" {
		t.Fatal(j.path)
	}
	if err := j.begin(); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err != nil {
		t.Fatal("空活动媒体账本不能续跑", err)
	}
	receipt := timbreJournalFixture("timbre.separate")
	receipt.Binding.Binding = snapshot.Bindings[0].Binding
	receipt.Binding.Component = snapshot.Bindings[0].Component
	receipt.Body.Component = receipt.Binding.Component
	if err := j.recordMedia(receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err == nil {
		t.Fatal("丢失提交被盲目重试")
	}
	if err := j.beforeSourceCleanup(); err == nil {
		t.Fatal("未决源清理被放行")
	}
	if err := j.finish(); err == nil {
		t.Fatal("未决成功被放行")
	}
	receipt = timbreJournalSnapshot(receipt, "failed", 1)
	if err := j.recordMedia(receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err != nil {
		t.Fatal("终态失败不能重试", err)
	}
	if _, err := os.Stat(filepath.Join(work, "highlight_center_jobs.json")); !os.IsNotExist(err) {
		t.Fatal("写进了高光账本")
	}
	if _, err := openCenterTimbreJournal(work, "2", snapshot); err == nil {
		t.Fatal("任务身份被忽略")
	}
}

func TestDevStandardCenterJournalAcknowledgedResume(t *testing.T) {
	snapshot, err := freezeCenterTimbre(domain.CenterTimbreConfig{Separate: true}, timbreCapabilities())
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	j, err := openCenterTimbreJournal(work, "1", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.begin(); err != nil {
		t.Fatal(err)
	}
	r := timbreJournalFixture("timbre.separate")
	r.Binding.Binding = snapshot.Bindings[0].Binding
	r.Binding.Component = snapshot.Bindings[0].Component
	r.Body.Component = r.Binding.Component
	r = timbreJournalSnapshot(r, "succeeded", 1)
	media := []integration.RuntimeMediaResult{}
	for _, id := range []string{"vocals", "background"} {
		media = append(media, integration.RuntimeMediaResult{ID: id, Bytes: "100", SHA256: strings.Repeat("a", 64), SampleRate: 48000, Channels: 2, DurationMS: 1000})
	}
	r.Completion = &integration.RuntimeCompletion{Snapshot: *r.Snapshot, Body: r.Body, Result: integration.RuntimeResult{Component: r.Binding.Component, Media: media}}
	if err := j.recordMedia(r); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err == nil {
		t.Fatal("未确认的成功被续跑")
	}
	r.Snapshot.Acknowledged = true
	r.Snapshot.Cursor++
	if err := j.recordMedia(r); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err != nil {
		t.Fatal("已确认终态不能重跑", err)
	}
	snapshot.Bindings[0].Binding.Revision++
	if _, err := openCenterTimbreJournal(work, "1", snapshot); err == nil {
		t.Fatal("快照哈希未绑定")
	}
}

func TestDevStandardCenterDSPRunUsesProductionEngineWithoutSession(t *testing.T) {
	work := t.TempDir()
	core := configfixture.FullCoreProfile()
	core.Dedup.AudioTimbre.Enabled = false
	cfg := config.DefaultLocal()
	cfg.SrcDir = filepath.Join(work, "missing-source")
	cfg.OutDir = filepath.Join(work, "output")
	cfg.Project = "offline-boundary"
	cfg.EpisodeRegex = `^(.*)$`
	// 开发版默认开启模板融合,离线边界用例没有 bundled 模板资源,显式关掉。
	cfg.Overlay.TemplateFusion.Enabled = false
	vf := &devTimbreVerifier{core: core}
	events := make(chan engine.Event, 256)
	s := &server{runner: ffmpeg.NewRunner(filepath.Join(work, "bin"))}
	err := runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
		return s.runCenterTimbreTask(context.Background(), &store.Task{ID: 1, WorkDir: work}, cfg, vf, nil, inner, highlight.FrozenCenterTimbre{Schema: 1, Bindings: []highlight.CenterExecutionBinding{}})
	})
	if err == nil || !strings.Contains(err.Error(), "missing-source") {
		t.Fatalf("未在无中心的情况下到达生产源扫描: %v", err)
	}
	close(events)
	for event := range events {
		if event.Type == engine.EvAllDone {
			t.Fatal("源扫描失败却报告成功")
		}
	}
	if _, err := os.Stat(filepath.Join(work, "center_timbre_jobs.json")); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*core, config.CoreProfile{}) {
		t.Fatal("秘方域未清零")
	}
}

func TestDevStandardCenterTerminalWaitsForFinalization(t *testing.T) {
	events := make(chan engine.Event, 4)
	err := runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
		inner <- engine.Event{Type: engine.EvAllDone}
		return errors.New("session close failed")
	})
	if err == nil || len(events) != 0 {
		t.Fatal("终态事件提前上报")
	}
}
