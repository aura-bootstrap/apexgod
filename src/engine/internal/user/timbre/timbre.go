// Package timbre 音频音色处理阶段:母带构建之后、ValidateMaster 之前插入。
// 三层能力:DSP 着色(不进本包,走 compose.BuildAudioChain)、音源分离(Demucs sidecar)、
// AI 语音转换(Seed-VC sidecar)。任一环节失败按 fallback 策略回落,出片主流程不中断。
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
	Device   string   // 分离设备 cuda/cpu
	Fallback string   // 触发的回落: ""/dsp/original
	Stage    string   // 失败环节: extract/separate/convert/voices/mix
}

// Process 对 masterPath 执行音色处理,返回替换后的母带路径(失败/关闭时返回原路径)。
// 永不返回 error:所有失败内部按 fallback 回落,调用方只需消费 Report。
// audioBitrate 为封装回母带时的 AAC 码率(取 spec.output_spec.audio_bitrate)。
func Process(ctx context.Context, r *ffmpeg.Runner, cfg config.AudioTimbreCfg, masterPath, workDir, audioBitrate string, logf func(string, ...any)) (string, Report) {
	out, rep, _ := process(ctx, r, cfg, masterPath, workDir, audioBitrate, logf, nil, false)
	return out, rep
}

// Models consumes model results only; transport and execution identity belong to the caller.
type Models interface {
	Separate(context.Context, string, string, string) (string, error)
	Convert(context.Context, string, string, string) error
}

// ProcessWithModels never falls back to sidecar for explicitly requested AI work.
func ProcessWithModels(ctx context.Context, r *ffmpeg.Runner, cfg config.AudioTimbreCfg, masterPath, workDir, audioBitrate string, logf func(string, ...any), models Models) (string, Report, error) {
	return process(ctx, r, cfg, masterPath, workDir, audioBitrate, logf, models, true)
}

