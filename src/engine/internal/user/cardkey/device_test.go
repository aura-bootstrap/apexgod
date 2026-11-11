package cardkey

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHardwareNormalizationFilteringAndIntersection(t *testing.T) {
	cases := map[string]string{
		"  ab  cd \r\n":  "AB CD",
		"default string": "DEFAULT STRING",
	}
	for in, want := range cases {
		if got := normalizeHardwareValue(in); got != want {
			t.Fatalf("normalizeHardwareValue(%q)=%q want %q", in, got, want)
		}
	}
	for _, invalid := range []string{"", "0000-0000", "ff:ff:ff", "unknown", "Default String", "To Be Filled By O.E.M."} {
		if _, ok := qualifiedHardwareValue(invalid); ok {
			t.Fatalf("占位/空值应过滤: %q", invalid)
		}
	}
	fp, ok := fingerprintHardware(HardwareBaseboardSerial, " board-sn-1 ")
	if !ok || fp.Type != HardwareBaseboardSerial || len(fp.Hash) != 64 || fp.Hash != strings.ToUpper(fp.Hash) {
		t.Fatalf("硬件 hash 异常: %+v ok=%v", fp, ok)
	}
	in := []HardwareFingerprint{
		{Type: "SMBIOS_UUID", Hash: strings.Repeat("b", 64)},
		{Type: HardwareDiskSerial, Hash: strings.Repeat("A", 64)},
		{Type: HardwareDiskSerial, Hash: strings.Repeat("a", 64)},
		{Type: "mac", Hash: strings.Repeat("C", 64)},
	}
	norm := NormalizeHardwareFingerprints(in)
	if len(norm) != 2 || norm[0].Type != HardwareDiskSerial || norm[1].Type != HardwareSMBIOSUUID {
		t.Fatalf("排序去重异常: %+v", norm)
	}
	if !HardwareIntersects(norm, []HardwareFingerprint{{Type: HardwareDiskSerial, Hash: strings.Repeat("a", 64)}}) {
		t.Fatal("同 type/hash 应有交集")
	}
	if HardwareIntersects(norm, []HardwareFingerprint{{Type: HardwareBaseboardSerial, Hash: strings.Repeat("A", 64)}}) {
		t.Fatal("仅 hash 相同但 type 不同不得判交集")
	}
}

func vectorIdentity(t *testing.T) *DeviceIdentity {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	privateKey := ed25519.NewKeyFromSeed(seed)
	publicKey := privateKey.Public().(ed25519.PublicKey)
	return &DeviceIdentity{
		Version: deviceIdentityVersion, DeviceID: deviceID(publicKey),
		PublicKey:  base64.StdEncoding.EncodeToString(publicKey),
		PrivateKey: base64.StdEncoding.EncodeToString(privateKey),
	}
}

