package transcript

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	if got := StreamFailureCode(NewStreamFailure("center_spool_full", cause)); got != "center_spool_full" {
		t.Fatalf("capacity code = %q", got)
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

type sidecarStreamBackend struct {
	calls int
}

func (b *sidecarStreamBackend) Identity() string { return "model-center:whisper-stream" }

func (b *sidecarStreamBackend) TranscribeStream(_ context.Context, episode domain.Episode, _ audio.PreparedAudio, _ StreamOptions, emit func(StreamCommit) error) error {
	b.calls++
	if emit != nil {
		return emit(StreamCommit{EpisodeNumber: episode.EpisodeNumber, Revision: 1, CommittedThroughSec: 10, Items: []domain.TranscriptItem{{StartSec: 0, EndSec: 1, Text: "中心转写"}}, Final: true})
	}
	return nil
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

func TestSidecarStreamingTranscriberSkipsCenterAndCommitsCompleteTimeline(t *testing.T) {
	episode := writeSidecarEpisode(t, "1\n00:00:01,000 --> 00:00:08,000\n同名字幕。\n\n2\n00:00:09,000 --> 00:00:12,000\n整段越界。\n")
	backend := &sidecarStreamBackend{}
	wrapper := &SidecarStreamingTranscriber{Backend: backend}
	prepared := audio.PreparedAudio{DurationSec: 10, MediaDurationSec: 5}
	if identity := wrapper.IdentityForEpisode(episode, prepared); !strings.HasPrefix(identity, "sidecar:") {
		t.Fatalf("sidecar 来源身份错误: %q", identity)
	}
	var commits []StreamCommit
	err := wrapper.TranscribeStream(context.Background(), episode, prepared, DefaultStreamOptions(), func(commit StreamCommit) error {
		commits = append(commits, commit)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if backend.calls != 0 {
		t.Fatalf("流式字幕命中仍调用中心: %d", backend.calls)
	}
	if len(commits) != 1 || !commits[0].Final || commits[0].Revision != 1 || commits[0].CommittedThroughSec != 5 || len(commits[0].Items) != 1 || commits[0].Items[0].EndSec != 5 {
		t.Fatalf("流式 sidecar 提交不完整: %+v", commits)
	}
}

func TestSidecarStreamingTranscriberFallsBackAndPropagatesEmitError(t *testing.T) {
	missing := writeSidecarEpisode(t, "")
	backend := &sidecarStreamBackend{}
	wrapper := &SidecarStreamingTranscriber{Backend: backend}
	if identity := wrapper.IdentityForEpisode(missing, audio.PreparedAudio{DurationSec: 10}); identity != "model-center:whisper-stream" {
		t.Fatalf("缺少 sidecar 时中心来源身份错误: %q", identity)
	}
	if err := wrapper.TranscribeStream(context.Background(), missing, audio.PreparedAudio{DurationSec: 10}, DefaultStreamOptions(), nil); err != nil {
		t.Fatal(err)
	}
	if backend.calls != 1 {
		t.Fatalf("缺少 sidecar 未回落中心: %d", backend.calls)
	}

	episode := writeSidecarEpisode(t, "1\n00:00:01,000 --> 00:00:03,000\n同名字幕。\n")
	emitErr := errors.New("submit failed")
	if err := wrapper.TranscribeStream(context.Background(), episode, audio.PreparedAudio{DurationSec: 10}, DefaultStreamOptions(), func(StreamCommit) error { return emitErr }); !errors.Is(err, emitErr) {
		t.Fatalf("sidecar 提交错误被吞掉: %v", err)
	}
	if backend.calls != 1 {
		t.Fatalf("sidecar 提交失败后不应再调用中心: %d", backend.calls)
	}
}

func TestSidecarStreamingTranscriberHonorsCancellation(t *testing.T) {
	episode := writeSidecarEpisode(t, "1\n00:00:01,000 --> 00:00:03,000\n同名字幕。\n")
	backend := &sidecarStreamBackend{}
	wrapper := &SidecarStreamingTranscriber{Backend: backend}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := wrapper.TranscribeStream(ctx, episode, audio.PreparedAudio{DurationSec: 10}, DefaultStreamOptions(), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消未优先返回: %v", err)
	}
	if backend.calls != 0 {
		t.Fatalf("取消后仍调用中心: %d", backend.calls)
	}
}

func TestLoadSidecarStrictDistinguishesAbsentInvalidAndVTT(t *testing.T) {
	episode := writeSidecarEpisode(t, "")
	if _, found, err := LoadSidecarStrict(episode); found || err != nil {
		t.Fatalf("absent sidecar: found=%t err=%v", found, err)
	}
	base := strings.TrimSuffix(episode.VideoPath, filepath.Ext(episode.VideoPath))
	if err := os.WriteFile(base+".vtt", []byte("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nVTT 字幕\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, found, err := LoadSidecarStrict(episode)
	if err != nil || !found || len(result.Items) != 1 || result.Items[0].Text != "VTT 字幕" {
		t.Fatalf("VTT strict load: %+v found=%t err=%v", result, found, err)
	}
	if err := os.WriteFile(base+".srt", []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, found, err := LoadSidecarStrict(episode); !found || err == nil {
		t.Fatalf("higher-priority bad SRT was hidden by valid VTT: found=%t err=%v", found, err)
	}
	if err := os.WriteFile(base+".srt", []byte("1\n00:00:01,000 --> 00:00:01,000\n零长度\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, found, err := LoadSidecarStrict(episode); !found || err == nil {
		t.Fatalf("invalid timeline was accepted: found=%t err=%v", found, err)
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
