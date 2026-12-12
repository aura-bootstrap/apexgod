package cardkey

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/user/config"
)

// ---- 机器码 ----

func fakeIfaces(list []net.Interface) func() ([]net.Interface, error) {
	return func() ([]net.Interface, error) { return list, nil }
}

func iface(name, mac string, flags net.Flags) net.Interface {
	hw, _ := net.ParseMAC(mac)
	return net.Interface{Name: name, HardwareAddr: hw, Flags: flags | net.FlagUp}
}

func testHardware() ([]HardwareFingerprint, error) {
	return []HardwareFingerprint{{Type: HardwareSMBIOSUUID, Hash: strings.Repeat("A", 64)}}, nil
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

// ---- cardkey.json 读写(v2 整体 DPAPI) ----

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
	// v2 落盘:整体 DPAPI blob——文件里看不到任何明文字段(授权码/机器码/param_key 全无)
	raw, _ := os.ReadFile(KeyPath(dir))
	sraw := string(raw)
	if !strings.Contains(sraw, `"v": 2`) || !strings.Contains(sraw, `"blob"`) {
		t.Fatalf("应为 v2 外壳: %s", sraw)
	}
	for _, leak := range []string{string(pk), "AAAA-BBBB-CCCC-DDDD", "mh123", "param_key_dpapi", "card_key"} {
		if strings.Contains(sraw, leak) {
			t.Fatalf("v2 落盘不应含明文 %q: %s", leak, sraw)
		}
	}
	back, err := LoadKeyFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if back.CardKey != "AAAA-BBBB-CCCC-DDDD" || back.MachineHash != "mh123" || back.ParamVersion != 7 {
		t.Fatalf("v2 读回字段错: %+v", back)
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

// v1 旧文件(字段平铺)兼容读取 + 原地迁移重写为 v2
func TestKeyFileV1Migration(t *testing.T) {
	dir := t.TempDir()
	pk := []byte("0123456789abcdef0123456789abcdef")
	kf, err := NewKeyFile("AAAA-BBBB-CCCC-DDDD", "mh123", pk, 100, 200, 7)
	if err != nil {
		t.Fatal(err)
	}
	// 手写 v1 形态(不经 SaveKeyFile)
	v1, _ := json.MarshalIndent(kf, "", "  ")
	if err := os.WriteFile(KeyPath(dir), v1, 0o600); err != nil {
		t.Fatal(err)
	}
	back, err := LoadKeyFile(dir)
	if err != nil {
		t.Fatalf("v1 应兼容读取: %v", err)
	}
	got, err := back.ParamKey()
	if err != nil || string(got) != string(pk) {
		t.Fatalf("v1 param_key 解出失败: %v", err)
	}
	// 迁移:落盘已变 v2
	raw, _ := os.ReadFile(KeyPath(dir))
	if !strings.Contains(string(raw), `"v": 2`) {
		t.Fatalf("v1 读取后应迁移重写为 v2: %s", raw)
	}
}

// ---- 信封与重试 ----

// captureServer 记录每次请求信封,按脚本应答。
func captureServer(t *testing.T, script func(attempt int, env map[string]any) (int, any)) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}}
	if err := c.Verify(context.Background(), "AAAA-BBBB-CCCC-DDDD", "mh"); err != nil {
		t.Fatal(err)
	}
	env := (*got)[0]
	if env["action"] != "verify" {
		t.Fatalf("信封头错: %v", env)
	}
	if _, has := env["project"]; has {
		t.Fatalf("去 project 后信封不应再含 project 字段: %v", env)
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
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(d time.Duration) { sleeps = append(sleeps, d) }}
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
	c2 := &Client{BaseURL: srv2.URL, HTTP: srv2.Client(), Sleep: func(time.Duration) {}}
	if err := c2.Verify(context.Background(), "k", "m"); err == nil {
		t.Fatal("持续 500 应报错")
	}

	// 终态业务错误(非可重试码)不重试
	srv3, got3 := captureServer(t, func(int, map[string]any) (int, any) {
		return 200, map[string]any{"ok": false, "code": "CARD_BANNED", "message": "已封禁"}
	})
	c3 := &Client{BaseURL: srv3.URL, HTTP: srv3.Client(), Sleep: func(time.Duration) {}}
	err := c3.Verify(context.Background(), "k", "m")
	var ce *CodedError
	if !errors.As(err, &ce) || ce.Code != "CARD_BANNED" {
		t.Fatalf("应返回 CodedError: %v", err)
	}
	if len(*got3) != 1 {
		t.Fatalf("业务错误不应重试: %d 次", len(*got3))
	}
}

type verifyTaskTimeoutTransport struct {
	t         *testing.T
	timeouts  int
	calls     int
	nonces    map[string]bool
	lastNonce string
}

