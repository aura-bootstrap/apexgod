package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// V2 持久化黄金字节:current/hist/lock 的 JSON 形状与 r2 逐字节一致,
// 收敛后不得引入 track 等新增字段,保证旧库数据与旧客户端读取不受影响。
func TestV2ParamsStorageGoldenBytes(t *testing.T) {
	st, _ := newTestStoreClocked(t, time.Unix(1700000000, 0))
	ctx := context.Background()

	if keyParams != "fengshen-slicer:params:current" ||
		keyParamsHist != "fengshen-slicer:params:hist:" ||
		keyParamsLockIdx != "fengshen-slicer:params:locks" ||
		keyParamsLock != "fengshen-slicer:params:lock:" {
		t.Fatalf("V2 存储键常量漂移: %q %q %q %q", keyParams, keyParamsHist, keyParamsLockIdx, keyParamsLock)
	}

	payload := json.RawMessage(" { \"b\": 2, \"a\": 1 } ")
	ok, err := st.casParams(ctx, nil, 7, payload, true)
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
	old, found, err := st.getParams(ctx)
	if err != nil || !found {
		t.Fatalf("读 CAS 基线: found=%v err=%v", found, err)
	}
	ok, err = st.casParams(ctx, old, 8, json.RawMessage(`{"next":true}`), false)
	if err != nil || !ok {
		t.Fatalf("V2 CAS 更新: ok=%v err=%v", ok, err)
	}
	rv, _ = st.cli.GET(keyParams)
	const currentV2 = `{"version":8,"payload":{"next":true}}`
	if rv.String() != currentV2 {
		t.Fatalf("V2 CAS 新值字节漂移: got=%s want=%s", rv.String(), currentV2)
	}
	ok, err = st.casParams(ctx, old, 9, json.RawMessage(`{"stale":true}`), false)
	if err != nil || ok {
		t.Fatalf("旧 CAS 基线必须失败: ok=%v err=%v", ok, err)
	}

	if err := st.putParamsHist(ctx, 7, payload, "admin", 1700000001); err != nil {
		t.Fatal(err)
	}
	rv, _ = st.cli.GET(keyParamsHist + "7")
	const historyGolden = `{"version":7,"payload":{"b":2,"a":1},"saved_at":1700000001,"actor":"admin"}`
	if rv.String() != historyGolden {
		t.Fatalf("V2 paramsHistStored 黄金字节漂移:\n got=%s\nwant=%s", rv.String(), historyGolden)
	}

	entry := ParamLockEntry{ID: 1, MaxClientVersion: "2.0.0", Version: 7, CreatedAt: 1700000000, Actor: "admin"}
	if err := st.putParamLock(ctx, entry, payload); err != nil {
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

// V2 ParamPack 黄金向量:AAD 与 AES-GCM 密文形状必须与 r2 逐字节一致,
// 老客户端持有的 param_key 解包行为不得漂移。
func TestV2ParamPackGoldenVector(t *testing.T) {
	const (
		card    = "AAAA-BBBB-CCCC-DDDD"
		nonce   = "nonce-golden"
		version = int64(7)
	)
	legacyAAD := "AAAA-BBBB-CCCC-DDDD|nonce-golden|7"
	if got := ParamAAD(card, nonce, version); got != legacyAAD {
		t.Fatalf("V2 legacy AAD 漂移: %q", got)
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
