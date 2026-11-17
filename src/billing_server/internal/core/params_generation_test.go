package core_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	redimo "github.com/aura-studio/redimo/v2"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

// 配置域统一迁移回归:旧 params:v3:* 版本化键只读保留,存量 V3 版本锁与已签发 ConfigRef
// 经别名继续生效;统一历史与旧号段撞号时按 generation 域存在性消歧。
func TestLegacyV3LockAndConfigRefResolveViaReadOnlyAliases(t *testing.T) {
	s := testutil.NewServer(t)
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	// 旧 V3 快照在生产中只经补全器写入,核心字段必在:先走一次真实 V3 保存,
	// 取其 generation 域字节作为旧命名空间的快照内容。
	saveV3GenerationConfig(t, s, "legacy-v3", 0)
	row, err := s.GetParams(ctx(), core.ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	var domains map[string]json.RawMessage
	if err := json.Unmarshal(row.Payload, &domains); err != nil {
		t.Fatal(err)
	}
	legacyV3 := domains["generation"]
	if len(legacyV3) == 0 {
		t.Fatal("统一保存后 generation 域缺失")
	}
	legacyKeys := map[string]string{
		"fengshen-slicer:params:v3:current": core.MarshalStoredParams(4, legacyV3),
		"fengshen-slicer:params:v3:hist:4":  core.MarshalStoredParamsHist(4, legacyV3, s.Now().Unix(), "legacy-admin"),
		"fengshen-slicer:params:v3:locks": string(mustJSON(t, []core.ParamLockEntry{
			{ID: 1, MaxClientVersion: "3.13.0", Version: 4, CreatedAt: s.Now().Unix(), Actor: "legacy-admin"},
		})),
		"fengshen-slicer:params:v3:lock:1": string(mustJSON(t, map[string]any{
			"id": 1, "max_client_version": "3.13.0", "payload": legacyV3,
			"version": 4, "created_at": s.Now().Unix(), "actor": "legacy-admin",
		})),
	}
	for key, val := range legacyKeys {
		if _, err := cli.SET(key, val); err != nil {
			t.Fatal(err)
		}
	}
	// 合并态:统一 current 已到 v57(V2 时代字节,尚无 generation 域);
	// 统一 hist:4 是 V2 时代快照,与旧 V3 号段撞号,不得被误认为 V3 配置。
	if _, err := cli.SET("fengshen-slicer:params:current",
		core.MarshalStoredParams(57, json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`))); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET("fengshen-slicer:params:hist:4",
		core.MarshalStoredParamsHist(4, json.RawMessage(`{"v":4}`), s.Now().Unix(), "v2-admin")); err != nil {
		t.Fatal(err)
	}
	setV3GenerationKeys(t, s)
	fixture := activateV3Device(t, s)

	// 存量 V3 客户端命中旧版本锁别名:ParamVersion 仍是旧号段 4,内容来自旧快照。
	oldEnv := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.13.0"), "legacy-lock-route")
	oldResp := call(t, s, oldEnv, "10.30.0.1")
	if !oldResp.OK || oldResp.ConfigTrack != core.ConfigTrackV3 || oldResp.ParamVersion != 4 || oldResp.ParamPack == nil {
		t.Fatalf("旧 V3 版本锁别名路由失败: %+v", oldResp)
	}
	var oldParams map[string]any
	oldAAD, err := core.ParamAADForTrack(core.ConfigTrackV3, fixture.key, oldEnv.Auth.Nonce, 4)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.UnpackParams(fixture.paramKey, oldResp.ParamPack, oldAAD, &oldParams); err != nil {
		t.Fatal(err)
	}
	if oldParams["client"].(map[string]any)["ui"].(map[string]any)["prompt_placeholder"] != "legacy-v3" {
		t.Fatalf("旧锁快照内容错误: %v", oldParams)
	}

	// 已签发旧 ConfigRef(version=4)经 generation_auth:统一 hist:4 无 generation 域 →
	// 回落旧 params:v3:hist:4 别名取执行快照,模板内容逐字来自旧快照。
	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 4, ContractVersion: core.V3ContractVersion}
	auth := authorizeV3ForTest(t, s, fixture, ref, "legacy-ref-auth", "template-1", 1)
	if !auth.OK || auth.ConfigRef == nil || *auth.ConfigRef != ref || auth.Execution == nil ||
		auth.Execution.Template.Name != "正脸模板" || auth.Execution.Template.DialogueText != "原始台词" {
		t.Fatalf("旧 ConfigRef 别名执行快照错误: %+v", auth)
	}

	// 新客户端越过旧阈值取统一 current:generation 域从旧 current 只读投影,内容同源仅版本升。
	newResp := call(t, s, v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.99.0"), "legacy-current-project"), "10.30.0.1")
	if !newResp.OK || newResp.ParamVersion != 57 || newResp.ParamPack == nil {
		t.Fatalf("新客户端应取统一 current v57: %+v", newResp)
	}
	var newParams map[string]any
	newAAD, err := core.ParamAADForTrack(core.ConfigTrackV3, fixture.key, "legacy-current-project", 57)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.UnpackParams(fixture.paramKey, newResp.ParamPack, newAAD, &newParams); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(oldParams, newParams) {
		t.Fatalf("迁移窗口新旧客户端 V3 投影内容应同源:\nold=%v\nnew=%v", oldParams, newParams)
	}

	// 旧键只读:全部路由/授权不得改写旧命名空间任何字节。
	for key, want := range legacyKeys {
		rv, err := cli.GET(key)
		if err != nil {
			t.Fatal(err)
		}
		if rv.String() != want {
			t.Fatalf("旧键 %s 被改写:\n got=%s\nwant=%s", key, rv.String(), want)
		}
	}

	// 旧锁 detail 缺失同样 fail-closed,不回退 current。
	if _, err := cli.DEL("fengshen-slicer:params:v3:lock:1"); err != nil {
		t.Fatal(err)
	}
	missing := call(t, s, v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.13.0"), "legacy-lock-missing"), "10.30.0.1")
	if missing.OK || missing.Code != core.CodeNoParams || missing.ConfigTrack != core.ConfigTrackV3 {
		t.Fatalf("旧 V3 锁 detail 缺失必须 fail-closed: %+v", missing)
	}
}

// V2 视图保存推高共享版本号,但 V3 客户端投影内容必须逐字不变(仅版本号升)。
func TestV2SaveKeepsV3ClientProjectionContent(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3Prompt(t, s, "stable-content", 0)
	fixture := activateV3Device(t, s)
	unpack := func(nonce string, wantVersion int64) map[string]any {
		t.Helper()
		env := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), nonce)
		resp := call(t, s, env, "10.30.0.1")
		if !resp.OK || resp.ParamVersion != wantVersion || resp.ParamPack == nil {
			t.Fatalf("V3 下发异常: %+v", resp)
		}
		aad, err := core.ParamAADForTrack(core.ConfigTrackV3, fixture.key, nonce, wantVersion)
		if err != nil {
			t.Fatal(err)
		}
		var params map[string]any
		if err := core.UnpackParams(fixture.paramKey, resp.ParamPack, aad, &params); err != nil {
			t.Fatal(err)
		}
		return params
	}
	before := unpack("v2-save-before", 1)
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 1234), "v2-admin", 1, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	after := unpack("v2-save-after", 2)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("V2 保存后 V3 投影内容漂移:\nbefore=%v\nafter=%v", before, after)
	}
}

// 回滚断代前旧快照(含 device/scoring 模型直连字段)必须成功:隐式回填先摘字段再补全;
// 表单/粘贴路径显式提交同字段仍拒绝。
func TestRollbackPrunesLegacyModelFieldsFromOldSnapshot(t *testing.T) {
	s := testutil.NewServer(t)
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	legacyRaw := mustJSON(t, legacyModelSchemaPayload(900))
	removedRaw := mustJSON(t, removedModelSchemaPayload(1200))
	if _, err := cli.SET("fengshen-slicer:params:current", core.MarshalStoredParams(2, removedRaw)); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET("fengshen-slicer:params:hist:1",
		core.MarshalStoredParamsHist(1, legacyRaw, s.Now().Unix(), "legacy-admin")); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET("fengshen-slicer:params:hist:2",
		core.MarshalStoredParamsHist(2, removedRaw, s.Now().Unix(), "admin")); err != nil {
		t.Fatal(err)
	}
	version, err := s.RollbackParams(ctx(), 1, "admin", core.ConfigTrackV2)
	if err != nil || version != 3 {
		t.Fatalf("回滚含 device/scoring 旧快照失败: version=%d err=%v", version, err)
	}
	row, err := s.GetParams(ctx(), core.ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(row.Payload, &got); err != nil {
		t.Fatal(err)
	}
	assertModelSchemaShape(t, got, false)
	if targetDuration(got) != 900 {
		t.Fatalf("回滚应恢复旧快照业务档位: target_duration_sec=%v", targetDuration(got))
	}
	if _, err := s.PutParams(ctx(), legacyRaw, "admin", 3, core.ConfigTrackV2); err == nil ||
		!strings.Contains(err.Error(), core.CodeBadRequest) {
		t.Fatalf("显式提交模型直连字段仍须拒绝: %v", err)
	}
}
