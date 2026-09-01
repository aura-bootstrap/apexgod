//go:build !windows

package mediadur

import "os"

// replaceFile 类 Unix 的 rename 天然允许覆盖已存在目标(原子)。
func replaceFile(tmp, target string) error { return os.Rename(tmp, target) }
