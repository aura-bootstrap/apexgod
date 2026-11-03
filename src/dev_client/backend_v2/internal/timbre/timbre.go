// Package timbre 音频音色处理阶段:母带构建之后、ValidateMaster 之前插入。
// 三层能力:DSP 着色(不进本包,走 compose.BuildAudioChain)、音源分离(Demucs sidecar)、
// AI 语音转换(Seed-VC sidecar)。任一环节失败按 fallback 策略回落,出片主流程不中断。
package timbre

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/ffmpeg"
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
	rep := Report{}
	if !cfg.Enabled {
		return masterPath, rep
	}
	rep.Layers = append(rep.Layers, "dsp")
	exe, err := os.Executable()
	if err != nil {
		return masterPath, rep
	}
	exeDir := filepath.Dir(exe)

	fallback := func(stage string, ferr error) (string, Report) {
		logf("音色处理失败 stage=%s: %v;按 %s 回落", stage, ferr, cfg.Fallback)
		rep.Fallback = cfg.Fallback
		rep.Stage = stage
		return masterPath, rep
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
	if err != nil || dur0 <= 0 {
		return fallback("extract", fmt.Errorf("母带时长读取失败: %v", err))
	}

	vocals, bgm := srcWAV, ""
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	// 2. 音源分离(AC4.5:VC 开启时联动要求)
	if cfg.NeedsSeparation() {
		sc, err := locateSidecar(exeDir)
		if err != nil {
			return fallback("separate", err)
		}
		vocals, bgm, rep.Device, err = separate(ctx, sc, r, cfg.StemSeparation, srcWAV, dir, logf)
		if err != nil {
			return fallback("separate", err)
		}
		rep.Layers = append(rep.Layers, "stem")
	}

	// 3. AI 语音转换(层内回落:失败用原干声继续,分离/混音成果保留)
	if cfg.Enabled && cfg.VoiceConversion.Enabled {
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
	if err != nil || abs(durM-dur0) >= 0.1 {
		return fallback("mix", fmt.Errorf("混音产物时长 %.3fs 与基准 %.3fs 偏差超限", durM, dur0))
	}

	// 5. 封装回母带:视频流 copy 零改动,音频替换;校验交给 ValidateMaster
	out := filepath.Join(dir, "master_timbre"+filepath.Ext(masterPath))
	if err := r.Run(ctx, muxArgs(masterPath, mixed, out, audioBitrate, dur0), ""); err != nil {
		return fallback("mix", err)
	}

	logf("音色处理: 层=%v 设备=%s 音色=%s 混音=%.2f/%.2f 伴奏变速=%.1f%%",
		rep.Layers, rep.Device, rep.Voice, vg, bg, tempoPct)
	return out, rep
}

// resolveVoiceDir 音色库目录:相对路径相对 exeDir 解析(与 fonts/ 同约定)。
func resolveVoiceDir(exeDir, dir string) string {
	if filepath.IsAbs(dir) {
		return dir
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
