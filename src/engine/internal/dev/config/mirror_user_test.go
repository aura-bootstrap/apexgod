// 镜像守护:开发版执行链与用户版在「合并语义 + 归零保留集 + 域字段表」上同构。
// 刻意不对称(不得当成漂移去"修"):
//   - 默认值按渠道分化:2026-11-17 起开发版出厂默认按「用户版 UI 可见集」划分,
//     秘方域(master 非 UI 子字段/dedup/encoding/spec/concurrency)全零,
//     完整配方只存测试夹具 configfixture;用户版出厂仍是服务端下发前的保守默认
//     (full/音色关),两侧默认值不可互比,本守护只比语义与字段表;
//   - highlight 域为用户版独有;
//   - env.ffmpeg_url 已下线,开发版迁移时精确剥除(本地化红线),用户版仍保留。
//
// 两渠道 Config 是不同 Go 类型且不可互转,故用规范化 JSON(键排序)比对:
// 结构体字段声明顺序两侧不同,直接比 Marshal 字节会误报。
package config

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	userconfig "fengshen-slicer/engine/internal/user/config"
)

// coreFields 是两渠道必须同构的秘方/可见域(highlight 为用户版独有,刻意排除)。
var coreFields = []string{"Master", "Dedup", "Overlay", "Encoding", "Spec", "Concurrency"}

// localFields 是归零后仍保留的本地可见域。Env 因 ffmpeg_url 不对称,单列不入镜像。
var localFields = []string{"Project", "SrcDir", "OutDir", "EpisodeRegex", "EpisodeFiles", "MasterFile", "OutName", "VersionsPerProcess"}

func canonicalJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var m any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	// map 键由 encoding/json 排序输出,消除两侧字段声明顺序差异
	b, err = json.Marshal(m)
	if err != nil {
		t.Fatalf("规范化失败: %v", err)
	}
	return string(b)
}

func assertDomainsEqual(t *testing.T, label string, dev, user any) {
	t.Helper()
	dv, uv := reflect.ValueOf(dev), reflect.ValueOf(user)
	for _, f := range coreFields {
		dj := canonicalJSON(t, dv.FieldByName(f).Interface())
		uj := canonicalJSON(t, uv.FieldByName(f).Interface())
		if dj != uj {
			t.Errorf("%s: 域 %s 两渠道漂移\n dev=%s\nuser=%s", label, f, dj, uj)
		}
	}
}

// jsonKeyPaths 递归收集 JSON 键路径(数组取首元素形状),用于字段表镜像。
func jsonKeyPaths(t *testing.T, v any) []string {
	t.Helper()
	var m any
	if err := json.Unmarshal([]byte(canonicalJSON(t, v)), &m); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	var out []string
	var walk func(any, string)
	walk = func(n any, path string) {
		switch x := n.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				out = append(out, path+"/"+k)
				walk(x[k], path+"/"+k)
			}
		case []any:
			if len(x) > 0 {
				walk(x[0], path+"[]")
			}
		}
	}
	walk(m, "")
	return out
}

// applyPatch 把 JSON 补丁深合并进配置。两渠道共用同一套 json 键,
// 故一份补丁可双投,不必为每个渠道重写一遍 typed 赋值。
func applyPatch(t *testing.T, dst any, patch map[string]any) {
	t.Helper()
	b, err := json.Marshal(dst)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	mergePatch(m, patch)
	b, err = json.Marshal(m)
	if err != nil {
		t.Fatalf("补丁序列化失败: %v", err)
	}
	if err := json.Unmarshal(b, dst); err != nil {
		t.Fatalf("补丁回写失败: %v", err)
	}
}

func mergePatch(dst map[string]any, patch map[string]any) {
	for k, v := range patch {
		if sub, ok := v.(map[string]any); ok {
			if cur, ok := dst[k].(map[string]any); ok {
				mergePatch(cur, sub)
				continue
			}
		}
		dst[k] = v
	}
}