func TestDeviceProtocolVectors(t *testing.T) {
	identity := vectorIdentity(t)
	const (
		card              = "AAAA-BBBB-CCCC-DDDD"
		wantPublic        = "A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg="
		wantID            = "56475AA75463474C0285DF5DBF2BCAB73DA651358839E9B77481B2EAB107708C"
		wantHardware      = "EC2F55F9BE5A28ECE8EFC3DD280B8729BDE7B2BEF5540FAD42369FC0DC84CE92"
		wantTranscriptHex = "31383A66656E677368656E2D6465766963652D763131313A7665726966792D7461736B31393A414141412D424242422D434343432D4444444436343A4142414241424142414241424142414241424142414241424142414241424142414241424142414241424142414241424142414241424142414241424142414236343A3536343735414137353436333437344330323835444635444246324243414237334441363531333538383339453942373734383142324541423130373730384336343A4543324635354639424535413238454345384546433344443238304238373239424445374232424546353534304641443432333639464330444338344345393231303A3137303030303030303031313A6E6F6E63652D666978656436343A31323938364636304146304237423737303634344638393631414642454242323546463832423639353242363431324238393131313332413332314435324232"
		wantSignature     = "ynMX6vgtihX6RV2kq8SVvV2QjbYem+84nqzlTJOfWAGpZFTavXSvJcJmxFlNX/hE8ee/jlreiyD7L8EKaXryCQ=="
		wantMigration     = "1B273DA9CE393A9C13AA037D5682F47F48436B37FFF986F9ED18CB0105319AC2"
	)
	mh := strings.Repeat("AB", 32)
	fps := []HardwareFingerprint{
		{Type: HardwareSMBIOSUUID, Hash: strings.Repeat("1", 64)},
		{Type: HardwareDiskSerial, Hash: strings.Repeat("2", 64)},
	}
	if identity.PublicKey != wantPublic || identity.DeviceID != wantID {
		t.Fatalf("身份向量漂移: pub=%s id=%s", identity.PublicKey, identity.DeviceID)
	}
	if got := HardwareSetDigest(fps); got != wantHardware {
		t.Fatalf("硬件摘要向量漂移: %s", got)
	}
	taskInfo := []byte(`{"band":true}`)
	transcript := DeviceTranscript("verify-task", card, mh, identity.DeviceID, fps, 1700000000, "nonce-fixed", taskInfo)
	if got := strings.ToUpper(hex.EncodeToString(transcript)); got != wantTranscriptHex {
		t.Fatalf("transcript 向量漂移:\n%s", got)
	}
	signature, err := signDevice(identity, "verify-task", card, mh, fps, 1700000000, "nonce-fixed", taskInfo)
	if err != nil || signature != wantSignature {
		t.Fatalf("签名向量漂移: %s err=%v", signature, err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 32)
	}
	if got := MigrationProof(key, "migrate-device", card, mh, identity.DeviceID, identity.PublicKey, fps, 1700000000, "nonce-fixed", nil); got != wantMigration {
		t.Fatalf("迁移 HMAC 向量漂移: %s", got)
	}
}

