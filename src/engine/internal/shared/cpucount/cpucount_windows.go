//go:build windows

package cpucount

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const relationProcessorCore = 0

var procGetLogicalProcessorInformationEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetLogicalProcessorInformationEx")

// Physical returns physical cores rather than hyperthreaded logical CPUs.
func Physical() int {
	var size uint32
	procGetLogicalProcessorInformationEx.Call(relationProcessorCore, 0, uintptr(unsafe.Pointer(&size)))
	if size < 8 {
		return runtime.NumCPU()
	}
	buffer := make([]byte, size)
	result, _, _ := procGetLogicalProcessorInformationEx.Call(relationProcessorCore, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
	if result == 0 {
		return runtime.NumCPU()
	}
	cores := 0
	for offset := 0; offset+8 <= int(size); {
		entrySize := int(*(*uint32)(unsafe.Pointer(&buffer[offset+4])))
		if entrySize < 8 || offset+entrySize > int(size) {
			return runtime.NumCPU()
		}
		cores++
		offset += entrySize
	}
	if cores == 0 {
		return runtime.NumCPU()
	}
	return cores
}