func (tr *verifyTaskTimeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.calls++
	deadline, ok := req.Context().Deadline()
	if !ok {
		tr.t.Error("verify-task 请求缺少超时 deadline")
	} else if remaining := time.Until(deadline); remaining < 9*time.Second || remaining > 10*time.Second {
		tr.t.Errorf("verify-task 单次超时应为 10 秒，实际剩余 %v", remaining)
	}
	var env envelope
	if err := json.NewDecoder(req.Body).Decode(&env); err != nil {
		tr.t.Errorf("解码请求信封: %v", err)
	}
	if env.Action != "verify-task" {
		tr.t.Errorf("action = %q，应为 verify-task", env.Action)
	}
	if tr.nonces[env.Auth.Nonce] {
		tr.t.Errorf("第 %d 次请求复用了 nonce %q", tr.calls, env.Auth.Nonce)
	}
	tr.nonces[env.Auth.Nonce] = true
	tr.lastNonce = env.Auth.Nonce
	if tr.calls <= tr.timeouts {
		return nil, context.DeadlineExceeded
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(
			`{"ok":true,"param_pack":{"v":3,"iv":"x","ct":"y","tag":"z"},"param_version":1}`)),
		Request: req,
	}, nil
}

func TestVerifyTaskTimeoutRetries(t *testing.T) {
	t.Run("第100次重试成功", func(t *testing.T) {
		transport := &verifyTaskTimeoutTransport{t: t, timeouts: 100, nonces: map[string]bool{}}
		var sleeps []time.Duration
		client := &Client{
			BaseURL: "https://verify-task.test",
			HTTP:    &http.Client{Transport: transport},
			Sleep:   func(d time.Duration) { sleeps = append(sleeps, d) },
		}
		pack, nonce, version, err := client.FetchParams(context.Background(), "k", "m", json.RawMessage(`{"band":true}`))
		if err != nil {
			t.Fatal(err)
		}
		if pack == nil || version != 1 {
			t.Fatalf("成功响应解析错误: pack=%+v version=%d", pack, version)
		}
		if transport.calls != 101 || len(transport.nonces) != 101 {
			t.Fatalf("初次请求加 100 次重试应共 101 次，且 nonce 全唯一: calls=%d nonces=%d", transport.calls, len(transport.nonces))
		}
		if nonce != transport.lastNonce {
			t.Fatalf("AAD 应使用成功请求的 nonce: got=%q want=%q", nonce, transport.lastNonce)
		}
		if len(sleeps) != 0 {
			t.Fatalf("超时重试不应叠加普通退避: %v", sleeps)
		}
	})

	t.Run("重试100次后仍超时则失败", func(t *testing.T) {
		transport := &verifyTaskTimeoutTransport{t: t, timeouts: 101, nonces: map[string]bool{}}
		client := &Client{
			BaseURL: "https://verify-task.test",
			HTTP:    &http.Client{Transport: transport},
			Sleep:   func(time.Duration) { t.Error("超时重试不应调用普通退避") },
		}
		_, _, _, err := client.FetchParams(context.Background(), "k", "m", nil)
		if err == nil || !strings.Contains(err.Error(), "授权参数下发请求重试 100 次后仍超时") {
			t.Fatalf("重试耗尽应返回明确超时错误: %v", err)
		}
		if transport.calls != 101 || len(transport.nonces) != 101 {
			t.Fatalf("失败后不得进行第 101 次重试: calls=%d nonces=%d", transport.calls, len(transport.nonces))
		}
	})
}

func TestVerifyTaskNonTimeoutRetryLimitUnchanged(t *testing.T) {
	srv, got := captureServer(t, func(int, map[string]any) (int, any) {
		return http.StatusInternalServerError, map[string]any{"ok": false}
	})
	var sleeps []time.Duration
	client := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(d time.Duration) { sleeps = append(sleeps, d) }}
	_, _, _, err := client.FetchParams(context.Background(), "k", "m", nil)
	if err == nil || !strings.Contains(err.Error(), "重试 3 次后仍失败") {
		t.Fatalf("非超时错误应沿用三次重试后失败: %v", err)
	}
	if len(*got) != 4 {
		t.Fatalf("非超时错误应共尝试 4 次: %d", len(*got))
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if !reflect.DeepEqual(sleeps, want) {
		t.Fatalf("非超时错误退避应为 1s/2s/4s: %v", sleeps)
	}
}

func TestDeviceMigrationConflictRetried(t *testing.T) {
	// 并发版本授权同卡 verify 撞 CAS:首次瞬态冲突,退避后恢复 → 2 次尝试,退避 1s。
	srv, got := captureServer(t, func(attempt int, _ map[string]any) (int, any) {
		if attempt < 2 {
			return 200, map[string]any{"ok": false, "code": "DEVICE_MIGRATION_CONFLICT", "message": "授权状态已被并发变更,请重试"}
		}
		return 200, map[string]any{"ok": true}
	})
	var sleeps []time.Duration
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(d time.Duration) { sleeps = append(sleeps, d) }}
	if err := c.Verify(context.Background(), "k", "m"); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 2 {
		t.Fatalf("瞬态冲突应重试至成功: %d 次", len(*got))
	}
	if !reflect.DeepEqual(sleeps, []time.Duration{time.Second}) {
		t.Fatalf("首次冲突后退避 1s: %v", sleeps)
	}

	// 永久性迁移冲突重试耗尽仍报错(不静默吞掉)。
	srv2, got2 := captureServer(t, func(int, map[string]any) (int, any) {
		return 200, map[string]any{"ok": false, "code": "DEVICE_MIGRATION_CONFLICT", "message": "该授权码已绑定其他设备身份"}
	})
	c2 := &Client{BaseURL: srv2.URL, HTTP: srv2.Client(), Sleep: func(time.Duration) {}}
	err := c2.Verify(context.Background(), "k", "m")
	var ce *CodedError
	if !errors.As(err, &ce) || ce.Code != "DEVICE_MIGRATION_CONFLICT" {
		t.Fatalf("重试耗尽应返回 CodedError: %v", err)
	}
	if len(*got2) != 4 {
		t.Fatalf("应尝试 4 次后放弃: %d", len(*got2))
	}
}

