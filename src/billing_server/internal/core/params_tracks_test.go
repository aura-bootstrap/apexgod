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
	var payload map[string]any
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload["client"].(map[string]any)["ui"].(map[string]any)["prompt_placeholder"].(string)
}

func TestParamsTracksIsolateCASHistoryRollbackLocksAndAudit(t *testing.T) {
	s := newParamsTrackServer(t)
	ctx := context.Background()
	if _, err := s.GetParams(ctx, ConfigTrackV3); err == nil {
		t.Fatal("V3 未配置必须返回 NO_PARAMS")
	} else if ce, ok := err.(*codedError); !ok || ce.code != CodeNoParams || ce.track != ConfigTrackV3 {
		t.Fatalf("V3 未配置错误轨道不正确: %v", err)
	}

	v2Version, err := s.PutParams(ctx, json.RawMessage(`{}`), "v2-admin", 0, ConfigTrackV2)
	if err != nil || v2Version != 1 {
		t.Fatalf("V2 首存: version=%d err=%v", v2Version, err)
	}
	if _, err := s.GetParams(ctx, ConfigTrackV3); err == nil {
		t.Fatal("V2 已配置后 V3 仍不得跨轨回落")
	}
	v3Version, err := s.PutParams(ctx,
		json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3-one"}}}`), "v3-admin", 0, ConfigTrackV3)
	if err != nil || v3Version != 1 {
		t.Fatalf("V3 首存: version=%d err=%v", v3Version, err)
	}
	v2First, _ := s.GetParams(ctx, ConfigTrackV2)
	v3First, _ := s.GetParams(ctx, ConfigTrackV3)
	if v2First.Version != 1 || v3First.Version != 1 || string(v2First.Payload) == string(v3First.Payload) {
		t.Fatalf("两轨应允许同号不同 payload: V2=%+v V3=%+v", v2First, v3First)
	}

	if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "stale", 0, ConfigTrackV2); err == nil ||
		!strings.Contains(err.Error(), CodeConflict) {
		t.Fatalf("V2 base_version 应只与本轨 current 比较: %v", err)
	}
	v3Version, err = s.PutParams(ctx,
		json.RawMessage(`{"client":{"ui":{"prompt_placeholder":"v3-two"}}}`), "v3-admin", 1, ConfigTrackV3)
	if err != nil || v3Version != 2 {
		t.Fatalf("V3 二版: version=%d err=%v", v3Version, err)
	}
	v2AfterV3Write, _ := s.GetParams(ctx, ConfigTrackV2)
	if v2AfterV3Write.Version != 1 || string(v2AfterV3Write.Payload) != string(v2First.Payload) {
		t.Fatal("V3 保存不得修改 V2 current/version")
	}
	v2Version, err = s.PutParams(ctx,
		json.RawMessage(`{"master":{"assembly":{"target_duration_sec":1234}}}`), "v2-admin", 1, ConfigTrackV2)
	if err != nil || v2Version != 2 {
		t.Fatalf("V2 二版: version=%d err=%v", v2Version, err)
	}

	v2Hist1, err := s.GetParamsHistoryDetail(ctx, 1, ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	v3Hist1, err := s.GetParamsHistoryDetail(ctx, 1, ConfigTrackV3)
	if err != nil {
		t.Fatal(err)
	}
	if string(v2Hist1.Payload) != string(v2First.Payload) || string(v3Hist1.Payload) != string(v3First.Payload) {
		t.Fatal("同号历史详情必须按 track+version 寻址")
	}
	v3Version, err = s.RollbackParams(ctx, 1, "v3-rollback", ConfigTrackV3)
	if err != nil || v3Version != 3 {
		t.Fatalf("V3 回滚应在本轨产生 v3: version=%d err=%v", v3Version, err)
	}
	v3Current, _ := s.GetParams(ctx, ConfigTrackV3)
	v2Current, _ := s.GetParams(ctx, ConfigTrackV2)
	if got := v3Prompt(t, v3Current); got != "v3-one" {
		t.Fatalf("V3 回滚读取了错误历史: prompt=%q", got)
	}
	if v2Current.Version != 2 || !strings.Contains(string(v2Current.Payload), `"target_duration_sec":1234`) {
		t.Fatalf("V3 回滚不得修改 V2: %+v", v2Current)
	}
	v2History, _ := s.ParamsHistory(ctx, ConfigTrackV2)
	v3History, _ := s.ParamsHistory(ctx, ConfigTrackV3)
	if len(v2History) != 2 || len(v3History) != 3 {
		t.Fatalf("历史谱系应独立: V2=%+v V3=%+v", v2History, v3History)
	}

	v2Lock, err := s.CreateParamLock(ctx, 1, "2.0.0", "v2-lock", ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	v3Lock, err := s.CreateParamLock(ctx, 1, "2.0.0", "v3-lock", ConfigTrackV3)
	if err != nil {
		t.Fatal(err)
	}
	if v2Lock.ID != 1 || v3Lock.ID != 1 {
		t.Fatalf("两轨锁 ID 应各自从 1 开始: V2=%+v V3=%+v", v2Lock, v3Lock)
	}
	v2LockDetail, _ := s.GetParamLock(ctx, 1, ConfigTrackV2)
	v3LockDetail, _ := s.GetParamLock(ctx, 1, ConfigTrackV3)
	if string(v2LockDetail.Payload) != string(v2First.Payload) || string(v3LockDetail.Payload) != string(v3First.Payload) {
		t.Fatal("锁快照必须来源本轨历史")
	}
	if err := s.DeleteParamLock(ctx, 1, "v3-unlock", ConfigTrackV3); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetParamLock(ctx, 1, ConfigTrackV3); err == nil {
		t.Fatal("V3 锁删除后不得存在")
	}
	if _, err := s.GetParamLock(ctx, 1, ConfigTrackV2); err != nil {
		t.Fatalf("V3 解锁不得删除同号 V2 锁: %v", err)
	}
	v2Locks, _ := s.ParamLocks(ctx, ConfigTrackV2)
	v3Locks, _ := s.ParamLocks(ctx, ConfigTrackV3)
	if len(v2Locks) != 1 || len(v3Locks) != 0 {
		t.Fatalf("锁索引应独立: V2=%+v V3=%+v", v2Locks, v3Locks)
	}

	v2Audit, err := s.AuditList(ctx, "__params__")
	if err != nil {
		t.Fatal(err)
	}
	v3Audit, err := s.AuditList(ctx, "__params__:v3")
	if err != nil {
		t.Fatal(err)
	}
	if len(v2Audit) != 3 || len(v3Audit) != 5 {
		t.Fatalf("参数审计应分轨: V2=%d V3=%d", len(v2Audit), len(v3Audit))
	}
	for _, entry := range v3Audit {
		if detail, _ := entry["detail"].(string); !strings.Contains(detail, "track=v3") {
			t.Fatalf("V3 审计详情缺少 track: %+v", entry)
		}
	}
}

func TestParamsHistoryBothTracksDirectAddressingAndTTLGap(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	ctx := context.Background()
	for _, track := range []ConfigTrack{ConfigTrackV2, ConfigTrackV3} {
		if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "one", 0, track); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutParams(ctx, json.RawMessage(`{}`), "two", 1, track); err != nil {
			t.Fatal(err)
		}
	}
	expired := mustMarshal(paramsHistStored{
		Version: 1, Payload: json.RawMessage(`{}`), SavedAt: s.Now().Unix() - paramsHistTTLSeconds - 1, Actor: "expired",
	})
	if _, err := s.store.cli.SET(keyParamsHistV3+"1", expired); err != nil {
		t.Fatal(err)
	}

	recorder.reset()
	v3History, err := s.ParamsHistory(ctx, ConfigTrackV3)
	if err != nil || len(v3History) != 1 || v3History[0].Version != 2 {
		t.Fatalf("V3 应跳过本轨 TTL 缺口: history=%+v err=%v", v3History, err)
	}
	v2History, err := s.ParamsHistory(ctx, ConfigTrackV2)
	if err != nil || len(v2History) != 2 {
		t.Fatalf("V3 TTL 缺口不得影响 V2: history=%+v err=%v", v2History, err)
	}
	if recorder.count("Scan") != 0 || recorder.count("Query") != 0 {
		t.Fatalf("双轨历史禁止 Scan/Query 回退: %v", recorder.snapshot())
	}
	if recorder.count("BatchGetItem") < 2 || recorder.count("GetItem") < 2 {
		t.Fatalf("双轨历史应 direct BatchGET: %v", recorder.snapshot())
	}
}

func TestV2ParamsStorageGoldenKeysAndBytes(t *testing.T) {
	st, _ := newTestStoreClocked(t, time.Unix(1700000000, 0))
	ctx := context.Background()
	keyCases := []struct {
		track ConfigTrack
		kind  string
		want  string
	}{
		{ConfigTrackV2, "current", "fengshen-slicer:params:current"},
		{ConfigTrackV3, "current", "fengshen-slicer:params:v3:current"},
		{ConfigTrackV2, "history", "fengshen-slicer:params:hist:7"},
		{ConfigTrackV3, "history", "fengshen-slicer:params:v3:hist:7"},
		{ConfigTrackV2, "locks", "fengshen-slicer:params:locks"},
		{ConfigTrackV3, "locks", "fengshen-slicer:params:v3:locks"},
		{ConfigTrackV2, "lock", "fengshen-slicer:params:lock:1"},
		{ConfigTrackV3, "lock", "fengshen-slicer:params:v3:lock:1"},
		{ConfigTrackV2, "audit", "__params__"},
		{ConfigTrackV3, "audit", "__params__:v3"},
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
