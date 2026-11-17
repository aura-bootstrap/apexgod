package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type secretWrite struct {
	arn     string
	key     string
	version string
}

type recordingSecretWriter struct {
	mu      sync.Mutex
	calls   []secretWrite
	arrived chan struct{}
	release chan struct{}
}

func (w *recordingSecretWriter) PutSecretValue(_ context.Context, input *secretsmanager.PutSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error) {
	w.mu.Lock()
	version := fmt.Sprintf("version-%d", len(w.calls)+1)
	w.calls = append(w.calls, secretWrite{arn: aws.ToString(input.SecretId), key: aws.ToString(input.SecretString), version: version})
	arrived, release := w.arrived, w.release
	w.mu.Unlock()
	if arrived != nil {
		arrived <- struct{}{}
		<-release
	}
	return &secretsmanager.PutSecretValueOutput{ARN: input.SecretId, VersionId: aws.String(version)}, nil
}

func (w *recordingSecretWriter) snapshot() []secretWrite {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]secretWrite(nil), w.calls...)
}

func configureRecordingSecrets(s *core.Server) *recordingSecretWriter {
	writer := &recordingSecretWriter{}
	s.ConfigureProviderSecrets(writer,
		"arn:aws:secretsmanager:ap-east-1:123456789012:secret:deepseek",
		"arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax")
	return writer
}

func TestMaskProviderKey(t *testing.T) {
	for input, want := range map[string]string{
		"sk-123456": "sk-1***",
		"abcd":      "abcd***",
		"abc":       "***",
		"":          "***",
		"ab cdef":   "***",
		"密钥abcdef":  "***",
	} {
		if got := core.MaskProviderKey(input); got != want {
			t.Errorf("MaskProviderKey(%q)=%q want %q", input, got, want)
		}
	}
}

func TestProviderKeyLifecycleAndParamsIsolation(t *testing.T) {
	s := testutil.NewServer(t)
	writer := configureRecordingSecrets(s)
	admin := seedAdmin(t, s)
	const deepSeekKey = "sk-deepseek-secret"
	const miniMaxKey = "mm"
	const replacementKey = "replacement-deepseek-secret"

	resp := adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3"}}}`), "base_version": 0,
	})
	if !resp.OK || resp.ParamVersion != 1 {
		t.Fatalf("V3 首存失败: %+v", resp)
	}

	resp = adminCall(t, s, "PUT", "/admin/params/provider-key?track=v3", admin, map[string]any{
		"provider": "deepseek", "key": deepSeekKey,
	})
	if !resp.OK || !resp.IsSet || resp.Provider != core.ProviderDeepSeek || resp.MaskedKey != "sk-d***" || resp.UpdatedAt <= 0 {
		t.Fatalf("DeepSeek Key 设置响应错误: %+v", resp)
	}
	assertNoSecretMaterial(t, resp, deepSeekKey, "secret_arn", "secret_version_id")

	resp = adminCall(t, s, "PUT", "/admin/params/provider-key?track=v3", admin, map[string]any{
		"provider": "minimax", "key": miniMaxKey,
	})
	if !resp.OK || resp.MaskedKey != "***" {
		t.Fatalf("短 Key 必须全掩码: %+v", resp)
	}
	assertNoSecretMaterial(t, resp, miniMaxKey, "secret_arn", "secret_version_id")

	current := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !current.OK || current.ProviderSecretStatus == nil ||
		current.ProviderSecretStatus.DeepSeek.MaskedKey != "sk-d***" ||
		current.ProviderSecretStatus.MiniMax.MaskedKey != "***" ||
		!current.ProviderSecretStatus.DeepSeek.IsSet || !current.ProviderSecretStatus.MiniMax.IsSet {
		t.Fatalf("V3 envelope 秘密状态错误: %+v", current)
	}
	assertNoSecretMaterial(t, current, deepSeekKey, miniMaxKey, "secret_arn", "secret_version_id")

	v2 := adminCall(t, s, "PUT", "/admin/params", admin, map[string]any{
		"payload": json.RawMessage(`{}`), "base_version": 1,
	})
	if !v2.OK {
		t.Fatalf("V2 首存失败: %+v", v2)
	}
	v2 = adminCall(t, s, "GET", "/admin/params", admin, nil)
	if !v2.OK || v2.ProviderSecretStatus != nil {
		t.Fatalf("V2 不得返回 Provider 秘密状态: %+v", v2)
	}

	resp = adminCall(t, s, "PUT", "/admin/params/provider-key?track=v3", admin, map[string]any{
		"provider": "deepseek", "key": replacementKey,
	})
	if !resp.OK || resp.MaskedKey != "repl***" {
		t.Fatalf("主动替换 Key 失败: %+v", resp)
	}
	current = adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if current.ProviderSecretStatus.DeepSeek.MaskedKey != "repl***" || current.ProviderSecretStatus.MiniMax.MaskedKey != "***" {
		t.Fatalf("替换一个 Provider 不得影响另一个: %+v", current.ProviderSecretStatus)
	}
	assertNoSecretMaterial(t, current, deepSeekKey, miniMaxKey, replacementKey)

	callsBeforeParams := len(writer.snapshot())
	resp = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload":      json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3-two"}}}`),
		"base_version": 2,
	})
	if !resp.OK || resp.ParamVersion != 3 {
		t.Fatalf("普通配置保存失败: %+v", resp)
	}
	resp = adminCall(t, s, "POST", "/admin/params/rollback?track=v3", admin, map[string]any{"version": 1})
	if !resp.OK || resp.ParamVersion != 4 {
		t.Fatalf("普通配置回滚失败: %+v", resp)
	}
	resp = adminCall(t, s, "POST", "/admin/params/locks?track=v3", admin, map[string]any{
		"version": 3, "max_client_version": "3.0.0",
	})
	if !resp.OK {
		t.Fatalf("普通配置建锁失败: %+v", resp)
	}
	_ = adminCall(t, s, "GET", "/admin/params/history?track=v3", admin, nil)
	_ = adminCall(t, s, "GET", "/admin/params/history/1?track=v3", admin, nil)
	_ = adminCall(t, s, "GET", "/admin/params/locks/1?track=v3", admin, nil)
	if got := len(writer.snapshot()); got != callsBeforeParams {
		t.Fatalf("普通配置/历史/回滚/锁不得写秘密: before=%d after=%d", callsBeforeParams, got)
	}
	current = adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if current.ProviderSecretStatus.DeepSeek.MaskedKey != "repl***" || current.ProviderSecretStatus.MiniMax.MaskedKey != "***" {
		t.Fatalf("普通配置操作不得清除 Key: %+v", current.ProviderSecretStatus)
	}

	resp = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{"server":{"deepseek":{"key":"sk-d***"}}}`), "base_version": 4,
	})
	if resp.OK || resp.Code != core.CodeBadRequest || len(writer.snapshot()) != callsBeforeParams {
		t.Fatalf("掩码不得经普通配置写入秘密存储: %+v", resp)
	}
	for _, request := range []struct {
		path string
		body map[string]any
	}{
		{"/admin/params/provider-key", map[string]any{"provider": "deepseek", "key": "v2-key"}},
		{"/admin/params/provider-key?track=v3", map[string]any{"provider": "other", "key": "other-key"}},
		{"/admin/params/provider-key?track=v3", map[string]any{"provider": "deepseek", "key": ""}},
	} {
		resp = adminCall(t, s, "PUT", request.path, admin, request.body)
		if resp.OK || resp.Code != core.CodeBadRequest {
			t.Errorf("非法 Provider Key 请求应拒绝: %s %+v", request.path, resp)
		}
	}
	if got := len(writer.snapshot()); got != callsBeforeParams {
		t.Fatalf("非法请求不得调用秘密存储: %d", got)
	}

	calls := writer.snapshot()
	if len(calls) != 3 || calls[0].key != deepSeekKey || calls[1].key != miniMaxKey || calls[2].key != replacementKey {
		t.Fatalf("秘密写入次数或内容错误: %+v", calls)
	}
	if calls[0].arn == calls[1].arn || calls[0].arn != calls[2].arn {
		t.Fatalf("Provider 固定 ARN 或隔离错误: %+v", calls)
	}
}

