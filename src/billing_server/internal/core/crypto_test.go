package core

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

func TestGenerateCardKeyFormat(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		k, err := GenerateCardKey()
		if err != nil {
			t.Fatal(err)
		}
		if len(k) != 19 || k[4] != '-' || k[9] != '-' || k[14] != '-' {
			t.Fatalf("格式错: %q", k)
		}
		raw := strings.ReplaceAll(k, "-", "")
		for _, r := range raw {
			if !strings.ContainsRune(crockford, r) {
				t.Fatalf("字母表外字符 %q in %q", r, k)
			}
		}
		if seen[k] {
			t.Fatalf("200 次内碰撞(熵不足): %q", k)
		}
		seen[k] = true
	}
}

func TestNormalizeCardKey(t *testing.T) {
	// 小写/无横杠/易混字符 O→0、I/L→1
	got, err := NormalizeCardKey("abcd-efgh jklm-npqr")
	if err != nil {
		t.Fatal(err)
	}
	if got != "ABCD-EFGH-JK1M-NPQR" {
		t.Fatalf("归一化错: %q", got)
	}
	if _, err := NormalizeCardKey("OOOO-OOOO-OOOO-OOOO"); err != nil {
		t.Fatal(err) // 全 O 合法 → 全 0
	}
	if _, err := NormalizeCardKey("ABC"); err == nil {
		t.Fatal("长度不足应报错")
	}
	if _, err := NormalizeCardKey("ABCD-EFGH-JK!M-NPQR"); err == nil {
		t.Fatal("非法字符应报错")
	}
}

func TestParamPackRoundTrip(t *testing.T) {
	key, _ := IssueParamKey()
	obj := map[string]any{"master": map[string]any{"assembly": map[string]any{"target_duration_sec": 3600}}}
	aad := ParamAAD("AAAA-BBBB-CCCC-DDDD", "nonce1", 7)
	p1, err := PackParams(key, obj, aad)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := UnpackParams(key, p1, aad, &out); err != nil {
		t.Fatal(err)
	}
	if out["master"].(map[string]any)["assembly"].(map[string]any)["target_duration_sec"].(float64) != 3600 {
		t.Fatalf("round-trip 不一致: %v", out)
	}
	// IV 随机性:同明文 100 次密文两两不同
	seen := map[string]bool{p1.CT: true}
	for i := 0; i < 100; i++ {
		p, _ := PackParams(key, obj, aad)
		if seen[p.CT] {
			t.Fatal("同明文两次密文相同(IV 未随机)")
		}
		seen[p.CT] = true
	}
	// 篡改密文/tag/AAD 全失败
	bad := *p1
	ciphertextReplacement := byte('A')
	if p1.CT[4] == ciphertextReplacement {
		ciphertextReplacement = 'B'
	}
	bad.CT = p1.CT[:4] + string(ciphertextReplacement) + p1.CT[5:]
	if UnpackParams(key, &bad, aad, &out) == nil {
		t.Fatal("密文篡改应失败")
	}
	bad = *p1
	tagReplacement := byte('A')
	if p1.Tag[4] == tagReplacement {
		tagReplacement = 'B'
	}
	bad.Tag = p1.Tag[:4] + string(tagReplacement) + p1.Tag[5:]
	if UnpackParams(key, &bad, aad, &out) == nil {
		t.Fatal("tag 篡改应失败")
	}
	if UnpackParams(key, p1, ParamAAD("AAAA-BBBB-CCCC-DDDD", "nonce2", 7), &out) == nil {
		t.Fatal("AAD 不匹配应失败")
	}
	wrongKey, _ := IssueParamKey()
	if UnpackParams(wrongKey, p1, aad, &out) == nil {
		t.Fatal("错密钥应失败")
	}
}

