//go:build !windows

package cardkey

import "errors"

// querySystemDiskSerial 非 Windows 平台无实现(引擎只发 Windows 桌面版);
// 返回错误使机器码走降级路径(仅 MAC)。
func querySystemDiskSerial() (string, error) {
	return "", errors.New("非 Windows 平台不支持物理盘序列号采集")
}
