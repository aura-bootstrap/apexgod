package cardkey

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const testDevelopmentKey = "3FvuHMfyKWwFeoukeOK3ra2EeRVeQoIXn2jEC9ZLvgk="

func TestLocalLicenseActivateValidateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	license, err := ActivateLocalLicense(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("ActivateLocalLicense: %v", err)
	}
	identity, err := LoadDeviceIdentity(dir)
	if err != nil {
		t.Fatalf("device identity should exist after activation: %v", err)
	}
	if license.DeviceID != identity.DeviceID {
		t.Fatalf("license device_id=%q want %q", license.DeviceID, identity.DeviceID)
	}
	if license.KeyFingerprint != DevelopmentKeyFingerprint(testDevelopmentKey) {
		t.Fatalf("license fingerprint mismatch")
	}
	if license.ActivatedAt <= 0 {
		t.Fatalf("activated_at should be set: %d", license.ActivatedAt)
	}
	got, err := ValidateLocalLicense(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("ValidateLocalLicense: %v", err)
	}
	if got.DeviceID != license.DeviceID || got.ActivatedAt != license.ActivatedAt {
		t.Fatalf("validated license differs: %+v vs %+v", got, license)
	}
}

func TestLocalLicenseActivateIdempotentPreservesActivatedAt(t *testing.T) {
	dir := t.TempDir()
	first, err := ActivateLocalLicense(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("first activate: %v", err)
	}
	second, err := ActivateLocalLicense(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("second activate: %v", err)
	}
	if second.ActivatedAt != first.ActivatedAt {
		t.Fatalf("re-activation should preserve activated_at: %d vs %d", second.ActivatedAt, first.ActivatedAt)
	}
}

func TestLocalLicenseEmptyKeyRejected(t *testing.T) {
	dir := t.TempDir()
	if _, err := ActivateLocalLicense(dir, "  "); !errors.Is(err, ErrLocalAuthNoKey) {
		t.Fatalf("activate with empty key want ErrLocalAuthNoKey got %v", err)
	}
	if _, err := ValidateLocalLicense(dir, ""); !errors.Is(err, ErrLocalAuthNoKey) {
		t.Fatalf("validate with empty key want ErrLocalAuthNoKey got %v", err)
	}
	if _, err := os.Stat(LocalLicensePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("empty-key activation must not write a license file: %v", err)
	}
}

func TestLocalLicenseValidateBeforeActivateIsNotActivated(t *testing.T) {
	dir := t.TempDir()
	if _, err := ValidateLocalLicense(dir, testDevelopmentKey); !errors.Is(err, ErrLocalAuthNotActivated) {
		t.Fatalf("validate before activate want ErrLocalAuthNotActivated got %v", err)
	}
}

func TestLocalLicenseWrongKeyMismatch(t *testing.T) {
	dir := t.TempDir()
	if _, err := ActivateLocalLicense(dir, testDevelopmentKey); err != nil {
		t.Fatalf("activate: %v", err)
	}
	_, err := ValidateLocalLicense(dir, "a-different-development-key")
	if !errors.Is(err, ErrLocalAuthKeyMismatch) {
		t.Fatalf("validate with wrong key want ErrLocalAuthKeyMismatch got %v", err)
	}
	// 换钥重新激活应就地重绑并通过校验。
	if _, err := ActivateLocalLicense(dir, "a-different-development-key"); err != nil {
		t.Fatalf("re-activate with new key: %v", err)
	}
	if _, err := ValidateLocalLicense(dir, "a-different-development-key"); err != nil {
		t.Fatalf("validate after re-activate: %v", err)
	}
}

func TestLocalLicenseDeviceMismatchOnCopy(t *testing.T) {
	src := t.TempDir()
	if _, err := ActivateLocalLicense(src, testDevelopmentKey); err != nil {
		t.Fatalf("activate src: %v", err)
	}
	dst := t.TempDir()
	// dst 有自己的设备身份;把 src 的 license.json 拷过去应因 device_id 不匹配而失效。
	if _, err := LoadOrCreateDeviceIdentity(dst); err != nil {
		t.Fatalf("dst identity: %v", err)
	}
	data, err := os.ReadFile(LocalLicensePath(src))
	if err != nil {
		t.Fatalf("read src license: %v", err)
	}
	if err := os.WriteFile(LocalLicensePath(dst), data, 0o600); err != nil {
		t.Fatalf("write dst license: %v", err)
	}
	if _, err := ValidateLocalLicense(dst, testDevelopmentKey); !errors.Is(err, ErrLocalAuthDeviceMismatch) {
		t.Fatalf("copied license want ErrLocalAuthDeviceMismatch got %v", err)
	}
}

func TestLocalLicenseClearThenNotActivated(t *testing.T) {
	dir := t.TempDir()
	if _, err := ActivateLocalLicense(dir, testDevelopmentKey); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if err := ClearLocalLicense(dir); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, err := ValidateLocalLicense(dir, testDevelopmentKey); !errors.Is(err, ErrLocalAuthNotActivated) {
		t.Fatalf("validate after clear want ErrLocalAuthNotActivated got %v", err)
	}
	// 幂等:再清一次不报错。
	if err := ClearLocalLicense(dir); err != nil {
		t.Fatalf("clear again: %v", err)
	}
	// 清除本地授权不得动稳定设备身份。
	if _, err := LoadDeviceIdentity(dir); err != nil {
		t.Fatalf("device identity must survive clear: %v", err)
	}
}

func TestLocalLicenseCorruptFileIsCredentialInvalid(t *testing.T) {
	dir := t.TempDir()
	if _, err := ActivateLocalLicense(dir, testDevelopmentKey); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if err := os.WriteFile(LocalLicensePath(dir), []byte("{ not json"), 0o600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if _, err := LoadLocalLicense(dir); !errors.Is(err, ErrCredentialInvalid) {
		t.Fatalf("corrupt license want ErrCredentialInvalid got %v", err)
	}
}

func TestDevelopmentKeyFingerprintStableAndDistinct(t *testing.T) {
	a := DevelopmentKeyFingerprint(testDevelopmentKey)
	if a != DevelopmentKeyFingerprint("  "+testDevelopmentKey+"  ") {
		t.Fatal("fingerprint should ignore surrounding whitespace")
	}
	if len(a) != 64 {
		t.Fatalf("fingerprint should be sha256 hex (64 chars) got %d", len(a))
	}
	if a == DevelopmentKeyFingerprint("another-key") {
		t.Fatal("distinct keys must yield distinct fingerprints")
	}
	if a == testDevelopmentKey {
		t.Fatal("fingerprint must not equal the key itself")
	}
}

func TestLocalLicensePathInDataRoot(t *testing.T) {
	dir := t.TempDir()
	if got := LocalLicensePath(dir); got != filepath.Join(dir, "license.json") {
		t.Fatalf("license path=%q", got)
	}
}
