package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// ---- 保存补全(completeParamsPayload)与默认值表契约测试 ----

func defsDecode(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	m, err := decodeParamsObject(raw)
	if err != nil {
		t.Fatalf("解析失败: %v (%s)", err, raw)
	}
	return m
}

// defsAt 取嵌套字段;路径不存在返回 (nil, false)。
func defsAt(m map[string]any, path ...string) (any, bool) {
	var cur any = m
	for _, k := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = obj[k]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// defsLeaves 收集叶路径 → 值(对象下钻,数组与标量都算叶)。
func defsLeaves(m map[string]any, prefix string, out map[string]any) {
	for k, v := range m {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if child, ok := v.(map[string]any); ok {
			defsLeaves(child, p, out)
			continue
		}
		out[p] = v
	}
}

func defsNum(t *testing.T, got any, want string) {
	t.Helper()
	if n, ok := got.(json.Number); !ok || n.String() != want {
		t.Errorf("数值应为 %s,得 %#v", want, got)
	}
}

type legacyParamsLayoutCase struct {
	name    string
	oldPath string
	newPath string
	payload map[string]any
}

func legacyParamsLayoutCases() []legacyParamsLayoutCase {
	cases := make([]legacyParamsLayoutCase, 0, 10)
	for _, item := range []struct {
		key   string
		group string
	}{
		{"shuffle_align_shot", "shot_alignment"},
		{"scene_threshold", "shot_alignment"},
		{"avoid_bad_frames", "bad_frame_avoidance"},
		{"black_min_dur", "bad_frame_avoidance"},
		{"black_pix_th", "bad_frame_avoidance"},
		{"freeze_min_dur", "bad_frame_avoidance"},
		{"seg_black_budget", "bad_frame_avoidance"},
	} {
		cases = append(cases, legacyParamsLayoutCase{
			name:    "master_" + item.key,
			oldPath: "master." + item.key,
			newPath: "master." + item.group + "." + item.key,
			payload: map[string]any{"master": map[string]any{item.key: true}},
		})
	}
	for _, key := range []string{"dsp_coloring", "stem_separation", "voice_conversion"} {
		cases = append(cases, legacyParamsLayoutCase{
			name:    "audio_timbre_" + key,
			oldPath: "dedup.audio_timbre." + key,
			newPath: "dedup." + key,
			payload: map[string]any{"dedup": map[string]any{"audio_timbre": map[string]any{key: map[string]any{}}}},
		})
	}
	return cases
}

func TestCompleteParamsPayloadRejectsLegacyLayout(t *testing.T) {
	for _, tc := range legacyParamsLayoutCases() {
		t.Run(tc.name+"_explicit", func(t *testing.T) {
			raw, err := json.Marshal(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			_, err = completeParamsPayload(raw, nil)
			if err == nil || !strings.Contains(err.Error(), tc.oldPath) || !strings.Contains(err.Error(), tc.newPath) {
				t.Fatalf("显式旧结构应拒绝并提示新路径 %s: %v", tc.newPath, err)
			}
		})
		t.Run(tc.name+"_current", func(t *testing.T) {
			raw, err := json.Marshal(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			_, err = completeParamsPayload(json.RawMessage(`{}`), raw)
			if err == nil || !strings.Contains(err.Error(), tc.oldPath) {
				t.Fatalf("旧 current 不得补全新旧双结构: %v", err)
			}
		})
	}
}

func TestCompleteParamsPayloadFillOrder(t *testing.T) {
	payload := json.RawMessage(`{
		"master": {"assembly": {"target_duration_sec": 1000}},
		"clip": {"cropping": {"mode": "window"}},
		"extra": {"keep": [1, "x", true]}
	}`)
	current := json.RawMessage(`{
		"dedup": {"vignette": {"probability": 0.9}},
		"clip": {"cropping": {"max_head_trim_sec": 0.5}},
		"master": {"assembly": {"minimum_overlap_sec": 7}},
		"stale_domain": {"old": 1}
	}`)
	out, err := completeParamsPayload(payload, current)
	if err != nil {
		t.Fatal(err)
	}
	got := defsDecode(t, out)

	// 显式提交优先
	if v, _ := defsAt(got, "master", "assembly", "target_duration_sec"); v != json.Number("1000") {
		t.Errorf("显式提交值应保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "clip", "cropping", "mode"); v != "window" {
		t.Errorf("显式提交值应保留,得 %#v", v)
	}
	// 当前已存次之(payload 未给)
	if v, _ := defsAt(got, "master", "assembly", "minimum_overlap_sec"); v != json.Number("7") {
		t.Errorf("缺项应取当前已存值,得 %#v", v)
	}
	if v, _ := defsAt(got, "clip", "cropping", "max_head_trim_sec"); v != json.Number("0.5") {
		t.Errorf("缺项应取当前已存值,得 %#v", v)
	}
	// 通用内置默认值兜底(当前也没有);clip 不再拥有专用默认表。
	if v, _ := defsAt(got, "master", "cropping", "window_duration_sec", "max"); v != json.Number("720") {
		t.Errorf("缺项应取内置默认值,得 %#v", v)
	}
	if _, ok := defsAt(got, "clip", "cropping", "window_duration_sec"); ok {
		t.Error("clip 额外配置不得按已删除的专用默认值补全")
	}
	if v, _ := defsAt(got, "dedup", "soft_glow", "probability"); v != json.Number("0.5") {
		t.Errorf("缺项应取内置默认值,得 %#v", v)
	}
	// 当前值对象内的缺项同样被默认值补全(下钻)
	if v, _ := defsAt(got, "dedup", "vignette", "probability"); v != json.Number("0.9") {
		t.Errorf("当前对象内已有值应保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "dedup", "vignette", "strength", "max"); v != json.Number("0.15") {
		t.Errorf("当前对象内缺项应补默认值,得 %#v", v)
	}
	// 额外键透传(payload 与 current 的)
	if v, ok := defsAt(got, "extra", "keep"); !ok || !reflect.DeepEqual(v, []any{json.Number("1"), "x", true}) {
		t.Errorf("额外键应透传,得 %#v", v)
	}
	if v, ok := defsAt(got, "stale_domain", "old"); !ok || v != json.Number("1") {
		t.Errorf("当前 payload 的额外键应透传,得 %#v", v)
	}
	// 不论是否携带 clip,都只按同一份通用默认表补齐,额外配置不删除。
	wantLeaves := map[string]any{}
	defsLeaves(paramsDefaults, "", wantLeaves)
	gotLeaves := map[string]any{}
	defsLeaves(got, "", gotLeaves)
	for p := range wantLeaves {
		if _, ok := gotLeaves[p]; !ok {
			t.Errorf("补全后缺键: %s", p)
		}
	}
}

func TestCompleteParamsPayloadPreservesClipWithoutMasterConversion(t *testing.T) {
	payload := json.RawMessage(`{"master":{"cropping":{"mode":"full"}}}`)
	current := json.RawMessage(`{
		"master":{"assembly":{"target_duration_sec":1000}},
		"clip":{"cropping":{"mode":"window","window_duration_sec":{"min":10,"max":20}},"bookends":{"enabled":true}}
	}`)
	out, err := completeParamsPayload(payload, current)
	if err != nil {
		t.Fatal(err)
	}
	got := defsDecode(t, out)
	if v, _ := defsAt(got, "clip", "cropping", "mode"); v != "window" {
		t.Errorf("current 的 clip 额外配置应原样保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "clip", "cropping", "window_duration_sec", "max"); v != json.Number("20") {
		t.Errorf("clip 自有值不得被通用默认值改写,得 %#v", v)
	}
	if v, _ := defsAt(got, "clip", "bookends", "enabled"); v != true {
		t.Errorf("clip.bookends 应原样保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "master", "assembly", "target_duration_sec"); v != json.Number("1000") {
		t.Errorf("最新 master 原字段应继承当前值,得 %#v", v)
	}
	if v, _ := defsAt(got, "master", "cropping", "mode"); v != "full" {
		t.Errorf("最新显式值应保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "master", "cropping", "window_duration_sec", "max"); v != json.Number("720") {
		t.Errorf("clip 不得转换到 master,缺项应使用通用默认值,得 %#v", v)
	}
}

func TestCompleteParamsPayloadFalsyAndNull(t *testing.T) {
	payload := json.RawMessage(`{
		"clip": {"avoid_bad_frames": false, "black_min_dur": 0},
		"overlay": {"top_band": {"enabled": false, "colors": []}, "title": {"texts": [], "font_file": ""}},
		"concurrency": {"automatic_concurrency": {"enabled": false}}
	}`)
	out, err := completeParamsPayload(payload, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := defsDecode(t, out)
	// 显式假值/空值不得被默认值顶掉
	if v, _ := defsAt(got, "clip", "avoid_bad_frames"); v != false {
		t.Errorf("显式 false 应保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "clip", "black_min_dur"); v != json.Number("0") {
		t.Errorf("显式 0 应保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "overlay", "top_band", "colors"); !reflect.DeepEqual(v, []any{}) {
		t.Errorf("显式空数组应保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "overlay", "title", "texts"); !reflect.DeepEqual(v, []any{}) {
		t.Errorf("显式空数组应保留,得 %#v", v)
	}
	if v, _ := defsAt(got, "overlay", "title", "font_file"); v != "" {
		t.Errorf("显式空串应保留,得 %#v", v)
	}
	// 通用默认表中的 null 视为未填并补默认值。
	nulled := json.RawMessage(`{"dedup": {"soft_glow": null}, "master": {"bad_frame_avoidance": {"avoid_bad_frames": null}}}`)
	out, err = completeParamsPayload(nulled, nil)
	if err != nil {
		t.Fatal(err)
	}
	got = defsDecode(t, out)
	if v, _ := defsAt(got, "dedup", "soft_glow", "probability"); v != json.Number("0.5") {
		t.Errorf("null 应视为缺项补默认值,得 %#v", v)
	}
	if v, _ := defsAt(got, "master", "bad_frame_avoidance", "avoid_bad_frames"); v != true {
		t.Errorf("null 应视为缺项补默认值,得 %#v", v)
	}
}

func TestCompleteParamsPayloadIdempotent(t *testing.T) {
	payload := json.RawMessage(`{"clip": {"cropping": {"mode": "full"}}}`)
	once, err := completeParamsPayload(payload, nil)
	if err != nil {
		t.Fatal(err)
	}
	twice, err := completeParamsPayload(once, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(once) != string(twice) {
		t.Errorf("补全应幂等:\n%s\n%s", once, twice)
	}
	// 空 payload 首配 = 纯默认值表
	fromEmpty, err := completeParamsPayload(json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	emptyLeaves := map[string]any{}
	defsLeaves(defsDecode(t, fromEmpty), "", emptyLeaves)
	defLeaves := map[string]any{}
	defsLeaves(defsDecode(t, paramsDefaultsJSON), "", defLeaves)
	if !reflect.DeepEqual(emptyLeaves, defLeaves) {
		t.Errorf("空 payload 补全后应与默认值表一致: got=%d def=%d", len(emptyLeaves), len(defLeaves))
	}
}

// TestParamsDefaultsTableContract 锁定默认值表(开发版调优母本)的结构与关键档位:
// 开发版默认值调整后此表须同步重导,失败即提醒同步。
func TestParamsDefaultsTableContract(t *testing.T) {
	def := defsDecode(t, paramsDefaultsJSON)
	for _, d := range []string{"master", "dedup", "overlay", "encoding", "spec", "concurrency", "subtitle", "highlight"} {
		if _, ok := def[d]; !ok {
			t.Errorf("默认值表缺配置域 %s", d)
		}
	}
	if len(def) != 8 {
		t.Errorf("默认值表应恰有八域,得 %d", len(def))
	}
	leaves := map[string]any{}
	defsLeaves(def, "", leaves)
	// 257 → 251:模型中心唯一入口断代删除 highlight.scoring 五字段与
	// dedup.stem_separation.device 共六条叶路径;后续三级同构仅移动路径,叶数不变。
	// 285 → 251:generation/V3 下线,generation 域 34 条叶路径退出默认表。
	// 251 → 253:highlight.media 新增字幕开关与镜头阈值两条叶路径。
	// 253 → 275:新增 subtitle 规范域 22 条叶路径。
	// 275 → 277:字幕检测新增修复引擎与 OCR 模型两叶;277 → 278:字幕样式新增自动适配字号。
	if len(leaves) != 278 {
		t.Errorf("默认值表叶路径应 278 条(range 计 min/max 两条),得 %d", len(leaves))
	}
	if _, present := defsAt(def, "subtitle", "mode"); present {
		t.Error("默认值表不得再含 subtitle.mode 根字段")
	}
	// R15.13 档位:四个开关全开 + 关键推荐值(与开发版 config.go 对齐)
	cases := []struct {
		path []string
		want any
	}{
		{[]string{"master", "bad_frame_avoidance", "avoid_bad_frames"}, true},
		{[]string{"master", "shot_alignment", "shuffle_align_shot"}, true},
		{[]string{"dedup", "container_metadata", "metadata_jitter"}, true},
		{[]string{"encoding", "gpu_color_pipeline", "enabled"}, true},
		{[]string{"encoding", "automatic_encoding", "enabled"}, true},
		{[]string{"concurrency", "automatic_concurrency", "enabled"}, true},
		{[]string{"master", "cropping", "mode"}, "shuffle"},
		{[]string{"master", "cropping", "micro_segment_count", "min"}, json.Number("1")},
		{[]string{"master", "transition", "probability"}, json.Number("0.017452006980802817")},
		{[]string{"dedup", "geometry_transform", "rotation_max_degrees"}, json.Number("0.3")},
		{[]string{"master", "assembly", "target_duration_sec"}, json.Number("900")},
		{[]string{"encoding", "encoder", "codec"}, "h264_nvenc"},
		{[]string{"encoding", "encoder", "preset"}, "p6"},
		{[]string{"encoding", "encoder", "timeout_sec"}, json.Number("1800")},
		{[]string{"concurrency", "task_scheduling", "worker_count"}, json.Number("1")},
		{[]string{"subtitle", "processing", "mode"}, "off"},
		{[]string{"spec", "output_spec", "audio_sample_rate_hz"}, json.Number("44100")},
		{[]string{"dedup", "audio_adjustment", "eq_bands"}, []any{json.Number("80"), json.Number("250"), json.Number("800"), json.Number("2500"), json.Number("8000")}},
	}
	for _, c := range cases {
		got, ok := defsAt(def, c.path...)
		if !ok {
			t.Errorf("默认值表缺 %v", c.path)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v 应为 %#v,得 %#v", c.path, c.want, got)
		}
	}
}

// TestParamsDefaultsHighlightDomainMatchesServer 锁定默认表 highlight 域与服务器高光默认档位
// 逐字段一致：任一侧调整后此测试失败即提醒同步，避免管理端首屏与执行档位分叉。
func TestParamsDefaultsHighlightDomainMatchesServer(t *testing.T) {
	def := defsDecode(t, paramsDefaultsJSON)
	want, err := HighlightParamsDomain(DefaultStreamHighlightConfig(), DraftHighlightExportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(def[highlightDomainKey], want) {
		gotJSON, _ := json.Marshal(def[highlightDomainKey])
		wantJSON, _ := json.Marshal(want)
		t.Errorf("highlight 默认域漂移:\n got=%s\nwant=%s", gotJSON, wantJSON)
	}
	payload, err := completeParamsPayload(json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := highlightConfigFromDomain(defsDecode(t, payload)[highlightDomainKey].(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, DefaultStreamHighlightConfig()) {
		t.Errorf("补全后的高光配置应等于服务器默认档位: %+v", cfg)
	}
}