func TestDeviceIdentityStableAndClearPreservesIt(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil || second.DeviceID != first.DeviceID || second.PrivateKey != first.PrivateKey {
		t.Fatalf("重复加载应保持同一身份: first=%+v second=%+v err=%v", first, second, err)
	}
	raw, err := os.ReadFile(IdentityPath(dir))
	if err != nil || strings.Contains(string(raw), first.PrivateKey) || !strings.Contains(string(raw), `"v": 1`) {
		t.Fatalf("身份应整体 DPAPI 外壳保存: %s err=%v", raw, err)
	}
	pk := []byte("0123456789abcdef0123456789abcdef")
	kf, _ := NewKeyFile("AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64), pk, 1, 2, 0)
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	g := &Guard{ExeDir: dir}
	if err := g.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKeyFile(dir); !errors.Is(err, ErrNotActivated) {
		t.Fatalf("Clear 应只清 cardkey: %v", err)
	}
	after, err := LoadDeviceIdentity(dir)
	if err != nil || after.DeviceID != first.DeviceID {
		t.Fatalf("Clear 必须保留身份: %+v err=%v", after, err)
	}
}

func TestLegacyKeyFileMigratesBeforeVerify(t *testing.T) {
	dir := t.TempDir()
	paramKey := []byte("0123456789abcdef0123456789abcdef")
	kf, _ := NewKeyFile("AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64), paramKey, 1, 2, 0)
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	var actions []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env envelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Error(err)
		}
		actions = append(actions, env.Action)
		if env.Auth.DeviceVersion != 1 || env.Auth.DeviceSignature == "" || env.Auth.DevicePublicKey == "" {
			t.Errorf("设备字段缺失: %+v", env.Auth)
		}
		if env.Action == "migrate-device" {
			want := MigrationProof(paramKey, env.Action, env.Auth.CardKey, env.Auth.MachineHash, env.Auth.DeviceID, env.Auth.DevicePublicKey, env.Auth.HardwareFingerprints, env.Auth.TS, env.Auth.Nonce, nil)
			if env.Auth.MigrationProof != want {
				t.Errorf("migration_proof 错: got=%s want=%s", env.Auth.MigrationProof, want)
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()
	g := &Guard{ExeDir: dir, Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}, HardwareFunc: testHardware}
	if err := g.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(actions, ",") != "migrate-device,verify" {
		t.Fatalf("旧卡应先迁移再校验: %v", actions)
	}
	migrated, err := LoadKeyFile(dir)
	if err != nil || migrated.DeviceVersion != 1 || migrated.DeviceID == "" {
		t.Fatalf("迁移落盘异常: %+v err=%v", migrated, err)
	}
}

func TestDeviceRetryRegeneratesNonceAndSignature(t *testing.T) {
	identity := vectorIdentity(t)
	fps, _ := testHardware()
	var auths []auth
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env envelope
		json.NewDecoder(r.Body).Decode(&env)
		auths = append(auths, env.Auth)
		if len(auths) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}
	if err := c.VerifyDevice(context.Background(), "AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64), identity, fps); err != nil {
		t.Fatal(err)
	}
	if len(auths) != 2 || auths[0].Nonce == auths[1].Nonce || auths[0].DeviceSignature == auths[1].DeviceSignature {
		t.Fatalf("重试必须刷新 nonce/签名: %+v", auths)
	}
}

func TestMigrationFailurePreservesCredentials(t *testing.T) {
	dir := t.TempDir()
	paramKey := []byte("0123456789abcdef0123456789abcdef")
	kf, _ := NewKeyFile("AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64), paramKey, 1, 2, 0)
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "code": "DEVICE_MIGRATION_CONFLICT", "message": "already migrated",
		})
	}))
	defer srv.Close()
	g := &Guard{ExeDir: dir, Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}, HardwareFunc: testHardware}
	err := g.Check(context.Background())
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Code != "DEVICE_MIGRATION_CONFLICT" {
		t.Fatalf("应返回迁移冲突: %v", err)
	}
	stored, err := LoadKeyFile(dir)
	if err != nil || stored.DeviceVersion != 0 {
		t.Fatalf("迁移失败应保留旧 KeyFile 且不推进版本: %+v err=%v", stored, err)
	}
	if _, err := LoadDeviceIdentity(dir); err != nil {
		t.Fatalf("迁移失败不得删除身份: %v", err)
	}
}

func TestHardwareMismatchPreservesCredentials(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	paramKey := []byte("0123456789abcdef0123456789abcdef")
	kf, _ := NewKeyFile("AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64), paramKey, 1, 2, 0)
	kf.DeviceVersion = deviceIdentityVersion
	kf.DeviceID = identity.DeviceID
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "code": "HARDWARE_MISMATCH", "message": "no intersection",
		})
	}))
	defer srv.Close()
	g := &Guard{ExeDir: dir, Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}, HardwareFunc: testHardware}
	err = g.Check(context.Background())
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Code != "HARDWARE_MISMATCH" {
		t.Fatalf("应返回硬件不匹配: %v", err)
	}
	if _, err := LoadKeyFile(dir); err != nil {
		t.Fatalf("硬件不匹配不得删除授权: %v", err)
	}
	if _, err := LoadDeviceIdentity(dir); err != nil {
		t.Fatalf("硬件不匹配不得删除身份: %v", err)
	}
}

func TestVerifyTaskSignsExactWireTaskInfo(t *testing.T) {
	identity := vectorIdentity(t)
	fps, _ := testHardware()
	publicKey, _, err := identity.keys()
	if err != nil {
		t.Fatal(err)
	}
	verified := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env envelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Error(err)
		}
		signature, err := base64.StdEncoding.DecodeString(env.Auth.DeviceSignature)
		if err != nil {
			t.Error(err)
		}
		transcript := DeviceTranscript(env.Action, env.Auth.CardKey, env.Auth.MachineHash, env.Auth.DeviceID,
			env.Auth.HardwareFingerprints, env.Auth.TS, env.Auth.Nonce, env.TaskInfo)
		verified = ed25519.Verify(publicKey, transcript, signature)
		json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "param_pack": ParamPack{V: 3, IV: "x", CT: "y", Tag: "z"}, "param_version": 1,
		})
	}))
	defer srv.Close()
	input := json.RawMessage(" { \n \"text\" : \"<tag>&\", \"band\" : true } ")
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}
	if _, _, _, err := c.FetchParamsDevice(context.Background(), "AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64), identity, fps, input); err != nil {
		t.Fatal(err)
	}
	if !verified {
		t.Fatal("verify-task 签名必须覆盖服务端实际收到的 task_info 字节")
	}
}