// sameInputs 造一组两渠道逐字节相同的输入:以用户版 Default() 为共同基线
// (开发版生产默认已清空秘方,不再能当基线),跨类型灌进开发版 Config
// (highlight/env.ffmpeg_url 等用户版独有键被忽略或落 RawMessage,均不入比对)。
func sameInputs(t *testing.T) (*Config, *userconfig.Config, *CoreProfile, *userconfig.CoreProfile) {
	t.Helper()
	devLocal := Default()
	userLocal := userconfig.Default()
	b, err := json.Marshal(userLocal)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if err := json.Unmarshal(b, devLocal); err != nil {
		t.Fatalf("跨渠道灌入失败: %v", err)
	}
	devCore := DefaultCoreProfile()
	userCore := userconfig.DefaultCoreProfile()
	b, err = json.Marshal(userCore)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if err := json.Unmarshal(b, devCore); err != nil {
		t.Fatalf("跨渠道灌入失败: %v", err)
	}
	return devLocal, userLocal, devCore, userCore
}

func TestStrictSchemaAndMasterDecodeMirrorUser(t *testing.T) {
	_, _, devCore, userCore := sameInputs(t)
	devRaw, err := json.Marshal(devCore)
	if err != nil {
		t.Fatal(err)
	}
	userRaw, err := json.Marshal(userCore)
	if err != nil {
		t.Fatal(err)
	}
	if err := RequireFullSchema(devRaw); err != nil {
		t.Fatalf("开发版完整 Schema 应接受当前 master 结构: %v", err)
	}
	if err := userconfig.RequireFullSchema(userRaw); err != nil {
		t.Fatalf("用户版完整 Schema 应接受当前 master 结构: %v", err)
	}
	var devDecoded CoreProfile
	var userDecoded userconfig.CoreProfile
	if err := DecodeStrict(devRaw, &devDecoded); err != nil {
		t.Fatalf("开发版应直读 master: %v", err)
	}
	if err := userconfig.DecodeStrict(userRaw, &userDecoded); err != nil {
		t.Fatalf("用户版应直读 master: %v", err)
	}
	assertDomainsEqual(t, "当前严格 Schema 直读", devDecoded, userDecoded)

	withExtraClip := func(raw []byte) []byte {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err != nil {
			t.Fatal(err)
		}
		object["clip"] = json.RawMessage(`{"cropping":{"mode":"window"}}`)
		legacyRaw, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		return legacyRaw
	}
	devLegacy := withExtraClip(devRaw)
	userLegacy := withExtraClip(userRaw)
	if err := RequireFullSchema(devLegacy); err == nil {
		t.Fatal("开发版完整 Schema 不得接受或迁移 clip")
	}
	if err := userconfig.RequireFullSchema(userLegacy); err == nil {
		t.Fatal("用户版完整 Schema 不得接受或迁移 clip")
	}
	if err := DecodeStrict(devLegacy, &devDecoded); err == nil {
		t.Fatal("开发版严格解码不得接受 clip")
	}
	if err := userconfig.DecodeStrict(userLegacy, &userDecoded); err == nil {
		t.Fatal("用户版严格解码不得接受 clip")
	}
}

func TestSharedDomainSchemaMirrorUser(t *testing.T) {
	// 只比字段表,不比默认值(默认值按渠道刻意分化);基线同 sameInputs
	dev, user := Default(), userconfig.Default()
	b, err := json.Marshal(user)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if err := json.Unmarshal(b, dev); err != nil {
		t.Fatalf("跨渠道灌入失败: %v", err)
	}
	dv, uv := reflect.ValueOf(*dev), reflect.ValueOf(*user)
	for _, f := range coreFields {
		dk := jsonKeyPaths(t, dv.FieldByName(f).Interface())
		uk := jsonKeyPaths(t, uv.FieldByName(f).Interface())
		if !reflect.DeepEqual(dk, uk) {
			t.Errorf("域 %s 字段表漂移\n dev=%v\nuser=%v", f, dk, uk)
		}
	}
	devCore, userCore := DefaultCoreProfile(), userconfig.DefaultCoreProfile()
	b, err = json.Marshal(userCore)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if err := json.Unmarshal(b, devCore); err != nil {
		t.Fatalf("跨渠道灌入失败: %v", err)
	}
	dcv, ucv := reflect.ValueOf(*devCore), reflect.ValueOf(*userCore)
	for _, f := range coreFields {
		dk := jsonKeyPaths(t, dcv.FieldByName(f).Interface())
		uk := jsonKeyPaths(t, ucv.FieldByName(f).Interface())
		if !reflect.DeepEqual(dk, uk) {
			t.Errorf("CoreProfile 域 %s 字段表漂移\n dev=%v\nuser=%v", f, dk, uk)
		}
	}
}

