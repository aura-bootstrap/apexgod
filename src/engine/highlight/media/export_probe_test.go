package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func exportProbeFixture(seconds int) map[string]any {
	duration := strconv.Itoa(seconds)
	return map[string]any{
		"format": map[string]any{"duration": duration, "start_time": "0"},
		"streams": []any{
			map[string]any{"codec_type": "video", "codec_name": "h264", "duration": duration, "start_time": "0", "avg_frame_rate": "25/1", "r_frame_rate": "25/1"},
			map[string]any{"codec_type": "audio", "codec_name": "aac", "duration": duration, "start_time": "0", "sample_rate": "51200"},
		},
	}
}

func exportProbeJSON(t *testing.T, doc map[string]any) string {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exportProbeTracks(doc map[string]any) (map[string]any, map[string]any, map[string]any) {
	streams := doc["streams"].([]any)
	return doc["format"].(map[string]any), streams[0].(map[string]any), streams[1].(map[string]any)
}

func TestVerifyExportDurationsAndCommand(t *testing.T) {
	if ErrInvalidExport.Error() != "highlight_output_duration_invalid" {
		t.Fatalf("unstable sentinel: %v", ErrInvalidExport)
	}
	for _, seconds := range []int{1, 20, 60, 120, 37, 599, 600} {
		t.Run(strconv.Itoa(seconds), func(t *testing.T) {
			doc := exportProbeFixture(seconds)
			format, video, audio := exportProbeTracks(doc)
			format["start_time"], video["start_time"], audio["start_time"] = "0.003", "0.002", "0.001"
			video["avg_frame_rate"] = "30000/1001"
			audio["sample_rate"] = "48000"
			runner := &fakeRunner{stdout: exportProbeJSON(t, doc)}
			info, err := NewClient("unused", "ffprobe tool", runner).VerifyExport(context.Background(), "export file.mp4", seconds)
			if err != nil {
				t.Fatal(err)
			}
			if info.ContainerDurationSec != float64(seconds) || info.VideoDurationSec != float64(seconds) || info.AudioDurationSec != float64(seconds) || info.ContainerStartSec != 0.003 || info.VideoStartSec != 0.002 || info.AudioStartSec != 0.001 {
				t.Fatalf("measured metadata lost: %+v", info)
			}
			if math.Abs(info.FPS-30000.0/1001) > 1e-12 || info.SampleRate != 48000 || math.Abs(info.ToleranceSec-(1001.0/30000+1024.0/48000)) > 1e-12 {
				t.Fatalf("wrong frame tolerance: %+v", info)
			}
			assertSingleCall(t, runner, []string{"ffprobe tool", "-v", "error", "-show_entries", "format=duration,start_time:stream=codec_type,codec_name,duration,start_time,avg_frame_rate,r_frame_rate,sample_rate", "-of", "json", "export file.mp4"})
		})
	}
}

func TestVerifyExportRatesAndStreamOrder(t *testing.T) {
	for _, tc := range []struct {
		fps, sampleRate string
		frame, aacFrame float64
	}{
		{"24/1", "16000", 1.0 / 24, 1024.0 / 16000},
		{"30/1", "44100", 1.0 / 30, 1024.0 / 44100},
		{"60/1", "48000", 1.0 / 60, 1024.0 / 48000},
	} {
		t.Run(tc.fps+"/"+tc.sampleRate, func(t *testing.T) {
			doc := exportProbeFixture(37)
			_, video, audio := exportProbeTracks(doc)
			video["avg_frame_rate"], audio["sample_rate"] = tc.fps, tc.sampleRate
			delete(video, "r_frame_rate")
			delete(audio, "avg_frame_rate")
			doc["streams"] = []any{audio, video}
			info, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", 37)
			if err != nil || math.Abs(info.ToleranceSec-tc.frame-tc.aacFrame) > 1e-12 {
				t.Fatalf("rate/order mismatch: %+v, %v", info, err)
			}
		})
	}
}

func TestVerifyExportAcceptsProbeRoundedSingleFrameStart(t *testing.T) {
	doc := exportProbeFixture(47)
	format, video, audio := exportProbeTracks(doc)
	format["duration"] = "47.034221"
	video["start_time"] = "0.038023"
	video["duration"] = "46.996198"
	video["avg_frame_rate"] = "263/10"
	audio["duration"] = "47.020998"
	audio["sample_rate"] = "44100"
	info, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", 47)
	if err != nil {
		t.Fatalf("ffprobe-rounded single-frame start rejected: %+v, %v", info, err)
	}
	video["start_time"] = "0.038024"
	if _, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", 47); !errors.Is(err, ErrInvalidExport) {
		t.Fatalf("start beyond the probe-rounded frame accepted: %v", err)
	}
}

