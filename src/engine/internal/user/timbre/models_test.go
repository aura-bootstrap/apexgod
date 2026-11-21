package timbre

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// The test binary doubles as FFmpeg/FFprobe; no media tools or weights are needed.
func modelMediaHelper() {
	if os.Getenv("TIMBRE_MEDIA_HELPER") != "1" {
		return
	}
	args := strings.Join(os.Args[1:], " ")
	file := os.Args[len(os.Args)-1]
	if strings.Contains(args, "format=duration") {
		fmt.Print("6\n")
		os.Exit(0)
	}
	if strings.Contains(args, "-show_entries") {
		data, err := os.ReadFile(file)
		if err != nil {
			os.Exit(2)
		}
		if string(data) == "bad" {
			os.Exit(2)
		}
		if strings.HasPrefix(string(data), "{") {
			fmt.Print(string(data))
		} else {
			fmt.Print(`{"streams":[{"duration":"6","sample_rate":"44100","channels":1,"codec_name":"pcm_s16le"}],"format":{"format_name":"wav"}}`)
		}
		os.Exit(0)
	}
	if err := os.WriteFile(file, []byte("media"), 0600); err != nil {
		os.Exit(2)
	}
	if log := os.Getenv("TIMBRE_MEDIA_LOG"); log != "" {
		f, _ := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if f != nil {
			fmt.Fprintln(f, args)
			f.Close()
		}
	}
	os.Exit(0)
}

type fakeModels struct {
	separate func(context.Context, string, string, string) (string, error)
	convert  func(context.Context, string, string, string) error
}

func (m fakeModels) Separate(c context.Context, s, v, b string) (string, error) {
	return m.separate(c, s, v, b)
}
func (m fakeModels) Convert(c context.Context, s, r, o string) error { return m.convert(c, s, r, o) }
func mediaRunner(t *testing.T) *ffmpeg.Runner {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIMBRE_MEDIA_HELPER", "1")
	return &ffmpeg.Runner{FFmpeg: self, FFprobe: self}
}
func mediaWrite(paths ...string) error {
	for _, p := range paths {
		if err := os.WriteFile(p, []byte("media"), 0600); err != nil {
			return err
		}
	}
	return nil
}
func quiet(string, ...any) {}

func TestModelsWAVContract(t *testing.T) {
	r := mediaRunner(t)
	for _, tc := range []struct {
		name, duration, rate, codec, format string
		channels                            int
		valid                               bool
	}{
		{"mono", "6", "22050", "pcm_s16le", "wav", 1, true},
		{"stereo", "6.099", "48000", "pcm_f32le", "wav", 2, true},
		{"long", "6.101", "48000", "pcm_s16le", "wav", 2, false},
		{"nan", "NaN", "48000", "pcm_s16le", "wav", 2, false},
		{"inf", "+Inf", "48000", "pcm_s16le", "wav", 2, false},
		{"zero", "0", "48000", "pcm_s16le", "wav", 2, false},
		{"rate", "6", "0", "pcm_s16le", "wav", 2, false},
		{"channels", "6", "48000", "pcm_s16le", "wav", 0, false},
		{"format", "6", "48000", "pcm_s16le", "mp3", 2, false},
		{"codec", "6", "48000", "mp3", "wav", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "result.wav")
			data := fmt.Sprintf(`{"streams":[{"duration":%q,"sample_rate":%q,"channels":%d,"codec_name":%q}],"format":{"format_name":%q}}`, tc.duration, tc.rate, tc.channels, tc.codec, tc.format)
			if err := os.WriteFile(file, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := modelWAV(context.Background(), r, file, 6); (err == nil) != tc.valid {
				t.Fatalf("valid=%v: %v", tc.valid, err)
			}
		})
	}
}

