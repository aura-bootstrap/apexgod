package compose

// 镜像守护:dev/user 执行包同源 cp 的「逐字同步清单」。
// 导入路径差异(internal/dev/ → internal/user/)归一后比字节;行尾差异先归一 LF。
//
// 具名例外(不得当成漂移去"修"):
//   - dedup/dedup_test.go:开发版出厂音色默认开,零值语义用例须显式关闭,内容刻意不对称;
//   - engine/engine.go、engine/sources.go、dedup/dedup.go、dedup/export_fps.go、
//     ffmpeg/ffmpeg.go 等:dev 本地 autoconc/音色默认等渠道差异,不入清单。
//
// 清单内文件任一侧改动须 cp 同步另一侧;确需分叉时先改本清单并注释理由。

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

var mirrorSyncFiles = []string{
	"compose/chunkargs_test.go",
	"compose/chunked_e2e_test.go",
	"compose/compose.go",
	"compose/compose_test.go",
	"compose/display_matrix_e2e_test.go",
	"compose/finishing.go",
	"compose/finishing_e2e_test.go",
	"compose/fps_sites_test.go",
	"compose/full_mode_e2e_test.go",
	"compose/full_mode_test.go",
	"compose/gpuchain.go",
	"compose/gpuchain_e2e_test.go",
	"compose/output_name_test.go",
	"compose/output_ownership_test.go",
	"compose/rational_chunk_test.go",
	"compose/stage_trace.go",
	"compose/stage_trace_test.go",
	"engine/dynamic_sources.go",
	"engine/dynamic_sources_test.go",
	"engine/highlight_progress.go",
	"engine/highlight_progress_test.go",
	"engine/level_test.go",
	"engine/media_preflight_test.go",
	"engine/output_ownership_test.go",
	"engine/source_version.go",
	"engine/sources_test.go",
	"engine/stage_trace_wiring_test.go",
	"engine/stream_adapter.go",
	"engine/stream_adapter_test.go",
	"dedup/mark_persistence_test.go",
	"ffmpeg/chunked.go",
	"ffmpeg/chunked_test.go",
	"ffmpeg/cpu_limit_other.go",
	"ffmpeg/cpu_limit_windows.go",
	"ffmpeg/cpu_limit_windows_test.go",
	"ffmpeg/fallback.go",
	"ffmpeg/fallback_test.go",
	"ffmpeg/proc_other.go",
	"ffmpeg/proc_windows.go",
	"ffmpeg/resource_other.go",
	"ffmpeg/resource_windows.go",
	"ffmpeg/resource_windows_test.go",
	"ffmpeg/retry_test.go",
}

func TestExecutionPackagesMirrorUser(t *testing.T) {
	for _, rel := range mirrorSyncFiles {
		devRaw, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("dev 侧不可读 %s: %v", rel, err)
		}
		userRaw, err := os.ReadFile(filepath.Join("..", "..", "user", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("user 侧不可读 %s: %v", rel, err)
		}
		devNorm := bytes.ReplaceAll(devRaw, []byte("internal/dev/"), []byte("internal/user/"))
		devNorm = bytes.ReplaceAll(devNorm, []byte("\r\n"), []byte("\n"))
		userNorm := bytes.ReplaceAll(userRaw, []byte("\r\n"), []byte("\n"))
		if !bytes.Equal(devNorm, userNorm) {
			t.Errorf("%s 双端漂移(导入归一后仍不一致),须 cp 同步或更新清单", rel)
		}
	}
}
