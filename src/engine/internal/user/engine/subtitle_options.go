package engine

import (
	"context"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/shared/subtitletext"
	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func subtitleProgressContext(ctx context.Context, events chan<- Event, taskID int) context.Context {
	return subtitleproc.WithProgress(ctx, func(update subtitleproc.Progress) {
		emitSubtitleStageProgress(events, taskID, update)
	})
}

func emitSubtitleStageProgress(events chan<- Event, taskID int, update subtitleproc.Progress) {
	message := update.Stage
	if message == "" {
		message = update.StageID
	}
	emit(events, Event{
		Type: EvStageProgress, TaskID: taskID, StageID: update.StageID, Pct: update.Pct, Msg: message,
		StagePct: update.StagePct, FramesDone: update.FramesDone, FramesTotal: update.FramesTotal,
		EventsDone: update.EventsDone, EventsTotal: update.EventsTotal, CuesDone: update.CuesDone,
		CuesTotal: update.CuesTotal, SegmentIndex: update.SegmentIndex, SegmentCount: update.SegmentCount,
		CacheHit: update.CacheHit,
	})
}

func emitTraditionalComposeProgress(events chan<- Event, taskID int, pct float64, subtitles bool) {
	if subtitles {
		emit(events, Event{Type: EvTaskProgress, TaskID: taskID, Pct: -1, Msg: "传统合成中…", StageID: "traditional_generate"})
		return
	}
	emit(events, Event{Type: EvTaskProgress, TaskID: taskID, Pct: pct})
}

type SubtitleTranscriptResolver interface {
	SubtitleTranscript(sourcePath string) (domain.Transcript, bool)
}

type SubtitleOptions struct {
	Cues                  subtitleproc.CueProvider
	Cleaner               subtitleproc.Cleaner
	Rewriter              subtitletext.Rewriter
	Transcripts           SubtitleTranscriptResolver
	PrepareSubtitleSource func(context.Context, SourceVersion) (SourceVersion, error)
}

// AttachSource snapshots analysis evidence before queueing. The returned
// transcript and all word slices are independent of the collector and of later
// center-session recovery.
func (o SubtitleOptions) AttachSource(source SourceVersion) SourceVersion {
	if o.Transcripts == nil || source.SourcePath == "" {
		return source
	}
	transcript, found := o.Transcripts.SubtitleTranscript(source.SourcePath)
	if !found {
		return source
	}
	transcript = cloneSubtitleTranscript(transcript)
	source.SubtitleTranscript = &transcript
	return source
}

func cloneSubtitleTranscript(in domain.Transcript) domain.Transcript {
	out := in
	out.Items = append([]domain.TranscriptItem(nil), in.Items...)
	for i := range out.Items {
		out.Items[i].Words = append([]domain.TranscriptWord(nil), in.Items[i].Words...)
	}
	return out
}

func (o SubtitleOptions) resolve(cfg *config.Config, r *ffmpeg.Runner, workDir string) (*subtitleproc.Processor, error) {
	mode := cfg.Subtitle.ProcessorConfig().Mode
	if mode == "" || mode == subtitleproc.ModeOff {
		return nil, nil
	}
	processor, err := compose.NewSubtitleProcessor(r, workDir)
	if err != nil {
		return nil, err
	}
	processor.Cues = o.Cues
	if o.Cleaner != nil {
		if routed, ok := o.Cleaner.(*subtitleproc.RoutingCleaner); ok && routed.Core == nil {
			routed.Core = processor.Cleaner
			if core, ok := processor.Cleaner.(subtitleproc.CoreCleaner); ok {
				routed.FFmpeg, routed.FFprobe = core.FFmpeg, core.FFprobe
			}
		}
		processor.Cleaner = o.Cleaner
	}
	processor.Rewriter = o.Rewriter
	return processor, nil
}
