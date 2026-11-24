package fusion

import (
	"fmt"
	"path/filepath"
)

var assetsRoot string

// SetAssetsRoot receives the fusion assets directory (Assets.FusionDir,
// <assets>/templates/template_fusion_assets), not the overall assets directory.
// Its direct mode1/mode2 children replace exeDir/data/template_fusion.
func SetAssetsRoot(root string) { assetsRoot = root }

// BundledDirectory resolves only the two shipped template sets, relative to
// the executable's directory unless an assets root is configured. No config or
// working-directory path is accepted.
func BundledDirectory(exeDir, mode string) (string, error) {
	switch mode {
	case "mode1", "mode2":
		if assetsRoot != "" {
			return filepath.Join(assetsRoot, mode), nil
		}
		return filepath.Join(exeDir, "data", "template_fusion", mode), nil
	default:
		return "", fmt.Errorf("模板融合模式无效: %q", mode)
	}
}