func TestEditingFieldsLiveUnderMasterAcrossChannels(t *testing.T) {
	relativePaths := []string{
		"cropping.mode",
		"cropping.window_duration_sec",
		"cropping.max_head_trim_sec",
		"cropping.shuffle_segment_count",
		"cropping.micro_segment_count",
		"shuffle_align_shot",
		"scene_threshold",
		"avoid_bad_frames",
		"black_min_dur",
		"black_pix_th",
		"freeze_min_dur",
		"seg_black_budget",
		"bookends.intro_enabled",
		"bookends.intro_path",
		"bookends.outro_enabled",
		"bookends.outro_path",
		"transition.probability",
		"transition.kind",
		"transition.frames",
	}
	for _, tc := range []struct {
		name string
		dev  any
		user any
	}{
		{"Config", Default(), userconfig.Default()},
		{"CoreProfile", DefaultCoreProfile(), userconfig.DefaultCoreProfile()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devPaths := jsonKeyPaths(t, tc.dev)
			userPaths := jsonKeyPaths(t, tc.user)
			for _, set := range []struct {
				name  string
				paths []string
			}{{"dev", devPaths}, {"user", userPaths}} {
				if slicesContains(set.paths, "/clip") {
					t.Errorf("%s %s 最新 JSON 不得生成顶级 clip", set.name, tc.name)
				}
				for _, relative := range relativePaths {
					want := "/master/" + strings.ReplaceAll(relative, ".", "/")
					if !slicesContains(set.paths, want) {
						t.Errorf("%s %s 缺十九叶落点 %s", set.name, tc.name, want)
					}
					if slicesContains(set.paths, "/clip/"+strings.ReplaceAll(relative, ".", "/")) {
						t.Errorf("%s %s 仍生成旧落点 %s", set.name, tc.name, relative)
					}
				}
			}
		})
	}
}

func slicesContains(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

func TestMergeCoreMirrorUser(t *testing.T) {
	// 参数库窗口刻意区别于本地默认(600..720),否则"谁胜"不可观测
	coreWindow := map[string]any{
		"master": map[string]any{"cropping": map[string]any{
			"window_duration_sec": map[string]any{"min": 100, "max": 200},
		}},
	}
	cases := []struct {
		name       string
		localPatch map[string]any
		wantWindow RangeF
	}{
		{"本地窗口有效→本地胜", nil, RangeF{600, 720}},
		{"本地无覆盖(min=0)→参数库胜", map[string]any{
			"master": map[string]any{"cropping": map[string]any{
				"window_duration_sec": map[string]any{"min": 0, "max": 0},
			}},
		}, RangeF{100, 200}},
		{"本地非法覆盖(max<min)→参数库胜", map[string]any{
			"master": map[string]any{"cropping": map[string]any{
				"window_duration_sec": map[string]any{"min": 500, "max": 400},
			}},
		}, RangeF{100, 200}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			devLocal, userLocal, devCore, userCore := sameInputs(t)
			if c.localPatch != nil {
				applyPatch(t, devLocal, c.localPatch)
				applyPatch(t, userLocal, c.localPatch)
			}
			applyPatch(t, devCore, coreWindow)
			applyPatch(t, userCore, coreWindow)

			devMerged := MergeCore(devLocal, devCore)
			userMerged := userconfig.MergeCore(userLocal, userCore)
			assertDomainsEqual(t, c.name, *devMerged, *userMerged)
			if devMerged.Master.Cropping.WindowDurationSec != c.wantWindow {
				t.Errorf("窗口优先级: got %v, want %v", devMerged.Master.Cropping.WindowDurationSec, c.wantWindow)
			}
		})
	}
}