func TestProviderSecretOperationsDoNotMutateUnifiedParams(t *testing.T) {
	s := testutil.NewServer(t)
	writer := configureRecordingSecrets(s)
	ctx := context.Background()
	if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "v2-admin", 0, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutParams(ctx, json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3-one"}}}`), "v3-admin", 1, core.ConfigTrackV3); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateParamLock(ctx, 1, "3.0.0", "admin", core.ConfigTrackV3); err != nil {
		t.Fatal(err)
	}
	type trackSnapshot struct {
		version     int64
		payload     string
		history     int
		locks       int
		lockPayload string
	}
	snapshot := func(track core.ConfigTrack) trackSnapshot {
		t.Helper()
		current, err := s.GetParams(ctx, track)
		if err != nil {
			t.Fatal(err)
		}
		history, err := s.ParamsHistory(ctx, track)
		if err != nil {
			t.Fatal(err)
		}
		locks, err := s.ParamLocks(ctx, track)
		if err != nil {
			t.Fatal(err)
		}
		lock, err := s.GetParamLock(ctx, 1, track)
		if err != nil {
			t.Fatal(err)
		}
		return trackSnapshot{version: current.Version, payload: string(current.Payload), history: len(history), locks: len(locks), lockPayload: string(lock.Payload)}
	}
	generationOf := func(payload string) string {
		t.Helper()
		var domains map[string]json.RawMessage
		if err := json.Unmarshal([]byte(payload), &domains); err != nil {
			t.Fatal(err)
		}
		return string(domains["generation"])
	}
	before := snapshot(core.ConfigTrackV2)
	if got := snapshot(core.ConfigTrackV3); got != before {
		t.Fatalf("统一库两视图必须同源: V2=%+v V3=%+v", before, got)
	}
	if _, err := s.SetProviderKey(ctx, core.ConfigTrackV3, core.ProviderDeepSeek, "sk-cross-track-deepseek", "admin"); err != nil {
		t.Fatal(err)
	}
	for _, track := range []core.ConfigTrack{core.ConfigTrackV2, core.ConfigTrackV3} {
		if got := snapshot(track); got != before {
			t.Fatalf("DeepSeek Secret 修改了统一参数谱系(%s): before=%+v after=%+v", track, before, got)
		}
	}

	if version, err := s.PutParams(ctx, json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`), "v2-admin", 2, core.ConfigTrackV2); err != nil || version != 3 {
		t.Fatalf("V2 视图保存: version=%d err=%v", version, err)
	}
	afterV2Save := snapshot(core.ConfigTrackV3)
	if afterV2Save.version != 3 || afterV2Save.history != 3 || afterV2Save.locks != 1 ||
		afterV2Save.lockPayload != before.lockPayload {
		t.Fatalf("V2 保存后谱系异常: %+v", afterV2Save)
	}
	if generationOf(afterV2Save.payload) != generationOf(before.payload) {
		t.Fatalf("V2 保存不得改写 generation 域内容:\nbefore=%s\nafter=%s",
			generationOf(before.payload), generationOf(afterV2Save.payload))
	}
	if _, err := s.SetProviderKey(ctx, core.ConfigTrackV3, core.ProviderMiniMax, "sk-cross-track-minimax", "admin"); err != nil {
		t.Fatal(err)
	}
	for _, track := range []core.ConfigTrack{core.ConfigTrackV2, core.ConfigTrackV3} {
		if got := snapshot(track); got != afterV2Save {
			t.Fatalf("MiniMax Secret 修改了统一参数谱系(%s): before=%+v after=%+v", track, afterV2Save, got)
		}
	}

	if version, err := s.PutParams(ctx, json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3-two"}}}`), "v3-admin", 3, core.ConfigTrackV3); err != nil || version != 4 {
		t.Fatalf("V3 视图保存: version=%d err=%v", version, err)
	}
	final := snapshot(core.ConfigTrackV2)
	if final.version != 4 || final.history != 4 || final.locks != 1 || final.lockPayload != before.lockPayload {
		t.Fatalf("统一谱系或锁快照异常: %+v", final)
	}
	if !strings.Contains(final.payload, `"target_duration_sec":1234`) {
		t.Fatalf("V3 保存不得丢 V2 域: %s", final.payload)
	}
	if got := snapshot(core.ConfigTrackV3); got != final {
		t.Fatalf("V3 保存后两视图仍须同源: V2=%+v V3=%+v", final, got)
	}
	statuses, err := s.ProviderSecretStatuses(ctx, core.ConfigTrackV3)
	if err != nil || !statuses.DeepSeek.IsSet || !statuses.MiniMax.IsSet || len(writer.snapshot()) != 2 {
		t.Fatalf("普通配置交叉操作改变了 Secret 状态: statuses=%+v writes=%d err=%v", statuses, len(writer.snapshot()), err)
	}
}

