package main

// /api/cardkey 端点测试:脱敏形态 + active/inactive/error 三态。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/internal/cardkey"
)

func TestCardKeyMask(t *testing.T) {
	if got := cardKeyMask("ABCD-EFGH-JKLM-NPQR"); got != "ABCD-****-****-NPQR" {
		t.Fatalf("授权码脱敏错: %s", got)
	}
	// 机器码取前 16 位分组明文,不打码(与管理端 groupMachine16 同则)
	for _, c := range []struct{ in, want string }{
		{"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "0123-4567-89AB-CDEF"},
		{strings.Repeat("cda717b2e3f4a5b6", 4), "CDA7-17B2-E3F4-A5B6"},
		{"  22fd512233445566  ", "22FD-5122-3344-5566"},
		{"22fd5122334455", "22FD-5122-3344-55"},
		{"", ""},
	} {
		if got := hashMask(c.in); got != c.want {
			t.Fatalf("hashMask(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCardkeyStatusStatesAndDeviceMask(t *testing.T) {
	inactive := cardkeyStatusJSON(&cardkey.Guard{ExeDir: t.TempDir()})
	if inactive["status"] != "inactive" || inactive["activated"] != false {
		t.Fatalf("缺失文件应为 inactive: %+v", inactive)
	}

	brokenDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(brokenDir, "cardkey.json"), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := cardkeyStatusJSON(&cardkey.Guard{ExeDir: brokenDir})
	if broken["status"] != "error" || broken["code"] != "CREDENTIAL_INVALID" || broken["activated"] != false {
		t.Fatalf("损坏凭据不得伪装 inactive: %+v", broken)
	}

	kf := &cardkey.KeyFile{
		CardKey: "AAAA-BBBB-CCCC-DDDD",
		// 小写以同时验证 hashMask 的 ToUpper 归一化
		MachineHash: strings.Repeat("cda717b2e3f4a5b6", 4),
		DeviceID:    strings.Repeat("F70E111122223333", 4),
		ActivatedAt: 1, ExpiresAt: 2,
	}
	active := cardkeyActiveJSON(kf)
	if active["status"] != "active" || active["machine_hash"] != "F70E-1111-2222-3333" {
		t.Fatalf("新卡应优先显示 device_id 前 16 位分组: %+v", active)
	}
	kf.DeviceID = ""
	if got := cardkeyActiveJSON(kf)["machine_hash"]; got != "CDA7-17B2-E3F4-A5B6" {
		t.Fatalf("旧卡应回退 machine_hash 前 16 位分组: %v", got)
	}
}