func TestErrorHintCoverage(t *testing.T) {
	codes := []string{
		"CARD_NOT_FOUND", "CARD_BANNED", "CARD_BOUND_OTHER", "CARD_EXPIRED",
		"REPLAY", "TS_SKEW", "RATE_LIMITED", "TASK_INFO_INVALID",
		"UNAUTHORIZED", "SERVER_BUSY", "NO_PARAMS", "BAD_REQUEST",
	}
	for _, code := range codes {
		h := Hint(&CodedError{Code: code, Message: "raw"})
		text, _ := hintParts(&CodedError{Code: code, Message: "raw"})
		if text == "" || text == "raw" || strings.Contains(text, code) {
			t.Fatalf("%s 缺中文提示: %q", code, text)
		}
		if !strings.HasSuffix(h, " ["+code+"]") {
			t.Fatalf("%s 提示未附错误码: %q", code, h)
		}
	}
	// 未知码回退原始 message,但仍须带码(未知码恰恰最需要定位)
	if h := Hint(&CodedError{Code: "WEIRD", Message: "服务端原话"}); h != "服务端原话 [WEIRD]" {
		t.Fatalf("未知码应回退 message 并带码: %q", h)
	}
	// 网络错误兜底提示
	if h := Hint(errors.New("dial tcp")); !strings.Contains(h, "网络") ||
		!strings.HasSuffix(h, " ["+codeLocalNetwork+"]") {
		t.Fatalf("网络错误提示: %q", h)
	}
}

// 一机一码/设备身份类失败走本地 sentinel,不带服务端码。这些恰恰是最难远程
// 定位的一类(用户只会截图"请联系发行方"),必须各自有可区分的伪码。
func TestLocalErrorHintCarriesCode(t *testing.T) {
	cases := map[error]string{
		ErrNotActivated:      codeLocalNotActivated,
		ErrCredentialInvalid: codeLocalCredentialBroken,
		ErrDeviceIdentity:    codeLocalDeviceIdentity,
		ErrMachineChanged:    codeLocalMachineChanged,
		ErrReactivate:        codeLocalReactivate,
		errNoServer:          codeLocalNoServer,
	}
	seen := map[string]bool{}
	for err, want := range cases {
		h := Hint(err)
		if !strings.HasSuffix(h, " ["+want+"]") {
			t.Fatalf("%v 提示未附 %s: %q", err, want, h)
		}
		if seen[want] {
			t.Fatalf("伪码 %s 重复,无法区分校验环节", want)
		}
		seen[want] = true
		// 包一层仍须命中(实际调用链常经 fmt.Errorf("%w") 包装)
		if w := Hint(fmt.Errorf("外层: %w", err)); !strings.HasSuffix(w, " ["+want+"]") {
			t.Fatalf("包装后丢码: %q", w)
		}
	}
}

// ---- unpack / Zeroize ----

func coreForTest(t *testing.T, mutate func(map[string]any)) map[string]any {
	t.Helper()
	raw, err := json.Marshal(config.DefaultCoreProfile())
	if err != nil {
		t.Fatal(err)
	}
	var core map[string]any
	if err := json.Unmarshal(raw, &core); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(core)
	}
	return core
}

func packForTest(t *testing.T, key []byte, obj any, aad string) *ParamPack {
	t.Helper()
	pt, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return packRawForTest(t, key, pt, aad)
}

