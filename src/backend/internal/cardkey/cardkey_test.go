package cardkey

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/internal/config"
)

// ---- 机器码 ----

func fakeIfaces(list []net.Interface) func() ([]net.Interface, error) {
	return func() ([]net.Interface, error) { return list, nil }
}

func iface(name, mac string, flags net.Flags) net.Interface {
	hw, _ := net.ParseMAC(mac)
	return net.Interface{Name: name, HardwareAddr: hw, Flags: flags | net.FlagUp}
}

func TestMachineIDRules(t *testing.T) {
	defer func(old func() ([]net.Interface, error)) { interfacesFunc = old }(interfacesFunc)
	defer func(old func() (string, error)) { diskSerialFunc = old }(diskSerialFunc)

	// 黑名单虚拟网卡被剔除;MAC 按字节升序取首个(与网卡名序无关)
	interfacesFunc = fakeIfaces([]net.Interface{
		iface("Loopback Pseudo-Interface 1", "00:11:22:33:44:55", net.FlagLoopback),
		iface("TAP-Windows Adapter V9", "aa:aa:aa:aa:aa:aa", 0),
		iface("ZeroTier One", "bb:bb:bb:bb:bb:bb", 0),
		iface("向日葵 Oray", "cc:cc:cc:cc:cc:cc", 0),
		iface("以太网 2", "02:00:4c:4f:4f:50", 0), // 字节序较小,应选中
		iface("Ethernet", "ee:ee:ee:ee:ee:ee", 0),
		iface("无MAC网卡", "", 0),
	})
	diskSerialFunc = func() (string, error) { return "PHYSICAL-SN-1", nil }
	h1, degraded, err := MachineID()
	if err != nil || degraded {
		t.Fatalf("MachineID err=%v degraded=%v", err, degraded)
	}
	if len(h1) != 64 {
		t.Fatalf("机器码应为 sha256 hex(64 字符): %q", h1)
	}
	// 同名表乱序/改名后结果稳定(选中的是同一 MAC,与名称无关)
	interfacesFunc = fakeIfaces([]net.Interface{
		iface("改名后乙太網", "02:00:4c:4f:4f:50", 0),
		iface("Wintun Userspace Tunnel", "dd:dd:dd:dd:dd:dd", 0),
		iface("Ethernet 9", "ee:ee:ee:ee:ee:ee", 0),
	})
	h2, _, err := MachineID()
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("网卡改名/乱序后机器码应稳定: %s vs %s", h1, h2)
	}
	// 磁盘序列号失败 → 降级标记 + 哈希不同
	diskSerialFunc = func() (string, error) { return "", errors.New("wmi down") }
	h3, degraded, err := MachineID()
	if err != nil || !degraded {
		t.Fatalf("磁盘失败应降级: err=%v degraded=%v", err, degraded)
	}
	if h3 == h1 {
		t.Fatal("降级机器码应与完整机器码不同")
	}
	// 全黑名单 → 报错
	interfacesFunc = fakeIfaces([]net.Interface{iface("TAP-Windows", "aa:aa:aa:aa:aa:aa", 0)})
	if _, _, err := MachineID(); err == nil {
		t.Fatal("无物理网卡应报错")
	}
}

// ---- DPAPI round-trip(Windows 真跑) ----

func TestDPAPIRoundTrip(t *testing.T) {
	plain := []byte("0123456789abcdef0123456789abcdef")
	enc, err := protect(plain)
	if err != nil {
		t.Fatalf("protect: %v", err)
	}
	if string(enc) == string(plain) {
		t.Fatal("密文不应等于明文")
	}
	dec, err := unprotect(enc)
	if err != nil {
		t.Fatalf("unprotect: %v", err)
	}
	if string(dec) != string(plain) {
		t.Fatal("round-trip 不一致")
	}
	// 篡改失败
	enc[0] ^= 0xff
	if _, err := unprotect(enc); err == nil {
		t.Fatal("篡改密文应解不开")
	}
	// 空输入拒绝
	if _, err := protect(nil); err == nil {
		t.Fatal("空输入应报错")
	}
}

// ---- cardkey.json 读写 ----

func TestKeyFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadKeyFile(dir); !errors.Is(err, ErrNotActivated) {
		t.Fatalf("缺失应 ErrNotActivated: %v", err)
	}
	pk := []byte("0123456789abcdef0123456789abcdef")
	kf, err := NewKeyFile("AAAA-BBBB-CCCC-DDDD", "mh123", pk, 100, 200, 7)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(kf.ParamKeyDPAPI, string(pk)) {
		t.Fatal("落盘不应含 param_key 明文")
	}
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	// 落盘文件不含 param_key 明文
	raw, _ := os.ReadFile(KeyPath(dir))
	if strings.Contains(string(raw), string(pk)) {
		t.Fatal("cardkey.json 不应含 param_key 明文")
	}
	back, err := LoadKeyFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := back.ParamKey()
	if err != nil || string(got) != string(pk) {
		t.Fatalf("param_key round-trip 失败: %v", err)
	}
	// 清除
	if err := ClearKeyFile(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKeyFile(dir); !errors.Is(err, ErrNotActivated) {
		t.Fatalf("清除后应未激活: %v", err)
	}
}

// ---- 信封与重试 ----

// captureServer 记录每次请求信封,按脚本应答。
func captureServer(t *testing.T, script func(attempt int, env map[string]any) (int, any)) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		json.NewDecoder(r.Body).Decode(&env)
		got = append(got, env)
		code, body := script(len(got), env)
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func TestEnvelopeShape(t *testing.T) {
	srv, got := captureServer(t, func(int, map[string]any) (int, any) {
		return 200, map[string]any{"ok": true}
	})
	c := &Client{BaseURL: srv.URL, Project: "fengshen", Sleep: func(time.Duration) {}}
	if err := c.Verify(context.Background(), "AAAA-BBBB-CCCC-DDDD", "mh"); err != nil {
		t.Fatal(err)
	}
	env := (*got)[0]
	if env["project"] != "fengshen" || env["action"] != "verify" {
		t.Fatalf("信封头错: %v", env)
	}
	a := env["auth"].(map[string]any)
	if a["card_key"] != "AAAA-BBBB-CCCC-DDDD" || a["machine_hash"] == "" {
		t.Fatalf("auth 错: %v", a)
	}
	ts := int64(a["ts"].(float64))
	if d := time.Now().Unix() - ts; d < -5 || d > 5 {
		t.Fatalf("ts 应为当前秒级时间: %d", ts)
	}
	nonce, _ := a["nonce"].(string)
	if len(nonce) < 20 {
		t.Fatalf("nonce 形态异常: %q", nonce)
	}
	// 两次请求 nonce 不同
	c.Verify(context.Background(), "AAAA-BBBB-CCCC-DDDD", "mh")
	if (*got)[1]["auth"].(map[string]any)["nonce"] == nonce {
		t.Fatal("nonce 应每次随机")
	}
}