func TestVerifyExportStrictDriftAtLongTargets(t *testing.T) {
	for _, seconds := range []int{1, 20, 60, 120, 37, 600} {
		for _, delta := range []string{".05", ".049999999999", ".050000000001"} {
			doc := exportProbeFixture(seconds)
			_, video, audio := exportProbeTracks(doc)
			video["duration"] = strconv.Itoa(seconds) + delta
			audio["duration"] = strconv.Itoa(seconds-1) + ".95"
			_, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", seconds)
			wantValid := delta == ".049999999999"
			if (err == nil) != wantValid || (err != nil && !errors.Is(err, ErrInvalidExport)) {
				t.Fatalf("target %d delta %s: %v", seconds, delta, err)
			}
		}
	}
}

func TestVerifyExportTimingBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(map[string]any, map[string]any, map[string]any)
		valid bool
	}{
		{"combined start and duration exceed end tolerance", func(f, v, a map[string]any) {
			f["duration"], v["duration"], a["duration"] = "20.06", "20.06", "20.06"
			f["start_time"], v["start_time"], a["start_time"] = "0.06", "0.04", "0.02"
		}, false},
		{"inclusive end bounds", func(f, v, a map[string]any) {
			f["duration"], v["duration"], a["duration"] = "20", "20.02", "20.04"
			f["start_time"], v["start_time"], a["start_time"] = "0.06", "0.04", "0.02"
		}, true},
		{"container end exceeds", func(f, _, _ map[string]any) { f["start_time"], f["duration"] = "0.03", "20.030000000001" }, false},
		{"video end exceeds", func(_, v, _ map[string]any) { v["start_time"], v["duration"] = "0.03", "20.030000000001" }, false},
		{"audio end exceeds", func(_, _, a map[string]any) { a["start_time"], a["duration"] = "0.02", "20.040000000001" }, false},
		{"inclusive lower duration", func(f, v, a map[string]any) { f["duration"], v["duration"], a["duration"] = "19.94", "19.94", "19.94" }, true},
		{"container long", func(f, _, _ map[string]any) { f["duration"] = "20.060000000001" }, false},
		{"video short", func(_, v, _ map[string]any) { v["duration"] = "19.939999999999" }, false},
		{"audio long", func(_, _, a map[string]any) { a["duration"] = "20.060000000001" }, false},
		{"container short", func(f, _, _ map[string]any) { f["duration"] = "19.939999999999" }, false},
		{"video long", func(_, v, _ map[string]any) { v["duration"] = "20.060000000001" }, false},
		{"audio short", func(_, _, a map[string]any) { a["duration"] = "19.939999999999" }, false},
		{"container start", func(f, _, _ map[string]any) { f["start_time"] = "0.060000000001" }, false},
		{"video start", func(_, v, _ map[string]any) { v["start_time"] = "0.040000000001" }, false},
		{"audio start", func(_, _, a map[string]any) { a["start_time"] = "0.020000000001" }, false},
		{"duration drift below", func(_, v, a map[string]any) { v["duration"], a["duration"] = "20.05", "19.950000000001" }, true},
		{"duration drift exactly 100ms", func(_, v, a map[string]any) { v["duration"], a["duration"] = "20.05", "19.95" }, false},
		{"duration drift exactly 100ms reverse", func(_, v, a map[string]any) { v["duration"], a["duration"] = "19.95", "20.05" }, false},
		{"duration drift above", func(_, v, a map[string]any) { v["duration"], a["duration"] = "20.05", "19.949999999999" }, false},
		{"end drift below", func(_, v, a map[string]any) {
			v["start_time"], v["duration"], a["duration"] = "0.04", "20.02", "19.960000000001"
		}, true},
		{"end drift exactly 100ms", func(_, v, a map[string]any) { v["start_time"], v["duration"], a["duration"] = "0.04", "20.02", "19.96" }, false},
		{"end drift exactly 100ms reverse", func(_, v, a map[string]any) { a["start_time"], v["duration"], a["duration"] = "0.02", "19.96", "20.04" }, false},
		{"end drift above", func(_, v, a map[string]any) {
			v["start_time"], v["duration"], a["duration"] = "0.04", "20.02", "19.959999999999"
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := exportProbeFixture(20)
			f, v, a := exportProbeTracks(doc)
			tc.edit(f, v, a)
			runner := &fakeRunner{stdout: exportProbeJSON(t, doc)}
			info, err := NewClient("", "", runner).VerifyExport(context.Background(), "export.mp4", 20)
			if tc.valid && err != nil {
				t.Fatalf("valid boundary rejected: %v", err)
			}
			if !tc.valid && !errors.Is(err, ErrInvalidExport) {
				t.Fatalf("invalid boundary accepted: %+v, %v", info, err)
			}
			if info.VideoDurationSec == 0 || info.AudioDurationSec == 0 || info.ToleranceSec == 0 {
				t.Fatalf("policy rejection discarded measurements: %+v", info)
			}
		})
	}
}

