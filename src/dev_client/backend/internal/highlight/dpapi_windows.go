//go:build windows

package highlight

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	secretCrypt32       = windows.NewLazySystemDLL("crypt32.dll")
	secretProtectProc   = secretCrypt32.NewProc("CryptProtectData")
	secretUnprotectProc = secretCrypt32.NewProc("CryptUnprotectData")
	secretLocalFree     = windows.NewLazySystemDLL("kernel32.dll").NewProc("LocalFree")
)

type secretDataBlob struct {
	size uint32
	data *byte
}

func secretPlatformAvailable() error {
	if err := secretCrypt32.Load(); err != nil {
		return err
	}
	if err := secretProtectProc.Find(); err != nil {
		return err
	}
	return secretUnprotectProc.Find()
}

func protectSecret(plaintext []byte) ([]byte, error) {
	if err := secretPlatformAvailable(); err != nil {
		return nil, err
	}
	return cryptSecret(secretProtectProc, plaintext)
}

func unprotectSecret(ciphertext []byte) ([]byte, error) {
	if err := secretPlatformAvailable(); err != nil {
		return nil, err
	}
	return cryptSecret(secretUnprotectProc, ciphertext)
}

func cryptSecret(proc *windows.LazyProc, input []byte) ([]byte, error) {
	if len(input) == 0 {
		return nil, fmt.Errorf("DPAPI 输入为空")
	}
	in := secretDataBlob{size: uint32(len(input)), data: &input[0]}
	var out secretDataBlob
	result, _, callErr := proc.Call(
		uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)),
	)
	if result == 0 {
		return nil, fmt.Errorf("DPAPI 调用失败: %v", callErr)
	}
	defer secretLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	output := make([]byte, out.size)
	copy(output, unsafe.Slice(out.data, out.size))
	return output, nil
}
