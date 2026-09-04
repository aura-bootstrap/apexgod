package core

import (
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
	obj := map[string]any{"concat": map[string]any{"target_length": 3600}}
	aad := ParamAAD("AAAA-BBBB-CCCC-DDDD", "nonce1", 7)
	p1, err := PackParams(key, obj, aad)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := UnpackParams(key, p1, aad, &out); err != nil {
		t.Fatal(err)
	}
	if out["concat"].(map[string]any)["target_length"].(float64) != 3600 {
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
	bad.CT = p1.CT[:4] + "A" + p1.CT[5:]
	if UnpackParams(key, &bad, aad, &out) == nil {
		t.Fatal("密文篡改应失败")
	}
	bad = *p1
	bad.Tag = p1.Tag[:4] + "A" + p1.Tag[5:]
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
	if _, err := DecodeKey("MASTER_KEY", ""); err == nil {
		t.Fatal("空应报错")
	}
	if _, err := DecodeKey("MASTER_KEY", "short"); err == nil {
		t.Fatal("长度错应报错")
	}
	k, err := DecodeKey("MASTER_KEY", "0123456789abcdef0123456789abcdef")
	if err != nil || len(k) != 32 {
		t.Fatalf("原文 32 字节: %v", err)
	}
}