func packRawForTest(t *testing.T, key, pt []byte, aad string) *ParamPack {
	t.Helper()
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

func TestUnpackCoreProfileServerHighlightWire(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	aad := ParamAAD("AAAA-BBBB-CCCC-DDDD", "nonce-highlight-wire", 69)
	unpack := func(payload any) (*config.CoreProfile, error) {
		return UnpackCoreProfile(key, packForTest(t, key, payload, aad), "AAAA-BBBB-CCCC-DDDD", "nonce-highlight-wire", 69)
	}

	server := coreForTest(t, func(core map[string]any) {
		highlight := core["highlight"].(map[string]any)
		delete(highlight, "local")
		highlight["analysis_chain"] = "audio_text_stream_v1"
		highlight["audio_feature_schema"] = "audio_features_v1"
		highlight["media"] = map[string]any{"subtitle_enabled": false, "scene_threshold": 0.42}
		highlight["export"] = map[string]any{"schema": 1, "export_duration_seconds": map[string]any{"min": 3, "max": 60, "default": 60}}
	})
	decoded, err := unpack(server)
	if err != nil {
		t.Fatalf("服务器高光公开协议字段与 media 应兼容: %v", err)
	}
	if decoded.Highlight.AnalysisChain != "audio_text_stream_v1" || decoded.Highlight.AudioFeatureSchema != "audio_features_v1" {
		t.Fatalf("公开协议身份字段丢失: %+v", decoded.Highlight)
	}
	wantMedia := config.HighlightMediaCfg{SubtitleEnabled: false, SceneThreshold: 0.42}
	if decoded.Highlight.Media != wantMedia {
		t.Fatalf("服务器 media 未原样解包: %+v", decoded.Highlight.Media)
	}
	if decoded.Highlight.Export == nil || decoded.Highlight.Export.Schema != 1 {
		t.Fatalf("服务器导出策略版本未保留: %+v", decoded.Highlight.Export)
	}

	// v69 之前没有 media，旧 local 也不再是服务器必填域；仅缺省 media 时补默认值。
	legacy := coreForTest(t, func(core map[string]any) {
		highlight := core["highlight"].(map[string]any)
		delete(highlight, "local")
		delete(highlight, "media")
		highlight["analysis_chain"] = "audio_text_stream_v1"
		highlight["audio_feature_schema"] = "audio_features_v1"
	})
	decoded, err = unpack(legacy)
	if err != nil || decoded.Highlight.Media != config.DefaultHighlightMedia() {
		t.Fatalf("旧服务器配置缺省 media 应使用默认值: %+v err=%v", decoded.Highlight.Media, err)
	}

	forward := coreForTest(t, func(core map[string]any) {
		core["future_domain"] = map[string]any{"unknown": true}
		core["master"].(map[string]any)["future_master_field"] = "ignored"
		core["highlight"].(map[string]any)["future_server_field"] = true
	})
	if _, err := unpack(forward); err != nil {
		t.Fatalf("服务器新增顶层域与嵌套字段应递归忽略: %v", err)
	}

	for name, mutate := range map[string]func(map[string]any){
		"显式 null media": func(core map[string]any) {
			core["highlight"].(map[string]any)["media"] = nil
		},
		"非法链身份类型": func(core map[string]any) {
			core["highlight"].(map[string]any)["analysis_chain"] = true
		},
		"非法音频 schema 类型": func(core map[string]any) {
			core["highlight"].(map[string]any)["audio_feature_schema"] = 1
		},
		"非法导出策略版本类型": func(core map[string]any) {
			core["highlight"].(map[string]any)["export"] = map[string]any{"schema": "1", "export_duration_seconds": map[string]any{"min": 3, "max": 60, "default": 60}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			invalid := coreForTest(t, func(core map[string]any) {
				highlight := core["highlight"].(map[string]any)
				delete(highlight, "local")
				highlight["analysis_chain"] = "audio_text_stream_v1"
				highlight["audio_feature_schema"] = "audio_features_v1"
				mutate(core)
			})
			if _, err := unpack(invalid); err == nil {
				t.Fatal("严格校验不得因公开协议兼容而放宽")
			}
		})
	}
}

func TestUnpackAndZeroize(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	core := coreForTest(t, nil)
	aad := ParamAAD("AAAA-BBBB-CCCC-DDDD", "nonce-1", 3)
	pack := packForTest(t, key, core, aad)

	cp, err := UnpackCoreProfile(key, pack, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Master.Assembly.TargetDurationSec != 900 || cp.Master.Cropping.Mode != "full" {
		t.Fatalf("解包内容错: %+v", cp)
	}
	if cp.Dedup.TemporalProcessing.InterpolationProbability != 0.6 || cp.Dedup.TemporalProcessing.InterpolationMode != "linear" {
		t.Fatalf("参数包插值默认值错: %v/%q", cp.Dedup.TemporalProcessing.InterpolationProbability, cp.Dedup.TemporalProcessing.InterpolationMode)
	}
	explicit := coreForTest(t, func(core map[string]any) {
		temporalProcessing := core["dedup"].(map[string]any)["temporal_processing"].(map[string]any)
		temporalProcessing["interpolation_probability"] = 0
		temporalProcessing["interpolation_mode"] = "blend"
		master := core["master"].(map[string]any)
		master["bad_frame_avoidance"].(map[string]any)["avoid_bad_frames"] = false
		master["cropping"].(map[string]any)["window_duration_sec"].(map[string]any)["min"] = 0
	})
	explicitPack := packForTest(t, key, explicit, aad)
	explicitCP, err := UnpackCoreProfile(key, explicitPack, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if explicitCP.Dedup.TemporalProcessing.InterpolationProbability != 0 || explicitCP.Dedup.TemporalProcessing.InterpolationMode != "blend" ||
		explicitCP.Master.BadFrameAvoidance.AvoidBadFrames || explicitCP.Master.Cropping.WindowDurationSec.Min != 0 {
		t.Fatalf("显式 false/0/range 不应被兜底覆盖: %+v", explicitCP)
	}
	legacy := coreForTest(t, func(core map[string]any) {
		master := core["master"].(map[string]any)
		clip := map[string]any{}
		for _, key := range []string{"cropping", "bookends", "transition"} {
			clip[key] = master[key]
			delete(master, key)
		}
		for _, group := range []string{"shot_alignment", "bad_frame_avoidance"} {
			for key, value := range master[group].(map[string]any) {
				clip[key] = value
			}
			delete(master, group)
		}
		core["clip"] = clip
	})
	unknown := coreForTest(t, func(core map[string]any) { core["future_domain"] = map[string]any{"unknown": true} })
	if _, err := UnpackCoreProfile(key, packForTest(t, key, unknown, aad), "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3); err != nil {
		t.Fatalf("服务器新增配置域应忽略: %v", err)
	}
	missing := coreForTest(t, func(core map[string]any) { delete(core, "dedup") })
	for name, payload := range map[string]any{"旧 clip": legacy, "缺域": missing} {
		invalidPack := packForTest(t, key, payload, aad)
		if _, err := UnpackCoreProfile(key, invalidPack, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3); err == nil {
			t.Fatalf("%s参数包应拒绝，不得静默默认: %v", name, payload)
		}
	}
	for _, invalid := range []any{[]any{"not-object"}, nil} {
		invalidPack := packForTest(t, key, invalid, aad)
		if _, err := UnpackCoreProfile(key, invalidPack, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3); err == nil {
			t.Fatalf("非对象参数包内容应拒绝: %#v", invalid)
		}
	}
	multiplePack := packRawForTest(t, key, []byte(`{} {}`), aad)
	if _, err := UnpackCoreProfile(key, multiplePack, "AAAA-BBBB-CCCC-DDDD", "nonce-1", 3); err == nil {
		t.Fatal("对象后追加第二个 JSON 值应拒绝")
	}
	// AAD 不匹配(nonce/版本/授权码任一错)必失败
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
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		json.NewDecoder(r.Body).Decode(&env)
		a := env["auth"].(map[string]any)
		lastNonce, _ = a["nonce"].(string)
		switch env["action"] {
		case "activate":
			json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "param_key": base64.StdEncoding.EncodeToString(serverKey), "expires_at": 999})
		case "verify-task":
			core := coreForTest(t, func(core map[string]any) {
				core["master"].(map[string]any)["assembly"].(map[string]any)["target_duration_sec"] = 1200
			})
			pack := packForTest(t, serverKey, core, ParamAAD(a["card_key"].(string), lastNonce, 5))
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "param_pack": pack, "param_version": 5})
		default:
			json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer srv.Close()

	legacyMachineCalls := 0
	g := &Guard{
		ExeDir: dir,
		Client: &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}},
		MachineIDFunc: func() (string, bool, error) {
			legacyMachineCalls++
			return "", false, errors.New("新设备激活不应采集旧机器码")
		},
		HardwareFunc: testHardware,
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
	if kf.MachineHash != kf.DeviceID || len(kf.DeviceID) != 64 || kf.ExpiresAt != 999 || legacyMachineCalls != 0 {
		t.Fatalf("新卡应直接使用稳定 device_id 且不采旧机器码: %+v calls=%d", kf, legacyMachineCalls)
	}
	// FetchCore 解包成功 + param_version 回填
	cp, ver, err := g.FetchCore(context.Background(), json.RawMessage(`{"band":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if cp.Master.Assembly.TargetDurationSec != 1200 || ver != 5 {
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

// 服务端重签 param_key(换 key 打包) → 本地旧 key 解包失败，返回错误但保留全部本地凭据。
func TestGuardKeyMismatchPreservesCredentials(t *testing.T) {
	dir := t.TempDir()
	serverKey := []byte("0123456789abcdef0123456789abcdef")
	newKey := []byte("99999999999999999999999999999999")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		Client:        &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}},
		MachineIDFunc: func() (string, bool, error) { return "mh", false, nil },
		HardwareFunc:  testHardware,
	}
	if _, err := g.Activate(context.Background(), "AAAA-BBBB-CCCC-DDDD"); err != nil {
		t.Fatal(err)
	}
	_, _, err := g.FetchCore(context.Background(), nil)
	if !errors.Is(err, ErrReactivate) {
		t.Fatalf("密钥失配应 ErrReactivate: %v", err)
	}
	if _, err := LoadKeyFile(dir); err != nil {
		t.Fatalf("密钥失配不得删除 cardkey.json: %v", err)
	}
	if _, err := LoadDeviceIdentity(dir); err != nil {
		t.Fatalf("密钥失配不得删除 device_identity.json: %v", err)
	}
}

// ---- 同机幂等重激活(S1 协议客户端侧) ----

// wrapForTest 服务端 WrapParamKey 同式:b64(iv12 ‖ ct ‖ tag16),AAD=wrapAAD(cardKey, nonce)。
func wrapForTest(t *testing.T, oldKey, newKey []byte, aad string) string {
	t.Helper()
	iv := make([]byte, 12)
	for i := range iv {
		iv[i] = byte(i + 1)
	}
	blk, _ := aes.NewCipher(oldKey)
	g, _ := cipher.NewGCM(blk)
	sealed := g.Seal(nil, iv, newKey, []byte(aad))
	return base64.StdEncoding.EncodeToString(append(iv, sealed...))
}

// 同机重激活:客户端带 proof(绑本次 ts/nonce),服务端验后轮换 key 封装回传;
// 客户端解封落盘,后续 FetchCore 用新 key 解包。
func TestGuardReactivateWrapped(t *testing.T) {
	dir := t.TempDir()
	key1 := []byte("0123456789abcdef0123456789abcdef")
	key2 := []byte("99999999999999999999999999999999")
	const card = "AAAA-BBBB-CCCC-DDDD"
	machineHash := ""
	activations := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		json.NewDecoder(r.Body).Decode(&env)
		a := env["auth"].(map[string]any)
		ts := int64(a["ts"].(float64))
		nonce := a["nonce"].(string)
		switch env["action"] {
		case "activate":
			activations++
			if activations == 1 {
				machineHash = a["machine_hash"].(string)
				if machineHash == "" || machineHash != a["device_id"].(string) {
					t.Errorf("首激活机器码应为 device_id: %+v", a)
				}
				// 首激活:无 proof,明文回传 key1
				if a["proof"] != nil && a["proof"] != "" {
					t.Errorf("首激活不应带 proof")
				}
				json.NewEncoder(w).Encode(map[string]any{
					"ok": true, "param_key": base64.StdEncoding.EncodeToString(key1), "expires_at": 999})
				return
			}
			// 重激活:校验 proof(服务端用存储 key1 重算)
			want := reactivateProof(key1, card, machineHash, ts, nonce)
			if a["proof"] != want {
				json.NewEncoder(w).Encode(map[string]any{
					"ok": false, "code": "CARD_BOUND_OTHER", "message": "授权凭据校验失败"})
				return
			}
			// 轮换 key2,以旧 key1 封装回传(AAD 绑本次 nonce)
			json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "param_key": wrapForTest(t, key1, key2, wrapAAD(card, nonce)),
				"param_key_wrapped": true, "expires_at": 999})
		case "verify-task":
			// 用当前 key2 打包(验客户端确已轮换)
			core := coreForTest(t, func(core map[string]any) {
				core["master"].(map[string]any)["assembly"].(map[string]any)["target_duration_sec"] = 777
			})
			pack := packForTest(t, key2, core, ParamAAD(a["card_key"].(string), nonce, 9))
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "param_pack": pack, "param_version": 9})
		default:
			json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer srv.Close()

	g := &Guard{
		ExeDir:       dir,
		Client:       &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}},
		HardwareFunc: testHardware,
	}
	if _, err := g.Activate(context.Background(), card); err != nil {
		t.Fatal(err)
	}
	// 同机重激活:proof 通过 → 封装解封 → 落盘为 key2
	if _, err := g.Activate(context.Background(), card); err != nil {
		t.Fatalf("同机重激活应成功: %v", err)
	}
	kf, err := LoadKeyFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := kf.ParamKey()
	if err != nil || string(pk) != string(key2) {
		t.Fatalf("落盘应为轮换后 key2: %v", err)
	}
	// 新 key 解包 verify-task
	cp, ver, err := g.FetchCore(context.Background(), json.RawMessage(`{"band":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if cp.Master.Assembly.TargetDurationSec != 777 || ver != 9 {
		t.Fatalf("轮换后 FetchCore: %+v ver=%d", cp, ver)
	}
	// 篡改场景:proof 错(第三方无旧 key)→ CARD_BOUND_OTHER
	bad := reactivateProof([]byte("xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"), card, machineHash, 1, "n")
	if bad == reactivateProof(key1, card, machineHash, 1, "n") {
		t.Fatal("自检:错 key 的证明应不同")
	}
}

// Status 只读本地状态；硬件变化或采集失败只影响 Check，绝不擦除凭据。
func TestGuardStatusDoesNotCollectAndHardwareFailurePreservesCredentials(t *testing.T) {
	dir := t.TempDir()
	serverKey := []byte("0123456789abcdef0123456789abcdef")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "param_key": base64.StdEncoding.EncodeToString(serverKey), "expires_at": 999})
	}))
	defer srv.Close()
	calls := 0
	g := &Guard{
		ExeDir:        dir,
		Client:        &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}},
		MachineIDFunc: func() (string, bool, error) { return "mh-A", false, nil },
		HardwareFunc: func() ([]HardwareFingerprint, error) {
			calls++
			if calls == 1 {
				return testHardware()
			}
			return nil, ErrHardwareUnavailable
		},
	}
	if _, err := g.Activate(context.Background(), "AAAA-BBBB-CCCC-DDDD"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("激活应仅采集一次硬件: %d", calls)
	}
	if _, err := g.Status(); err != nil {
		t.Fatalf("Status 应只读成功: %v", err)
	}
	if calls != 1 {
		t.Fatalf("Status 不得采集硬件: %d", calls)
	}
	if err := g.Check(context.Background()); !errors.Is(err, ErrHardwareUnavailable) {
		t.Fatalf("Check 应返回硬件采集错误: %v", err)
	}
	if _, err := LoadKeyFile(dir); err != nil {
		t.Fatalf("采集失败不得删除 cardkey.json: %v", err)
	}
	if _, err := LoadDeviceIdentity(dir); err != nil {
		t.Fatalf("采集失败不得删除 device_identity.json: %v", err)
	}
}

