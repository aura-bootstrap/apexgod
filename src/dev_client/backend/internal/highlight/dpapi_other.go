//go:build !windows

package highlight

import "fmt"

func secretPlatformAvailable() error { return fmt.Errorf("DPAPI 仅支持 Windows") }

func protectSecret([]byte) ([]byte, error) { return nil, secretPlatformAvailable() }

func unprotectSecret([]byte) ([]byte, error) { return nil, secretPlatformAvailable() }
