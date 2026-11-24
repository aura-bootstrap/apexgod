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

// BundledDirectory resolves only the two shipped template sets through the
// directory previously resolved from assets_manifest.json. It never guesses a
// package, executable or working-directory fallback.
func BundledDirectory(_, mode string) (string, error) {
	switch mode {
	case "mode1", "mode2":
		if assetsRoot == "" {
			return "", fmt.Errorf("资源清单未提供模板融合目录")
		}
		return filepath.Join(assetsRoot, mode), nil
	default:
		return "", fmt.Errorf("模板融合模式无效: %q", mode)
	}
}