// VMHint:虚拟化网卡特征命中;采集失败按 false
func TestVMHint(t *testing.T) {
	defer func(old func() ([]net.Interface, error)) { interfacesFunc = old }(interfacesFunc)
	interfacesFunc = fakeIfaces([]net.Interface{
		iface("VMware Virtual Ethernet Adapter", "00:50:56:11:22:33", 0),
		iface("Ethernet", "aa:bb:cc:dd:ee:ff", 0),
	})
	if !VMHint() {
		t.Fatal("vmware 网卡应命中 VMHint")
	}
	interfacesFunc = fakeIfaces([]net.Interface{iface("Ethernet", "aa:bb:cc:dd:ee:ff", 0)})
	if VMHint() {
		t.Fatal("纯物理网卡不应命中")
	}
	interfacesFunc = func() ([]net.Interface, error) { return nil, errors.New("down") }
	if VMHint() {
		t.Fatal("采集失败应 false(宁漏不误)")
	}
}

// ---- 授权码归一化(与服务端 NormalizeCardKey 同则;两端不一致=proof/AAD 全崩)----

func TestNormalizeCardKey(t *testing.T) {
	// 横杠/空格/大小写不敏感;易混字符 O→0、I/L→1;输出带横杠标准形
	for in, want := range map[string]string{
		"AAAABBBBCCCCDDDD":      "AAAA-BBBB-CCCC-DDDD",
		"aaaa-bbbb-cccc-dddd":   "AAAA-BBBB-CCCC-DDDD",
		"AAAA BBBB CCCC DDDD":   "AAAA-BBBB-CCCC-DDDD",
		" aaaa bbbB cccc dddd ": "AAAA-BBBB-CCCC-DDDD",
		"OOOO-OOOO-OOOO-OOOO":   "0000-0000-0000-0000", // 字母 O → 数字 0
		"oooo-iiii-llll-oooo":   "0000-1111-1111-0000", // 小写同样映射
		"AB0O-1I1L-CCCC-DDDD":   "AB00-1111-CCCC-DDDD", // 混合:0/O、1/I/L 同位
	} {
		got, err := NormalizeCardKey(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeCardKey(%q) = %q, %v;want %q", in, got, err, want)
		}
	}
	// 非法字符(U 不在 crockford 表)/长度不符/空串 一律拒
	for _, bad := range []string{"AAAA-BBBB-CCCC-DDDU", "AAAA-BBBB-CCCC-DDD!", "AAAA-BBBB-CCCC-DDD", "AAAA-BBBB-CCCC-DDDDD", ""} {
		if _, err := NormalizeCardKey(bad); err == nil {
			t.Fatalf("%q 应报非法", bad)
		}
	}
}

