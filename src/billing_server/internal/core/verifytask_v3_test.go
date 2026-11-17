package core_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	redimo "github.com/aura-studio/redimo/v2"
	"github.com/aws/smithy-go/middleware"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

type v3DeviceFixture struct {
	key       string
	paramKey  []byte
	private   ed25519.PrivateKey
	fps       []core.HardwareFingerprint
	expiresAt int64
}

func activateV3Device(t *testing.T, s *core.Server) v3DeviceFixture {
	t.Helper()
	return activateV3Card(t, s, newCard(t, s), "v3-device-activate")
}

func activateV3DevelopmentDevice(t *testing.T, s *core.Server) v3DeviceFixture {
	t.Helper()
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{
		Count: 1, Batch: "v3-development", ValidDays: 30, GenerationDev: true, Actor: "v3-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	return activateV3Card(t, s, keys[0], "v3-development-device-activate")
}

func activateV3Card(t *testing.T, s *core.Server, key, nonce string) v3DeviceFixture {
	t.Helper()
	_, private := deviceKeys(t)
	fps := []core.HardwareFingerprint{fp("disk_serial", "A"), fp("smbios_uuid", "B")}
	auth := signedDeviceAuth(t, private, "activate", key, mhA, nonce, fps, nil)
	resp := call(t, s, core.Envelope{Action: "activate", Auth: auth}, "10.30.0.1")
	if !resp.OK {
		t.Fatalf("设备激活失败: %+v", resp)
	}
	paramKey, err := base64.StdEncoding.DecodeString(resp.ParamKey)
	if err != nil || len(paramKey) != 32 {
		t.Fatalf("param_key 形态错误: len=%d err=%v", len(paramKey), err)
	}
	return v3DeviceFixture{key: key, paramKey: paramKey, private: private, fps: fps, expiresAt: resp.ExpiresAt}
}

func v3TaskInfo(t *testing.T, version string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"config_track": "v3", "ver": version, "contract_version": core.V3ContractVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func v3DeviceEnvelope(t *testing.T, fixture v3DeviceFixture, taskInfo []byte, nonce string) core.Envelope {
	t.Helper()
	auth := signedDeviceAuth(t, fixture.private, "verify-task", fixture.key, mhA, nonce, fixture.fps, taskInfo)
	auth.DevicePublicKey = ""
	return core.Envelope{Action: "verify-task", TaskInfo: taskInfo, Auth: auth}
}

func saveV3Prompt(t *testing.T, s *core.Server, prompt string, baseVersion int64) int64 {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"client": map[string]any{"ui": map[string]any{"prompt_placeholder": prompt}}})
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.PutParams(ctx(), payload, "v3-test", baseVersion, core.ConfigTrackV3)
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func saveV3GenerationConfig(t *testing.T, s *core.Server, prompt string, baseVersion int64) int64 {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"client": map[string]any{"ui": map[string]any{"prompt_placeholder": prompt}},
		"server": map[string]any{
			"templates": []any{map[string]any{
				"id": "template-1", "version": 1, "name": "正脸模板",
				"visual_requirement": "原始画面", "camera_requirement": "原始运镜", "dialogue_text": "原始台词",
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.PutParams(ctx(), payload, "v3-test", baseVersion, core.ConfigTrackV3)
	if err != nil {
		t.Fatal(err)
	}
	systemPayload, err := json.Marshal(map[string]any{"server": map[string]any{
		"deepseek": map[string]any{"url": "https://deepseek.example/v1/chat/completions", "model": "deepseek-v4.1-flash"},
		"minimax":  map[string]any{"url": "https://minimax.example/v2", "model": "MiniMax-H3"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutV3SystemConfig(ctx(), systemPayload, "v3-test"); err != nil {
		t.Fatal(err)
	}
	return version
}

func setV3GenerationKeys(t *testing.T, s *core.Server) {
	t.Helper()
	configureRecordingSecrets(s)
	for provider, key := range map[core.Provider]string{
		core.ProviderDeepSeek: "sk-deepseek-generation-canary",
		core.ProviderMiniMax:  "sk-minimax-generation-canary",
	} {
		if _, err := s.SetProviderKey(ctx(), core.ConfigTrackV3, provider, key, "v3-test"); err != nil {
			t.Fatal(err)
		}
	}
}

func authorizeV3ForTest(t *testing.T, s *core.Server, fixture v3DeviceFixture, ref core.ConfigRef, nonce, templateID string, templateVersion int64, developmentTemplates ...core.V3TextTemplate) core.GenerationAuthResponse {
	t.Helper()
	env := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), nonce)
	signedEnvelope, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	request := core.GenerationAuthRequest{
		SignedEnvelope: signedEnvelope, ConfigRef: ref, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthCreateJob, TemplateID: templateID, TemplateVersion: templateVersion,
		Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	}
	if len(developmentTemplates) > 0 {
		request.DevelopmentTemplate = &developmentTemplates[0]
	}
	return s.AuthorizeGeneration(ctx(), request)
}

func authorizeV3UploadForTest(t *testing.T, s *core.Server, fixture v3DeviceFixture, ref core.ConfigRef, nonce string) core.GenerationAuthResponse {
	t.Helper()
	env := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), nonce)
	signedEnvelope, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: signedEnvelope, ConfigRef: ref, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthImageUpload,
	})
}

type generationAuthOperationRecorder struct {
	mu    sync.Mutex
	names []string
}

func (r *generationAuthOperationRecorder) record(stack *middleware.Stack) error {
	return stack.Initialize.Add(middleware.InitializeMiddlewareFunc(
		"generation-auth-operation-recorder",
		func(ctx context.Context, input middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
			r.mu.Lock()
			r.names = append(r.names, middleware.GetOperationName(ctx))
			r.mu.Unlock()
			return next.HandleInitialize(ctx, input)
		},
	), middleware.Before)
}

func (r *generationAuthOperationRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = nil
}

func (r *generationAuthOperationRecorder) count(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, operation := range r.names {
		if operation == name {
			count++
		}
	}
	return count
}

func TestSameCardUnifiedIssueAndCrossTrackAADFailure(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 3600), "v2-test", 0, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	fixture := activateV3Device(t, s)

	// 统一库:V2 保存后 V3 请求立即可取 generation 域默认投影,不再 NO_PARAMS。
	defaulted := call(t, s, v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "dual-v3-default"), "10.30.0.1")
	if !defaulted.OK || defaulted.ConfigTrack != core.ConfigTrackV3 || defaulted.ContractVersion != core.V3ContractVersion ||
		defaulted.ParamVersion != 1 || defaulted.ParamPack == nil {
		t.Fatalf("V2 保存后 V3 应取统一 current 的 generation 域: %+v", defaulted)
	}
	if version := saveV3Prompt(t, s, "same-card-v3", 1); version != 2 {
		t.Fatalf("V3 视图保存应续统一版本号=%d", version)
	}

	v2Task := []byte(`{"band":true,"target":100}`)
	v2Env := v3DeviceEnvelope(t, fixture, v2Task, "dual-v2")
	v2Resp := call(t, s, v2Env, "10.30.0.1")
	if !v2Resp.OK || v2Resp.ConfigTrack != core.ConfigTrackV2 || v2Resp.ContractVersion != 0 ||
		v2Resp.ParamVersion != 2 || v2Resp.ParamPack == nil || v2Resp.ParamPack.V != 3 || v2Resp.ExpiresAt != fixture.expiresAt {
		t.Fatalf("同卡 V2 下发异常: %+v", v2Resp)
	}
	var v2Params map[string]any
	v2AAD, err := core.ParamAADForTrack(core.ConfigTrackV2, fixture.key, v2Env.Auth.Nonce, v2Resp.ParamVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.UnpackParams(fixture.paramKey, v2Resp.ParamPack, v2AAD, &v2Params); err != nil {
		t.Fatal(err)
	}
	if _, present := v2Params["master"]; !present {
		t.Fatalf("V2 参数包缺少既有 master 配置: %v", v2Params)
	}
	gen, present := v2Params["generation"].(map[string]any)
	if !present {
		t.Fatalf("V2 参数包应透传 generation 域(老客户端宽松解码忽略): %v", v2Params)
	}
	genRaw, _ := json.Marshal(gen)
	for _, forbidden := range []string{"deepseek", "minimax", "secret_arn", "api_key"} {
		if strings.Contains(string(genRaw), forbidden) {
			t.Fatalf("V2 透传的 generation 域不得含系统/秘密字段 %s: %s", forbidden, genRaw)
		}
	}

	v3Env := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "dual-v3")
	v3Resp := call(t, s, v3Env, "10.30.0.1")
	if !v3Resp.OK || v3Resp.ConfigTrack != core.ConfigTrackV3 || v3Resp.ContractVersion != core.V3ContractVersion ||
		v3Resp.ParamVersion != 2 || v3Resp.ParamPack == nil || v3Resp.ParamPack.V != 3 || v3Resp.ExpiresAt != fixture.expiresAt {
		t.Fatalf("同卡 V3 下发异常: %+v", v3Resp)
	}
	var v3Params map[string]any
	v3AAD, err := core.ParamAADForTrack(core.ConfigTrackV3, fixture.key, v3Env.Auth.Nonce, v3Resp.ParamVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.UnpackParams(fixture.paramKey, v3Resp.ParamPack, v3AAD, &v3Params); err != nil {
		t.Fatal(err)
	}
	if _, present := v3Params["server"]; present {
		t.Fatalf("公共 V3 参数包不得包含 server: %v", v3Params)
	}
	if _, present := v3Params["master"]; present {
		t.Fatalf("公共 V3 参数包不得包含 V2 七域: %v", v3Params)
	}
	if templates, present := v3Params["templates"].([]any); !present || len(templates) != 0 {
		t.Fatalf("公共 V3 参数包应包含空模板投影: %v", v3Params)
	}
	for _, forbidden := range []string{"deepseek", "minimax", "secret_arn", "provider_secret_status"} {
		if _, present := v3Params[forbidden]; present {
			t.Fatalf("公共 V3 参数包不得包含 %s: %v", forbidden, v3Params)
		}
	}
	ui := v3Params["client"].(map[string]any)["ui"].(map[string]any)
	if ui["prompt_placeholder"] != "same-card-v3" || v3Params["contract_version"] != float64(core.V3ContractVersion) {
		t.Fatalf("V3 client 投影错误: %v", v3Params)
	}
	legacyV3NonceAAD := core.ParamAAD(fixture.key, v3Env.Auth.Nonce, v3Resp.ParamVersion)
	if err := core.UnpackParams(fixture.paramKey, v3Resp.ParamPack, legacyV3NonceAAD, &v3Params); err == nil {
		t.Fatal("V3 密文不得用同 nonce/version 的 V2 AAD 解包")
	}
	wrongV3AAD, _ := core.ParamAADForTrack(core.ConfigTrackV3, fixture.key, v2Env.Auth.Nonce, v2Resp.ParamVersion)
	if err := core.UnpackParams(fixture.paramKey, v2Resp.ParamPack, wrongV3AAD, &v2Params); err == nil {
		t.Fatal("V2 密文不得用 V3 AAD 解包")
	}
}

func TestV3ConditionalConfigRefresh(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3Prompt(t, s, "conditional-v1", 0)
	fixture := activateV3Device(t, s)
	conditionalTaskInfo := func(base int64) []byte {
		raw, err := json.Marshal(map[string]any{
			"config_track": "v3", "ver": "3.0.0", "contract_version": core.V3ContractVersion,
			"base_param_version": base,
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	initial := call(t, s, v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "conditional-initial"), "10.30.0.1")
	if !initial.OK || initial.ParamVersion != 1 || initial.ParamPack == nil {
		t.Fatalf("首次应完整下发: %+v", initial)
	}
	unchanged := call(t, s, v3DeviceEnvelope(t, fixture, conditionalTaskInfo(1), "conditional-unchanged"), "10.30.0.1")
	if !unchanged.OK || unchanged.ParamVersion != 1 || unchanged.ParamPack != nil || unchanged.ConfigTrack != core.ConfigTrackV3 || unchanged.ContractVersion != core.V3ContractVersion {
		t.Fatalf("同版本应省略参数包: %+v", unchanged)
	}
	saveV3Prompt(t, s, "conditional-v2", 1)
	changed := call(t, s, v3DeviceEnvelope(t, fixture, conditionalTaskInfo(1), "conditional-changed"), "10.30.0.1")
	if !changed.OK || changed.ParamVersion != 2 || changed.ParamPack == nil {
		t.Fatalf("版本变化应完整下发: %+v", changed)
	}
	var params map[string]any
	aad, err := core.ParamAADForTrack(core.ConfigTrackV3, fixture.key, "conditional-changed", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.UnpackParams(fixture.paramKey, changed.ParamPack, aad, &params); err != nil {
		t.Fatal(err)
	}
	if params["client"].(map[string]any)["ui"].(map[string]any)["prompt_placeholder"] != "conditional-v2" {
		t.Fatalf("应下发新版本内容: %v", params)
	}
}

func TestV3RawTaskInfoVerifiedBeforeParsing(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3Prompt(t, s, "raw-task-info", 0)
	fixture := activateV3Device(t, s)
	raw := []byte(`{ "config_track" : "v3", "ver" : "3.0.0", "contract_version" : 2 }`)
	env := v3DeviceEnvelope(t, fixture, raw, "raw-v3-good")
	authRaw, _ := json.Marshal(env.Auth)
	body := []byte(`{"action":"verify-task","task_info":` + string(raw) + `,"auth":` + string(authRaw) + `}`)
	resp := s.HandleRequest(ctx(), core.Request{Method: "POST", Path: "/", Body: body, SourceIP: "10.30.0.1"})
	if !resp.OK || resp.ConfigTrack != core.ConfigTrackV3 {
		t.Fatalf("带原始空白字节的已签名 V3 task_info 应通过: %+v", resp)
	}

	// 新 nonce 仍签原始 contract_version=2，但上送篡改成 1；必须先得到设备签名错误，
	// 而不是先解析后返回 TASK_INFO_INVALID。
	tamperedEnv := v3DeviceEnvelope(t, fixture, raw, "raw-v3-tampered")
	tamperedRaw := []byte(`{ "config_track" : "v3", "ver" : "3.0.0", "contract_version" : 1 }`)
	tamperedAuth, _ := json.Marshal(tamperedEnv.Auth)
	tamperedBody := []byte(`{"action":"verify-task","task_info":` + string(tamperedRaw) + `,"auth":` + string(tamperedAuth) + `}`)
	resp = s.HandleRequest(ctx(), core.Request{Method: "POST", Path: "/", Body: tamperedBody, SourceIP: "10.30.0.1"})
	if resp.Code != core.CodeDeviceProofInvalid {
		t.Fatalf("task_info 原始字节篡改应先验签失败: %+v", resp)
	}
}

func TestV3SignedLegacyContractFailsClosedWithoutV2Fallback(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 3600), "v2-test", 0, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	saveV3Prompt(t, s, "current-v3", 1)
	fixture := activateV3Device(t, s)
	legacy := []byte(`{"config_track":"v3","ver":"3.0.0","contract_version":1,"prompt":"legacy text"}`)
	response := call(t, s, v3DeviceEnvelope(t, fixture, legacy, "signed-legacy-v3"), "10.30.0.1")
	if response.OK || response.Code != core.CodeTaskInfoInvalid || response.ParamPack != nil || response.ParamVersion != 0 {
		t.Fatalf("已签名旧纯文本 V3 契约必须 fail-closed: %+v", response)
	}
	v2Task := []byte(`{"band":true,"target":100}`)
	v2Response := call(t, s, v3DeviceEnvelope(t, fixture, v2Task, "v2-after-legacy-v3"), "10.30.0.1")
	if !v2Response.OK || v2Response.ConfigTrack != core.ConfigTrackV2 || v2Response.ParamPack == nil {
		t.Fatalf("旧 V3 拒绝不得影响显式 V2 请求: %+v", v2Response)
	}
}

func TestV3MissingLockDetailFailsClosedWithoutCrossTrackFallback(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3Prompt(t, s, "locked-v3", 0)
	saveV3Prompt(t, s, "current-v3", 1)
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 3600), "v2-test", 2, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	v3Lock, err := s.CreateParamLock(ctx(), 1, "3.0.0", "v3-test", core.ConfigTrackV3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateParamLock(ctx(), 2, "2.12.13", "v2-test", core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	fixture := activateV3Device(t, s)
	if v3Lock.ID != 1 {
		t.Fatalf("首把统一锁 ID 应为 1: %+v", v3Lock)
	}
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	if _, err := cli.DEL("fengshen-slicer:params:lock:1"); err != nil {
		t.Fatal(err)
	}

	v3Resp := call(t, s, v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "missing-v3-lock"), "10.30.0.1")
	if v3Resp.OK || v3Resp.Code != core.CodeNoParams || v3Resp.ConfigTrack != core.ConfigTrackV3 || v3Resp.ParamVersion != 0 {
		t.Fatalf("V3 锁 detail 缺失必须 fail-closed: lock=%+v resp=%+v", v3Lock, v3Resp)
	}
	// V2 客户端命中同一把缺 detail 的锁:保留回退 current 语义,不 fail-closed。
	v2Task, _ := json.Marshal(map[string]any{"band": true, "target": 100, "ver": "3.0.0"})
	v2Resp := call(t, s, v3DeviceEnvelope(t, fixture, v2Task, "v2-lock-fallback-current"), "10.30.0.1")
	if !v2Resp.OK || v2Resp.ConfigTrack != core.ConfigTrackV2 || v2Resp.ParamVersion != 3 {
		t.Fatalf("V2 锁 detail 缺失应回退统一 current: %+v", v2Resp)
	}
	// 另一把 V2 阈值锁不受影响,旧客户端仍命中冻结快照。
	v2OldTask, _ := json.Marshal(map[string]any{"band": true, "target": 100, "ver": "2.12.13"})
	v2OldResp := call(t, s, v3DeviceEnvelope(t, fixture, v2OldTask, "v2-old-lock-works"), "10.30.0.1")
	if !v2OldResp.OK || v2OldResp.ConfigTrack != core.ConfigTrackV2 || v2OldResp.ParamVersion != 2 {
		t.Fatalf("V2 旧阈值锁应命中 v2 冻结快照: %+v", v2OldResp)
	}
}

func TestGenerationAuthConfigRefStaleAndSecretNonLeakage(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3GenerationConfig(t, s, "server-policy-only", 0)
	setV3GenerationKeys(t, s)
	fixture := activateV3Device(t, s)
	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 1, ContractVersion: core.V3ContractVersion}
	resp := authorizeV3ForTest(t, s, fixture, ref, "generation-auth-ok", "template-1", 1)
	if !resp.OK || resp.Principal != fixture.key || resp.ConfigRef == nil || *resp.ConfigRef != ref ||
		resp.ServerPolicy == nil || resp.ServerPolicy.Provider != "minimax-h3" || resp.ServerPolicy.QuotaUnits != 1 || resp.ExpiresAt != fixture.expiresAt ||
		resp.Execution == nil || resp.Execution.Template.ID != "template-1" || resp.Execution.Template.Version != 1 ||
		resp.Execution.Template.CameraRequirement != "原始运镜" ||
		resp.Execution.DeepSeek.URL != "https://deepseek.example/v1/chat/completions" ||
		resp.Execution.DeepSeek.Model != "deepseek-v4.1-flash" ||
		resp.Execution.DeepSeek.SecretARN != "arn:aws:secretsmanager:ap-east-1:123456789012:secret:deepseek" ||
		resp.Execution.MiniMax.URL != "https://minimax.example/v2" || resp.Execution.MiniMax.Model != "MiniMax-H3" ||
		resp.Execution.MiniMax.SecretARN != "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax" {
		t.Fatalf("generation_auth 成功响应异常: %+v", resp)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	allowedRoot := map[string]bool{"ok": true, "principal": true, "config_ref": true, "server_policy_snapshot": true, "execution_snapshot": true, "expires_at": true}
	for key := range root {
		if !allowedRoot[key] {
			t.Fatalf("generation_auth 响应含未允许字段 %s: %s", key, raw)
		}
	}
	for _, leaked := range []string{`"param_pack"`, `"param_key"`, `"param_key_enc"`, `"master"`, `"master_key"`, `"client"`, `"upstream_token"`, `"authorization"`, `"secret_version_id"`, `"masked_key"`, "sk-deepseek-generation-canary", "sk-minimax-generation-canary"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("generation_auth 响应泄露字段 %s: %s", leaked, raw)
		}
	}

	updatedSystem := json.RawMessage(`{"server":{"deepseek":{"url":"https://deepseek-new.example/v1/chat/completions"},"minimax":{"url":"https://minimax-new.example/v2"}}}`)
	if err := s.PutV3SystemConfig(ctx(), updatedSystem, "v3-test"); err != nil {
		t.Fatal(err)
	}
	latestSystem := authorizeV3ForTest(t, s, fixture, ref, "generation-auth-latest-system", "template-1", 1)
	if !latestSystem.OK || latestSystem.Execution == nil ||
		latestSystem.Execution.DeepSeek.URL != "https://deepseek-new.example/v1/chat/completions" ||
		latestSystem.Execution.MiniMax.URL != "https://minimax-new.example/v2" {
		t.Fatalf("系统保存不得使用户引用过期,执行快照须用最新系统配置: %+v", latestSystem)
	}

	saveV3Prompt(t, s, "new-current", 1)
	stale := authorizeV3ForTest(t, s, fixture, ref, "generation-auth-stale", "template-1", 1)
	if stale.OK || stale.Code != core.CodeConfigStale || stale.Principal != "" || stale.ConfigRef != nil || stale.ServerPolicy != nil || stale.Execution != nil {
		t.Fatalf("实际选中配置变化应 CONFIG_STALE: %+v", stale)
	}

	mismatchEnv := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "generation-auth-version-mismatch")
	mismatchEnvelope, _ := json.Marshal(mismatchEnv)
	currentRef := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 2, ContractVersion: core.V3ContractVersion}
	mismatch := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: mismatchEnvelope, ConfigRef: currentRef, SourceIP: "10.30.0.1", ClientVersion: "3.0.1",
		Purpose: core.GenerationAuthCreateJob, TemplateID: "template-1", TemplateVersion: 1,
		Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	})
	if mismatch.OK || mismatch.Code != core.CodeTaskInfoInvalid {
		t.Fatalf("外部 client_version 不得绕过已签名版本锁路由: %+v", mismatch)
	}

	// Lambda 直连也允许 signed_envelope 为 JSON 字符串；内部 task_info 原始字节仍不变。
	stringEnv := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "generation-auth-string-envelope")
	objectRaw, _ := json.Marshal(stringEnv)
	stringRaw, _ := json.Marshal(string(objectRaw))
	stringResp := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: stringRaw, ConfigRef: currentRef, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthCreateJob, TemplateID: "template-1", TemplateVersion: 1,
		Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	})
	if !stringResp.OK || stringResp.ConfigRef == nil || *stringResp.ConfigRef != currentRef || stringResp.Execution == nil {
		t.Fatalf("字符串 signed_envelope 直连形态应通过: %+v", stringResp)
	}
}

