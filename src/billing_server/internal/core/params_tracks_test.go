package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func newParamsTrackServer(t *testing.T) *Server {
	t.Helper()
	ddb, table := newRedimoTable(t)
	s := &Server{Now: time.Now}
	s.AttachStore(ddb, table)
	return s
}

// generationPrompt 读取存量 payload 里惰性透传的 generation 域提示语(generation/V3 下线后不再补全)。
func generationPrompt(t *testing.T, payload json.RawMessage) string {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(payload, &root); err != nil {
		t.Fatal(err)
	}
	gen, ok := root["generation"].(map[string]any)
	if !ok {
		t.Fatalf("payload 缺 generation 透传域: %s", payload)
	}
	return gen["client"].(map[string]any)["ui"].(map[string]any)["prompt_placeholder"].(string)
}

func TestParamsStoreCASHistoryRollbackLocksAndAudit(t *testing.T) {
	s := newParamsTrackServer(t)
	ctx := context.Background()
	if _, err := s.GetParams(ctx, ConfigTrackV2); err == nil {
		t.Fatal("未配置必须返回 NO_PARAMS")
	} else if ce, ok := err.(*codedError); !ok || ce.code != CodeNoParams || ce.track != ConfigTrackV2 {
		t.Fatalf("未配置错误轨道不正确: %v", err)
	}

	v1, err := s.PutParams(ctx, json.RawMessage(`{}`), "admin", 0, ConfigTrackV2)
	if err != nil || v1 != 1 {
		t.Fatalf("首存: version=%d err=%v", v1, err)
	}
	if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "stale", 0, ConfigTrackV2); err == nil ||
		!strings.Contains(err.Error(), CodeConflict) {
		t.Fatalf("base_version 应与 current 比较: %v", err)
	}
	// generation/V3 下线后,存量 generation 字节只作额外键惰性透传,不再参与补全。
	v2, err := s.PutParams(ctx,
		json.RawMessage(`{"generation":{"client":{"ui":{"prompt_placeholder":"gen-one"}}}}`), "admin", 1, ConfigTrackV2)
	if err != nil || v2 != 2 {
		t.Fatalf("二版: version=%d err=%v", v2, err)
	}
	v3, err := s.PutParams(ctx,
		json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`), "admin", 2, ConfigTrackV2)
	if err != nil || v3 != 3 {
		t.Fatalf("三版: version=%d err=%v", v3, err)
	}
	cur, _ := s.GetParams(ctx, ConfigTrackV2)
	if cur.Version != 3 {
		t.Fatalf("当前版本: %+v", cur)
	}
	if !strings.Contains(string(cur.Payload), `"target_duration_sec":1234`) {
		t.Fatalf("V2 域保存未生效: %+v", cur)
	}
	if got := generationPrompt(t, cur.Payload); got != "gen-one" {
		t.Fatalf("后续保存不得改写 generation 透传内容: prompt=%q", got)
	}

	hist2, err := s.GetParamsHistoryDetail(ctx, 2, ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	if got := generationPrompt(t, hist2.Payload); got != "gen-one" {
		t.Fatalf("历史快照 generation 透传内容错误: prompt=%q", got)
	}
	v4, err := s.RollbackParams(ctx, 2, "rollback", ConfigTrackV2)
	if err != nil || v4 != 4 {
		t.Fatalf("回滚应产生 v4: version=%d err=%v", v4, err)
	}
	cur, _ = s.GetParams(ctx, ConfigTrackV2)
	if cur.Version != 4 {
		t.Fatalf("回滚后版本: %+v", cur)
	}
	if got := generationPrompt(t, cur.Payload); got != "gen-one" {
		t.Fatalf("回滚读取了错误历史: prompt=%q", got)
	}
	if !strings.Contains(string(cur.Payload), `"target_duration_sec":900`) {
		t.Fatalf("回滚必须整包恢复快照(V2 域随快照回到默认 900): %+v", cur)
	}
	hist, _ := s.ParamsHistory(ctx, ConfigTrackV2)
	if len(hist) != 4 {
		t.Fatalf("历史应单线 4 版: %+v", hist)
	}

	lock1, err := s.CreateParamLock(ctx, 1, "2.0.0", "lock", ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	if lock1.ID != 1 {
		t.Fatalf("锁 ID 应从 1 开始: %+v", lock1)
	}
	if _, err := s.CreateParamLock(ctx, 2, "2.0.0", "dup", ConfigTrackV2); err == nil ||
		!strings.Contains(err.Error(), CodeConflict) {
		t.Fatalf("阈值唯一约束应生效: %v", err)
	}
	lock2, err := s.CreateParamLock(ctx, 2, "3.0.0", "lock", ConfigTrackV2)
	if err != nil || lock2.ID != 2 {
		t.Fatalf("第二把锁: %+v err=%v", lock2, err)
	}
	hist1, err := s.GetParamsHistoryDetail(ctx, 1, ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	d1, _ := s.GetParamLock(ctx, 1, ConfigTrackV2)
	if string(d1.Payload) != string(hist1.Payload) {
		t.Fatal("锁快照必须来源历史")
	}
	d2, _ := s.GetParamLock(ctx, 2, ConfigTrackV2)
	if string(d2.Payload) != string(hist2.Payload) {
		t.Fatal("第二把锁快照必须来源 v2 历史")
	}
	if err := s.DeleteParamLock(ctx, 2, "unlock", ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetParamLock(ctx, 2, ConfigTrackV2); err == nil {
		t.Fatal("锁删除后不得存在")
	}
	locks, _ := s.ParamLocks(ctx, ConfigTrackV2)
	if len(locks) != 1 || locks[0].ID != 1 {
		t.Fatalf("锁索引应只剩 ID1: %+v", locks)
	}

	audit, err := s.AuditList(ctx, "__params__")
	if err != nil {
		t.Fatal(err)
	}
	// 3 次保存 + 1 次回滚 + 2 次建锁 + 1 次解锁 = 7,全部落统一审计链。
	if len(audit) != 7 {
		t.Fatalf("参数审计应单链 7 条: %d %+v", len(audit), audit)
	}
	for _, entry := range audit {
		if detail, _ := entry["detail"].(string); strings.Contains(detail, "track=v3") {
			t.Fatalf("审计详情不得带 track 前缀: %+v", entry)
		}
	}
	legacyAudit, err := s.AuditList(ctx, "__params__:v3")
	if err != nil {
		t.Fatal(err)
	}
	if len(legacyAudit) != 0 {
		t.Fatalf("旧 V3 审计链只读保留,新操作不得写入: %+v", legacyAudit)
	}
}

func TestParamsHistoryDirectAddressingAndTTLGap(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	ctx := context.Background()
	if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "one", 0, ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "two", 1, ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	expired := mustMarshal(paramsHistStored{
		Version: 1, Payload: json.RawMessage(`{}`), SavedAt: s.Now().Unix() - paramsHistTTLSeconds - 1, Actor: "expired",
	})
	if _, err := s.store.cli.SET(keyParamsHist+"1", expired); err != nil {
		t.Fatal(err)
	}

	recorder.reset()
	history, err := s.ParamsHistory(ctx, ConfigTrackV2)
	if err != nil || len(history) != 1 || history[0].Version != 2 {
		t.Fatalf("应跳过 TTL 缺口: history=%+v err=%v", history, err)
	}
	if recorder.count("Scan") != 0 || recorder.count("Query") != 0 {
		t.Fatalf("历史禁止 Scan/Query 回退: %v", recorder.snapshot())
	}
	if recorder.count("BatchGetItem") < 1 || recorder.count("GetItem") < 1 {
		t.Fatalf("历史应 direct BatchGET: %v", recorder.snapshot())
	}
}

func TestV2ParamsStorageGoldenKeysAndBytes(t *testing.T) {
	st, _ := newTestStoreClocked(t, time.Unix(1700000000, 0))
	ctx := context.Background()
	keyCases := []struct {
		kind string
		want string
	}{
		{"current", "fengshen-slicer:params:current"},
		{"history", "fengshen-slicer:params:hist:7"},
		{"locks", "fengshen-slicer:params:locks"},
		{"lock", "fengshen-slicer:params:lock:1"},
		{"audit", "__params__"},
	}
	for _, tc := range keyCases {
		var got string
		var err error
		switch tc.kind {
		case "current":
			got, err = paramsCurrentKey(ConfigTrackV2)
		case "history":
			got, err = paramsHistKey(ConfigTrackV2, 7)
		case "locks":
			got, err = paramsLockIdxKey(ConfigTrackV2)
		case "lock":
			got, err = paramsLockKey(ConfigTrackV2, 1)
		case "audit":
			got, err = paramsAuditKey(ConfigTrackV2)
		}
		if err != nil || got != tc.want {
			t.Errorf("%s key=%q err=%v want=%q", tc.kind, got, err, tc.want)
		}
	}

	payload := json.RawMessage(" { \"b\": 2, \"a\": 1 } ")
	ok, err := st.casParams(ctx, nil, 7, payload, true, ConfigTrackV2)
	if err != nil || !ok {
		t.Fatalf("V2 current 首写: ok=%v err=%v", ok, err)
	}
	rv, err := st.cli.GET(keyParams)
	if err != nil {
		t.Fatal(err)
	}
	const currentV1 = `{"version":7,"payload":{"b":2,"a":1}}`
	if rv.String() != currentV1 {
		t.Fatalf("V2 paramsStored 黄金字节漂移:\n got=%s\nwant=%s", rv.String(), currentV1)
	}
	old, found, err := st.getParams(ctx, ConfigTrackV2)
	if err != nil || !found {
		t.Fatalf("读 CAS 基线: found=%v err=%v", found, err)
	}
	ok, err = st.casParams(ctx, old, 8, json.RawMessage(`{"next":true}`), false, ConfigTrackV2)
	if err != nil || !ok {
		t.Fatalf("V2 CAS 更新: ok=%v err=%v", ok, err)
	}
	rv, _ = st.cli.GET(keyParams)
	const currentV2 = `{"version":8,"payload":{"next":true}}`
	if rv.String() != currentV2 {
		t.Fatalf("V2 CAS 新值字节漂移: got=%s want=%s", rv.String(), currentV2)
	}
	ok, err = st.casParams(ctx, old, 9, json.RawMessage(`{"stale":true}`), false, ConfigTrackV2)
	if err != nil || ok {
		t.Fatalf("旧 CAS 基线必须失败: ok=%v err=%v", ok, err)
	}

	if err := st.putParamsHist(ctx, 7, payload, "admin", 1700000001, ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	rv, _ = st.cli.GET(keyParamsHist + "7")
	const historyGolden = `{"version":7,"payload":{"b":2,"a":1},"saved_at":1700000001,"actor":"admin"}`
	if rv.String() != historyGolden {
		t.Fatalf("V2 paramsHistStored 黄金字节漂移:\n got=%s\nwant=%s", rv.String(), historyGolden)
	}

	entry := ParamLockEntry{ID: 1, MaxClientVersion: "2.0.0", Version: 7, CreatedAt: 1700000000, Actor: "admin"}
	if err := st.putParamLock(ctx, entry, payload, ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	rv, _ = st.cli.GET(keyParamsLock + "1")
	const lockGolden = `{"id":1,"max_client_version":"2.0.0","payload":{"b":2,"a":1},"version":7,"created_at":1700000000,"actor":"admin"}`
	if rv.String() != lockGolden {
		t.Fatalf("V2 paramLockStored 黄金字节漂移:\n got=%s\nwant=%s", rv.String(), lockGolden)
	}
	rv, _ = st.cli.GET(keyParamsLockIdx)
	const lockIndexGolden = `[{"id":1,"max_client_version":"2.0.0","version":7,"created_at":1700000000,"actor":"admin"}]`
	if rv.String() != lockIndexGolden {
		t.Fatalf("V2 锁索引黄金字节漂移:\n got=%s\nwant=%s", rv.String(), lockIndexGolden)
	}
	for _, raw := range []string{currentV1, currentV2, historyGolden, lockGolden, lockIndexGolden} {
		if strings.Contains(raw, `"track"`) {
			t.Fatalf("V2 持久化结构不得新增 track 字段: %s", raw)
		}
	}
}
