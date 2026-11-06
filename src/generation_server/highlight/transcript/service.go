package transcript

import (
	"context"
	"strings"

	"fengshen-slicer/generation_server/highlight/domain"
)

type ProgressFunc func(message string, percent int)

type Transcriber interface {
	Transcribe(context.Context, domain.Episode, ProgressFunc) (domain.Transcript, error)
}

type SidecarLoader func(domain.Episode) (domain.Transcript, bool)

type Service struct {
	Backend     Transcriber
	Cache       *PersistentCache
	Sidecar     SidecarLoader
	Identity    func() string
	Diagnostics func(domain.Diagnostic)
}

func (s *Service) Transcribe(ctx context.Context, episode domain.Episode, progress ProgressFunc) (domain.Transcript, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transcript{}, err
	}
	if s.Sidecar != nil {
		if sidecar, ok := s.Sidecar(episode); ok && usable(sidecar) {
			return sidecar, nil
		}
		s.diagnose(domain.Diagnostic{Code: "sidecar_unavailable", Message: "有效同名字幕不可用，继续尝试缓存或本地转写", EpisodeNumber: episode.EpisodeNumber})
	}
	if s.Backend == nil {
		return domain.Transcript{}, &InvalidResultError{}
	}
	identity := ""
	if s.Identity != nil {
		identity = s.Identity()
	} else if identified, ok := s.Backend.(interface{ Identity() string }); ok {
		identity = identified.Identity()
	}
	if s.Cache != nil && identity != "" {
		if cached, ok := s.Cache.Load(episode.VideoPath, identity); ok {
			return cached, nil
		}
	}
	result, err := s.Backend.Transcribe(ctx, episode, progress)
	if err != nil {
		return domain.Transcript{}, err
	}
	if !usable(result) || identity == "" || result.Source != identity {
		return domain.Transcript{}, &InvalidResultError{}
	}
	if s.Cache != nil {
		if err := s.Cache.Store(episode.VideoPath, identity, result); err != nil {
			return domain.Transcript{}, err
		}
	}
	return result, nil
}

func (s *Service) diagnose(diagnostic domain.Diagnostic) {
	if s.Diagnostics != nil {
		s.Diagnostics(diagnostic)
	}
}

func usable(result domain.Transcript) bool {
	return strings.TrimSpace(result.Source) != "" && (len(result.Items) > 0 || result.ConfirmedNoSpeech) && result.Validate() == nil
}

// ConfirmNoSpeech applies the visual-only evidence gate. Empty ASR output,
// unknown sources and unreliable VAD statistics are never promoted to success.
func ConfirmNoSpeech(source string, evidence *domain.NoSpeechEvidence) (domain.Transcript, bool) {
	if strings.TrimSpace(source) == "" || evidence == nil || !evidence.Reliable || strings.TrimSpace(evidence.Backend) == "" {
		return domain.Transcript{}, false
	}
	result := domain.Transcript{Source: source, ConfirmedNoSpeech: true, NoSpeechEvidence: evidence}
	return result, result.Validate() == nil
}

type InvalidResultError struct{}

func (*InvalidResultError) Error() string { return "转写结果无效或来源不明确" }