func TestGenerationAuthImageUploadNeedsNoTemplateOrProviderSecrets(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3GenerationConfig(t, s, "image-upload", 0)
	fixture := activateV3Device(t, s)
	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 1, ContractVersion: core.V3ContractVersion}
	resp := authorizeV3UploadForTest(t, s, fixture, ref, "generation-image-upload")
	if !resp.OK || resp.Principal != fixture.key || resp.ConfigRef == nil || *resp.ConfigRef != ref ||
		resp.ServerPolicy == nil || resp.Execution != nil || resp.ExpiresAt != fixture.expiresAt {
		t.Fatalf("图片上传授权不应解析模板或 Provider 秘密: %+v", resp)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"execution_snapshot", "secret_arn", "masked_key", "param_pack", "param_key"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("图片上传授权泄露字段 %s: %s", forbidden, raw)
		}
	}
	create := authorizeV3ForTest(t, s, fixture, ref, "generation-create-still-needs-secrets", "template-1", 1)
	if create.OK || create.Code != core.CodeProviderNotConfigured {
		t.Fatalf("创建 Job 仍须要求双 Provider 秘密: %+v", create)
	}
	env := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "generation-image-upload-with-template")
	signedEnvelope, _ := json.Marshal(env)
	withTemplate := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: signedEnvelope, ConfigRef: ref, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthImageUpload, TemplateID: "template-1", TemplateVersion: 1,
	})
	if withTemplate.OK || withTemplate.Code != core.CodeBadRequest {
		t.Fatalf("上传授权携带模板应拒绝: %+v", withTemplate)
	}
}