func TestModelsDisabledAndDSP(t *testing.T) {
	r := mediaRunner(t)
	for _, enabled := range []bool{false, true} {
		cfg := config.DedupCfg{AudioTimbre: config.AudioTimbreCfg{Enabled: enabled, Fallback: "dsp"}}
		out, rep, err := ProcessWithModels(context.Background(), r, cfg, "master.mp4", t.TempDir(), "", quiet, nil)
		if err != nil || rep.Stage != "" || rep.Fallback != "" || (out == "master.mp4") == enabled {
			t.Fatalf("%s %+v %v", out, rep, err)
		}
	}
}

func TestModelsFailures(t *testing.T) {
	boom := errors.New("model failed")
	for _, mode := range []string{"nil", "separate", "cancel", "missing", "bad-vocals", "bad-bgm", "duration", "rate", "channels", "convert", "bad-vc", "cancel-vc", "missing-vc", "voices"} {
		t.Run(mode, func(t *testing.T) {
			r := mediaRunner(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cfg := config.DedupCfg{AudioTimbre: config.AudioTimbreCfg{Enabled: true, Fallback: "dsp"}}
			cfg.StemSeparation.Enabled = true
			cfg.VoiceConversion.Enabled = mode == "convert" || mode == "bad-vc" || mode == "cancel-vc" || mode == "missing-vc" || mode == "voices"
			cfg.VoiceConversion.VoiceLibraryDir = writeVoiceLib(t, `{"voices":[{"id":"va","file":"a.wav"}]}`)
			if mode == "voices" {
				cfg.VoiceConversion.VoicePick = "fixed"
				cfg.VoiceConversion.FixedVoice = "missing"
			}
			m := fakeModels{separate: func(c context.Context, s, v, b string) (string, error) {
				if mode == "separate" {
					return "cuda", boom
				}
				if mode == "cancel" {
					cancel()
					return "cuda", nil
				}
				if mode == "missing" {
					return "cuda", nil
				}
				if err := mediaWrite(v, b); err != nil {
					return "", err
				}
				if mode == "bad-vocals" {
					os.WriteFile(v, []byte("bad"), 0600)
				}
				if mode == "bad-bgm" {
					os.WriteFile(b, []byte("bad"), 0600)
				}
				if mode == "duration" {
					os.WriteFile(b, []byte(`{"streams":[{"duration":"6.2","sample_rate":"48000","channels":2,"codec_name":"pcm_s16le"}],"format":{"format_name":"wav"}}`), 0600)
				}
				if mode == "rate" {
					os.WriteFile(v, []byte(`{"streams":[{"duration":"6","sample_rate":"0","channels":2,"codec_name":"pcm_s16le"}],"format":{"format_name":"wav"}}`), 0600)
				}
				if mode == "channels" {
					os.WriteFile(v, []byte(`{"streams":[{"duration":"6","sample_rate":"48000","channels":0}]}`), 0600)
				}
				return "cpu", nil
			}, convert: func(c context.Context, s, ref, o string) error {
				if mode == "cancel-vc" {
					cancel()
					return nil
				}
				if mode == "missing-vc" {
					return nil
				}
				if mode == "bad-vc" {
					return os.WriteFile(o, []byte("bad"), 0600)
				}
				return boom
			}}
			var models Models = m
			if mode == "nil" {
				models = nil
			}
			out, rep, err := ProcessWithModels(ctx, r, cfg, "master.mp4", t.TempDir(), "", quiet, models)
			stage := "separate"
			if mode == "convert" || mode == "bad-vc" || mode == "cancel-vc" || mode == "missing-vc" {
				stage = "convert"
			}
			if mode == "voices" {
				stage = "voices"
			}
			if err == nil || out != "master.mp4" || rep.Stage != stage || rep.Fallback != "" || strings.Contains(strings.Join(rep.Layers, ","), "vc") {
				t.Fatalf("%s %+v %v", out, rep, err)
			}
			if stage == "separate" && (rep.Device != "" || len(rep.Layers) != 1) {
				t.Fatalf("false success: %+v", rep)
			}
			if (mode == "cancel" || mode == "cancel-vc") && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel lost: %v", err)
			}
			if (mode == "separate" || mode == "convert") && !errors.Is(err, boom) {
				t.Fatalf("cause lost: %v", err)
			}
		})
	}
}

