package cardkey

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"unicode"
)

const hardwareHashDomain = "fengshen-hw-v1"

const (
	HardwareSMBIOSUUID      = "smbios_uuid"
	HardwareBaseboardSerial = "baseboard_serial"
	HardwareDiskSerial      = "disk_serial"
)

var validHardwareTypes = map[string]bool{
	HardwareSMBIOSUUID: true, HardwareBaseboardSerial: true,
	HardwareDiskSerial: true,
}

// HardwareFingerprint is a privacy-preserving stable hardware observation.
type HardwareFingerprint struct {
	Type string `json:"type"`
	Hash string `json:"hash"`
}

// ErrHardwareUnavailable means no qualified native hardware source was available.
var ErrHardwareUnavailable = &CodedError{Code: "HARDWARE_UNAVAILABLE", Message: "未采集到可用硬件标识"}

var hardwarePlaceholders = map[string]bool{
	"UNKNOWN": true, "NONE": true, "N/A": true, "NA": true,
	"DEFAULT STRING": true, "TO BE FILLED BY O.E.M.": true,
	"TO BE FILLED BY OEM": true, "NOT SPECIFIED": true,
	"SYSTEM SERIAL NUMBER": true, "INVALID": true,
}

// normalizeHardwareValue normalizes firmware strings without changing meaningful punctuation.
func normalizeHardwareValue(v string) string {
	v = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, v))
	v = strings.Join(strings.Fields(v), " ")
	return strings.ToUpper(v)
}

func qualifiedHardwareValue(v string) (string, bool) {
	v = normalizeHardwareValue(v)
	if v == "" || hardwarePlaceholders[v] {
		return "", false
	}
	compact := strings.NewReplacer("-", "", ":", "", " ", "", ".", "").Replace(v)
	if compact == "" {
		return "", false
	}
	allZero, allF := true, true
	for _, r := range compact {
		if r != '0' {
			allZero = false
		}
		if r != 'F' {
			allF = false
		}
	}
	return v, !allZero && !allF
}

func fingerprintHardware(kind, value string) (HardwareFingerprint, bool) {
	value, ok := qualifiedHardwareValue(value)
	if !ok || !validHardwareTypes[kind] {
		return HardwareFingerprint{}, false
	}
	sum := sha256.Sum256([]byte(hardwareHashDomain + "|" + kind + "|" + value))
	return HardwareFingerprint{Type: kind, Hash: strings.ToUpper(hex.EncodeToString(sum[:]))}, true
}

// NormalizeHardwareFingerprints validates, sorts and removes duplicate type/hash pairs.
func NormalizeHardwareFingerprints(in []HardwareFingerprint) []HardwareFingerprint {
	seen := make(map[string]bool)
	counts := make(map[string]int)
	out := make([]HardwareFingerprint, 0, len(in))
	for _, fp := range in {
		fp.Type = strings.ToLower(strings.TrimSpace(fp.Type))
		fp.Hash = strings.ToUpper(strings.TrimSpace(fp.Hash))
		if !validHardwareTypes[fp.Type] || len(fp.Hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(fp.Hash); err != nil {
			continue
		}
		key := fp.Type + "\x00" + fp.Hash
		if seen[key] || counts[fp.Type] >= 8 || len(out) >= 24 {
			continue
		}
		seen[key] = true
		counts[fp.Type]++
		out = append(out, fp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Hash < out[j].Hash
	})
	return out
}

// HardwareIntersects reports whether two normalized sets share any exact type/hash pair.
func HardwareIntersects(a, b []HardwareFingerprint) bool {
	set := make(map[string]bool)
	for _, fp := range NormalizeHardwareFingerprints(a) {
		set[fp.Type+"\x00"+fp.Hash] = true
	}
	for _, fp := range NormalizeHardwareFingerprints(b) {
		if set[fp.Type+"\x00"+fp.Hash] {
			return true
		}
	}
	return false
}

// HardwareFingerprints gathers all available native sources. Partial failures are tolerated.
func HardwareFingerprints() ([]HardwareFingerprint, error) {
	values, err := collectHardwareValues()
	var out []HardwareFingerprint
	for kind, list := range values {
		for _, value := range list {
			if fp, ok := fingerprintHardware(kind, value); ok {
				out = append(out, fp)
			}
		}
	}
	out = NormalizeHardwareFingerprints(out)
	if len(out) == 0 {
		if err != nil {
			return nil, errors.Join(ErrHardwareUnavailable, err)
		}
		return nil, ErrHardwareUnavailable
	}
	return out, nil
}
