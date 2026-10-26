// 参数历史列表「直接寻址、零扫描」回归(DDB 集成测试)。
// 背景:线上 redimo 表混存 nonce/审计/限频等 10 万+ 杂键,PROVISIONED 小配额下
// 全表 Scan 必被限流退避 → 撞 Lambda 10s 超时 → 管理端版本页反复「服务端繁忙」。
// paramsHistory 改为 current 读 N + BatchGET params:hist:1..N 后,本组用例锁死该纪律。
package core

import (
	"context"
	"encoding/json"
	"testing"

	redimo "github.com/aura-studio/redimo/v2"
)

// 三版本 + 人为缺口(删 v2 历史行,模拟 best-effort 跟写失败/180 天 TTL 回收):
// 列表须跳过缺口、新→旧,且全程不得出现 Scan/Query,只走 GetItem+BatchGetItem。
func TestParamsHistoryDirectAddressingNoScan(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	ctx := context.Background()

	v1, err := s.PutParams(ctx, json.RawMessage(`{}`), "admin", 0, ConfigTrackV2)
	if err != nil || v1 != 1 {
		t.Fatalf("首配应 v1: v=%d err=%v", v1, err)
	}
	v2, err := s.PutParams(ctx, json.RawMessage(`{}`), "root", v1, ConfigTrackV2)
	if err != nil || v2 != 2 {
		t.Fatalf("二版应 v2: v=%d err=%v", v2, err)
	}
	v3, err := s.PutParams(ctx, json.RawMessage(`{}`), "admin", v2, ConfigTrackV2)
	if err != nil || v3 != 3 {
		t.Fatalf("三版应 v3: v=%d err=%v", v3, err)
	}

	// 制造缺口:v2 历史行消失
	cli := redimo.NewClient(s.store.ddb).Table(s.store.tableName).StronglyConsistent()
	if _, err := cli.DEL(keyParamsHist + itoa(2)); err != nil {
		t.Fatalf("删 v2 历史行: %v", err)
	}

	recorder.reset()
	hist, err := s.ParamsHistory(ctx, ConfigTrackV2)
	if err != nil {
		t.Fatalf("列表不应报错: %v", err)
	}
	if len(hist) != 2 || hist[0].Version != 3 || hist[1].Version != 1 {
		t.Fatalf("应跳过缺口按新→旧返回 [3 1],得 %+v", hist)
	}
	ops := recorder.snapshot()
	if recorder.count("Scan") != 0 || recorder.count("Query") != 0 {
		t.Fatalf("历史列表禁止 Scan/Query(直接寻址): operations=%v", ops)
	}
	if recorder.count("GetItem") == 0 || recorder.count("BatchGetItem") == 0 {
		t.Fatalf("应走 GetItem(current)+BatchGetItem(hist): operations=%v", ops)
	}
}

// 使用中版本历史行缺失(CAS 成、best-effort 跟写失败的遗留断口,或 180 天 TTL 回收):
// 列表必须自愈——补记 current 行(actor=system-repair),使用中版本必在列表且内容
// 与 current payload 一致;详情端点同样自愈可读。非当前版本缺口仍只跳过(见上例)。
func TestParamsHistoryRepairsMissingCurrentRow(t *testing.T) {
	s, _ := newRecordedListServer(t)
	ctx := context.Background()

	v1, err := s.PutParams(ctx, json.RawMessage(`{}`), "admin", 0, ConfigTrackV2)
	if err != nil || v1 != 1 {
		t.Fatalf("首配应 v1: v=%d err=%v", v1, err)
	}
	v2, err := s.PutParams(ctx, json.RawMessage(`{}`), "root", v1, ConfigTrackV2)
	if err != nil || v2 != 2 {
		t.Fatalf("二版应 v2: v=%d err=%v", v2, err)
	}

	// 断口:current(v2) 历史行消失
	cli := redimo.NewClient(s.store.ddb).Table(s.store.tableName).StronglyConsistent()
	if _, err := cli.DEL(keyParamsHist + itoa(2)); err != nil {
		t.Fatalf("删 v2 历史行: %v", err)
	}

	hist, err := s.ParamsHistory(ctx, ConfigTrackV2)
	if err != nil {
		t.Fatalf("列表不应报错: %v", err)
	}
	if len(hist) != 2 || hist[0].Version != 2 || hist[1].Version != 1 {
		t.Fatalf("自愈后应含 [2 1]: %+v", hist)
	}
	if hist[0].Actor != paramsHistRepairActor {
		t.Fatalf("补记行 actor 应标记 %s: %+v", paramsHistRepairActor, hist[0])
	}

	// 补记已真实落库:详情可读,且 payload 与 current 逐字节一致
	d, err := s.GetParamsHistoryDetail(ctx, 2, ConfigTrackV2)
	if err != nil {
		t.Fatalf("使用中版本详情必须可读: %v", err)
	}
	cur, err := s.GetParams(ctx, ConfigTrackV2)
	if err != nil {
		t.Fatal(err)
	}
	if string(d.Payload) != string(cur.Payload) {
		t.Fatalf("详情 payload 须等于 current:\n%s\n%s", d.Payload, cur.Payload)
	}

	// 幂等:再次列表行已存在,不产生新版本,不重复补记
	hist2, err := s.ParamsHistory(ctx, ConfigTrackV2)
	if err != nil || len(hist2) != 2 {
		t.Fatalf("再次列表应稳定 [2 1]: %+v err=%v", hist2, err)
	}
	if cur2, _ := s.GetParams(ctx, ConfigTrackV2); cur2.Version != 2 {
		t.Fatalf("自愈不得推进版本: %d", cur2.Version)
	}

	// 非当前版本缺口不触发补记:删 v1,列表只剩 v2
	if _, err := cli.DEL(keyParamsHist + itoa(1)); err != nil {
		t.Fatalf("删 v1 历史行: %v", err)
	}
	hist3, err := s.ParamsHistory(ctx, ConfigTrackV2)
	if err != nil || len(hist3) != 1 || hist3[0].Version != 2 {
		t.Fatalf("非当前缺口只跳过不补记: %+v err=%v", hist3, err)
	}
}

// 未配过参数:current 不在 ⟺ 无任何历史,返回空表而非报错;同样不得扫描。
func TestParamsHistoryEmptyWithoutParams(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	recorder.reset()
	hist, err := s.ParamsHistory(context.Background(), ConfigTrackV2)
	if err != nil || len(hist) != 0 {
		t.Fatalf("未配置应空表无错: hist=%+v err=%v", hist, err)
	}
	if recorder.count("Scan") != 0 {
		t.Fatalf("空路径也不得 Scan: operations=%v", recorder.snapshot())
	}
}
