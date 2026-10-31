//go:build !windows

package cardkey

import "errors"

var errNativeHardwareUnsupported = errors.New("非 Windows 平台不支持原生硬件采集")

func collectHardwareValues() (map[string][]string, error) {
	return map[string][]string{}, errNativeHardwareUnsupported
}

// querySystemDiskSerial remains available only for legacy machine_hash compatibility.
func querySystemDiskSerial() (string, error) {
	return "", errNativeHardwareUnsupported
}