func TestProviderKeyMetadataCASConflictKeepsSingleReferencedState(t *testing.T) {
	s := testutil.NewServer(t)
	writer := configureRecordingSecrets(s)
	writer.arrived = make(chan struct{}, 2)
	writer.release = make(chan struct{})
	admin := seedAdmin(t, s)

	type result struct {
		key  string
		resp core.Resp
	}
	results := make(chan result, 2)
	for _, key := range []string{"first-secret", "other-secret"} {
		go func() {
			resp := adminCall(t, s, "PUT", "/admin/params/provider-key?track=v3", admin, map[string]any{
				"provider": "deepseek", "key": key,
			})
			results <- result{key: key, resp: resp}
		}()
	}
	<-writer.arrived
	<-writer.arrived
	close(writer.release)

	var successes, conflicts int
	var winningMask string
	for i := 0; i < 2; i++ {
		result := <-results
		assertNoSecretMaterial(t, result.resp, result.key)
		switch {
		case result.resp.OK:
			successes++
			winningMask = result.resp.MaskedKey
		case result.resp.Code == core.CodeConflict:
			conflicts++
		default:
			t.Fatalf("并发 Key 写入返回意外结果: %+v", result.resp)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("CAS 必须一成一冲突: success=%d conflict=%d", successes, conflicts)
	}
	if len(writer.snapshot()) != 2 {
		t.Fatalf("并发测试应产生两个未合并的秘密版本: %+v", writer.snapshot())
	}
	_ = adminCall(t, s, "PUT", "/admin/params?track=v3", admin, map[string]any{
		"payload": json.RawMessage(`{}`), "base_version": 0,
	})
	current := adminCall(t, s, "GET", "/admin/params?track=v3", admin, nil)
	if !current.OK || current.ProviderSecretStatus == nil || current.ProviderSecretStatus.DeepSeek.MaskedKey != winningMask {
		t.Fatalf("CAS 后应只投影一个已提交元数据状态: %+v", current)
	}
}

func assertNoSecretMaterial(t *testing.T, resp core.Resp, forbidden ...string) {
	t.Helper()
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range forbidden {
		if value != "" && strings.Contains(string(raw), value) {
			t.Fatalf("响应泄漏禁止材料 %q: %s", value, raw)
		}
	}
}
