package core

import (
	"testing"
)

func TestConfigTrackParsingStrict(t *testing.T) {
	track, err := configTrackFromTaskInfo(map[string]any{"ver": "3.0.0"})
	if err != nil || track != ConfigTrackV2 {
		t.Fatalf("只有缺省 config_track 才兼容 V2，ver 不得选轨: track=%q err=%v", track, err)
	}
	for _, raw := range []any{"", "v3", "V3", "v4", 3.0, true, nil} {
		if _, err := configTrackFromTaskInfo(map[string]any{"config_track": raw}); err == nil {
			t.Fatalf("非法显式 track 应拒绝: %#v", raw)
		}
	}

	cases := []struct {
		path string
		want ConfigTrack
		bad  bool
	}{
		{path: "/admin/params", want: ConfigTrackV2},
		{path: "/admin/params?track=v2", want: ConfigTrackV2},
		{path: "/admin/params?track=v3", bad: true},
		{path: "/admin/params?track=", bad: true},
		{path: "/admin/params?track", bad: true},
		{path: "/admin/params?track=V3", bad: true},
		{path: "/admin/params?track=v2&track=v3", bad: true},
		{path: "/admin/params?track=%GG", bad: true},
	}
	for _, tc := range cases {
		got, err := configTrackFromAdminRequest(Request{Path: tc.path, Body: []byte(`{"track":"v3"}`)})
		if tc.bad {
			if err == nil {
				t.Errorf("%s 应拒绝", tc.path)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got=%q err=%v want=%q", tc.path, got, err, tc.want)
		}
	}
}

func TestV2ParamPackGoldenVectorAndTrackAAD(t *testing.T) {
	const (
		card    = "AAAA-BBBB-CCCC-DDDD"
		nonce   = "nonce-golden"
		version = int64(7)
	)
	legacyAAD := "AAAA-BBBB-CCCC-DDDD|nonce-golden|7"
	if got := ParamAAD(card, nonce, version); got != legacyAAD {
		t.Fatalf("V2 legacy AAD 漂移: %q", got)
	}
	trackAAD, err := ParamAADForTrack(ConfigTrackV2, card, nonce, version)
	if err != nil || trackAAD != legacyAAD {
		t.Fatalf("V2 track AAD 必须逐字节保持 legacy: %q err=%v", trackAAD, err)
	}
	for _, invalid := range []ConfigTrack{"v3", "v4"} {
		if _, err := ParamAADForTrack(invalid, card, nonce, version); err == nil {
			t.Fatalf("非法轨道不得生成 AAD: %q", invalid)
		}
	}

	key := []byte("0123456789abcdef0123456789abcdef")
	pack := &ParamPack{
		V:   3,
		IV:  "AAECAwQFBgcICQoL",
		CT:  "VsfNTvsipt7duV2cBa6jY4N8Ib0NjET2",
		Tag: "8PFjnTIYlWz381CEE48z7A==",
	}
	var got map[string]any
	if err := UnpackParams(key, pack, legacyAAD, &got); err != nil {
		t.Fatalf("V2 黄金向量解包失败: %v", err)
	}
	if got["v2"] != true || got["target"] != float64(100) {
		t.Fatalf("V2 黄金向量明文错误: %v", got)
	}
	newPack, err := PackParams(key, map[string]any{"v2": true}, legacyAAD)
	if err != nil || newPack.V != 3 {
		t.Fatalf("ParamPack.V 必须保持 3: pack=%+v err=%v", newPack, err)
	}
}
