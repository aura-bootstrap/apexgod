package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// legacyFullBody 造一份旧开发版磁盘配置:完整七域 + 任务级标量 + 已下线的 env.ffmpeg_url。
func legacyFullBody(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(Default())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	var master map[string]json.RawMessage
	if err := json.Unmarshal(object["master"], &master); err != nil {
		t.Fatal(err)
	}
	clip := map[string]json.RawMessage{}
	for _, key := range []string{
		"bookends", "cropping", "transition", "shuffle_align_shot", "scene_threshold",
		"avoid_bad_frames", "black_min_dur", "black_pix_th", "freeze_min_dur", "seg_black_budget",
	} {
		clip[key] = master[key]
		delete(master, key)
	}
	object["master"], err = json.Marshal(master)
	if err != nil {
		t.Fatal(err)
	}
	object["clip"], err = json.Marshal(clip)
	if err != nil {
		t.Fatal(err)
	}
	object["env"] = json.RawMessage(`{"font":"msyh.ttc","proxy":"","ffmpeg_url":"https://example.invalid/ffmpeg.zip"}`)
	body, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestLooksLikeLegacyFull(t *testing.T) {
	if !LooksLikeLegacyFull(legacyFullBody(t)) {
		t.Fatal("完整七域应判为旧全量形态")
	}
	projection, err := MarshalLocal(Default())
	if err != nil {
		t.Fatal(err)
	}
	if LooksLikeLegacyFull(projection) {
		t.Fatal("本地投影不应判为旧全量形态")
	}
	if LooksLikeLegacyFull([]byte(`{`)) {
		t.Fatal("非法 JSON 不应判为旧全量形态")
	}
	if LooksLikeLegacyFull([]byte(`{"master":{},"clip":{}}`)) {
		t.Fatal("缺域不应判为旧全量形态")
	}
}

func TestStripRemovedEnvFields(t *testing.T) {
	stripped := StripRemovedEnvFields(legacyFullBody(t))
	var object map[string]json.RawMessage
	if err := json.Unmarshal(stripped, &object); err != nil {
		t.Fatal(err)
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(object["env"], &env); err != nil {
		t.Fatal(err)
	}
	if _, ok := env["ffmpeg_url"]; ok {
		t.Fatal("env.ffmpeg_url 应被剥除")
	}
	if _, ok := env["font"]; !ok {
		t.Fatal("env.font 不应被剥除")
	}
	if _, ok := object["master"]; !ok {
		t.Fatal("其他域不应被动")
	}

	noEnv := []byte(`{"project":"x"}`)
	if string(StripRemovedEnvFields(noEnv)) != string(noEnv) {
		t.Fatal("无 env 时应原样返回")
	}
	broken := []byte(`{`)
	if string(StripRemovedEnvFields(broken)) != string(broken) {
		t.Fatal("非法 JSON 应原样返回")
	}
}

func TestSplitLegacyFull(t *testing.T) {
	local, params, err := SplitLegacyFull(legacyFullBody(t))
	if err != nil {
		t.Fatal(err)
	}
	if LooksLikeLegacyFull(local) {
		t.Fatal("拆出的本地投影不应仍含完整秘方域")
	}
	if !LooksLikeLegacyFull(params) {
		t.Fatal("拆出的参数 payload 应含最新六域")
	}
	for _, body := range [][]byte{local, params} {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(body, &object); err != nil {
			t.Fatal(err)
		}
		if _, ok := object["clip"]; ok {
			t.Fatal("拆分产物不得残留 clip")
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal(object["env"], &env); err != nil {
			t.Fatal(err)
		}
		if _, ok := env["ffmpeg_url"]; ok {
			t.Fatal("两份产物都不应残留 env.ffmpeg_url")
		}
	}
	c, err := DecodeLocal(local)
	if err != nil {
		t.Fatalf("拆出的投影应可解码: %v", err)
	}
	if c.Project != Default().Project || !c.CoreEmpty() {
		t.Fatal("投影应保留任务级标量且秘方为零")
	}
	if err := RequireFullSchema(params); err != nil {
		t.Fatalf("参数 payload 应过完整 schema: %v", err)
	}
}

func TestSplitLegacyFullRejectsBrokenShape(t *testing.T) {
	body := []byte(`{"master":{},"clip":{},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{}}`)
	if _, _, err := SplitLegacyFull(body); err == nil {
		t.Fatal("域内形状残缺应拒绝")
	}
}

func TestRequireFullSchemaRejectsRemovedClip(t *testing.T) {
	_, params, err := SplitLegacyFull(legacyFullBody(t))
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(params, &object); err != nil {
		t.Fatal(err)
	}
	object["clip"] = json.RawMessage(`{}`)
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if err := RequireFullSchema(raw); err == nil {
		t.Fatal("最新完整 Schema 不得接受 clip")
	}
}

func TestMarshalParamsDropsHighlight(t *testing.T) {
	c := Default()
	c.Highlight = json.RawMessage(`{}`)
	raw, err := MarshalParams(c)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	if _, ok := object["highlight"]; ok {
		t.Fatal("参数库 payload 不得携带 highlight 执行快照")
	}
	if len(c.Highlight) == 0 {
		t.Fatal("MarshalParams 不得改写调用方配置")
	}
}

func TestLoadLocalWithReportLegacyFullKeepsFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := legacyFullBody(t)
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	c, rep, err := LoadLocalWithReport(p)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.LegacyFull {
		t.Fatal("应报告旧全量形态待上层迁移")
	}
	if rep.BackupPath != "" {
		t.Fatal("旧全量形态的备份由上层迁移负责,此处不备份")
	}
	if !c.CoreEmpty() || c.Project != Default().Project {
		t.Fatal("应就地拆出本地投影")
	}
	after, rerr := os.ReadFile(p)
	if rerr != nil || string(after) != string(body) {
		t.Fatal("加载阶段不得改写磁盘旧文件")
	}
}
