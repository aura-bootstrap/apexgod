package fusion

import (
	"fmt"
	"path/filepath"
)

// BundledDirectory resolves only the two shipped template sets, relative to
// the executable's directory. No config or working-directory path is accepted.
func BundledDirectory(exeDir, mode string) (string, error) {
	switch mode {
	case "mode1", "mode2":
		return filepath.Join(exeDir, "data", "template_fusion", mode), nil
	default:
		return "", fmt.Errorf("模板融合模式无效: %q", mode)
	}
}