func TestClearDamagedKeyFilePreservesIdentity(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(KeyPath(dir), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&Guard{ExeDir: dir}).Clear(); err != nil {
		t.Fatalf("Clear 应可删除损坏授权文件: %v", err)
	}
	if _, err := os.Stat(KeyPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("cardkey.json 应已删除: %v", err)
	}
	stored, err := LoadDeviceIdentity(dir)
	if err != nil || stored.DeviceID != identity.DeviceID {
		t.Fatalf("Clear 不得删除或替换身份: %+v err=%v", stored, err)
	}
}

// reconcileGuard 造一张 device v1 的本地凭据,外加一个按脚本应答 verify 的假服务端。
func reconcileGuard(t *testing.T, resp func(w http.ResponseWriter)) (*Guard, string) {
	t.Helper()
	dir := t.TempDir()
	identity, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	kf, _ := NewKeyFile("AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64),
		[]byte("0123456789abcdef0123456789abcdef"), 1, 2, 0)
	kf.DeviceVersion = deviceIdentityVersion
	kf.DeviceID = identity.DeviceID
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp(w)
	}))
	t.Cleanup(srv.Close)
	return &Guard{ExeDir: dir, Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(),
		Sleep: func(time.Duration) {}}, HardwareFunc: testHardware}, dir
}

func codeResponder(code string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": code, "message": code})
	}
}

// TestReconcileClearsOnUnbind 服务端明确「已不绑本机」的三个码必须清本地凭据,
// 让 UI 下一次刷新回落未激活并露出激活入口。
func TestReconcileClearsOnUnbind(t *testing.T) {
	for _, code := range []string{"CARD_NOT_ACTIVATED", "CARD_BOUND_OTHER", "CARD_NOT_FOUND"} {
		t.Run(code, func(t *testing.T) {
			g, dir := reconcileGuard(t, codeResponder(code))
			kf, err := g.Reconcile(context.Background())
			if kf != nil || !errors.Is(err, ErrNotActivated) {
				t.Fatalf("%s 应回落未激活: kf=%+v err=%v", code, kf, err)
			}
			if _, err := os.Stat(KeyPath(dir)); !os.IsNotExist(err) {
				t.Fatalf("%s 应已清除 cardkey.json: %v", code, err)
			}
			if _, err := LoadDeviceIdentity(dir); err != nil {
				t.Fatalf("%s 不得删除设备身份: %v", code, err)
			}
		})
	}
}

// TestReconcileKeepsCredentialOnAmbiguous 无法判定绑定关系时凭据必须留着:
// 限频/服务端故障/时间偏移/到期/封禁/硬件类错误一律不清,否则离线或限频会误踢用户。
// RATE_LIMITED/SERVER_BUSY/REPLAY 是 call 的可重试码,耗尽重试后错误码被包掉,
// 正因此落在清除白名单外——这里只断言「没清」,不要求错误带业务码。
func TestReconcileKeepsCredentialOnAmbiguous(t *testing.T) {
	codes := []string{"RATE_LIMITED", "SERVER_BUSY", "TS_SKEW", "REPLAY",
		"CARD_EXPIRED", "CARD_BANNED", "DEVICE_PROOF_INVALID", "HARDWARE_MISMATCH",
		"DEVICE_MIGRATION_CONFLICT"}
	for _, code := range codes {
		t.Run(code, func(t *testing.T) {
			g, dir := reconcileGuard(t, codeResponder(code))
			kf, err := g.Reconcile(context.Background())
			if err == nil {
				t.Fatalf("%s 应返回错误", code)
			}
			if errors.Is(err, ErrNotActivated) {
				t.Fatalf("%s 不得判定为未激活", code)
			}
			if kf == nil {
				t.Fatalf("%s 应回传本地凭据供原状态展示", code)
			}
			if _, err := LoadKeyFile(dir); err != nil {
				t.Fatalf("%s 不得清除本地凭据: %v", code, err)
			}
		})
	}
}

