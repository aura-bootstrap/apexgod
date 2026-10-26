package core_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

func deviceKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func fp(typ, value string) core.HardwareFingerprint {
	return core.HardwareFingerprint{Type: typ, Hash: strings.Repeat(value, 64)}
}

// TestMachineLabelGroupsFirstSixteen 机器码审计展示值:取前 16 位分组明文、不打码,
// 与两端前端显示同一串;不足 16 位按实际长度分组。
func TestMachineLabelGroupsFirstSixteen(t *testing.T) {
	cases := []struct{ in, want string }{
		{"22FD51223344556677889900AABBEE5D", "22FD-5122-3344-5566"},
		{strings.Repeat("22FD512233445566", 4), "22FD-5122-3344-5566"},
		{"  0123456789abcdef0123456789abcdef  ", "0123-4567-89AB-CDEF"},
		{"12345678", "1234-5678"},
		{"AB1", "AB1"},
		{"", ""},
	}
	for _, c := range cases {
		if got := core.MachineLabel(c.in); got != c.want {
			t.Fatalf("MachineLabel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func signedDeviceAuth(t *testing.T, priv ed25519.PrivateKey, action, key, machine, nonce string, fps []core.HardwareFingerprint, taskInfo []byte) core.Auth {
	t.Helper()
	pub := priv.Public().(ed25519.PublicKey)
	a := core.Auth{
		CardKey: key, MachineHash: machine, TS: time.Now().Unix(), Nonce: nonce,
		DeviceVersion: 1, DeviceID: core.DeviceIDForPublicKey(pub),
		DevicePublicKey: base64.StdEncoding.EncodeToString(pub), HardwareFingerprints: fps,
	}
	transcript, err := core.DeviceTranscript(action, key, machine, a.DeviceID, fps, a.TS, nonce, taskInfo)
	if err != nil {
		t.Fatal(err)
	}
	a.DeviceSignature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, transcript))
	return a
}

func addMigrationProof(t *testing.T, a *core.Auth, paramKey []byte) {
	t.Helper()
	transcript, err := core.DeviceMigrationTranscript(a.CardKey, a.MachineHash, a.DeviceID, a.HardwareFingerprints, a.TS, a.Nonce, a.DevicePublicKey)
	if err != nil {
		t.Fatal(err)
	}
	a.MigrationProof = core.DeviceMigrationProof(paramKey, transcript)
}

func TestDeviceProtocolCanonicalizationAndBinding(t *testing.T) {
	fps := []core.HardwareFingerprint{
		{Type: "DISK_SERIAL", Hash: strings.Repeat("a", 64)},
		{Type: "smbios_uuid", Hash: strings.Repeat("B", 64)},
		{Type: "disk_serial", Hash: strings.Repeat("A", 64)},
	}
	norm, err := core.NormalizeHardwareFingerprints(fps)
	if err != nil {
		t.Fatal(err)
	}
	if len(norm) != 2 || norm[0].Type != "disk_serial" || norm[0].Hash != strings.Repeat("A", 64) || norm[1].Type != "smbios_uuid" {
		t.Fatalf("规范化排序去重错误: %+v", norm)
	}
	if _, err := core.NormalizeHardwareFingerprints(nil); err == nil || !strings.Contains(err.Error(), core.CodeHardwareUnavailable) {
		t.Fatalf("空硬件集合应 HARDWARE_UNAVAILABLE: %v", err)
	}
	if _, err := core.NormalizeHardwareFingerprints([]core.HardwareFingerprint{{Type: "mac", Hash: strings.Repeat("A", 64)}}); err == nil {
		t.Fatal("非白名单硬件类型应拒绝")
	}

	pub, priv := deviceKeys(t)
	id := core.DeviceIDForPublicKey(pub)
	taskA := []byte(`{"band":true,"target":100}`)
	taskB := []byte(`{"target":100,"band":true}`)
	tr1, err := core.DeviceTranscript("verify-task", "AAAA-BBBB-CCCC-DDDD", mhA, id, fps, 123, "n", taskA)
	if err != nil {
		t.Fatal(err)
	}
	tr2, _ := core.DeviceTranscript("verify-task", "AAAA-BBBB-CCCC-DDDD", mhA, id, fps, 123, "n", taskB)
	trVerify, _ := core.DeviceTranscript("verify", "AAAA-BBBB-CCCC-DDDD", mhA, id, fps, 123, "n", nil)
	if string(tr1) == string(tr2) || string(tr1) == string(trVerify) {
		t.Fatal("transcript 必须绑定 action 和 verify-task 原始 task_info SHA256")
	}
	if !ed25519.Verify(pub, tr1, ed25519.Sign(priv, tr1)) || ed25519.Verify(pub, tr2, ed25519.Sign(priv, tr1)) {
		t.Fatal("Ed25519 transcript 动作/任务隔离失败")
	}
	mig, _ := core.DeviceMigrationTranscript("AAAA-BBBB-CCCC-DDDD", mhA, id, fps, 123, "n", base64.StdEncoding.EncodeToString(pub))
	if string(mig) == string(tr1) || !strings.Contains(string(mig), "fengshen-device-migrate-v1") {
		t.Fatal("迁移 HMAC 必须使用独立域")
	}
}

func TestDeviceFirstBindVerifyAndSnapshot(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	pub, priv := deviceKeys(t)
	initial := []core.HardwareFingerprint{fp("smbios_uuid", "A"), fp("disk_serial", "B")}
	a := signedDeviceAuth(t, priv, "activate", key, mhA, "device-activate", initial, nil)
	res, err := s.Activate(ctx(), a, "user")
	if err != nil || res.ParamKey == "" {
		t.Fatalf("设备首绑失败: res=%+v err=%v", res, err)
	}
	stored, _ := s.GetCard(ctx(), key)
	if stored.DeviceVersion != 1 || stored.DeviceID != core.DeviceIDForPublicKey(pub) || stored.DevicePublicKey != base64.StdEncoding.EncodeToString(pub) || len(stored.HardwareFingerprints) != 2 {
		t.Fatalf("设备字段未随 activate 同事务落库: %+v", stored)
	}

	// 设备身份绑定后旧 machine_hash 可变化；任一 type+hash 相同即可通过，并替换完整快照。
	current := []core.HardwareFingerprint{fp("smbios_uuid", "A"), fp("baseboard_serial", "C")}
	v := signedDeviceAuth(t, priv, "verify", key, mhB, "device-verify", current, nil)
	v.DevicePublicKey = "" // 已绑定后的普通 verify 不需要重传公钥
	if _, err := s.Verify(ctx(), v); err != nil {
		t.Fatalf("旧机器码变化且任一同类型硬件命中应成功: %v", err)
	}
	stored, _ = s.GetCard(ctx(), key)
	if len(stored.HardwareFingerprints) != 2 || stored.HardwareFingerprints[0].Type != "baseboard_serial" || stored.HardwareFingerprints[1].Type != "smbios_uuid" || stored.VerifyCount != 1 {
		t.Fatalf("成功验证应替换完整规范快照并更新统计: %+v", stored)
	}

	zero := signedDeviceAuth(t, priv, "verify", key, mhB, "device-zero", []core.HardwareFingerprint{fp("disk_serial", "D")}, nil)
	zero.DevicePublicKey = ""
	if _, err := s.Verify(ctx(), zero); err == nil || !strings.Contains(err.Error(), core.CodeHardwareMismatch) {
		t.Fatalf("旧机器码变化也不得放过零硬件命中: %v", err)
	}
	crossType := signedDeviceAuth(t, priv, "verify", key, mhB, "device-cross", []core.HardwareFingerprint{fp("disk_serial", "A")}, nil)
	crossType.DevicePublicKey = ""
	if _, err := s.Verify(ctx(), crossType); err == nil || !strings.Contains(err.Error(), core.CodeHardwareMismatch) {
		t.Fatalf("同 hash 跨类型不得命中: %v", err)
	}

	badSig := signedDeviceAuth(t, priv, "verify", key, mhB, "device-badsig", current, nil)
	badSig.DevicePublicKey = ""
	badSig.DeviceSignature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	if _, err := s.Verify(ctx(), badSig); err == nil || !strings.Contains(err.Error(), core.CodeDeviceProofInvalid) {
		t.Fatalf("错签名应 DEVICE_PROOF_INVALID: %v", err)
	}
	otherPub, _ := deviceKeys(t)
	badKey := signedDeviceAuth(t, priv, "verify", key, mhB, "device-badkey", current, nil)
	badKey.DevicePublicKey = base64.StdEncoding.EncodeToString(otherPub)
	if _, err := s.Verify(ctx(), badKey); err == nil || !strings.Contains(err.Error(), core.CodeDeviceProofInvalid) {
		t.Fatalf("公钥替换应 DEVICE_PROOF_INVALID: %v", err)
	}
}

func TestLegacyVerifyStillRequiresMachineHash(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	if _, err := s.Activate(ctx(), auth(key, mhA), "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx(), auth(key, mhB)); err == nil || !strings.Contains(err.Error(), core.CodeCardBoundOther) {
		t.Fatalf("未迁移旧卡仍须校验 machine_hash: %v", err)
	}
}

func TestDeviceMigrationPreservesLegacyStateAndUnbindClears(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	legacy, err := s.Activate(ctx(), auth(key, mhA), "user")
	if err != nil {
		t.Fatal(err)
	}
	paramKey, _ := base64.StdEncoding.DecodeString(legacy.ParamKey)
	before, _ := s.GetCard(ctx(), key)
	_, priv := deviceKeys(t)
	fingerprints := []core.HardwareFingerprint{fp("baseboard_serial", "D")}
	bypass := signedDeviceAuth(t, priv, "activate", key, mhA, "migrate-bypass", fingerprints, nil)
	bypass.Proof = core.ReactivateProof(paramKey, key, mhA, bypass.TS, bypass.Nonce)
	if _, err := s.Activate(ctx(), bypass, "user"); err == nil || !strings.Contains(err.Error(), core.CodeDeviceMigrationConflict) {
		t.Fatalf("旧卡不得通过 activate 绕过迁移 HMAC: %v", err)
	}
	unchanged, _ := s.GetCard(ctx(), key)
	if unchanged.DeviceID != "" || unchanged.ParamKeyEnc != before.ParamKeyEnc || unchanged.Gen != before.Gen {
		t.Fatalf("迁移绕过失败不得修改卡行: %+v", unchanged)
	}
	wrongMachine := signedDeviceAuth(t, priv, "migrate-device", key, mhB, "migrate-wrong-machine", fingerprints, nil)
	addMigrationProof(t, &wrongMachine, paramKey)
	if _, err := s.MigrateDevice(ctx(), wrongMachine, "user"); err == nil || !strings.Contains(err.Error(), core.CodeCardBoundOther) {
		t.Fatalf("首次迁移仍须校验旧 machine_hash: %v", err)
	}
	a := signedDeviceAuth(t, priv, "migrate-device", key, mhA, "migrate-ok", fingerprints, nil)
	addMigrationProof(t, &a, paramKey)
	if _, err := s.MigrateDevice(ctx(), a, "user"); err != nil {
		t.Fatalf("旧卡迁移失败: %v", err)
	}
	after, _ := s.GetCard(ctx(), key)
	if after.ParamKeyEnc != before.ParamKeyEnc || after.ExpiresAt != before.ExpiresAt || after.ActivatedAt != before.ActivatedAt || after.MachineHash != before.MachineHash || after.Gen != before.Gen {
		t.Fatalf("迁移不得改变旧绑定关键字段: before=%+v after=%+v", before, after)
	}
	if after.DeviceVersion != 1 || after.DeviceMigratedAt == 0 || after.HardwareUpdatedAt == 0 {
		t.Fatalf("迁移设备字段缺失: %+v", after)
	}
	retryFingerprints := []core.HardwareFingerprint{fp("baseboard_serial", "D"), fp("disk_serial", "9")}
	retry := signedDeviceAuth(t, priv, "migrate-device", key, mhB, "migrate-retry", retryFingerprints, nil)
	addMigrationProof(t, &retry, paramKey)
	if _, err := s.MigrateDevice(ctx(), retry, "user"); err != nil {
		t.Fatalf("迁移后旧机器码变化但设备身份与任一硬件匹配应幂等成功: %v", err)
	}
	if err := s.Unbind(ctx(), key, "换机", "admin"); err != nil {
		t.Fatal(err)
	}
	unbound, _ := s.GetCard(ctx(), key)
	if unbound.DeviceID != "" || unbound.DevicePublicKey != "" || unbound.DeviceVersion != 0 || len(unbound.HardwareFingerprints) != 0 || unbound.HardwareUpdatedAt != 0 || unbound.DeviceMigratedAt != 0 {
		t.Fatalf("解绑必须清空全部设备字段: %+v", unbound)
	}
}

func TestDeviceMigrationRejectsBadProofAndConcurrentWrite(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	legacy, err := s.Activate(ctx(), auth(key, mhA), "user")
	if err != nil {
		t.Fatal(err)
	}
	paramKey, _ := base64.StdEncoding.DecodeString(legacy.ParamKey)
	_, priv := deviceKeys(t)
	base := signedDeviceAuth(t, priv, "migrate-device", key, mhA, "migrate-race", []core.HardwareFingerprint{fp("disk_serial", "E")}, nil)

	missing := base
	if _, err := s.MigrateDevice(ctx(), missing, "user"); err == nil || !strings.Contains(err.Error(), core.CodeDeviceProofRequired) {
		t.Fatalf("缺 migration_proof 应 DEVICE_PROOF_REQUIRED: %v", err)
	}
	bad := base
	bad.MigrationProof = strings.Repeat("0", 64)
	if _, err := s.MigrateDevice(ctx(), bad, "user"); err == nil || !strings.Contains(err.Error(), core.CodeDeviceProofInvalid) {
		t.Fatalf("错 HMAC 应 DEVICE_PROOF_INVALID: %v", err)
	}
	addMigrationProof(t, &base, paramKey)

	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.MigrateDevice(ctx(), base, "user")
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	wins, conflicts := 0, 0
	for err := range results {
		if err == nil {
			wins++
		} else if strings.Contains(err.Error(), core.CodeDeviceMigrationConflict) {
			conflicts++
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("并发迁移应一胜一冲突: wins=%d conflicts=%d", wins, conflicts)
	}
}

func TestMigratedDeviceReactivateRequiresBothProofs(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	legacy, err := s.Activate(ctx(), auth(key, mhA), "user")
	if err != nil {
		t.Fatal(err)
	}
	paramKey, _ := base64.StdEncoding.DecodeString(legacy.ParamKey)
	_, priv := deviceKeys(t)
	fps := []core.HardwareFingerprint{fp("smbios_uuid", "7")}
	migration := signedDeviceAuth(t, priv, "migrate-device", key, mhA, "reactivate-migrate", fps, nil)
	addMigrationProof(t, &migration, paramKey)
	if _, err := s.MigrateDevice(ctx(), migration, "user"); err != nil {
		t.Fatal(err)
	}

	reactivate := signedDeviceAuth(t, priv, "activate", key, mhB, "reactivate-device", fps, nil)
	reactivate.DevicePublicKey = ""
	if _, err := s.Activate(ctx(), reactivate, "user"); err == nil || !strings.Contains(err.Error(), core.CodeCardBoundOther) {
		t.Fatalf("旧机器码变化后设备签名正确但缺 ReactivateProof 仍应拒绝: %v", err)
	}
	reactivate.Proof = core.ReactivateProof(paramKey, key, mhB, reactivate.TS, reactivate.Nonce)
	badSignature := reactivate
	badSignature.DeviceSignature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	if _, err := s.Activate(ctx(), badSignature, "user"); err == nil || !strings.Contains(err.Error(), core.CodeDeviceProofInvalid) {
		t.Fatalf("ReactivateProof 正确但设备签名错误应拒绝: %v", err)
	}
	res, err := s.Activate(ctx(), reactivate, "user")
	if err != nil || !res.Wrapped || res.ExpiresAt != legacy.ExpiresAt {
		t.Fatalf("旧机器码变化且双证明正确的设备重激活应成功且不重置到期: res=%+v err=%v", res, err)
	}
}

func TestDeviceVerifyTaskBindsRawTaskInfo(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 3600), "admin", 0, core.ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	key := newCard(t, s)
	_, priv := deviceKeys(t)
	fps := []core.HardwareFingerprint{fp("disk_serial", "8")}
	activate := signedDeviceAuth(t, priv, "activate", key, mhA, "task-activate", fps, nil)
	if r := call(t, s, core.Envelope{Action: "activate", Auth: activate}, "10.9.0.1"); !r.OK {
		t.Fatalf("设备首绑: %+v", r)
	}

	taskInfo := []byte(`{"band":true,"target":100}`)
	verifyTask := signedDeviceAuth(t, priv, "verify-task", key, mhB, "task-good", fps, taskInfo)
	verifyTask.DevicePublicKey = ""
	if r := call(t, s, core.Envelope{Action: "verify-task", TaskInfo: taskInfo, Auth: verifyTask}, "10.9.0.1"); !r.OK || r.ParamPack == nil {
		t.Fatalf("旧机器码变化后按原始 task_info 签名应成功: %+v", r)
	}

	changedTask := []byte(`{"target":100,"band":true}`)
	changed := signedDeviceAuth(t, priv, "verify-task", key, mhB, "task-changed", fps, taskInfo)
	changed.DevicePublicKey = ""
	if r := call(t, s, core.Envelope{Action: "verify-task", TaskInfo: changedTask, Auth: changed}, "10.9.0.1"); r.Code != core.CodeDeviceProofInvalid {
		t.Fatalf("语义相同但原始 JSON 字节改变必须使签名失效: %+v", r)
	}

	wrongAction := signedDeviceAuth(t, priv, "verify", key, mhB, "task-action", fps, nil)
	wrongAction.DevicePublicKey = ""
	if r := call(t, s, core.Envelope{Action: "verify-task", TaskInfo: taskInfo, Auth: wrongAction}, "10.9.0.1"); r.Code != core.CodeDeviceProofInvalid {
		t.Fatalf("verify 签名不得用于 verify-task: %+v", r)
	}
}

func TestDeviceHandlerReplay(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	legacy := call(t, s, core.Envelope{Action: "activate", Auth: core.Auth{CardKey: key, MachineHash: mhA, TS: time.Now().Unix(), Nonce: "replay-activate"}}, "10.8.0.1")
	if !legacy.OK {
		t.Fatalf("legacy activate: %+v", legacy)
	}
	paramKey, _ := base64.StdEncoding.DecodeString(legacy.ParamKey)
	_, priv := deviceKeys(t)
	a := signedDeviceAuth(t, priv, "migrate-device", key, mhA, "replay-migrate", []core.HardwareFingerprint{fp("disk_serial", "F")}, nil)
	addMigrationProof(t, &a, paramKey)
	env := core.Envelope{Action: "migrate-device", Auth: a}
	if r := call(t, s, env, "10.8.0.1"); !r.OK {
		t.Fatalf("migrate-device handler: %+v", r)
	}
	if r := call(t, s, env, "10.8.0.1"); r.Code != core.CodeReplay {
		t.Fatalf("相同 nonce 重放应 REPLAY: %+v", r)
	}
}
