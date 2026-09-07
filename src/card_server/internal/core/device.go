package core

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	deviceDomain        = "fengshen-device-v1"
	deviceMigrateDomain = "fengshen-device-migrate-v1"
)

var hardwareTypeAllowed = map[string]bool{
	"smbios_uuid":      true,
	"baseboard_serial": true,
	"disk_serial":      true,
}

// NormalizeHardwareFingerprints 校验硬件类型和 SHA256 摘要，统一为小写类型、
// 大写 hex，并按 type/hash 排序去重。每类最多 8 个，总数最多 24 个。
func NormalizeHardwareFingerprints(in []HardwareFingerprint) ([]HardwareFingerprint, error) {
	if len(in) == 0 {
		return nil, cerr(CodeHardwareUnavailable, "未采集到可用硬件指纹")
	}
	seen := make(map[string]bool, len(in))
	counts := make(map[string]int)
	out := make([]HardwareFingerprint, 0, len(in))
	for _, fp := range in {
		t := strings.ToLower(strings.TrimSpace(fp.Type))
		if !hardwareTypeAllowed[t] {
			return nil, cerr(CodeBadRequest, "硬件指纹类型非法: "+t)
		}
		h, err := normalizeHexSHA256(fp.Hash)
		if err != nil {
			return nil, cerr(CodeBadRequest, "硬件指纹 hash 非法")
		}
		key := t + "\x00" + h
		if seen[key] {
			continue
		}
		seen[key] = true
		counts[t]++
		if counts[t] > 8 {
			return nil, cerr(CodeBadRequest, "同类硬件指纹最多 8 个")
		}
		out = append(out, HardwareFingerprint{Type: t, Hash: h})
		if len(out) > 24 {
			return nil, cerr(CodeBadRequest, "硬件指纹总数最多 24 个")
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Hash < out[j].Hash
	})
	return out, nil
}

func normalizeHexSHA256(s string) (string, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != 64 {
		return "", fmt.Errorf("SHA256 hex 须为 64 字符")
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", err
	}
	return s, nil
}

// HardwareFingerprintDigest 返回规范硬件集合的确定性 SHA256（大写 hex）。
// 摘要输入为逐项 netstring(type)、netstring(hash)，避免分隔符歧义。
func HardwareFingerprintDigest(fps []HardwareFingerprint) (string, error) {
	norm, err := NormalizeHardwareFingerprints(fps)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, fp := range norm {
		writeTranscriptField(h, fp.Type)
		writeTranscriptField(h, fp.Hash)
	}
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil))), nil
}

type transcriptWriter interface{ Write([]byte) (int, error) }

func writeTranscriptField(w transcriptWriter, value string) {
	_, _ = w.Write([]byte(strconv.Itoa(len(value))))
	_, _ = w.Write([]byte(":"))
	_, _ = w.Write([]byte(value))
}

func deviceTranscriptWithDomain(domain, action, cardKey, machineHash, deviceID string, fps []HardwareFingerprint, ts int64, nonce string, taskInfo []byte) ([]byte, error) {
	card, err := NormalizeCardKey(cardKey)
	if err != nil {
		return nil, err
	}
	machine, err := NormalizeMachineHash(machineHash)
	if err != nil {
		return nil, err
	}
	id, err := normalizeHexSHA256(deviceID)
	if err != nil {
		return nil, err
	}
	digest, err := HardwareFingerprintDigest(fps)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	for _, field := range []string{domain, action, card, machine, id, digest, strconv.FormatInt(ts, 10), nonce} {
		writeTranscriptField(&b, field)
	}
	if action == "verify-task" {
		h := sha256.Sum256(taskInfo)
		writeTranscriptField(&b, strings.ToUpper(hex.EncodeToString(h[:])))
	}
	return []byte(b.String()), nil
}

