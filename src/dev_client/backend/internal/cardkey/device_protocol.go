package cardkey

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
)

const (
	deviceTranscriptDomain = "fengshen-device-v1"
	deviceMigrateDomain    = "fengshen-device-migrate-v1"
)

func appendTranscriptField(dst []byte, value string) []byte {
	dst = strconv.AppendInt(dst, int64(len(value)), 10)
	dst = append(dst, ':')
	return append(dst, value...)
}

// HardwareSetDigest returns uppercase SHA-256 hex over sorted unique fingerprints.
// Its input is repeated UTF-8 netstring(type), netstring(hash).
func HardwareSetDigest(fingerprints []HardwareFingerprint) string {
	var encoded []byte
	for _, fp := range NormalizeHardwareFingerprints(fingerprints) {
		encoded = appendTranscriptField(encoded, fp.Type)
		encoded = appendTranscriptField(encoded, fp.Hash)
	}
	sum := sha256.Sum256(encoded)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func encodeProtocol(fields ...string) []byte {
	var out []byte
	for _, field := range fields {
		out = appendTranscriptField(out, field)
	}
	return out
}

func protocolFields(domain, action, cardKey, machineHash, deviceID string, fingerprints []HardwareFingerprint, ts int64, nonce string) []string {
	return []string{domain, action, cardKey, machineHash, deviceID, HardwareSetDigest(fingerprints), strconv.FormatInt(ts, 10), nonce}
}

// DeviceTranscript is the exact Ed25519 message: ordered UTF-8 netstrings. Only
// verify-task appends uppercase SHA-256 hex of the exact task_info bytes.
func DeviceTranscript(action, cardKey, machineHash, deviceID string, fingerprints []HardwareFingerprint, ts int64, nonce string, taskInfo []byte) []byte {
	fields := protocolFields(deviceTranscriptDomain, action, cardKey, machineHash, deviceID, fingerprints, ts, nonce)
	if action == "verify-task" {
		sum := sha256.Sum256(taskInfo)
		fields = append(fields, strings.ToUpper(hex.EncodeToString(sum[:])))
	}
	return encodeProtocol(fields...)
}

// MigrationProof is uppercase hex HMAC-SHA256 keyed by param_key. It binds the
// migration domain, fixed action, common fields, and canonical base64 public key.
func MigrationProof(paramKey []byte, action, cardKey, machineHash, deviceID, publicKeyB64 string, fingerprints []HardwareFingerprint, ts int64, nonce string, _ []byte) string {
	fields := protocolFields(deviceMigrateDomain, action, cardKey, machineHash, deviceID, fingerprints, ts, nonce)
	fields = append(fields, publicKeyB64)
	mac := hmac.New(sha256.New, paramKey)
	_, _ = mac.Write(encodeProtocol(fields...))
	return strings.ToUpper(hex.EncodeToString(mac.Sum(nil)))
}

func signDevice(identity *DeviceIdentity, action, cardKey, machineHash string, fingerprints []HardwareFingerprint, ts int64, nonce string, taskInfo []byte) (string, error) {
	_, privateKey, err := identity.keys()
	if err != nil {
		return "", err
	}
	signature := ed25519.Sign(privateKey, DeviceTranscript(action, cardKey, machineHash, identity.DeviceID, fingerprints, ts, nonce, taskInfo))
	return base64.StdEncoding.EncodeToString(signature), nil
}