func TestVerifyExportRejectsMissingAndInvalidMetadata(t *testing.T) {
	for _, track := range []string{"format", "video", "audio"} {
		fields := []string{"duration", "start_time"}
		if track == "video" {
			fields = append(fields, "avg_frame_rate", "codec_name")
		}
		if track == "audio" {
			fields = append(fields, "sample_rate", "codec_name")
		}
		for _, field := range fields {
			for _, value := range []any{nil, "", "N/A", "NaN", "Inf", "-1", "1e999", 20, true} {
				t.Run(fmt.Sprintf("%s/%s/%v", track, field, value), func(t *testing.T) {
					doc := exportProbeFixture(20)
					f, v, a := exportProbeTracks(doc)
					target := map[string]map[string]any{"format": f, "video": v, "audio": a}[track]
					if value == nil {
						delete(target, field)
					} else {
						target[field] = value
					}
					runner := &fakeRunner{stdout: exportProbeJSON(t, doc)}
					if _, err := NewClient("", "", runner).VerifyExport(context.Background(), "out.mp4", 20); !errors.Is(err, ErrInvalidExport) {
						t.Fatalf("invalid metadata accepted: %v", err)
					}
				})
			}
		}
	}
	for _, tc := range []struct{ field, value string }{
		{"avg_frame_rate", "0/1"}, {"avg_frame_rate", "25/0"}, {"avg_frame_rate", "-25/-1"}, {"avg_frame_rate", "25"}, {"avg_frame_rate", "25.0/1"}, {"avg_frame_rate", "1/1/1"}, {"avg_frame_rate", "9223372036854775808/1"},
		{"sample_rate", "0"}, {"sample_rate", "48000.0"}, {"sample_rate", "48000/1"}, {"sample_rate", "2147483648"}, {"codec_name", "mp3"},
	} {
		t.Run(tc.field+"/"+tc.value, func(t *testing.T) {
			doc := exportProbeFixture(20)
			_, v, a := exportProbeTracks(doc)
			if tc.field == "avg_frame_rate" {
				v[tc.field] = tc.value
			} else {
				a[tc.field] = tc.value
			}
			if _, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", 20); !errors.Is(err, ErrInvalidExport) {
				t.Fatalf("accepted: %v", err)
			}
		})
	}
	for _, track := range []string{"format", "video", "audio"} {
		doc := exportProbeFixture(20)
		f, v, a := exportProbeTracks(doc)
		map[string]map[string]any{"format": f, "video": v, "audio": a}[track]["duration"] = "0"
		if _, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", 20); !errors.Is(err, ErrInvalidExport) {
			t.Fatalf("zero %s duration accepted: %v", track, err)
		}
	}
}

func TestVerifyExportNullAndHostileTimestamps(t *testing.T) {
	for _, track := range []string{"format", "video", "audio"} {
		for _, field := range []string{"start_time", "duration"} {
			for _, value := range []any{nil, "-0.000001", "-1e-999", "0e99999999", "0x1p0", strings.Repeat("0", 129)} {
				doc := exportProbeFixture(20)
				f, v, a := exportProbeTracks(doc)
				map[string]map[string]any{"format": f, "video": v, "audio": a}[track][field] = value
				if _, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", 20); !errors.Is(err, ErrInvalidExport) {
					t.Fatalf("%s %s %v accepted: %v", track, field, value, err)
				}
			}
		}
	}
}

