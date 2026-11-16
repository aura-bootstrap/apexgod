// Package timbre 音频音色处理阶段:母带构建之后、ValidateMaster 之前插入。
// 三层能力:DSP 着色(不进本包,走 compose.BuildAudioChain)、音源分离与 AI 语音转换
// (一律经客户端模型中心)。任一环节失败即中止任务,母带字节不变,不降级出片。
package timbre

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// Report 一次音色处理的结果报告(进启动日志与 SSE)。
type Report struct {
	Layers   []string // 实际生效层: stem / vc(dsp 层在出片阶段物化,不在此报告)
	Voice    string   // 选中音色 id
	Device   string   // 分离设备,由中心绑定承载
	Fallback string   // 保留字段;中心唯一语义下不再产生降级
	Stage    string   // 失败环节: extract/separate/convert/voices/mix
}

// Models consumes model results only; transport and execution identity belong to the caller.
type Models interface {
	Separate(context.Context, string, string, string) (string, error)
	Convert(context.Context, string, string, string) error
}

// ProcessWithModels 对 masterPath 执行音色处理,返回替换后的母带路径。
// 失败一律返回 error 且母带保持原路径原字节,调用方据此中止任务。
// audioBitrate 为封装回母带时的 AAC 码率(取 spec.output_spec.audio_bitrate)。
func ProcessWithModels(ctx context.Context, r *ffmpeg.Runner, cfg config.AudioTimbreCfg, masterPath, workDir, audioBitrate string, logf func(string, ...any), models Models) (string, Report, error) {
	rep := Report{}
	fail := func(stage string, ferr error) (string, Report, error) {
		rep.Stage = stage
		if ctx.Err() != nil {
			ferr = ctx.Err()
		}
		return masterPath, rep, fmt.Errorf("音色处理 stage=%s: %w", stage, ferr)
	}
	if !cfg.Enabled {
		return masterPath, rep, nil
	}
	rep.Layers = append(rep.Layers, "dsp")
	exe, err := os.Executable()
	if err != nil {
		return fail("extract", err)
	}
	exeDir := filepath.Dir(exe)

	if err := ctx.Err(); err != nil {
		return fail("separate", err)
	}
	if cfg.NeedsSeparation() && models == nil {
		return fail("separate", fmt.Errorf("models 未提供"))
	}
	dir := filepath.Join(workDir, "timbre")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail("extract", err)
	}

	// 1. 抽取母带音频为 WAV(48kHz/立体声/16bit,后续所有环节的统一基准)
	srcWAV := filepath.Join(dir, "master_audio.wav")
	if err := r.Run(ctx, extractArgs(masterPath, srcWAV), ""); err != nil {
		return fail("extract", err)
	}
	// 时长基准取母带容器值:抽取重采样会垫 ~20ms 尾巴,以 WAV 为基准会把垫长带进终片
	dur0, err := r.ProbeDuration(ctx, masterPath)
	if err != nil || dur0 <= 0 || math.IsNaN(dur0) || math.IsInf(dur0, 0) {
		return fail("extract", fmt.Errorf("母带时长读取失败: %v", err))
	}

	vocals, bgm := srcWAV, ""
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	// 2. 音源分离(AC4.5:VC 开启时联动要求)
	if cfg.NeedsSeparation() {
		vocals, bgm, rep.Device, err = separateModels(ctx, models, r, srcWAV, dir)
		if err != nil {
			return fail("separate", err)
		}
		rep.Layers = append(rep.Layers, "stem")
	}

	// 3. AI 语音转换
	if cfg.Enabled && cfg.VoiceConversion.Enabled {
		lib, err := loadLibraryCached(resolveVoiceDir(exeDir, cfg.VoiceConversion.VoiceLibraryDir))
		if err != nil {
			return fail("voices", err)
		}
		v, err := lib.pick(rng, cfg.VoiceConversion.VoicePick, cfg.VoiceConversion.FixedVoice)
		if err != nil {
			return fail("voices", err)
		}
		out := filepath.Join(dir, "vocals_vc.wav")
		if err := convertModels(ctx, models, r, vocals, filepath.Join(lib.dir, v.File), out, cfg.VoiceConversion.PitchShiftSemitones); err != nil {
			return fail("convert", err)
		}
		vocals, rep.Voice = out, v.ID
		rep.Layers = append(rep.Layers, "vc")
	}

	// 4. 分轨扰动与混音(未分离时 bgm 为空,走整轨路径:仅增益恒等,等价直通)
	vg, bg := 1.0, 1.0
	tempoPct, tilt := 0.0, "off"
	if bgm != "" {
		vg = rangeFloat(rng, cfg.StemSeparation.VocalGain)
		bg = rangeFloat(rng, cfg.StemSeparation.BgmGain)
		tempoPct = cfg.StemSeparation.BgmTempoPct
		tilt = cfg.StemSeparation.BgmEqTilt
	}
	mixed := filepath.Join(dir, "mixed.wav")
	if err := mixStems(ctx, r, vocals, bgm, mixed, vg, bg, tilt, tempoPct, dur0, logf); err != nil {
		return fail("mix", err)
	}
	// 混音产物时长校验(AC5.3):与母带音频基准差 ≥0.1s 判失败
	durM, _, err := probeWAV(ctx, r.FFprobe, mixed)
	if err != nil || abs(durM-dur0) >= 0.1 || math.IsNaN(durM) || math.IsInf(durM, 0) {
		return fail("mix", fmt.Errorf("混音产物时长 %.3fs 与基准 %.3fs 偏差超限", durM, dur0))
	}

	// 5. 封装回母带:视频流 copy 零改动,音频替换;校验交给 ValidateMaster
	out := filepath.Join(dir, "master_timbre"+filepath.Ext(masterPath))
	if err := r.Run(ctx, muxArgs(masterPath, mixed, out, audioBitrate, dur0), ""); err != nil {
		return fail("mix", err)
	}

	if ctx.Err() != nil {
		return fail("mix", ctx.Err())
	}
	logf("音色处理: 层=%v 设备=%s 音色=%s 混音=%.2f/%.2f 伴奏变速=%.1f%%",
		rep.Layers, rep.Device, rep.Voice, vg, bg, tempoPct)
	return out, rep, nil
}

var assetsVoicesRoot string

// SetVoicesRoot points the default "voices" library at the installed assets
// root; custom relative libraries still resolve beside the executable.
func SetVoicesRoot(root string) { assetsVoicesRoot = root }

// resolveVoiceDir 音色库目录:默认 "voices" 取 assets 清单目录,其余相对路径相对 exeDir 解析。
func resolveVoiceDir(exeDir, dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	if dir == "voices" && assetsVoicesRoot != "" {
		return assetsVoicesRoot
	}
	return filepath.Join(exeDir, dir)
}

func rangeFloat(rng *rand.Rand, r config.RangeF) float64 {
	if r.Max <= r.Min {
		return r.Min
	}
	return r.Min + rng.Float64()*(r.Max-r.Min)
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
