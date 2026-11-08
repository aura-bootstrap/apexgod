//go:build !windows

package highlight

import "os"

// atomicReplace is also used by the development public-config writer.
func atomicReplace(source, target string) error { return os.Rename(source, target) }