func TestRetryBackoff(t *testing.T) {
	// 前 3 次网络层 500,第 4 次成功 → 总尝试 4 次,退避 1s/2s/4s
	srv, got := captureServer(t, func(attempt int, _ map[string]any) (int, any) {
		if attempt < 4 {
			return 500, map[string]any{"ok": false}
		}
		return 200, map[string]any{"ok": true}
	})
	var sleeps []time.Duration
	c := &Client{BaseURL: srv.URL, Project: "fengshen", Sleep: func(d time.Duration) { sleeps = append(sleeps, d) }}
	if err := c.Verify(context.Background(), "k", "m"); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 4 {
		t.Fatalf("应尝试 4 次: %d", len(*got))
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if !reflect.DeepEqual(sleeps, want) {
		t.Fatalf("退避应为 1s/2s/4s: %v", sleeps)
	}

	// 全失败 → 报错
	srv2, _ := captureServer(t, func(int, map[string]any) (int, any) {
		return 500, map[string]any{"ok": false}
	})
	c2 := &Client{BaseURL: srv2.URL, Project: "fengshen", Sleep: func(time.Duration) {}}
	if err := c2.Verify(context.Background(), "k", "m"); err == nil {
		t.Fatal("持续 500 应报错")
	}

	// 终态业务错误(非可重试码)不重试
	srv3, got3 := captureServer(t, func(int, map[string]any) (int, any) {
		return 200, map[string]any{"ok": false, "code": "CARD_BANNED", "message": "已封禁"}
	})
	c3 := &Client{BaseURL: srv3.URL, Project: "fengshen", Sleep: func(time.Duration) {}}
	err := c3.Verify(context.Background(), "k", "m")
	var ce *CodedError
	if !errors.As(err, &ce) || ce.Code != "CARD_BANNED" {
		t.Fatalf("应返回 CodedError: %v", err)
	}
	if len(*got3) != 1 {
		t.Fatalf("业务错误不应重试: %d 次", len(*got3))
	}
}

func TestErrorHintCoverage(t *testing.T) {
	codes := []string{
		"CARD_NOT_FOUND", "CARD_BANNED", "CARD_BOUND_OTHER", "CARD_EXPIRED",
		"REPLAY", "TS_SKEW", "RATE_LIMITED", "TASK_INFO_INVALID",
		"PROJECT_UNKNOWN", "UNAUTHORIZED", "SERVER_BUSY", "NO_PARAMS", "BAD_REQUEST",
	}
	for _, code := range codes {
		h := Hint(&CodedError{Code: code, Message: "raw"})
		if h == "" || h == "raw" || strings.Contains(h, code) {
			t.Fatalf("%s 缺中文提示: %q", code, h)
		}
	}
	// 未知码回退原始 message
	if h := Hint(&CodedError{Code: "WEIRD", Message: "服务端原话"}); h != "服务端原话" {
		t.Fatalf("未知码应回退 message: %q", h)
	}
	// 网络错误兜底提示
	if h := Hint(errors.New("dial tcp")); !strings.Contains(h, "网络") {
		t.Fatalf("网络错误提示: %q", h)
	}
}

// ---- unpack / Zeroize ----

func packForTest(t *testing.T, key []byte, obj any, aad string) *ParamPack {
	t.Helper()
	pt, _ := json.Marshal(obj)
	iv := make([]byte, 12)
	for i := range iv {
		iv[i] = byte(i)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		t.Fatal(err)
	}
	sealed := g.Seal(nil, iv, pt, []byte(aad))
	return &ParamPack{V: 3,
		IV:  base64.StdEncoding.EncodeToString(iv),
		CT:  base64.StdEncoding.EncodeToString(sealed[:len(sealed)-16]),
		Tag: base64.StdEncoding.EncodeToString(sealed[len(sealed)-16:]),
	}
}

func TestUnpackAndZeroize(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	core := map[string]any{"concat": map[string]any{"target_length": 900}, "clip": map[string]any{"mode": "full"}}
	aad := ParamAAD("AAAA-BBBB-CCCC-DDDD", "nonce-1", 3)
	pack := packForTest(t, key, core, aad)

	cp, err := UnpackCoreProfile(key, pack, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Concat.TargetLength != 900 || cp.Clip.Mode != "full" {
		t.Fatalf("解包内容错: %+v", cp)
	}
	// AAD 不匹配(nonce/版本/卡密任一错)必失败
	for _, bad := range [][3]string{
		{"AAAA-BBBB-CCCC-DDDD", "nonce-2", "3"},
		{"AAAA-BBBB-CCCC-DDDD", "nonce-1", "4"},
		{"XXXX-XXXX-XXXX-XXXX", "nonce-1", "3"},
	} {
		ver, _ := strconv.ParseInt(bad[2], 10, 64)
		if _, err := UnpackCoreProfile(key, pack, bad[0], bad[1], ver); err == nil {
			t.Fatalf("AAD 不匹配应失败: %v", bad)
		}
	}
	// 密文篡改失败
	tampered := *pack
	raw, _ := base64.StdEncoding.DecodeString(pack.CT)
	raw[0] ^= 0xff
	tampered.CT = base64.StdEncoding.EncodeToString(raw)
	if _, err := UnpackCoreProfile(key, &tampered, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3); err == nil {
		t.Fatal("密文篡改应失败")
	}
	// 密钥错失败
	if _, err := UnpackCoreProfile([]byte("99999999999999999999999999999999"), pack, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3); err == nil {
		t.Fatal("密钥失配应失败")
	}

	// Zeroize 后字段全零
	full := config.DefaultCoreProfile()
	Zeroize(full)
	if !reflect.ValueOf(*full).IsZero() {
		t.Fatalf("Zeroize 后应全零: %+v", full)
	}
	Zeroize(nil) // 不崩
}

// ---- Guard 编排:激活 → FetchCore → 密钥失配自愈 ----

func TestGuardLifecycle(t *testing.T) {
	dir := t.TempDir()
	serverKey := []byte("0123456789abcdef0123456789abcdef")
	var lastNonce string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		json.NewDecoder(r.Body).Decode(&env)
		a := env["auth"].(map[string]any)
		lastNonce, _ = a["nonce"].(string)
		switch env["action"] {
		case "activate":
			json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "param_key": base64.StdEncoding.EncodeToString(serverKey), "expires_at": 999})
		case "verify-task":
			core := map[string]any{"concat": map[string]any{"target_length": 1200}}
			pack := packForTest(t, serverKey, core, ParamAAD(a["card_key"].(string), lastNonce, 5))
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "param_pack": pack, "param_version": 5})
		default:
			json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer srv.Close()

	g := &Guard{
		ExeDir:        dir,
		Client:        &Client{BaseURL: srv.URL, Project: "fengshen", Sleep: func(time.Duration) {}},
		MachineIDFunc: func() (string, bool, error) { return "mh-fixed", false, nil },
	}
	// 未激活 FetchCore 拒
	if _, _, err := g.FetchCore(context.Background(), nil); !errors.Is(err, ErrNotActivated) {
		t.Fatalf("未激活应 ErrNotActivated: %v", err)
	}
	// 激活
	kf, err := g.Activate(context.Background(), "AAAA-BBBB-CCCC-DDDD")
	if err != nil {
		t.Fatal(err)
	}
	if kf.MachineHash != "mh-fixed" || kf.ExpiresAt != 999 {
		t.Fatalf("keyfile: %+v", kf)
	}
	// FetchCore 解包成功 + param_version 回填
	cp, ver, err := g.FetchCore(context.Background(), json.RawMessage(`{"band":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if cp.Concat.TargetLength != 1200 || ver != 5 {
		t.Fatalf("FetchCore: %+v ver=%d", cp, ver)
	}
	back, _ := LoadKeyFile(dir)
	if back.ParamVersion != 5 {
		t.Fatalf("param_version 应回填 5: %d", back.ParamVersion)
	}
	// Check 通过
	if err := g.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// 服务端重签 param_key(换 key 打包) → 本地旧 key 解包失败 → 自愈:清 cardkey.json + ErrReactivate
func TestGuardKeyMismatchSelfHeal(t *testing.T) {
	dir := t.TempDir()
	serverKey := []byte("0123456789abcdef0123456789abcdef")
	newKey := []byte("99999999999999999999999999999999")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		json.NewDecoder(r.Body).Decode(&env)
		a := env["auth"].(map[string]any)
		if env["action"] == "activate" {
			json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "param_key": base64.StdEncoding.EncodeToString(serverKey), "expires_at": 999})
			return
		}
		// verify-task 用"重签后"的新 key 打包 → 本地旧 key 解不开
		pack := packForTest(t, newKey, map[string]any{}, ParamAAD(a["card_key"].(string), a["nonce"].(string), 6))
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "param_pack": pack, "param_version": 6})
	}))
	defer srv.Close()

	g := &Guard{
		ExeDir:        dir,
		Client:        &Client{BaseURL: srv.URL, Project: "fengshen", Sleep: func(time.Duration) {}},
		MachineIDFunc: func() (string, bool, error) { return "mh", false, nil },
	}
	if _, err := g.Activate(context.Background(), "AAAA-BBBB-CCCC-DDDD"); err != nil {
		t.Fatal(err)
	}
	_, _, err := g.FetchCore(context.Background(), nil)
	if !errors.Is(err, ErrReactivate) {
		t.Fatalf("密钥失配应 ErrReactivate: %v", err)
	}
	if _, err := LoadKeyFile(dir); !errors.Is(err, ErrNotActivated) {
		t.Fatalf("自愈应清 cardkey.json: %v", err)
	}
}
