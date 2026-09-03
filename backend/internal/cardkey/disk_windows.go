//go:build windows

package cardkey

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// querySystemDiskSerial 取系统盘所在**物理盘**序列号(Win32_DiskDrive.SerialNumber,
// 非卷序列号)。经 PowerShell CIM:系统盘盘符 → 分区 → 物理盘。
// 失败返回错误(调用方走降级路径)。
func querySystemDiskSerial() (string, error) {
	letter := strings.TrimSuffix(strings.TrimSpace(os.Getenv("SystemDrive")), ":")
	if letter == "" {
		letter = "C"
	}
	// Get-Partition 拿系统分区所在 DiskNumber,再 Get-Disk 取物理盘 SerialNumber
	script := fmt.Sprintf(
		`$n=(Get-Partition -DriveLetter %s).DiskNumber; (Get-Disk -Number $n).SerialNumber`, letter)
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return "", fmt.Errorf("查询物理盘序列号失败: %v", err)
	}
	return strings.TrimSpace(string(out)), nil
}
