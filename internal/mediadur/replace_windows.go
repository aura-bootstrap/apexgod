//go:build windows

package mediadur

import "golang.org/x/sys/windows"

// replaceFile Windows 原子替换:os.Rename 不允许覆盖已存在目标,
// 用 MoveFileEx(REPLACE_EXISTING) 对齐 Python os.replace 语义。
func replaceFile(tmp, target string) error {
	tmpPtr, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(tmpPtr, targetPtr,
		windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
