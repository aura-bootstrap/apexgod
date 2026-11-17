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
