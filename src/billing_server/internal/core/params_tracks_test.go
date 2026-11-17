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

func v3Prompt(t *testing.T, row *ParamsRow) string {
	t.Helper()
	gen, present, err := generationDomainPayload(row.Payload)
	if err != nil || !present {
		t.Fatalf("统一 payload 缺 generation 域: present=%v err=%v", present, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(gen, &payload); err != nil {
		t.Fatal(err)
	}
	return payload["client"].(map[string]any)["ui"].(map[string]any)["prompt_placeholder"].(string)
}

func TestParamsUnifiedStoreCASHistoryRollbackLocksAndAudit(t *testing.T) {
	s := newParamsTrackServer(t)
	ctx := context.Background()
	for _, track := range []ConfigTrack{ConfigTrackV2, ConfigTrackV3} {
		if _, err := s.GetParams(ctx, track); err == nil {
			t.Fatalf("%s 未配置必须返回 NO_PARAMS", track)
		} else if ce, ok := err.(*codedError); !ok || ce.code != CodeNoParams || ce.track != track {
			t.Fatalf("%s 未配置错误轨道不正确: %v", track, err)
		}
	}

	v1, err := s.PutParams(ctx, json.RawMessage(`{}`), "v2-admin", 0, ConfigTrackV2)
	if err != nil || v1 != 1 {
		t.Fatalf("统一库首存: version=%d err=%v", v1, err)
	}
	v2First, _ := s.GetParams(ctx, ConfigTrackV2)
	v3First, _ := s.GetParams(ctx, ConfigTrackV3)
	if v2First.Version != 1 || v3First.Version != 1 || string(v2First.Payload) != string(v3First.Payload) {
		t.Fatalf("统一后两轨必须读到同一 current: V2=%+v V3=%+v", v2First, v3First)
	}

	// track 只是视图选择器:V3 形状保存映射到 generation 域,共用同一版本号。
	v2, err := s.PutParams(ctx,
		json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3-one"}}}`), "v3-admin", 1, ConfigTrackV3)
	if err != nil || v2 != 2 {
		t.Fatalf("V3 视图二版: version=%d err=%v", v2, err)
	}
	for _, track := range []ConfigTrack{ConfigTrackV2, ConfigTrackV3} {
		if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "stale", 0, track); err == nil ||
			!strings.Contains(err.Error(), CodeConflict) {
			t.Fatalf("%s base_version 应与统一 current 比较: %v", track, err)
		}
	}
	v3, err := s.PutParams(ctx,
		json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3-two"}}}`), "v3-admin", 2, ConfigTrackV3)
	if err != nil || v3 != 3 {
		t.Fatalf("V3 视图三版: version=%d err=%v", v3, err)
	}
	v4, err := s.PutParams(ctx,
		json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`), "v2-admin", 3, ConfigTrackV2)
	if err != nil || v4 != 4 {
		t.Fatalf("V2 视图四版: version=%d err=%v", v4, err)
	}
	curV2, _ := s.GetParams(ctx, ConfigTrackV2)
	curV3, _ := s.GetParams(ctx, ConfigTrackV3)
	if curV2.Version != 4 || curV3.Version != 4 || string(curV2.Payload) != string(curV3.Payload) {
		t.Fatalf("V2 保存后两轨仍须同一 current: V2=%+v V3=%+v", curV2, curV3)
	}
	if !strings.Contains(string(curV2.Payload), `"target_duration_sec":1234`) {
		t.Fatalf("V2 域保存未生效: %+v", curV2)
	}
	if got := v3Prompt(t, curV3); got != "v3-two" {
		t.Fatalf("V2 保存不得改写 generation 域内容: prompt=%q", got)
	}

	hist2V2, err := s.GetParamsHistoryDetail(ctx, 2, ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	hist2V3, err := s.GetParamsHistoryDetail(ctx, 2, ConfigTrackV3)
	if err != nil {
		t.Fatal(err)
	}
	if string(hist2V2.Payload) != string(hist2V3.Payload) {
		t.Fatal("同号历史详情两轨必须同一快照")
	}
	if got := v3Prompt(t, &ParamsRow{Payload: hist2V2.Payload}); got != "v3-one" {
		t.Fatalf("历史快照 generation 域内容错误: prompt=%q", got)
	}
	v5, err := s.RollbackParams(ctx, 2, "rollback", ConfigTrackV3)
	if err != nil || v5 != 5 {
		t.Fatalf("回滚应在统一线产生 v5: version=%d err=%v", v5, err)
	}
	cur, _ := s.GetParams(ctx, ConfigTrackV2)
	if cur.Version != 5 {
		t.Fatalf("回滚后版本: %+v", cur)
	}
	if got := v3Prompt(t, cur); got != "v3-one" {
		t.Fatalf("回滚读取了错误历史: prompt=%q", got)
	}
	if !strings.Contains(string(cur.Payload), `"target_duration_sec":900`) {
		t.Fatalf("回滚必须整包恢复统一快照(V2 域随快照回到默认 900): %+v", cur)
	}
	histV2, _ := s.ParamsHistory(ctx, ConfigTrackV2)
	histV3, _ := s.ParamsHistory(ctx, ConfigTrackV3)
	if len(histV2) != 5 || len(histV3) != 5 {
		t.Fatalf("历史应单线: V2=%+v V3=%+v", histV2, histV3)
	}
	for i := range histV2 {
		if histV2[i].Version != histV3[i].Version {
			t.Fatalf("两轨历史视图版本序不一致: V2=%+v V3=%+v", histV2, histV3)
		}
	}

	lock1, err := s.CreateParamLock(ctx, 1, "2.0.0", "v2-lock", ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	if lock1.ID != 1 {
		t.Fatalf("统一锁 ID 应从 1 开始: %+v", lock1)
	}
	if _, err := s.CreateParamLock(ctx, 2, "2.0.0", "dup", ConfigTrackV3); err == nil ||
		!strings.Contains(err.Error(), CodeConflict) {
		t.Fatalf("阈值唯一约束应跨视图全局生效: %v", err)
	}
	if _, err := s.CreateParamLock(ctx, 1, "3.0.0", "low", ConfigTrackV3); err == nil {
		t.Fatal("来源版本必须大于所有已锁版本(全局约束)")
	}
	lock2, err := s.CreateParamLock(ctx, 2, "3.0.0", "v3-lock", ConfigTrackV3)
	if err != nil || lock2.ID != 2 {
		t.Fatalf("第二把锁: %+v err=%v", lock2, err)
	}
	hist1, err := s.GetParamsHistoryDetail(ctx, 1, ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	d1V2, _ := s.GetParamLock(ctx, 1, ConfigTrackV2)
	d1V3, _ := s.GetParamLock(ctx, 1, ConfigTrackV3)
	if string(d1V2.Payload) != string(hist1.Payload) || string(d1V3.Payload) != string(hist1.Payload) {
		t.Fatal("锁快照必须来源统一历史且两轨同读")
	}
	d2, _ := s.GetParamLock(ctx, 2, ConfigTrackV3)
	if string(d2.Payload) != string(hist2V2.Payload) {
		t.Fatal("第二把锁快照必须来源 v2 历史")
	}
	if err := s.DeleteParamLock(ctx, 2, "unlock", ConfigTrackV3); err != nil {
		t.Fatal(err)
	}
	for _, track := range []ConfigTrack{ConfigTrackV2, ConfigTrackV3} {
		if _, err := s.GetParamLock(ctx, 2, track); err == nil {
			t.Fatalf("%s 视图锁删除后不得存在", track)
		}
		locks, _ := s.ParamLocks(ctx, track)
		if len(locks) != 1 || locks[0].ID != 1 {
			t.Fatalf("%s 锁索引应只剩 ID1: %+v", track, locks)
		}
	}

	audit, err := s.AuditList(ctx, "__params__")
	if err != nil {
		t.Fatal(err)
	}
	// 4 次保存 + 1 次回滚 + 2 次建锁 + 1 次解锁 = 8,全部落统一审计链。
	if len(audit) != 8 {
		t.Fatalf("参数审计应单链 8 条: %d %+v", len(audit), audit)
	}
	for _, entry := range audit {
		if detail, _ := entry["detail"].(string); strings.Contains(detail, "track=v3") {
			t.Fatalf("统一审计详情不得带 track 前缀: %+v", entry)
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

func TestParamsHistoryUnifiedDirectAddressingAndTTLGap(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	ctx := context.Background()
	if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "one", 0, ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "two", 1, ConfigTrackV3); err != nil {
		t.Fatal(err)
	}
	expired := mustMarshal(paramsHistStored{
		Version: 1, Payload: json.RawMessage(`{}`), SavedAt: s.Now().Unix() - paramsHistTTLSeconds - 1, Actor: "expired",
	})
	if _, err := s.store.cli.SET(keyParamsHist+"1", expired); err != nil {
		t.Fatal(err)
	}

	recorder.reset()
	v3History, err := s.ParamsHistory(ctx, ConfigTrackV3)
	if err != nil || len(v3History) != 1 || v3History[0].Version != 2 {
		t.Fatalf("应跳过统一线 TTL 缺口: history=%+v err=%v", v3History, err)
	}
	v2History, err := s.ParamsHistory(ctx, ConfigTrackV2)
	if err != nil || len(v2History) != 1 || v2History[0].Version != 2 {
		t.Fatalf("两轨共享同一条历史线(含同一缺口): history=%+v err=%v", v2History, err)
	}
	if recorder.count("Scan") != 0 || recorder.count("Query") != 0 {
		t.Fatalf("历史禁止 Scan/Query 回退: %v", recorder.snapshot())
	}
	if recorder.count("BatchGetItem") < 2 || recorder.count("GetItem") < 2 {
		t.Fatalf("历史应 direct BatchGET: %v", recorder.snapshot())
	}
}

func TestV2ParamsStorageGoldenKeysAndBytes(t *testing.T) {
	st, _ := newTestStoreClocked(t, time.Unix(1700000000, 0))
	ctx := context.Background()
	// 配置域统一后 track 只是视图选择器,两轨选择器收敛到同一组存储键。
	keyCases := []struct {
		track ConfigTrack
		kind  string
		want  string
	}{
		{ConfigTrackV2, "current", "fengshen-slicer:params:current"},
		{ConfigTrackV3, "current", "fengshen-slicer:params:current"},
		{ConfigTrackV2, "history", "fengshen-slicer:params:hist:7"},
		{ConfigTrackV3, "history", "fengshen-slicer:params:hist:7"},
		{ConfigTrackV2, "locks", "fengshen-slicer:params:locks"},
		{ConfigTrackV3, "locks", "fengshen-slicer:params:locks"},
		{ConfigTrackV2, "lock", "fengshen-slicer:params:lock:1"},
		{ConfigTrackV3, "lock", "fengshen-slicer:params:lock:1"},
		{ConfigTrackV2, "audit", "__params__"},
		{ConfigTrackV3, "audit", "__params__"},
	}
	for _, tc := range keyCases {
		var got string
		var err error
		switch tc.kind {
		case "current":
			got, err = paramsCurrentKey(tc.track)
		case "history":
			got, err = paramsHistKey(tc.track, 7)
		case "locks":
			got, err = paramsLockIdxKey(tc.track)
		case "lock":
			got, err = paramsLockKey(tc.track, 1)
		case "audit":
			got, err = paramsAuditKey(tc.track)
		}
		if err != nil || got != tc.want {
			t.Errorf("%s %s key=%q err=%v want=%q", tc.track, tc.kind, got, err, tc.want)
		}
	}
	// 旧 V3 版本化命名空间常量只读保留,作迁移基线与存量 ref/锁别名。
	if keyParamsV3 != "fengshen-slicer:params:v3:current" ||
		keyParamsHistV3 != "fengshen-slicer:params:v3:hist:" ||
		keyParamsLockIdxV3 != "fengshen-slicer:params:v3:locks" ||
		keyParamsLockV3 != "fengshen-slicer:params:v3:lock:" ||
		auditParamsV3 != "__params__:v3" {
		t.Fatal("旧 V3 命名空间常量漂移,存量别名将失效")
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
	// V3 视图选择器写同一键:CAS 基线跨视图生效。
	ok, err = st.casParams(ctx, old, 9, json.RawMessage(`{"stale":true}`), false, ConfigTrackV3)
	if err != nil || ok {
		t.Fatalf("V3 视图旧基线必须同样失败: ok=%v err=%v", ok, err)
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
