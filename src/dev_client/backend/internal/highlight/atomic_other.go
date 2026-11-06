//go:build !windows

package highlight

import "os"

func atomicReplace(source, target string) error { return os.Rename(source, target) }