func TestModelsReferencePitchAndMix(t *testing.T) {
	r := mediaRunner(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "commands")
	t.Setenv("TIMBRE_MEDIA_LOG", log)
	cfg := config.DedupCfg{AudioTimbre: config.AudioTimbreCfg{Enabled: true}}
	cfg.VoiceConversion.Enabled = true
	cfg.VoiceConversion.PitchShiftSemitones = 3
	cfg.VoiceConversion.VoiceLibraryDir = writeVoiceLib(t, `{"voices":[{"id":"va","file":"a.wav"}]}`)
	cfg.VoiceConversion.VoicePick = "fixed"
	cfg.VoiceConversion.FixedVoice = "va"
	calls := 0
	m := fakeModels{separate: func(c context.Context, s, v, b string) (string, error) { calls++; return "cpu", mediaWrite(v, b) }, convert: func(c context.Context, s, ref, o string) error {
		calls++
		if filepath.Base(s) != "vocals.wav" || ref != filepath.Join(cfg.VoiceConversion.VoiceLibraryDir, "a.wav") {
			t.Errorf("inputs %s %s", s, ref)
		}
		return mediaWrite(o)
	}}
	out, rep, err := ProcessWithModels(context.Background(), r, cfg, "master.mp4", dir, "192k", quiet, m)
	if err != nil || out == "master.mp4" || calls != 2 || rep.Voice != "va" || rep.Device != "cpu" || !reflect.DeepEqual(rep.Layers, []string{"dsp", "stem", "vc"}) {
		t.Fatalf("%s %+v %v calls=%d", out, rep, err, calls)
	}
	data, _ := os.ReadFile(log)
	for _, want := range []string{"asetrate=57081.94152", "atempo=0.840896", "amix=inputs=2:duration=first:normalize=0", "-b:a 192k"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %s: %s", want, data)
		}
	}
}

// 中心模型失败即中止任务:母带路径与字节都不变,报告不得出现降级层。
func TestModelsFailureLeavesMasterBytesIntact(t *testing.T) {
	for _, stage := range []string{"separate", "convert"} {
		t.Run(stage, func(t *testing.T) {
			r := mediaRunner(t)
			dir := t.TempDir()
			master := filepath.Join(dir, "master.mp4")
			original := "master bytes that must survive a center model failure"
			if err := os.WriteFile(master, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := config.DedupCfg{AudioTimbre: config.AudioTimbreCfg{Enabled: true, Fallback: "dsp"}}
			cfg.StemSeparation.Enabled = true
			if stage == "convert" {
				cfg.VoiceConversion.Enabled = true
				cfg.VoiceConversion.VoiceLibraryDir = writeVoiceLib(t, `{"voices":[{"id":"va","file":"a.wav"}]}`)
			}
			boom := errors.New("center model unavailable")
			m := fakeModels{separate: func(c context.Context, s, v, b string) (string, error) {
				if stage == "separate" {
					return "", boom
				}
				return "cpu", mediaWrite(v, b)
			}, convert: func(c context.Context, s, ref, o string) error { return boom }}
			out, rep, err := ProcessWithModels(context.Background(), r, cfg, master, dir, "128k", quiet, m)
			if !errors.Is(err, boom) {
				t.Fatalf("cause lost: %v", err)
			}
			if out != master {
				t.Fatalf("master path moved: %s", out)
			}
			if rep.Stage != stage || rep.Fallback != "" {
				t.Fatalf("want stage=%s without fallback: %+v", stage, rep)
			}
			after, rerr := os.ReadFile(master)
			if rerr != nil || string(after) != original {
				t.Fatalf("master bytes changed: %q %v", after, rerr)
			}
		})
	}
}
