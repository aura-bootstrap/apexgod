package transcript

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
)

func TestStreamFailureNativeExceptionAllowlist(t *testing.T) {
	cause := errors.New("private path and native what() must not escape")
	err := NewStreamFailure("center_result_invalid/native_exception", cause)
	if got := StreamFailureCode(err); got != "center_result_invalid/native_exception" {
		t.Fatalf("native exception code = %q", got)
	}
	if err.Error() != "center_result_invalid/native_exception" {
		t.Fatalf("unsafe diagnostic: %q", err.Error())
	}
	for _, code := range []string{"native_exception", "center_result_invalid/native_exception private", "center_result_invalid/std::range_error"} {
		if got := StreamFailureCode(NewStreamFailure(code, cause)); got != "center_stream_protocol_error" {
			t.Fatalf("unsafe code %q became %q", code, got)
		}
	}
}

// sidecarBackend 记录中心后端是否被调用:字幕命中时必须一次都不调用。
type sidecarBackend struct {
	preparedCalls int
	plainCalls    int
	err           error
}

func (b *sidecarBackend) Transcribe(context.Context, domain.Episode, ProgressFunc) (domain.Transcript, error) {
	b.plainCalls++
	if b.err != nil {
		return domain.Transcript{}, b.err
	}
	return domain.Transcript{Source: "model-center:whisper-batch", Items: []domain.TranscriptItem{{StartSec: 0, EndSec: 1, Text: "中心转写"}}}, nil
}

func (b *sidecarBackend) TranscribeWithAudio(context.Context, domain.Episode, audio.PreparedAudio, ProgressFunc) (domain.Transcript, error) {
	b.preparedCalls++
	if b.err != nil {
		return domain.Transcript{}, b.err
	}
	return domain.Transcript{Source: "model-center:whisper-batch", Items: []domain.TranscriptItem{{StartSec: 0, EndSec: 1, Text: "中心转写"}}}, nil
}

func writeSidecarEpisode(t *testing.T, subtitle string) domain.Episode {
	t.Helper()
	path := filepath.Join(t.TempDir(), "第1集.mp4")
	if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if subtitle != "" {
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), "第1集.srt"), []byte(subtitle), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return domain.Episode{EpisodeNumber: 1, VideoPath: path}
}

func TestSidecarTranscriberSkipsCenterOnSubtitleHit(t *testing.T) {
	episode := writeSidecarEpisode(t, "1\n00:00:01,000 --> 00:00:03,000\n同名字幕。\n")
	backend := &sidecarBackend{}
	wrapper := &SidecarTranscriber{Backend: backend}
	prepared := audio.PreparedAudio{SourceVideoPath: episode.VideoPath, DurationSec: 10, MediaDurationSec: 10}
	result, err := wrapper.TranscribeWithAudio(context.Background(), episode, prepared, nil)
	if err != nil {
		t.Fatal(err)
	}
	if backend.preparedCalls != 0 || backend.plainCalls != 0 {
		t.Fatalf("字幕命中仍调用中心后端: %+v", backend)
	}
	if len(result.Items) != 1 || result.Items[0].Text != "同名字幕。" {
		t.Fatalf("字幕内容错误: %+v", result)
	}
	if result.Source != "sidecar:"+filepath.Join(filepath.Dir(episode.VideoPath), "第1集.srt") {
		t.Fatalf("字幕来源身份错误: %q", result.Source)
	}
}

func TestSidecarTranscriberFallsBackToCenter(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		subtitle string
		duration float64
	}{
		{name: "no_sidecar", subtitle: "", duration: 10},
		// 字幕整段落在音轨之外:裁剪后为空,不得当作有效转写。
		{name: "beyond_audio", subtitle: "1\n00:00:20,000 --> 00:00:25,000\n越界字幕。\n", duration: 10},
		{name: "empty_text", subtitle: "1\n00:00:01,000 --> 00:00:03,000\n \n", duration: 10},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			episode := writeSidecarEpisode(t, testCase.subtitle)
			backend := &sidecarBackend{}
			wrapper := &SidecarTranscriber{Backend: backend}
			prepared := audio.PreparedAudio{SourceVideoPath: episode.VideoPath, DurationSec: testCase.duration, MediaDurationSec: testCase.duration}
			result, err := wrapper.TranscribeWithAudio(context.Background(), episode, prepared, nil)
			if err != nil {
				t.Fatal(err)
			}
			if backend.preparedCalls != 1 {
				t.Fatalf("字幕不可用未落到中心预备音轨接口: %+v", backend)
			}
			if result.Source != "model-center:whisper-batch" {
				t.Fatalf("中心转写来源错误: %+v", result)
			}
		})
	}
}

// 字幕时间轴超出音轨的部分必须裁掉,否则整集会被判时间轴漂移。
func TestSidecarTranscriberClipsToPreparedDuration(t *testing.T) {
	episode := writeSidecarEpisode(t, "1\n00:00:01,000 --> 00:00:08,000\n跨界字幕。\n\n2\n00:00:09,000 --> 00:00:12,000\n整段越界。\n")
	backend := &sidecarBackend{}
	wrapper := &SidecarTranscriber{Backend: backend}
	prepared := audio.PreparedAudio{SourceVideoPath: episode.VideoPath, DurationSec: 10, MediaDurationSec: 5}
	result, err := wrapper.TranscribeWithAudio(context.Background(), episode, prepared, nil)
	if err != nil {
		t.Fatal(err)
	}
	if backend.preparedCalls != 0 {
		t.Fatalf("裁剪后仍有效却调用中心: %+v", backend)
	}
	if len(result.Items) != 1 || result.Items[0].EndSec != 5 {
		t.Fatalf("字幕未按音轨时长裁剪: %+v", result.Items)
	}
}

func TestSidecarTranscriberPlainInterface(t *testing.T) {
	episode := writeSidecarEpisode(t, "1\n00:00:01,000 --> 00:00:03,000\n同名字幕。\n")
	backend := &sidecarBackend{}
	wrapper := &SidecarTranscriber{Backend: backend}
	if _, err := wrapper.Transcribe(context.Background(), episode, nil); err != nil {
		t.Fatal(err)
	}
	if backend.plainCalls != 0 || backend.preparedCalls != 0 {
		t.Fatalf("无预备音轨时字幕命中仍调用中心: %+v", backend)
	}
	missing := writeSidecarEpisode(t, "")
	if _, err := wrapper.Transcribe(context.Background(), missing, nil); err != nil {
		t.Fatal(err)
	}
	if backend.plainCalls != 1 {
		t.Fatalf("无预备音轨且无字幕未落到中心普通接口: %+v", backend)
	}
}

func TestSidecarTranscriberHonorsCancellation(t *testing.T) {
	episode := writeSidecarEpisode(t, "1\n00:00:01,000 --> 00:00:03,000\n同名字幕。\n")
	backend := &sidecarBackend{err: errors.New("不应被调用")}
	wrapper := &SidecarTranscriber{Backend: backend}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := wrapper.TranscribeWithAudio(ctx, episode, audio.PreparedAudio{DurationSec: 10}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消未优先返回: %v", err)
	}
	if backend.preparedCalls != 0 || backend.plainCalls != 0 {
		t.Fatalf("取消后仍调用中心: %+v", backend)
	}
}