// sameCardKey 归一化比较:同一授权码的不同用户输入形态视为同授权码(走同机幂等重激活)
func TestSameCardKey(t *testing.T) {
	if !sameCardKey("AB00-1111-CCCC-DDDD", "ab0o-1i1l-cccc-dddd") {
		t.Fatal("易混字符形态应判同授权码")
	}
	if sameCardKey("AB00-1111-CCCC-DDDD", "AB00-1111-CCCC-DDDE") {
		t.Fatal("不同授权码应判异")
	}
}

// 激活全链:用户输入易混形态 → 信封/落盘/后续请求一律用归一化形(与服务端所算 proof/AAD 同串)
func TestGuardActivateNormalizesCardKey(t *testing.T) {
	dir := t.TempDir()
	const canonical = "AB00-1111-CCCC-DDDD"
	serverKey := []byte("0123456789abcdef0123456789abcdef")
	var seenCardKeys []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env map[string]any
		json.NewDecoder(r.Body).Decode(&env)
		a := env["auth"].(map[string]any)
		seenCardKeys = append(seenCardKeys, a["card_key"].(string))
		json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "param_key": base64.StdEncoding.EncodeToString(serverKey), "expires_at": 999})
	}))
	defer srv.Close()
	g := &Guard{
		ExeDir:        dir,
		Client:        &Client{BaseURL: srv.URL, HTTP: srv.Client(), Sleep: func(time.Duration) {}},
		MachineIDFunc: func() (string, bool, error) { return "mh", false, nil },
		HardwareFunc:  testHardware,
	}
	// 用户把 0 打成 O、1 打成 I/L,还带小写和空格——激活须照常,且以归一化形出信
	kf, err := g.Activate(context.Background(), "ab0O 1i1L cccc dddd")
	if err != nil {
		t.Fatal(err)
	}
	if kf.CardKey != canonical {
		t.Fatalf("落盘授权码应为归一化形 %q,实为 %q", canonical, kf.CardKey)
	}
	if len(seenCardKeys) != 1 || seenCardKeys[0] != canonical {
		t.Fatalf("信封授权码应为归一化形 %q,实为 %v", canonical, seenCardKeys)
	}
	// 同一授权码的另一输入形态再激活:判同授权码(携带 proof 路径),信封仍归一化
	if _, err := g.Activate(context.Background(), "AB00-1111-CCCC-DDDD"); err != nil {
		t.Fatal(err)
	}
	if len(seenCardKeys) != 2 || seenCardKeys[1] != canonical {
		t.Fatalf("重激活信封授权码应为归一化形: %v", seenCardKeys)
	}
	// 非法授权码本地即拒(不发请求)
	if _, err := g.Activate(context.Background(), "AAAA-BBBB-CCCC-DDDU"); err == nil {
		t.Fatal("非法授权码应本地拒")
	}
	if len(seenCardKeys) != 2 {
		t.Fatalf("非法授权码不应发出请求: %v", seenCardKeys)
	}
}