func TestMergeCoreLocalVisibleDomainsWinMirrorUser(t *testing.T) {
	// 本地可见域全改 + 秘方域改脏:overlay/bookends/mode 恒取本地,秘方域恒取参数库
	localPatch := map[string]any{
		"overlay": map[string]any{"template_fusion": map[string]any{"enabled": false}},
		"master": map[string]any{
			"assembly": map[string]any{"target_duration_sec": 111},
			"bookends": map[string]any{"intro_enabled": true, "intro_path": `W:\片头.mp4`},
			"cropping": map[string]any{"mode": "window"},
		},
		"concurrency": map[string]any{"task_scheduling": map[string]any{"worker_count": 99}},
	}
	corePatch := map[string]any{
		"overlay": map[string]any{"template_fusion": map[string]any{"enabled": true}},
		"master": map[string]any{
			"assembly": map[string]any{"target_duration_sec": 1234},
			"bookends": map[string]any{"intro_enabled": false, "intro_path": ""},
			"cropping": map[string]any{"mode": "full"},
		},
		"concurrency": map[string]any{"task_scheduling": map[string]any{"worker_count": 4}},
	}
	devLocal, userLocal, devCore, userCore := sameInputs(t)
	applyPatch(t, devLocal, localPatch)
	applyPatch(t, userLocal, localPatch)
	applyPatch(t, devCore, corePatch)
	applyPatch(t, userCore, corePatch)

	devMerged := MergeCore(devLocal, devCore)
	userMerged := userconfig.MergeCore(userLocal, userCore)
	assertDomainsEqual(t, "本地可见域恒胜", *devMerged, *userMerged)

	if devMerged.Overlay.TemplateFusion.Enabled {
		t.Error("overlay 须恒取本地(参数库 overlay 被丢弃)")
	}
	if !devMerged.Master.Bookends.IntroEnabled || devMerged.Master.Bookends.IntroPath != `W:\片头.mp4` {
		t.Errorf("master.bookends 须恒取本地: %+v", devMerged.Master.Bookends)
	}
	if devMerged.Master.Cropping.Mode != "window" {
		t.Errorf("master.cropping.mode 须恒取本地: %q", devMerged.Master.Cropping.Mode)
	}
	if devMerged.Master.Assembly.TargetDurationSec != 1234 {
		t.Errorf("master 秘方域须恒取参数库: %v", devMerged.Master.Assembly.TargetDurationSec)
	}
	if devMerged.Concurrency.TaskScheduling.WorkerCount != 4 {
		t.Errorf("concurrency 秘方域须恒取参数库: %v", devMerged.Concurrency.TaskScheduling.WorkerCount)
	}
}

