package compose

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/shared/mediadur"
)

// Verify the actual Version pipeline with and without its final fusion/bookend mux.
func TestDisplayMatrixEndToEnd(t *testing.T) {
	r := finishTestRunner(t)
	for _, finishing := range []bool{false, true} {
		t.Run(fmt.Sprint("finishing=", finishing), func(t *testing.T) {
			dir := t.TempDir()
			body := filepath.Join(dir, "body.mp4")
			makeFinishVideo(t, r, body, "blue", "160x120", 3.24, 600)
			cfg, p := finishTestConfig(dir)
			cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{Min: 12, Max: 12}
			p.MetadataJitter, p.MetaEncoder = true, "DJI Pocket 3"
			ctx := context.Background()
			if finishing {
				intro := filepath.Join(dir, "intro.mp4")
				makeFinishVideo(t, r, intro, "red", "120x240", .48, 300)
				cfg.Master.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: intro, OutroEnabled: true, OutroPath: intro}
				templates := filepath.Join(dir, "templates")
				if err := os.Mkdir(templates, 0700); err != nil {
					t.Fatal(err)
				}
				finishTestCommand(t, r.FFmpeg, "-v", "error", "-y",
					"-f", "lavfi", "-i", "color=red@0.5:s=40x60:d=1,format=rgba",
					"-f", "lavfi", "-i", "color=green@0.5:s=40x60:d=1,format=rgba",
					"-filter_complex", "[0:v][1:v]hstack[v]", "-map", "[v]", "-frames:v", "1", filepath.Join(templates, "alpha.png"))
				cfg.Overlay.TemplateFusion = config.TemplateFusionCfg{Enabled: true, Mode: "mode1", SkipSeconds: .6, Opacity: .5}
				var err error
				ctx, err = prepareFinishingAt(ctx, cfg, installTestTemplates(t, cfg, templates))
				if err != nil {
					t.Fatal(err)
				}
			}
			ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 2})
			var offData, offDecoded []byte
			for _, enabled := range []bool{false, true} {
				cfg.Dedup.DisplayMatrix.ZeroKeyValues = enabled
				cfg.OutName = fmt.Sprintf("matrix-%t-{seq:03d}.mp4", enabled)
				// 两次用同一版本索引:PNG 融合动画参数按索引派生(animate.go),索引不同
				// 像素必然不同,与矩阵开关无关;同索引对比才能隔离开关自身影响
				out, err := Version(ctx, r, p, 1, "", "test", cfg, body, dir, func(s string) { t.Log(s) }, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(out)
				if err != nil {
					t.Fatal(err)
				}
				checkGeneratedMatrices(t, data, enabled)
				if err := mediadur.VerifyEncoder(data, "DJI Pocket 3"); err != nil {
					t.Fatal(err)
				}
				decoded := finishTestCommand(t, r.FFmpeg, "-v", "error", "-noautorotate", "-i", out, "-map", "0:v:0", "-map", "0:a:0", "-f", "framemd5", "-")
				if !enabled {
					offData, offDecoded = data, decoded
				} else {
					if !bytes.Equal(matrixMediaPayload(t, offData), matrixMediaPayload(t, data)) {
						t.Fatal("matrix toggle changed encoded media payload")
					}
					if !bytes.Equal(offDecoded, decoded) {
						t.Fatal("decoded frames/audio differ")
					}
					// Decode with the player's normal auto-rotation behavior as well.
					finishTestCommand(t, r.FFmpeg, "-v", "error", "-i", out, "-f", "null", "-")
				}
			}
		})
	}
}

func matrixMediaPayload(t *testing.T, data []byte) []byte {
	t.Helper()
	boxes, err := mediadur.IterBoxes(data, 0, len(data))
	if err != nil {
		t.Fatal(err)
	}
	var payload []byte
	for _, b := range boxes {
		if b.Kind == "mdat" {
			payload = append(payload, data[b.Start+b.HeaderSize:b.End]...)
		}
	}
	if len(payload) == 0 {
		t.Fatal("missing media")
	}
	return payload
}

func checkGeneratedMatrices(t *testing.T, data []byte, zero bool) {
	t.Helper()
	boxes, err := mediadur.WalkBoxes(data, 0, len(data))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, b := range boxes {
		if b.Kind != "mvhd" && b.Kind != "tkhd" {
			continue
		}
		offset := b.Start + b.HeaderSize + 36
		if b.Kind == "tkhd" {
			offset += 4
		}
		if data[b.Start+b.HeaderSize] == 1 {
			offset += 12
		}
		want := []uint32{65536, 0, 0, 0, 65536, 0, 0, 0, 0x40000000}
		if zero {
			want[0], want[4] = 0, 0
		}
		for i, value := range want {
			if binary.BigEndian.Uint32(data[offset+i*4:]) != value {
				t.Fatalf("%s entry %d (enabled=%v) differs", b.Kind, i, zero)
			}
		}
		// Duration patch coexists with matrix patch: all movie/track heads use 1000 Hz.
		durationOffset := b.Start + b.HeaderSize + 16
		if b.Kind == "tkhd" {
			durationOffset += 4
		}
		if data[b.Start+b.HeaderSize] != 0 {
			t.Fatal("unexpected test fixture version")
		}
		if binary.BigEndian.Uint32(data[durationOffset:]) != 12000 {
			t.Fatal("declared duration overwritten")
		}
		count++
	}
	if count != 3 {
		t.Fatalf("want movie + video + audio matrices, got %d", count)
	}
}
