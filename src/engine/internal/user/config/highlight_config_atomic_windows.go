//go:build windows

package config

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var highlightConfigMoveFileEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("MoveFileExW")

func replaceHighlightConfigFile(source, target string) error {
	src, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	result, _, callErr := highlightConfigMoveFileEx.Call(
		uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), 0x1|0x8,
	)
	if result == 0 {
		return callErr
	}
	return nil
}