func process(ctx context.Context, r *ffmpeg.Runner, cfg config.AudioTimbreCfg, masterPath, workDir, audioBitrate string, logf func(string, ...any), models Models, injected bool) (string, Report, error) {
	rep := Report{}
	strict := injected && cfg.NeedsSeparation()
	if !cfg.Enabled {
		return masterPath, rep, nil
	}
	rep.Layers = append(rep.Layers, "dsp")
	exe, err := os.Executable()
	if err != nil {
		if strict {
			rep.Stage = "extract"
			return masterPath, rep, fmt.Errorf("音色处理 stage=extract: %w", err)
		}
		return masterPath, rep, nil
	}
	exeDir := filepath.Dir(exe)

	fallback := func(stage string, ferr error) (string, Report, error) {
		if strict {
			rep.Stage = stage
			if ctx.Err() != nil {
				ferr = ctx.Err()
			}
			return masterPath, rep, fmt.Errorf("音色处理 stage=%s: %w", stage, ferr)
		}
		logf("音色处理失败 stage=%s: %v;按 %s 回落", stage, ferr, cfg.Fallback)
		rep.Fallback = cfg.Fallback
		rep.Stage = stage
		return masterPath, rep, nil
	}

	if strict {
		if err := ctx.Err(); err != nil {
			return fallback("separate", err)
		}
		if models == nil {
			return fallback("separate", fmt.Errorf("models 未提供"))
		}
	}
	dir := filepath.Join(workDir, "timbre")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fallback("extract", err)
	}

	// 1. 抽取母带音频为 WAV(48kHz/立体声/16bit,后续所有环节的统一基准)
	srcWAV := filepath.Join(dir, "master_audio.wav")
	if err := r.Run(ctx, extractArgs(masterPath, srcWAV), ""); err != nil {
		return fallback("extract", err)
	}
	// 时长基准取母带容器值:抽取重采样会垫 ~20ms 尾巴,以 WAV 为基准会把垫长带进终片
	dur0, err := r.ProbeDuration(ctx, masterPath)
	if err != nil || dur0 <= 0 || (strict && (math.IsNaN(dur0) || math.IsInf(dur0, 0))) {
		return fallback("extract", fmt.Errorf("母带时长读取失败: %v", err))
	}

	vocals, bgm := srcWAV, ""
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	// 2. 音源分离(AC4.5:VC 开启时联动要求)
	if cfg.NeedsSeparation() {
		if injected {
			vocals, bgm, rep.Device, err = separateModels(ctx, models, r, srcWAV, dir)
		} else {
			sc, serr := locateSidecar(exeDir)
			if serr != nil {
				return fallback("separate", serr)
			}
			vocals, bgm, rep.Device, err = separate(ctx, sc, r, cfg.StemSeparation, srcWAV, dir, logf)
		}
		if err != nil {
			return fallback("separate", err)
		}
		rep.Layers = append(rep.Layers, "stem")
	}

	// 3. AI 语音转换(层内回落:失败用原干声继续,分离/混音成果保留)
	if cfg.Enabled && cfg.VoiceConversion.Enabled && injected {
		lib, err := loadLibraryCached(resolveVoiceDir(exeDir, cfg.VoiceConversion.VoiceLibraryDir))
		if err != nil {
			return fallback("voices", err)
		}
		v, err := lib.pick(rng, cfg.VoiceConversion.VoicePick, cfg.VoiceConversion.FixedVoice)
		if err != nil {
			return fallback("voices", err)
		}
		out := filepath.Join(dir, "vocals_vc.wav")
		if err := convertModels(ctx, models, r, vocals, filepath.Join(lib.dir, v.File), out, cfg.VoiceConversion.PitchShiftSemitones); err != nil {
			return fallback("convert", err)
		}
		vocals, rep.Voice = out, v.ID
		rep.Layers = append(rep.Layers, "vc")
	} else if cfg.Enabled && cfg.VoiceConversion.Enabled {
		sc, _ := locateSidecar(exeDir)
		lib, lerr := loadLibraryCached(resolveVoiceDir(exeDir, cfg.VoiceConversion.VoiceLibraryDir))
		switch {
		case sc == nil:
			logf("音色处理 stage=convert: sidecar 不可用,人声保持原干声")
		case lerr != nil:
			logf("音色处理 stage=voices: %v,VC 层禁用,人声保持原干声", lerr)
		default:
			v, perr := lib.pick(rng, cfg.VoiceConversion.VoicePick, cfg.VoiceConversion.FixedVoice)
			if perr != nil {
				logf("音色处理 stage=voices: %v,人声保持原干声", perr)
				break
			}
			out := filepath.Join(dir, "vocals_vc.wav")
			if cerr := convert(ctx, sc, r, vocals, filepath.Join(lib.dir, v.File), out, cfg.VoiceConversion.PitchShiftSemitones, logf); cerr != nil {
				logf("音色处理 stage=convert: %v,人声保持原干声", cerr)
			} else {
				vocals = out
				rep.Voice = v.ID
				rep.Layers = append(rep.Layers, "vc")
			}
		}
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
		return fallback("mix", err)
	}
	// 混音产物时长校验(AC5.3):与母带音频基准差 ≥0.1s 判失败回落
	durM, _, err := probeWAV(ctx, r.FFprobe, mixed)
	if err != nil || abs(durM-dur0) >= 0.1 || (strict && (math.IsNaN(durM) || math.IsInf(durM, 0))) {
		return fallback("mix", fmt.Errorf("混音产物时长 %.3fs 与基准 %.3fs 偏差超限", durM, dur0))
	}

	// 5. 封装回母带:视频流 copy 零改动,音频替换;校验交给 ValidateMaster
	out := filepath.Join(dir, "master_timbre"+filepath.Ext(masterPath))
	if err := r.Run(ctx, muxArgs(masterPath, mixed, out, audioBitrate, dur0), ""); err != nil {
		return fallback("mix", err)
	}

	if strict && ctx.Err() != nil {
		return fallback("mix", ctx.Err())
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
