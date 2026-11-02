package core_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

func developmentV3Envelope(t *testing.T, s *core.Server, key []byte, installationID, nonce string, taskInfo json.RawMessage) core.Envelope {
	t.Helper()
	auth := core.Auth{TS: s.Now().Unix(), Nonce: nonce, DevelopmentID: installationID}
	auth.DevelopmentSignature = core.DevelopmentV3Proof(key, installationID, auth.TS, auth.Nonce, taskInfo)
	return core.Envelope{Action: "development-v3", TaskInfo: taskInfo, Auth: auth}
}

func TestDevelopmentV3ConfigAndGenerationWithoutCard(t *testing.T) {
	s := testutil.NewServer(t)
	key := bytes.Repeat([]byte{0x44}, 32)
	s.DevelopmentKey = key
	saveV3GenerationConfig(t, s, "development-auto", 0)
	setV3GenerationKeys(t, s)
	installationID := strings.Repeat("A", 64)

	env := developmentV3Envelope(t, s, key, installationID, "development-config", v3TaskInfo(t, "3.3.0"))
	resp := call(t, s, env, "10.40.0.1")
	if !resp.OK || resp.ParamPack == nil || resp.ConfigTrack != core.ConfigTrackV3 || resp.ParamVersion != 1 {
		t.Fatalf("无卡密开发配置下发失败: %+v", resp)
	}
	paramKey := core.DevelopmentV3ParamKey(key, installationID)
	aad, err := core.ParamAADForTrack(core.ConfigTrackV3, installationID, env.Auth.Nonce, resp.ParamVersion)
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := core.UnpackParams(paramKey, resp.ParamPack, aad, &params); err != nil {
		t.Fatal(err)
	}
	if params["client"].(map[string]any)["ui"].(map[string]any)["prompt_placeholder"] != "development-auto" {
		t.Fatalf("开发配置内容错误: %v", params)
	}

	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 1, ContractVersion: core.V3ContractVersion}
	uploadEnv := developmentV3Envelope(t, s, key, installationID, "development-upload", v3TaskInfo(t, "3.3.0"))
	uploadRaw, _ := json.Marshal(uploadEnv)
	upload := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: uploadRaw, ConfigRef: ref, SourceIP: "10.40.0.1", ClientVersion: "3.3.0",
		Purpose: core.GenerationAuthImageUpload,
	})
	if !upload.OK || upload.Principal != "dev:"+installationID || upload.ServerPolicy == nil || upload.Execution != nil {
		t.Fatalf("无卡密图片上传授权失败: %+v", upload)
	}

	template := core.V3TextTemplate{
		ID: "local-template", Version: 3, Name: "本地开发模板",
		VisualRequirement: "开发画面", CameraRequirement: "开发运镜", DialogueText: "开发台词",
	}
	createEnv := developmentV3Envelope(t, s, key, installationID, "development-create", v3TaskInfo(t, "3.3.0"))
	createRaw, _ := json.Marshal(createEnv)
	create := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: createRaw, ConfigRef: ref, SourceIP: "10.40.0.1", ClientVersion: "3.3.0",
		Purpose: core.GenerationAuthCreateJob, TemplateID: template.ID, TemplateVersion: template.Version,
		Resolution: "2K", DurationSeconds: 8, Ratio: "16:9", DevelopmentTemplate: &template,
	})
	if !create.OK || create.Principal != "dev:"+installationID || create.Execution == nil || create.Execution.Template != template ||
		create.ServerPolicy == nil || create.ServerPolicy.QuotaUnits != 1 || create.ExpiresAt <= s.Now().Unix() {
		t.Fatalf("无卡密开发任务授权失败: %+v", create)
	}
	if create.ExpiresAt > s.Now().Add(5*time.Minute).Unix() {
		t.Fatalf("开发授权有效期不应超过五分钟: %+v", create)
	}
}

