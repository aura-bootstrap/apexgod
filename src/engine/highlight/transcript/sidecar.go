package transcript

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/subtitle"
)

func LoadSidecar(episode domain.Episode) (domain.Transcript, bool) {
	result, found, err := LoadSidecarStrict(episode)
	if err != nil || !found {
		return domain.Transcript{}, false
	}
	return result, true
}

// LoadSidecarStrict distinguishes absence from a present but unreadable, empty
// or invalid sidecar. Analysis keeps LoadSidecar's legacy ASR fallback; remaster
// uses this strict form so bad user-authored subtitles are never hidden by ASR.
func LoadSidecarStrict(episode domain.Episode) (domain.Transcript, bool, error) {
	base := strings.TrimSuffix(episode.VideoPath, filepath.Ext(episode.VideoPath))
	for _, extension := range []string{".srt", ".vtt"} {
		path := base + extension
		if _, err := os.Lstat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return domain.Transcript{}, true, fmt.Errorf("sidecar %s: %w", path, err)
		}
		result, err := subtitle.Parse(path, "sidecar:"+path)
		if err != nil {
			return domain.Transcript{}, true, fmt.Errorf("sidecar %s: %w", path, err)
		}
		if !usable(result) {
			return domain.Transcript{}, true, fmt.Errorf("sidecar %s: 字幕为空或时间轴无效", path)
		}
		return result, true, nil
	}
	return domain.Transcript{}, false, nil
}

// SidecarTranscriber 在中心转写之前尝试同名字幕。字幕不是模型推理,命中即完全
// 跳过中心调用;未命中则原样落到中心后端。只包批处理链:流式链按窗口提交,
// 不接受整份字幕。
type SidecarTranscriber struct {
	Backend Transcriber
}

var _ Transcriber = (*SidecarTranscriber)(nil)
var _ PreparedAudioTranscriber = (*SidecarTranscriber)(nil)

func (s *SidecarTranscriber) Transcribe(ctx context.Context, episode domain.Episode, progress ProgressFunc) (domain.Transcript, error) {
	return s.transcribe(ctx, episode, nil, progress)
}

func (s *SidecarTranscriber) TranscribeWithAudio(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, progress ProgressFunc) (domain.Transcript, error) {
	return s.transcribe(ctx, episode, &prepared, progress)
}

func (s *SidecarTranscriber) transcribe(ctx context.Context, episode domain.Episode, prepared *audio.PreparedAudio, progress ProgressFunc) (domain.Transcript, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transcript{}, err
	}
	if sidecar, ok := LoadSidecar(episode); ok {
		sidecar = clipSidecarToPrepared(sidecar, prepared)
		if usable(sidecar) {
			return sidecar, nil
		}
	}
	if prepared != nil {
		if backend, ok := s.Backend.(PreparedAudioTranscriber); ok {
			return backend.TranscribeWithAudio(ctx, episode, *prepared, progress)
		}
	}
	return s.Backend.Transcribe(ctx, episode, progress)
}

type SidecarStreamingTranscriber struct {
	Backend StreamingTranscriber
}

var _ StreamingTranscriber = (*SidecarStreamingTranscriber)(nil)

func (s *SidecarStreamingTranscriber) TranscribeStream(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, options StreamOptions, emit func(StreamCommit) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if sidecar, ok := loadStreamSidecar(episode, prepared); ok {
		duration := prepared.DurationSec
		if prepared.MediaDurationSec > 0 && prepared.MediaDurationSec < duration {
			duration = prepared.MediaDurationSec
		}
		if emit != nil {
			return emit(StreamCommit{EpisodeNumber: episode.EpisodeNumber, Revision: 1, CommittedThroughSec: duration, Items: sidecar.Items, Final: true})
		}
		return nil
	}
	return s.Backend.TranscribeStream(ctx, episode, prepared, options, emit)
}

func (s *SidecarStreamingTranscriber) IdentityForEpisode(episode domain.Episode, prepared audio.PreparedAudio) string {
	if sidecar, ok := loadStreamSidecar(episode, prepared); ok {
		return sidecar.Source
	}
	return s.Identity()
}

func loadStreamSidecar(episode domain.Episode, prepared audio.PreparedAudio) (domain.Transcript, bool) {
	sidecar, ok := LoadSidecar(episode)
	if !ok {
		return domain.Transcript{}, false
	}
	sidecar = clipSidecarToPrepared(sidecar, &prepared)
	return sidecar, usable(sidecar)
}

func (s *SidecarStreamingTranscriber) Identity() string {
	if backend, ok := s.Backend.(interface{ Identity() string }); ok {
		return backend.Identity()
	}
	return ""
}

// 字幕时间轴可能超出实际音轨(容器声明时长与解码时长不一致),超出部分必须裁掉,
// 否则 audio.ValidateTimeline 会把整集判为时间轴漂移。
func clipSidecarToPrepared(result domain.Transcript, prepared *audio.PreparedAudio) domain.Transcript {
	if prepared == nil {
		return result
	}
	duration := prepared.DurationSec
	if prepared.MediaDurationSec > 0 && prepared.MediaDurationSec < duration {
		duration = prepared.MediaDurationSec
	}
	items := make([]domain.TranscriptItem, 0, len(result.Items))
	for _, item := range result.Items {
		if item.StartSec >= duration {
			continue
		}
		if item.EndSec > duration {
			item.EndSec = duration
		}
		words := make([]domain.TranscriptWord, 0, len(item.Words))
		for _, word := range item.Words {
			if word.StartSec >= duration {
				continue
			}
			if word.EndSec > duration {
				word.EndSec = duration
			}
			words = append(words, word)
		}
		item.Words = words
		items = append(items, item)
	}
	result.Items = items
	return result
}
