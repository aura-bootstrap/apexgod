//go:build windows

package cpucount

import (
	"testing"
	"unsafe"
)

func TestPhysicalMatchesWindowsTopology(t *testing.T) {
	var size uint32
	procGetLogicalProcessorInformationEx.Call(relationProcessorCore, 0, uintptr(unsafe.Pointer(&size)))
	if size < 8 {
		t.Fatal("Windows did not return processor topology size")
	}
	buffer := make([]byte, size)
	result, _, callErr := procGetLogicalProcessorInformationEx.Call(relationProcessorCore, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
	if result == 0 {
		t.Fatalf("Windows processor topology query failed (size=%d): %v", size, callErr)
	}
	want := 0
	for offset := 0; offset+8 <= int(size); {
		entrySize := int(*(*uint32)(unsafe.Pointer(&buffer[offset+4])))
		if entrySize < 8 || offset+entrySize > int(size) {
			t.Fatal("invalid Windows processor topology entry")
		}
		want++
		offset += entrySize
	}
	if got := Physical(); got != want {
		t.Fatalf("Physical()=%d, Windows topology=%d (logical CPU fallback indicates a failed query)", got, want)
	}
}