// TestReconcileKeepsCredentialOffline 服务不可达(传输层失败)同样不得清凭据。
func TestReconcileKeepsCredentialOffline(t *testing.T) {
	g, dir := reconcileGuard(t, func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	kf, err := g.Reconcile(context.Background())
	if err == nil {
		t.Fatal("5xx 耗尽重试后应返回错误")
	}
	var coded *CodedError
	if errors.As(err, &coded) {
		t.Fatalf("传输层失败不应带业务码: %v", coded)
	}
	if kf == nil {
		t.Fatal("离线应回传本地凭据供原状态展示")
	}
	if _, err := LoadKeyFile(dir); err != nil {
		t.Fatalf("离线不得清除本地凭据: %v", err)
	}
}

// TestReconcileBoundStillValid 绑定仍有效时原样回传凭据,不动磁盘。
func TestReconcileBoundStillValid(t *testing.T) {
	g, dir := reconcileGuard(t, func(w http.ResponseWriter) {
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	kf, err := g.Reconcile(context.Background())
	if err != nil || kf == nil {
		t.Fatalf("绑定有效应通过: kf=%+v err=%v", kf, err)
	}
	if _, err := LoadKeyFile(dir); err != nil {
		t.Fatalf("有效绑定不得动凭据: %v", err)
	}
}

// TestReconcileNotActivated 本来就没激活:直接 ErrNotActivated,不发请求。
func TestReconcileNotActivated(t *testing.T) {
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
	}))
	defer srv.Close()
	g := &Guard{ExeDir: t.TempDir(), Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(),
		Sleep: func(time.Duration) {}}, HardwareFunc: testHardware}
	if _, err := g.Reconcile(context.Background()); !errors.Is(err, ErrNotActivated) {
		t.Fatalf("未激活应直接返回 ErrNotActivated: %v", err)
	}
	if hit {
		t.Fatal("未激活不应发起网络请求")
	}
}

// TestReconcileClearsLegacyCardAtMigrateStage 旧卡(DeviceVersion=0)在 migrate-device
// 一步就会带码失败,同一套判据必须生效——否则旧卡解绑后永远回落不了未激活。
func TestReconcileClearsLegacyCardAtMigrateStage(t *testing.T) {
	dir := t.TempDir()
	kf, _ := NewKeyFile("AAAA-BBBB-CCCC-DDDD", strings.Repeat("A", 64),
		[]byte("0123456789abcdef0123456789abcdef"), 1, 2, 0)
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	var actions []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env envelope
		json.NewDecoder(r.Body).Decode(&env)
		actions = append(actions, env.Action)
		json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "code": "CARD_NOT_ACTIVATED", "message": "授权码未激活,无法迁移设备身份"})
	}))
	defer srv.Close()
	g := &Guard{ExeDir: dir, Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(),
		Sleep: func(time.Duration) {}}, HardwareFunc: testHardware}
	if _, err := g.Reconcile(context.Background()); !errors.Is(err, ErrNotActivated) {
		t.Fatalf("旧卡解绑应回落未激活: %v", err)
	}
	if actions[0] != "migrate-device" {
		t.Fatalf("旧卡首步应是 migrate-device: %v", actions)
	}
	if _, err := os.Stat(KeyPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("旧卡解绑应清凭据: %v", err)
	}
	if _, err := LoadDeviceIdentity(dir); err != nil {
		t.Fatalf("不得删除设备身份: %v", err)
	}
}
