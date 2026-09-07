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
	if got := hashMask("0123456789abcdef0123456789abcdef"); got != "0123…cdef" {
		t.Fatalf("机器码脱敏错: %s", got)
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
		CardKey: "AAAA-BBBB-CCCC-DDDD", MachineHash: "legacy-machine",
		DeviceID: strings.Repeat("D", 60) + "BEEF", ActivatedAt: 1, ExpiresAt: 2,
	}
	active := cardkeyActiveJSON(kf)
	if active["status"] != "active" || active["machine_hash"] != "DDDD…BEEF" {
		t.Fatalf("新卡应优先显示脱敏 device_id: %+v", active)
	}
	kf.DeviceID = ""
	if got := cardkeyActiveJSON(kf)["machine_hash"]; got != "lega…hine" {
		t.Fatalf("旧卡应回退 machine_hash: %v", got)
	}
}