func TestGenerationAuthUsesIndependentQuotaAndRejectsConfigOutsideSelection(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3GenerationConfig(t, s, "generation-settings", 0)
	setV3GenerationKeys(t, s)
	fixture := activateV3Device(t, s)
	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 1, ContractVersion: core.V3ContractVersion}
	env := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "generation-auth-2k-credit")
	signedEnvelope, _ := json.Marshal(env)
	resp := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: signedEnvelope, ConfigRef: ref, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthCreateJob, TemplateID: "template-1", TemplateVersion: 1,
		Resolution: "2K", DurationSeconds: 12, Ratio: "9:16",
	})
	if !resp.OK || resp.ServerPolicy == nil || resp.ServerPolicy.QuotaUnits != 1 {
		t.Fatalf("2K 创建授权应使用独立并发 quota: %+v", resp)
	}
	officialEnv := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "generation-auth-official-range")
	officialEnvelope, _ := json.Marshal(officialEnv)
	official := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: officialEnvelope, ConfigRef: ref, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthCreateJob, TemplateID: "template-1", TemplateVersion: 1,
		Resolution: "480p", DurationSeconds: 30, Ratio: "adaptive",
	})
	if !official.OK || official.ServerPolicy == nil || official.ServerPolicy.QuotaUnits != 1 {
		t.Fatalf("480p/adaptive/30 秒创建授权应使用独立并发 quota: %+v", official)
	}
	invalidEnv := v3DeviceEnvelope(t, fixture, v3TaskInfo(t, "3.0.0"), "generation-auth-invalid-duration")
	invalidEnvelope, _ := json.Marshal(invalidEnv)
	invalid := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: invalidEnvelope, ConfigRef: ref, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthCreateJob, TemplateID: "template-1", TemplateVersion: 1,
		Resolution: "768P", DurationSeconds: 3, Ratio: "16:9",
	})
	if invalid.OK || invalid.Code != core.CodeBadRequest {
		t.Fatalf("非法时长不得进入 Provider 执行授权: %+v", invalid)
	}
}

