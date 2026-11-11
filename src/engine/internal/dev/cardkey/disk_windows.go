//go:build windows

package cardkey

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	firmwareProviderRSMB      = 0x52534D42
	ioctlStorageQueryProperty = 0x002D1400
	ioctlVolumeGetDiskExtents = 0x00560000
	storageDeviceProperty     = 0
	propertyStandardQuery     = 0
)

var getSystemFirmwareTable = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemFirmwareTable")

func collectHardwareValues() (map[string][]string, error) {
	values := make(map[string][]string)
	var errs []error
	if smbios, err := readRawSMBIOS(); err != nil {
		errs = append(errs, err)
	} else if err := parseSMBIOS(smbios, values); err != nil {
		errs = append(errs, err)
	}
	serials, err := queryPhysicalDiskSerials()
	if err != nil {
		errs = append(errs, err)
	}
	values[HardwareDiskSerial] = append(values[HardwareDiskSerial], serials...)
	return values, errors.Join(errs...)
}

func readRawSMBIOS() ([]byte, error) {
	size, _, callErr := getSystemFirmwareTable.Call(firmwareProviderRSMB, 0, 0, 0)
	if size == 0 {
		return nil, fmt.Errorf("读取 SMBIOS 大小失败: %v", callErr)
	}
	buf := make([]byte, int(size))
	got, _, callErr := getSystemFirmwareTable.Call(firmwareProviderRSMB, 0, uintptr(unsafe.Pointer(&buf[0])), size)
	if got == 0 || got > size {
		return nil, fmt.Errorf("读取 SMBIOS 失败: %v", callErr)
	}
	return buf[:got], nil
}

func parseSMBIOS(raw []byte, out map[string][]string) error {
	// RawSMBIOSData: Used20CallingMethod, major, minor, DMI revision, uint32 length, table bytes.
	if len(raw) < 8 {
		return errors.New("SMBIOS 数据过短")
	}
	length := int(binary.LittleEndian.Uint32(raw[4:8]))
	if length <= 0 || length > len(raw)-8 {
		return errors.New("SMBIOS 长度非法")
	}
	table := raw[8 : 8+length]
	for pos := 0; pos+4 <= len(table); {
		kind, formattedLen := table[pos], int(table[pos+1])
		if formattedLen < 4 || pos+formattedLen > len(table) {
			return errors.New("SMBIOS 结构长度非法")
		}
		formatted := table[pos : pos+formattedLen]
		stringsStart := pos + formattedLen
		end := stringsStart
		for end+1 < len(table) && !(table[end] == 0 && table[end+1] == 0) {
			end++
		}
		if end+1 >= len(table) {
			return errors.New("SMBIOS 字符串区未终止")
		}
		stringArea := table[stringsStart : end+1]
		switch kind {
		case 1:
			if formattedLen >= 24 {
				out[HardwareSMBIOSUUID] = append(out[HardwareSMBIOSUUID], formatSMBIOSUUID(formatted[8:24]))
			}
		case 2:
			if formattedLen > 7 {
				appendSMBIOSString(out, HardwareBaseboardSerial, formatted[7], stringArea)
			}
		}
		pos = end + 2
		if kind == 127 {
			break
		}
	}
	return nil
}

func appendSMBIOSString(out map[string][]string, kind string, index byte, area []byte) {
	if value := smbiosString(area, index); value != "" {
		out[kind] = append(out[kind], value)
	}
}

func smbiosString(area []byte, index byte) string {
	if index == 0 {
		return ""
	}
	current := byte(1)
	start := 0
	for i, b := range area {
		if b != 0 {
			continue
		}
		if current == index {
			return string(area[start:i])
		}
		current++
		start = i + 1
	}
	return ""
}

func formatSMBIOSUUID(raw []byte) string {
	if len(raw) != 16 {
		return ""
	}
	// SMBIOS UUID uses little endian for the first three UUID fields.
	return fmt.Sprintf("%02X%02X%02X%02X-%02X%02X-%02X%02X-%02X%02X-%02X%02X%02X%02X%02X%02X",
		raw[3], raw[2], raw[1], raw[0], raw[5], raw[4], raw[7], raw[6],
		raw[8], raw[9], raw[10], raw[11], raw[12], raw[13], raw[14], raw[15])
}

func queryPhysicalDiskSerials() ([]string, error) {
	var serials []string
	var lastErr error
	for i := 0; i < 16; i++ {
		serial, err := queryPhysicalDiskSerial(i)
		if err != nil {
			lastErr = err
			continue
		}
		if serial != "" {
			serials = append(serials, serial)
		}
	}
	if len(serials) == 0 {
		if lastErr == nil {
			lastErr = errors.New("未找到物理磁盘序列号")
		}
		return nil, lastErr
	}
	return serials, nil
}

func queryPhysicalDiskSerial(number int) (string, error) {
	path, _ := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, number))
	h, err := windows.CreateFile(path, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	query := [12]byte{}
	binary.LittleEndian.PutUint32(query[0:4], storageDeviceProperty)
	binary.LittleEndian.PutUint32(query[4:8], propertyStandardQuery)
	buf := make([]byte, 4096)
	var returned uint32
	if err := windows.DeviceIoControl(h, ioctlStorageQueryProperty, &query[0], uint32(len(query)), &buf[0], uint32(len(buf)), &returned, nil); err != nil {
		return "", err
	}
	if returned < 28 {
		return "", errors.New("磁盘描述符过短")
	}
	offset := binary.LittleEndian.Uint32(buf[24:28])
	if offset == 0 || offset >= returned {
		return "", errors.New("磁盘序列号缺失")
	}
	end := offset
	for end < returned && buf[end] != 0 {
		end++
	}
	return strings.TrimSpace(string(buf[offset:end])), nil
}

// querySystemDiskSerial remains only for the legacy machine_hash path. It maps
// the system volume to its first physical extent natively; no shell is started.
func querySystemDiskSerial() (string, error) {
	drive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if drive == "" {
		drive = "C:"
	}
	drive = strings.TrimRight(drive, `\/`)
	if !strings.HasSuffix(drive, ":") {
		return "", errors.New("SystemDrive 形态非法")
	}
	volumePath, err := windows.UTF16PtrFromString(`\\.\` + drive)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(volumePath, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return "", fmt.Errorf("打开系统卷失败: %v", err)
	}
	defer windows.CloseHandle(h)

	// VOLUME_DISK_EXTENTS starts with DWORD count, four bytes of x64 alignment,
	// then DISK_EXTENT.DiskNumber. Only the first extent is needed for legacy parity.
	buf := make([]byte, 32)
	var returned uint32
	if err := windows.DeviceIoControl(h, ioctlVolumeGetDiskExtents, nil, 0, &buf[0], uint32(len(buf)), &returned, nil); err != nil {
		return "", fmt.Errorf("查询系统卷物理盘失败: %v", err)
	}
	if returned < 12 || binary.LittleEndian.Uint32(buf[0:4]) == 0 {
		return "", errors.New("系统卷没有物理盘 extent")
	}
	diskNumber := binary.LittleEndian.Uint32(buf[8:12])
	if diskNumber > 15 {
		return "", fmt.Errorf("系统盘编号超出支持范围: %d", diskNumber)
	}
	return queryPhysicalDiskSerial(int(diskNumber))
}