func TestDevelopmentV3RejectsReplayTamperingAndV2(t *testing.T) {
	s := testutil.NewServer(t)
	key := bytes.Repeat([]byte{0x45}, 32)
	s.DevelopmentKey = key
	saveV3Prompt(t, s, "development-guards", 0)
	installationID := strings.Repeat("B", 64)

	env := developmentV3Envelope(t, s, key, installationID, "development-replay", v3TaskInfo(t, "3.3.0"))
	if resp := call(t, s, env, "10.40.0.1"); !resp.OK {
		t.Fatalf("首次开发请求失败: %+v", resp)
	}
	if replay := call(t, s, env, "10.40.0.1"); replay.OK || replay.Code != core.CodeReplay {
		t.Fatalf("开发信封重放必须拒绝: %+v", replay)
	}

	tampered := developmentV3Envelope(t, s, key, installationID, "development-tampered", v3TaskInfo(t, "3.3.0"))
	tampered.TaskInfo = []byte(`{"config_track":"v3","ver":"3.3.1","contract_version":2}`)
	if resp := call(t, s, tampered, "10.40.0.1"); resp.OK || resp.Code != core.CodeUnauthorized {
		t.Fatalf("task_info 篡改必须验签失败: %+v", resp)
	}

	wrongKey := developmentV3Envelope(t, s, bytes.Repeat([]byte{0x46}, 32), installationID, "development-wrong-key", v3TaskInfo(t, "3.3.0"))
	if resp := call(t, s, wrongKey, "10.40.0.1"); resp.OK || resp.Code != core.CodeUnauthorized {
		t.Fatalf("错误开发凭证必须拒绝: %+v", resp)
	}

	v2 := developmentV3Envelope(t, s, key, installationID, "development-v2", []byte(`{"config_track":"v2","ver":"3.3.0"}`))
	if resp := call(t, s, v2, "10.40.0.1"); resp.OK || resp.Code != core.CodeForbidden {
		t.Fatalf("开发凭证不得进入 V2 配置轨道: %+v", resp)
	}
}

func TestDevelopmentV3BadSignatureDoesNotBurnNonce(t *testing.T) {
	s := testutil.NewServer(t)
	key := bytes.Repeat([]byte{0x47}, 32)
	s.DevelopmentKey = key
	saveV3Prompt(t, s, "development-nonce-after-auth", 0)
	installationID := strings.Repeat("C", 64)

	env := developmentV3Envelope(t, s, bytes.Repeat([]byte{0x48}, 32), installationID, "development-correctable", v3TaskInfo(t, "3.3.0"))
	if resp := call(t, s, env, "10.40.0.1"); resp.OK || resp.Code != core.CodeUnauthorized {
		t.Fatalf("错误签名必须拒绝: %+v", resp)
	}
	env.Auth.DevelopmentSignature = core.DevelopmentV3Proof(key, installationID, env.Auth.TS, env.Auth.Nonce, env.TaskInfo)
	if resp := call(t, s, env, "10.40.0.1"); !resp.OK {
		t.Fatalf("修正签名后同一 nonce 必须可用: %+v", resp)
	}
}

func TestDevelopmentV3PreauthRateLimitCannotBeSpreadAcrossInstallations(t *testing.T) {
	s := testutil.NewServer(t)
	s.DevelopmentKey = bytes.Repeat([]byte{0x49}, 32)
	wrongKey := bytes.Repeat([]byte{0x4a}, 32)

	for i := 0; i < 61; i++ {
		installationID := fmt.Sprintf("%064x", i+1)
		env := developmentV3Envelope(t, s, wrongKey, installationID, fmt.Sprintf("development-preauth-%d", i), v3TaskInfo(t, "3.3.0"))
		resp := call(t, s, env, "10.40.0.9")
		if i < 60 {
			if resp.OK || resp.Code != core.CodeUnauthorized {
				t.Fatalf("预认证限流前请求 %d 应仅验签失败: %+v", i, resp)
			}
		} else if resp.OK || resp.Code != core.CodeRateLimited {
			t.Fatalf("随机安装标识不得绕过仅 IP 预认证限流: %+v", resp)
		}
	}
}

func TestDevelopmentV3DisabledWithoutServerKey(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3Prompt(t, s, "development-disabled", 0)
	key := bytes.Repeat([]byte{0x4b}, 32)
	env := developmentV3Envelope(t, s, key, strings.Repeat("D", 64), "development-disabled", v3TaskInfo(t, "3.3.0"))
	if resp := call(t, s, env, "10.40.0.1"); resp.OK || resp.Code != core.CodeServerBusy {
		t.Fatalf("未配置服务端开发凭证必须关闭入口: %+v", resp)
	}
}