func TestMasterSealRoundTrip(t *testing.T) {
	mk := []byte("0123456789abcdef0123456789abcdef")
	pk, _ := IssueParamKey()
	enc, err := SealWithMaster(mk, pk)
	if err != nil {
		t.Fatal(err)
	}
	enc2, _ := SealWithMaster(mk, pk)
	if enc == enc2 {
		t.Fatal("信封加密同明文两次密文应不同")
	}
	got, err := OpenWithMaster(mk, enc)
	if err != nil || string(got) != string(pk) {
		t.Fatalf("信封 round-trip 失败: %v", err)
	}
	if _, err := OpenWithMaster([]byte("fedcba9876543210fedcba9876543210"), enc); err == nil {
		t.Fatal("错主密钥应失败")
	}
}

func TestDecodeKey(t *testing.T) {
	if _, err := DecodeKey("secrets.masterKey", ""); err == nil {
		t.Fatal("空应报错")
	}
	if _, err := DecodeKey("secrets.masterKey", "short"); err == nil {
		t.Fatal("长度错应报错")
	}
	k, err := DecodeKey("secrets.masterKey", "0123456789abcdef0123456789abcdef")
	if err != nil || len(k) != 32 {
		t.Fatalf("原文 32 字节: %v", err)
	}
	// base64(32 字节) 形态:prod profile 内嵌的就是这一种。
	b, err := DecodeKey("secrets.masterKey", base64.StdEncoding.EncodeToString(k))
	if err != nil || string(b) != string(k) {
		t.Fatalf("base64 形态: %v", err)
	}
}

// TestCursorRoundTrip 验证 v1 索引游标绑定查询计划与规范化筛选，但不绑定页容量。
func TestCursorRoundTrip(t *testing.T) {
	filter := CardFilter{Status: StatusBound, Batch: "b1", Machine: "aa-bb", From: 10, To: 20, Limit: 2}
	query, valid := planCardIndexQuery(filter)
	if !valid {
		t.Fatal("合法筛选应产生查询计划")
	}
	card := Card{PK: "AAAA-BBBB-CCCC-DDDD", CreatedAt: 15}
	cur := encodeCardListCursor(query, filter, card)
	if strings.ContainsAny(cur, "=+/") {
		t.Fatalf("游标须 URL 安全无填充: %q", cur)
	}
	back, err := decodeCardListCursor(cur, query, filter)
	if err != nil || back.CreatedAt != card.CreatedAt || back.CardKey != card.PK {
		t.Fatalf("round-trip 不一致: back=%+v err=%v", back, err)
	}
	filter.Limit = 50
	if _, err := decodeCardListCursor(cur, query, filter); err != nil {
		t.Fatalf("limit 变化不应使游标失效: %v", err)
	}
	if back, err := decodeCardListCursor("", query, filter); err != nil || back != nil {
		t.Fatalf("空游标应解为 nil: %v %v", back, err)
	}
	otherFilter := filter
	otherFilter.Batch = "b2"
	otherQuery, _ := planCardIndexQuery(otherFilter)
	if _, err := decodeCardListCursor(cur, otherQuery, otherFilter); err == nil {
		t.Fatal("跨筛选游标应判非法")
	}
	old := base64.RawURLEncoding.EncodeToString([]byte(`{"v":"v0","p":"status-batch","f":"x","c":15,"k":"AAAA-BBBB-CCCC-DDDD"}`))
	if _, err := decodeCardListCursor(old, query, filter); err == nil {
		t.Fatal("旧版本游标应判非法")
	}
	if _, err := decodeCardListCursor("!!!not-base64!!!", query, filter); err == nil {
		t.Fatal("垃圾游标应报错")
	}
}