func TestGenerationAuthFailsClosedForTemplateProviderAndSecrets(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3GenerationConfig(t, s, "complete", 0)
	fixture := activateV3Device(t, s)
	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 1, ContractVersion: core.V3ContractVersion}
	for _, request := range []struct {
		name            string
		templateID      string
		templateVersion int64
	}{{"模板不存在", "missing", 1}, {"模板版本不符", "template-1", 2}} {
		t.Run(request.name, func(t *testing.T) {
			resp := authorizeV3ForTest(t, s, fixture, ref, "generation-auth-"+request.templateID+"-bad", request.templateID, request.templateVersion)
			if resp.OK || resp.Code != core.CodeTemplateInvalid || resp.Execution != nil {
				t.Fatalf("精确模板解析应失败: %+v", resp)
			}
		})
	}
	missingSecrets := authorizeV3ForTest(t, s, fixture, ref, "generation-auth-no-secrets", "template-1", 1)
	if missingSecrets.OK || missingSecrets.Code != core.CodeProviderNotConfigured || missingSecrets.Execution != nil {
		t.Fatalf("秘密元数据缺失必须拒绝: %+v", missingSecrets)
	}
	setV3GenerationKeys(t, s)
	payload := json.RawMessage(`{"server":{"deepseek":{"url":""}}}`)
	if err := s.PutV3SystemConfig(ctx(), payload, "v3-test"); err != nil {
		t.Fatalf("保存缺 URL 系统配置: %v", err)
	}
	current, err := s.GetParams(ctx(), core.ConfigTrackV3)
	if err != nil || current.Version != 1 {
		t.Fatalf("系统保存不得推进用户版本: current=%+v err=%v", current, err)
	}
	missingURL := authorizeV3ForTest(t, s, fixture, ref, "generation-auth-no-url", "template-1", 1)
	if missingURL.OK || missingURL.Code != core.CodeProviderNotConfigured || missingURL.Execution != nil {
		t.Fatalf("Provider URL 缺失必须拒绝: %+v", missingURL)
	}
}

