//go:build windows

package cpucount

import (
	"runtime"
	"syscall"
	"unsafe"
)

const relationProcessorCore = 0

var procGetLogicalProcessorInformationEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetLogicalProcessorInformationEx")

// Physical returns the number of physical processor cores, falling back to the
// Go scheduler's CPU count if Windows cannot describe the processor topology.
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
