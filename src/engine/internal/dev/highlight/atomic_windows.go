//go:build windows

package highlight

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var secretMoveFileEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("MoveFileExW")

// atomicReplace is also used by the development public-config writer. Secret
// storage itself uses the shared package's equivalent platform implementation.
func atomicReplace(source, target string) error {
	src, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	result, _, callErr := secretMoveFileEx.Call(
		uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), 0x1|0x8,
	)
	if result == 0 {
		return callErr
	}
	return nil
}