func TestGenerationAuthDevelopmentTemplateAuthorization(t *testing.T) {
	s := testutil.NewServer(t)
	saveV3GenerationConfig(t, s, "development-template", 0)
	setV3GenerationKeys(t, s)
	normal := activateV3Device(t, s)
	development := activateV3DevelopmentDevice(t, s)
	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 1, ContractVersion: core.V3ContractVersion}
	template := core.V3TextTemplate{
		ID: "template-1", Version: 1, Name: "开发模板全文",
		VisualRequirement: "开发画面需求全文", CameraRequirement: "开发运镜需求全文", DialogueText: "开发台词全文",
	}

	forbidden := authorizeV3ForTest(t, s, normal, ref, "development-normal-forbidden", "template-1", 1, template)
	if forbidden.OK || forbidden.Code != core.CodeForbidden || forbidden.Execution != nil {
		t.Fatalf("普通卡携带 development_template 必须 FORBIDDEN: %+v", forbidden)
	}

	allowed := authorizeV3ForTest(t, s, development, ref, "development-card-allowed", "template-1", 1, template)
	if !allowed.OK || allowed.Execution == nil || allowed.ServerPolicy == nil {
		t.Fatalf("开发卡使用开发模板授权失败: %+v", allowed)
	}
	if allowed.Execution.Template != template {
		t.Fatalf("执行快照必须保留开发模板全文:\n got=%+v\nwant=%+v", allowed.Execution.Template, template)
	}
	if allowed.ServerPolicy.Provider != "minimax-h3" || allowed.ServerPolicy.QuotaUnits != 1 ||
		allowed.Execution.DeepSeek.URL != "https://deepseek.example/v1/chat/completions" ||
		allowed.Execution.DeepSeek.Model != "deepseek-v4.1-flash" ||
		allowed.Execution.DeepSeek.SecretARN != "arn:aws:secretsmanager:ap-east-1:123456789012:secret:deepseek" ||
		allowed.Execution.MiniMax.URL != "https://minimax.example/v2" || allowed.Execution.MiniMax.Model != "MiniMax-H3" ||
		allowed.Execution.MiniMax.SecretARN != "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax" {
		t.Fatalf("开发模板不得覆盖服务端 Provider 或 Policy: %+v", allowed)
	}

	for _, test := range []struct {
		name   string
		nonce  string
		mutate func(*core.V3TextTemplate)
	}{
		{name: "模板 ID 不一致", nonce: "development-id-mismatch", mutate: func(candidate *core.V3TextTemplate) { candidate.ID = "template-2" }},
		{name: "模板版本不一致", nonce: "development-version-mismatch", mutate: func(candidate *core.V3TextTemplate) { candidate.Version = 2 }},
		{name: "模板正文非法", nonce: "development-empty-body", mutate: func(candidate *core.V3TextTemplate) { candidate.VisualRequirement = "" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := template
			test.mutate(&candidate)
			response := authorizeV3ForTest(t, s, development, ref, test.nonce, "template-1", 1, candidate)
			if response.OK || response.Code != core.CodeTemplateInvalid || response.Execution != nil {
				t.Fatalf("非法开发模板必须 TEMPLATE_INVALID: %+v", response)
			}
		})
	}

	env := v3DeviceEnvelope(t, development, v3TaskInfo(t, "3.0.0"), "development-upload-template")
	signedEnvelope, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	upload := s.AuthorizeGeneration(ctx(), core.GenerationAuthRequest{
		SignedEnvelope: signedEnvelope, ConfigRef: ref, SourceIP: "10.30.0.1", ClientVersion: "3.0.0",
		Purpose: core.GenerationAuthImageUpload, DevelopmentTemplate: &template,
	})
	if upload.OK || upload.Code != core.CodeBadRequest || upload.Execution != nil {
		t.Fatalf("上传 purpose 携带 development_template 必须拒绝: %+v", upload)
	}
}

func TestGenerationAuthUsesDirectAddressedHistoryWithoutScan(t *testing.T) {
	recorder := &generationAuthOperationRecorder{}
	s := testutil.NewServerWithAPIOptions(t, recorder.record)
	saveV3GenerationConfig(t, s, "direct-history", 0)
	setV3GenerationKeys(t, s)
	fixture := activateV3Device(t, s)
	ref := core.ConfigRef{Track: core.ConfigTrackV3, ParamVersion: 1, ContractVersion: core.V3ContractVersion}
	recorder.reset()
	resp := authorizeV3ForTest(t, s, fixture, ref, "generation-auth-no-scan", "template-1", 1)
	if !resp.OK || resp.Execution == nil {
		t.Fatalf("直接寻址授权失败: %+v", resp)
	}
	if recorder.count("Scan") != 0 || recorder.count("GetItem") == 0 {
		t.Fatalf("generation_auth 历史与秘密元数据必须直接寻址: Scan=%d GetItem=%d", recorder.count("Scan"), recorder.count("GetItem"))
	}
}