func TestZeroizeCoreRetentionMirrorUser(t *testing.T) {
	devLocal, userLocal, devCore, userCore := sameInputs(t)
	patch := map[string]any{
		"project":  "镜像守护",
		"out_name": "mirror-{task}.mp4",
		"out_dir":  `W:\out`,
		"master": map[string]any{
			"bookends": map[string]any{"intro_enabled": true, "intro_path": `W:\片头.mp4`},
		},
	}
	applyPatch(t, devLocal, patch)
	applyPatch(t, userLocal, patch)

	devMerged := MergeCore(devLocal, devCore)
	userMerged := userconfig.MergeCore(userLocal, userCore)
	assertDomainsEqual(t, "归零前", *devMerged, *userMerged)
	// 归零前非零的本地域,归零后必须原样保留(Default() 里本就为空的域不参与判定)
	retained := map[string]bool{}
	for _, f := range localFields {
		retained[f] = !reflect.ValueOf(*devMerged).FieldByName(f).IsZero()
	}
	retained["Overlay"] = !reflect.ValueOf(*devMerged).FieldByName("Overlay").IsZero()
	retained["Env"] = !reflect.ValueOf(*devMerged).FieldByName("Env").IsZero()

	devMerged.ZeroizeCore()
	userMerged.ZeroizeCore()
	assertDomainsEqual(t, "归零后", *devMerged, *userMerged)
	for _, f := range localFields {
		dj := canonicalJSON(t, reflect.ValueOf(*devMerged).FieldByName(f).Interface())
		uj := canonicalJSON(t, reflect.ValueOf(*userMerged).FieldByName(f).Interface())
		if dj != uj {
			t.Errorf("归零后本地域 %s 两渠道漂移\n dev=%s\nuser=%s", f, dj, uj)
		}
	}

	// 保留集:秘方域全零,本地可见域与 master 六字段/overlay/env 仍在
	for _, c := range []struct {
		name string
		v    any
	}{{"dev", *devMerged}, {"user", *userMerged}} {
		rv := reflect.ValueOf(c.v)
		for _, f := range []string{"Dedup", "Encoding", "Spec", "Concurrency"} {
			if !rv.FieldByName(f).IsZero() {
				t.Errorf("%s: 归零后 %s 应为零值", c.name, f)
			}
		}
		master := rv.FieldByName("Master")
		if !master.FieldByName("Assembly").IsZero() || !master.FieldByName("OverlapDetection").IsZero() {
			t.Errorf("%s: 归零后 master 秘方组应为零值", c.name)
		}
		for _, f := range []string{"Transition", "ShuffleAlignShot", "SceneThreshold", "AvoidBadFrames", "BlackMinDur", "BlackPixTh", "FreezeMinDur", "SegBlackBudget"} {
			if !master.FieldByName(f).IsZero() {
				t.Errorf("%s: 归零后 master.%s 应为零值", c.name, f)
			}
		}
		cropping := master.FieldByName("Cropping")
		for _, f := range []string{"MaxHeadTrimSec", "ShuffleSegmentCount", "MicroSegmentCount"} {
			if !cropping.FieldByName(f).IsZero() {
				t.Errorf("%s: 归零后 master.cropping.%s 应为零值", c.name, f)
			}
		}
		for _, f := range []string{"Project", "SrcDir", "OutDir", "EpisodeRegex", "EpisodeFiles", "MasterFile", "OutName", "VersionsPerProcess", "Overlay", "Env"} {
			if retained[f] && rv.FieldByName(f).IsZero() {
				t.Errorf("%s: 归零后本地可见域 %s 不应被抹掉", c.name, f)
			}
		}
		if !master.FieldByName("Bookends").FieldByName("IntroEnabled").Bool() {
			t.Errorf("%s: 归零后 master.bookends 应保留", c.name)
		}
		if cropping.FieldByName("Mode").String() == "" {
			t.Errorf("%s: 归零后 master.cropping.mode 应保留", c.name)
		}
	}
	if devMerged.Project != "镜像守护" || userMerged.Project != "镜像守护" {
		t.Error("归零后 project 应保留本地值")
	}

	// 刻意不对称:开发版 Run 结束后 core 仍被预取式 Verifier 持有,切片底层数组
	// 不会随结构体替换而消失,故 ZeroizeCore 必须就地抹元素;用户版由 engine.Run
	// 的 *core = CoreProfile{} 立即丢弃整个 profile 达成同等效果。
	for i, s := range devCore.Dedup.TemporalProcessing.FrameRateCandidatesFPS {
		if s != "" {
			t.Errorf("dev 就地置零漏了 FrameRateCandidatesFPS[%d]=%q", i, s)
		}
	}
	for i, s := range devCore.Dedup.TemporalProcessing.DropCandidatesFPS {
		if s != "" {
			t.Errorf("dev 就地置零漏了 DropCandidatesFPS[%d]=%q", i, s)
		}
	}
	for i, v := range devCore.Dedup.EncodingVariation.CRFCandidates {
		if v != 0 {
			t.Errorf("dev 就地置零漏了 CRFCandidates[%d]=%v", i, v)
		}
	}
}