// TestNormalizeMachineHash 机器码形态闸:64 位十六进制,大小写归一为大写(canonical)。
func TestNormalizeMachineHash(t *testing.T) {
	up := strings.Repeat("AB", 32)
	if h, err := NormalizeMachineHash(strings.Repeat("ab", 32)); err != nil || h != up {
		t.Fatalf("小写应归一大写: %v %q", err, h)
	}
	if h, err := NormalizeMachineHash(up); err != nil || h != up {
		t.Fatalf("合法机器码: %v", err)
	}
	// 展示层的 16 位分组串不得回流协议:形态闸照旧拒绝(分组只属展示与审计,不属 wire)
	for _, bad := range []string{"", "shared01", strings.Repeat("ab", 32) + "ff", strings.Repeat("gh", 32), "1234-5678-90AB-CDEF", "1234567890ABCDEF"} {
		if _, err := NormalizeMachineHash(bad); err == nil {
			t.Fatalf("%q 应拒", bad)
		}
	}
}

// TestWrapParamKeyRoundTrip 同机幂等重激活的 key 封装:AAD/错 key/篡改全拒。
func TestWrapParamKeyRoundTrip(t *testing.T) {
	oldK, _ := IssueParamKey()
	newK, _ := IssueParamKey()
	aad := WrapAAD("AAAA-BBBB-CCCC-DDDD", "nonce-1")
	w, err := WrapParamKey(oldK, newK, aad)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnpackParamKey(oldK, w, aad)
	if err != nil || string(got) != string(newK) {
		t.Fatalf("解封失败: %v", err)
	}
	if _, err := UnpackParamKey(oldK, w, WrapAAD("AAAA-BBBB-CCCC-DDDD", "nonce-2")); err == nil {
		t.Fatal("AAD(nonce)不符应拒")
	}
	other, _ := IssueParamKey()
	if _, err := UnpackParamKey(other, w, aad); err == nil {
		t.Fatal("错 key 应拒")
	}
}

// TestReactivateProof 持有证明:绑 ts/nonce/授权码/机器码,任一不符即不同。
func TestReactivateProof(t *testing.T) {
	pk, _ := IssueParamKey()
	base := ReactivateProof(pk, "AAAA-BBBB-CCCC-DDDD", strings.Repeat("ab", 32), 100, "n1")
	if ReactivateProof(pk, "AAAA-BBBB-CCCC-DDDD", strings.Repeat("ab", 32), 100, "n1") != base {
		t.Fatal("同参数应确定性一致")
	}
	if ReactivateProof(pk, "AAAA-BBBB-CCCC-DDDD", strings.Repeat("ab", 32), 100, "n2") == base {
		t.Fatal("换 nonce 证明应变")
	}
	if ReactivateProof(pk, "AAAA-BBBB-CCCC-DDDD", strings.Repeat("ab", 32), 101, "n1") == base {
		t.Fatal("换 ts 证明应变")
	}
	other, _ := IssueParamKey()
	if ReactivateProof(other, "AAAA-BBBB-CCCC-DDDD", strings.Repeat("ab", 32), 100, "n1") == base {
		t.Fatal("换 key 证明应变")
	}
}

// TestReactivateProofFrozenProtocolTag 去 project 重构后,proof 消息体首段必须仍是字面量 "fengshen"
// (冻结协议常量 reactivateProtocolTag,AC-4):此处独立重算期望值再断言,构成"冻结"守卫——
// 任何人改动该常量都会使已激活客户端的重激活证明失配,此测试即失败。它失败 = 正在破坏线上兼容,应立即停止。
func TestReactivateProofFrozenProtocolTag(t *testing.T) {
	pk := []byte("0123456789abcdef0123456789abcdef") // 固定 32 字节,可复现
	card, machine, ts, nonce := "AAAA-BBBB-CCCC-DDDD", strings.Repeat("ab", 32), int64(1700000000), "fixednonce"
	mac := hmac.New(sha256.New, pk)
	fmt.Fprintf(mac, "reactivate|%s|%s|%s|%d|%s", "fengshen", card, machine, ts, nonce)
	want := hex.EncodeToString(mac.Sum(nil))
	if got := ReactivateProof(pk, card, machine, ts, nonce); got != want {
		t.Fatalf("冻结协议被破坏:reactivateProtocolTag 不再是 \"fengshen\"?\n got=%s\nwant=%s", got, want)
	}
}
