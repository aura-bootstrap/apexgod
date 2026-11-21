package config

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMasterFieldsDecodeFromNestedGroups(t *testing.T) {
	want := MasterCfg{
		Assembly:         MasterAssemblyCfg{TargetDurationSec: 901, MinimumOverlapSec: 2},
		OverlapDetection: OverlapDetectionCfg{WindowSec: 121, SampleFPS: 3, HashSize: 9, MaxHammingDistance: 11},
		Bookends: BookendsCfg{
			IntroEnabled: true, IntroPath: `W:\intro.mp4`,
			OutroEnabled: true, OutroPath: `W:\outro.mp4`,
		},
		Cropping: CroppingCfg{
			Mode: "shuffle", WindowDurationSec: RangeF{Min: 12, Max: 34}, MaxHeadTrimSec: 1.25,
			ShuffleSegmentCount: RangeF{Min: 2, Max: 4}, MicroSegmentCount: RangeF{Min: 1, Max: 3},
		},
		Transition: TransitionCfg{Probability: 0.25, Kind: "fade", Frames: RangeF{Min: 2, Max: 8}},
		ShotAlignment: ShotAlignmentCfg{
			ShuffleAlignShot: true,
			SceneThreshold:   0.4,
		},
		BadFrameAvoidance: BadFrameAvoidanceCfg{
			AvoidBadFrames: true,
			BlackMinDur:    0.6,
			BlackPixTh:     0.2,
			FreezeMinDur:   1.5,
			SegBlackBudget: 2.5,
		},
	}
	core := DefaultCoreProfile()
	core.Master = want
	raw, err := json.Marshal(core)
	if err != nil {
		t.Fatal(err)
	}
	if err := RequireFullSchema(raw); err != nil {
		t.Fatalf("当前完整 Schema 应接受 master 嵌套分组: %v", err)
	}
	var got CoreProfile
	if err := DecodeStrict(raw, &got); err != nil {
		t.Fatalf("当前严格解码应读取 master 嵌套分组: %v", err)
	}
	if !reflect.DeepEqual(got.Master, want) {
		t.Fatalf("master 嵌套分组往返不一致:\nwant=%+v\ngot=%+v", want, got.Master)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	if _, exists := top["clip"]; exists {
		t.Fatal("当前配置不得生成顶级 clip 域")
	}
}

func TestStrictDecodersRejectExtraClipWithoutMigration(t *testing.T) {
	coreRaw, err := json.Marshal(DefaultCoreProfile())
	if err != nil {
		t.Fatal(err)
	}
	withExtraClip := func(t *testing.T, raw []byte) []byte {
		t.Helper()
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err != nil {
			t.Fatal(err)
		}
		object["clip"] = json.RawMessage(`{"cropping":{"mode":"window","window_duration_sec":{"min":10,"max":20}},"bookends":{"intro_enabled":true}}`)
		patched, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		return patched
	}

	extraCore := withExtraClip(t, coreRaw)
	if err := RequireFullSchema(extraCore); err == nil {
		t.Fatal("完整 Schema 必须拒绝顶级 clip，不得改写为 master 配置")
	}
	var core CoreProfile
	if err := DecodeStrict(extraCore, &core); err == nil {
		t.Fatal("严格参数包解码必须拒绝顶级 clip")
	}

	localRaw, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeLocal(withExtraClip(t, localRaw)); err == nil {
		t.Fatal("本地投影必须拒绝 clip，不得把旧值迁入 master")
	}
}

func TestStrictDecodersRejectFlatMasterWithoutMigration(t *testing.T) {
	raw, err := json.Marshal(DefaultCoreProfile())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	master := object["master"].(map[string]any)
	for _, group := range []string{"shot_alignment", "bad_frame_avoidance"} {
		for key, value := range master[group].(map[string]any) {
			master[key] = value
		}
		delete(master, group)
	}
	flat, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if err := RequireFullSchema(flat); err == nil {
		t.Fatal("完整 Schema 必须拒绝旧 master 平铺字段")
	}
	var core CoreProfile
	if err := DecodeStrict(flat, &core); err == nil {
		t.Fatal("严格参数包解码必须拒绝旧 master 平铺字段")
	}
}

func TestRequireFullSchemaRejectsMalformedMaster(t *testing.T) {
	valid, err := json.Marshal(DefaultCoreProfile())
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(t *testing.T, fn func(map[string]any)) []byte {
		t.Helper()
		var object map[string]any
		if err := json.Unmarshal(valid, &object); err != nil {
			t.Fatal(err)
		}
		fn(object)
		raw, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	cases := map[string][]byte{
		"master 非对象": mutate(t, func(object map[string]any) { object["master"] = false }),
		"缺 master 子域": mutate(t, func(object map[string]any) {
			delete(object["master"].(map[string]any), "transition")
		}),
		"master 未知字段": mutate(t, func(object map[string]any) {
			object["master"].(map[string]any)["future_extension"] = true
		}),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if err := RequireFullSchema(raw); err == nil {
				t.Fatal("当前完整 Schema 应拒绝 malformed master")
			}
		})
	}
}