func TestVerifyExportTrackCardinality(t *testing.T) {
	for _, kind := range []string{"no streams", "no video", "no audio", "two videos", "two audios", "unknown track", "missing format", "null format"} {
		t.Run(kind, func(t *testing.T) {
			doc := exportProbeFixture(20)
			streams := doc["streams"].([]any)
			switch kind {
			case "no streams":
				delete(doc, "streams")
			case "no video":
				doc["streams"] = streams[1:]
			case "no audio":
				doc["streams"] = streams[:1]
			case "two videos":
				doc["streams"] = append(streams, streams[0])
			case "two audios":
				doc["streams"] = append(streams, streams[1])
			case "unknown track":
				streams[0].(map[string]any)["codec_type"] = "subtitle"
			case "missing format":
				delete(doc, "format")
			case "null format":
				doc["format"] = nil
			}
			if _, err := NewClient("", "", &fakeRunner{stdout: exportProbeJSON(t, doc)}).VerifyExport(context.Background(), "out.mp4", 20); !errors.Is(err, ErrInvalidExport) {
				t.Fatalf("accepted: %v", err)
			}
		})
	}
}

func TestVerifyExportJSONAndOutputBound(t *testing.T) {
	valid := exportProbeJSON(t, exportProbeFixture(20))
	for _, output := range []string{"", "{", "null", "[]", "{}", valid + "{}", valid + "null", valid + "garbage", valid + strings.Repeat(" ", (64<<10)-len(valid)+1)} {
		if _, err := NewClient("", "", &fakeRunner{stdout: output}).VerifyExport(context.Background(), "out.mp4", 20); !errors.Is(err, ErrInvalidExport) {
			t.Fatalf("invalid JSON/length %d accepted: %v", len(output), err)
		}
	}
	output := valid + strings.Repeat(" ", (64<<10)-len(valid))
	if _, err := NewClient("", "", &fakeRunner{stdout: output}).VerifyExport(context.Background(), "out.mp4", 20); err != nil {
		t.Fatalf("bounded valid output rejected: %v", err)
	}
}

func TestVerifyExportInvalidInputDoesNotRun(t *testing.T) {
	for _, tc := range []struct {
		path    string
		seconds int
	}{{"", 20}, {" \t", 20}, {"bad\x00path", 20}, {"out.mp4", 0}, {"out.mp4", -1}, {"out.mp4", 601}} {
		runner := &fakeRunner{}
		if _, err := NewClient("", "", runner).VerifyExport(context.Background(), tc.path, tc.seconds); !errors.Is(err, ErrInvalidExport) {
			t.Fatalf("invalid input accepted: %v", err)
		}
		if len(runner.calls) != 0 {
			t.Fatal("invalid input started runner")
		}
	}
}

func TestVerifyExportRunnerFailureAndCancellation(t *testing.T) {
	for _, cause := range []error{errRunner, context.Canceled, context.DeadlineExceeded} {
		runner := &fakeRunner{stdout: exportProbeJSON(t, exportProbeFixture(20)), err: cause}
		_, err := NewClient("", "", runner).VerifyExport(context.Background(), "out.mp4", 20)
		if !errors.Is(err, ErrInvalidExport) || !errors.Is(err, cause) {
			t.Fatalf("error identity lost: %v", err)
		}
	}
	for _, deadline := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if deadline {
			cancel()
			ctx, cancel = context.WithDeadline(context.Background(), time.Unix(0, 0))
		}
		cancel()
		runner := &fakeRunner{}
		_, err := NewClient("", "", runner).VerifyExport(ctx, "out.mp4", 20)
		if !errors.Is(err, ErrInvalidExport) || !errors.Is(err, ctx.Err()) || len(runner.calls) != 0 {
			t.Fatalf("canceled input ran or lost cause: %v, calls %d", err, len(runner.calls))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &fakeRunner{runHook: func(context.Context, ...string) (string, string, error) { cancel(); return "{}", "", errRunner }}
	_, err := NewClient("", "", runner).VerifyExport(ctx, "out.mp4", 20)
	if !errors.Is(err, ErrInvalidExport) || !errors.Is(err, context.Canceled) || !errors.Is(err, errRunner) {
		t.Fatalf("in-flight cancellation lost: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	runner.runHook = func(context.Context, ...string) (string, string, error) {
		cancel2()
		return exportProbeJSON(t, exportProbeFixture(20)), "", nil
	}
	if _, err := NewClient("", "", runner).VerifyExport(ctx2, "out.mp4", 20); !errors.Is(err, context.Canceled) || !errors.Is(err, ErrInvalidExport) {
		t.Fatalf("runner success hid cancellation: %v", err)
	}
}