// DeviceTranscript 构造 Ed25519 签名原文。所有字段按固定顺序以 UTF-8 netstring
// 编码；verify-task 最后额外加入原始 task_info 字节的 SHA256 大写 hex。
func DeviceTranscript(action, cardKey, machineHash, deviceID string, fps []HardwareFingerprint, ts int64, nonce string, taskInfo []byte) ([]byte, error) {
	return deviceTranscriptWithDomain(deviceDomain, action, cardKey, machineHash, deviceID, fps, ts, nonce, taskInfo)
}

// DeviceMigrationTranscript 构造 param_key HMAC 原文。它直接使用独立迁移域，并在
// 同一组规范字段后额外绑定新 Ed25519 公钥的标准 base64 文本。
func DeviceMigrationTranscript(cardKey, machineHash, deviceID string, fps []HardwareFingerprint, ts int64, nonce, publicKey string) ([]byte, error) {
	pub, err := parseDevicePublicKey(publicKey)
	if err != nil {
		return nil, err
	}
	base, err := deviceTranscriptWithDomain(deviceMigrateDomain, "migrate-device", cardKey, machineHash, deviceID, fps, ts, nonce, nil)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	_, _ = b.Write(base)
	writeTranscriptField(&b, b64(pub))
	return []byte(b.String()), nil
}

// DeviceIDForPublicKey 返回 raw Ed25519 public key 的 SHA256 大写 hex64。
func DeviceIDForPublicKey(publicKey []byte) string {
	h := sha256.Sum256(publicKey)
	return strings.ToUpper(hex.EncodeToString(h[:]))
}

// DeviceMigrationProof 返回迁移用 hex HMAC-SHA256，供客户端实现与测试复用。
func DeviceMigrationProof(paramKey []byte, transcript []byte) string {
	mac := hmac.New(sha256.New, paramKey)
	_, _ = mac.Write(transcript)
	return strings.ToUpper(hex.EncodeToString(mac.Sum(nil)))
}

func parseDevicePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, cerr(CodeDeviceProofInvalid, "设备公钥非法")
	}
	return ed25519.PublicKey(raw), nil
}

func verifyDeviceProof(a Auth, action string, taskInfo []byte, storedPublicKey string, requirePublicKey bool) ([]HardwareFingerprint, error) {
	if a.DeviceVersion != 1 || a.DeviceID == "" || a.DeviceSignature == "" {
		return nil, cerr(CodeDeviceProofRequired, "该操作需要设备身份签名")
	}
	fps, err := NormalizeHardwareFingerprints(a.HardwareFingerprints)
	if err != nil {
		return nil, err
	}
	publicKey := storedPublicKey
	if requirePublicKey {
		if a.DevicePublicKey == "" {
			return nil, cerr(CodeDeviceProofRequired, "首次绑定需要设备公钥")
		}
		publicKey = a.DevicePublicKey
	} else if a.DevicePublicKey != "" && a.DevicePublicKey != storedPublicKey {
		return nil, cerr(CodeDeviceProofInvalid, "设备公钥与已绑定公钥不符")
	}
	pub, err := parseDevicePublicKey(publicKey)
	if err != nil {
		return nil, err
	}
	id, err := normalizeHexSHA256(a.DeviceID)
	if err != nil || id != DeviceIDForPublicKey(pub) {
		return nil, cerr(CodeDeviceProofInvalid, "device_id 与设备公钥不匹配")
	}
	transcript, err := DeviceTranscript(action, a.CardKey, a.MachineHash, id, fps, a.TS, a.Nonce, taskInfo)
	if err != nil {
		return nil, cerr(CodeDeviceProofInvalid, "设备签名原文非法")
	}
	sig, err := base64.StdEncoding.DecodeString(a.DeviceSignature)
	if err != nil || !ed25519.Verify(pub, transcript, sig) {
		return nil, cerr(CodeDeviceProofInvalid, "设备签名校验失败")
	}
	return fps, nil
}

func hardwareIntersects(old, current []HardwareFingerprint) bool {
	seen := make(map[string]bool, len(old))
	for _, fp := range old {
		seen[fp.Type+"\x00"+fp.Hash] = true
	}
	for _, fp := range current {
		if seen[fp.Type+"\x00"+fp.Hash] {
			return true
		}
	}
	return false
}