// 旧版 keyfile 存了原始输入形态(未归一化):LoadKeyFile 读取时原地纠正,
// 否则后续 proof/解包全部与服务端错位(只能管理端解绑)。
func TestLoadKeyFileNormalizesLegacy(t *testing.T) {
	dir := t.TempDir()
	pk := []byte("0123456789abcdef0123456789abcdef")
	kf, err := NewKeyFile("ab0o-1i1l-cccc-dddd", "mh", pk, 100, 200, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	back, err := LoadKeyFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if back.CardKey != "AB00-1111-CCCC-DDDD" {
		t.Fatalf("读取应归一化: %q", back.CardKey)
	}
}

// SaveKeyFile 原子写:覆盖已存在文件正常(Windows rename 不能覆盖,走删旧再换),
// 不留 .tmp 残留。
func TestSaveKeyFileAtomicOverwrite(t *testing.T) {
	dir := t.TempDir()
	pk := []byte("0123456789abcdef0123456789abcdef")
	kf, _ := NewKeyFile("AAAA-BBBB-CCCC-DDDD", "mh", pk, 100, 200, 1)
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatal(err)
	}
	kf.ParamVersion = 2
	if err := SaveKeyFile(dir, kf); err != nil {
		t.Fatalf("覆盖写应成功: %v", err)
	}
	back, err := LoadKeyFile(dir)
	if err != nil || back.ParamVersion != 2 {
		t.Fatalf("覆盖后读回: %v %+v", err, back)
	}
	if _, err := os.Stat(KeyPath(dir) + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("不应残留 .tmp")
	}
	// ClearKeyFile 顺带清 .tmp 残留(手工种一个)
	os.WriteFile(KeyPath(dir)+".tmp", []byte("残"), 0o600)
	if err := ClearKeyFile(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(KeyPath(dir) + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("ClearKeyFile 应清掉 .tmp")
	}
}

// checkServer 强制 https;NewGuard 固定使用线上地址。
func TestCheckServerHTTPS(t *testing.T) {
	t.Setenv(runtimeEnvironmentVariable, "prod")
	g := &Guard{Client: &Client{BaseURL: "http://invalid.example"}}
	if err := g.checkServer(); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("http 应拒: %v", err)
	}
	if gu := NewGuard(t.TempDir()); gu.Client.BaseURL != ServerURL {
		t.Fatalf("服务地址=%s, want %s", gu.Client.BaseURL, ServerURL)
	}
}

func TestRuntimeSelectsServer(t *testing.T) {
	for _, runtime := range []string{"", "prod"} {
		t.Setenv(runtimeEnvironmentVariable, runtime)
		t.Setenv(sandboxURLEnv, "http://127.0.0.1:19999")
		if gu := NewGuard(t.TempDir()); gu.Client.BaseURL != ServerURL {
			t.Fatalf("runtime=%q 服务地址=%s, want %s", runtime, gu.Client.BaseURL, ServerURL)
		}
	}
	t.Setenv(runtimeEnvironmentVariable, "test")
	t.Setenv(sandboxURLEnv, "")
	if gu := NewGuard(t.TempDir()); gu.Client.BaseURL != localServerURL {
		t.Fatalf("test 默认服务地址=%s, want %s", gu.Client.BaseURL, localServerURL)
	}
	t.Setenv(sandboxURLEnv, "http://127.0.0.1:19999")
	gu := NewGuard(t.TempDir())
	if gu.Client.BaseURL != "http://127.0.0.1:19999" {
		t.Fatalf("test 覆盖服务地址=%s", gu.Client.BaseURL)
	}
	if err := gu.checkServer(); err != nil {
		t.Fatalf("test 本地 http 应可用: %v", err)
	}
}
