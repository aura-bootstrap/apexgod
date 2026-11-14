package devapp

// 开发版依赖清单 edition 加固:devapp 只由 -channel dev 拉起,depsEdition 恒 EditionDev,
// 不随「GENERATION_URL 在且无开发凭证」翻转(旧探针会把沙盒注入误判成用户版并丢掉 localauth)。
// 四组合(有/无 development.key × 有/无 GENERATION_URL)均须走本地能力项。

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/deps"
	"fengshen-slicer/engine/internal/dev/v3"
)

func TestDepsEditionAlwaysDevAcrossKeyAndGenerationURL(t *testing.T) {
	for _, tc := range []struct {
		name          string
		devKey        string
		generationURL string
	}{
		{"无key_无生成端点", "", ""},
		{"无key_有生成端点", "", "http://127.0.0.1:19000"},
		{"有key_无生成端点", localAuthTestKey, ""},
		{"有key_有生成端点", localAuthTestKey, "http://127.0.0.1:19000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(developmentKeyEnv, tc.devKey)
			t.Setenv(generationURLEnv, tc.generationURL)
			root := t.TempDir()
			srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(srv.close)

			if tc.devKey == "" && srv.developmentKey != "" {
				t.Fatalf("无 key 组合不得读到开发凭证: %q", srv.developmentKey)
			}
			if tc.generationURL != "" && (srv.v3 == nil || srv.v3.API == nil) {
				t.Fatal("有生成端点组合须真的构造出 API 客户端,否则旧探针条件不成立、本用例失去变异敏感性")
			}

			edition := srv.depsEdition()
			if edition != deps.EditionDev {
				t.Fatalf("devapp 恒为开发版,实为 %q", edition)
			}

			ai, err := deps.ChecksFor(deps.ModeAI, edition)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{deps.IDLocalAuth, deps.IDGeneration, deps.IDModelConfig, deps.IDFaceDetect} {
				if !slices.Contains(ai, want) {
					t.Fatalf("AI 清单缺本地项 %s: %v", want, ai)
				}
			}
			if slices.Contains(ai, deps.IDCardKey) {
				t.Fatalf("开发版 AI 清单不得含远端 cardkey: %v", ai)
			}
			traditional, err := deps.ChecksFor(deps.ModeTraditional, edition)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(traditional, deps.IDLocalAuth) || slices.Contains(traditional, deps.IDCardKey) {
				t.Fatalf("传统清单授权中心须为 localauth: %v", traditional)
			}

			env := srv.depsEnv(edition)
			if env.GenAPI != nil {
				t.Fatal("开发版不得接线远端生成 API")
			}
			if env.Local.Auth == nil || env.Local.Generation == nil ||
				env.Local.ModelConfig == nil || env.Local.FaceDetect == nil {
				t.Fatal("开发版四项本地能力探针必须全部接线")
			}

			// 生产注册表里 generation/facedetect/localauth 必须是本地探针:
			// 结果详情恒以本地标签开头,远端探针的「生成服务未配置/真实往返」不得出现。
			registry := deps.NewProductionRegistry(env)
			for id, label := range map[string]string{
				deps.IDGeneration: "生成栈本地就绪",
				deps.IDFaceDetect: "正脸检测本地信号",
				deps.IDLocalAuth:  "本地授权就绪",
			} {
				probe, ok := registry.Lookup(id)
				if !ok {
					t.Fatalf("注册表缺 %s", id)
				}
				got := probe(context.Background())
				if got.Detail != label && !strings.HasPrefix(got.Detail, label+": ") {
					t.Fatalf("%s 应走本地探针(%s),实为 %q", id, label, got.Detail)
				}
			}
		})
	}
}
