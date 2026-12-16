package userapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/user/config"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
)

func removeTestCapability() integration.RuntimeCapability {
	return subtitleCenterTestCapability(integration.SceneSubtitleRemove, "vsr-runner", integration.SubtitleRemoveProtocol, 3)
}

func removeTestBinding() highlightclient.Binding {
	capability := removeTestCapability()
	return highlightclient.Binding{Binding: *capability.Binding, Component: *capability.Component}
}

func TestSubtitleRemoveAndRemasterPlans(t *testing.T) {
	cfg := config.DefaultLocal()
	cfg.Subtitle.Processing.Mode = string(subtitleproc.ModeRemove)
	removeCaps := integration.RuntimeCapabilities{Schema: 1, Capabilities: []integration.RuntimeCapability{removeTestCapability()}}
	plan, err := standardSubtitleCenterPlan(cfg, removeCaps)
	if err != nil || plan == nil || plan.Remove.Binding.Scene != integration.SceneSubtitleRemove || plan.Transcribe.Binding.Scene != "" {
		t.Fatalf("remove plan = %+v, %v", plan, err)
	}
	if _, err = standardSubtitleCenterPlan(cfg, integration.RuntimeCapabilities{Schema: 1}); !errors.Is(err, integration.ErrCenterBindingMissing) {
		t.Fatalf("missing remove capability: %v", err)
	}
	cfg.Subtitle.Processing.Mode = string(subtitleproc.ModeRemaster)
	if _, err = standardSubtitleCenterPlan(cfg, removeCaps); !errors.Is(err, integration.ErrCenterBindingMissing) {
		t.Fatalf("remaster without ASR: %v", err)
	}
	removeCaps.Capabilities = append(removeCaps.Capabilities, subtitleCenterTestCapability("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol, 1))
	plan, err = standardSubtitleCenterPlan(cfg, removeCaps)
	if err != nil || plan == nil || plan.Transcribe.Binding.Scene != "highlight.transcribe" {
		t.Fatalf("remaster plan = %+v, %v", plan, err)
	}
}

func TestStandardCenterSubtitleJournalResumesFailedJobs(t *testing.T) {
	snapshot := config.FrozenCenterTimbre{Schema: 1, Bindings: []config.CenterExecutionBinding{}}
	plan := &subtitleCenterPlan{Remove: removeTestBinding()}
	work := t.TempDir()
	journal, err := openCenterTimbreSubtitleJournal(work, "1", snapshot, plan)
	if err != nil {
		t.Fatal(err)
	}
	if err = journal.begin(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err = journal.record(integration.RuntimeSnapshot{
		ID: "failed-job", TaskID: "1", SessionID: "session", RequestID: "request",
		Binding: plan.Remove.Binding, BodySHA256: strings.Repeat("e", 64),
		State: "failed", Code: "subtitle_remove_failed", Cursor: 51,
		CreatedAt: now, StartedAt: now, FinishedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = openCenterTimbreSubtitleJournal(work, "1", snapshot, plan); err != nil {
		t.Fatalf("subtitle jobs blocked standard task resume: %v", err)
	}
}

func TestHighlightRemovePlanUsesFrozenBindings(t *testing.T) {
	cfg := config.DefaultLocal()
	cfg.Subtitle.Processing.Mode = string(subtitleproc.ModeRemaster)
	remove := removeTestBinding()
	transcribeCapability := subtitleCenterTestCapability("highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol, 1)
	frozen := []config.CenterExecutionBinding{
		{Binding: remove.Binding, Component: remove.Component},
		{Binding: *transcribeCapability.Binding, Component: *transcribeCapability.Component},
	}
	plan, err := highlightSubtitleCenterPlan(cfg, integration.RuntimeCapabilities{}, frozen)
	if err != nil || plan == nil || plan.Remove != remove {
		t.Fatalf("frozen plan = %+v, %v", plan, err)
	}
	changed := *plan
	changed.Remove.Binding.Revision++
	if sameSubtitleCenterPlan(*plan, changed) {
		t.Fatal("same plan ignored remove binding")
	}
	first, err := subtitleCenterJournalHash("base", plan, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := subtitleCenterJournalHash("base", &changed, false)
	if err != nil || first == second || first == "base" {
		t.Fatalf("journal hashes %q %q, %v", first, second, err)
	}
}

type replaceableRemoveBackend struct{ calls int }

func (b *replaceableRemoveBackend) RemoveVideo(_ context.Context, input, output, mode, ocr string, band float64, progress func(float64) error) error {
	b.calls++
	if input == "" || output == "" || mode == "" || !strings.HasPrefix(ocr, "PP_OCRv5_") {
		return errors.New("invalid input")
	}
	if progress != nil {
		return progress(1)
	}
	return nil
}

func TestPureRemoveCenterReplaceUsesFreshSession(t *testing.T) {
	oldBackend, nextBackend := &replaceableRemoveBackend{}, &replaceableRemoveBackend{}
	plan := subtitleCenterPlan{Remove: removeTestBinding()}
	adapter, err := newReplaceableSubtitleCenter(&subtitleCenterState{sessionID: "old", plan: plan, cleaner: oldBackend}, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if adapter.options().Cleaner == nil {
		t.Fatal("routing cleaner was not injected")
	}
	if err = adapter.RemoveVideo(context.Background(), "in.mp4", "out.mp4", "sttn-auto", "PP_OCRv5_SERVER", .75, nil); err != nil {
		t.Fatal(err)
	}
	if err = adapter.Replace(&subtitleCenterState{sessionID: "next", plan: plan, cleaner: nextBackend}); err != nil {
		t.Fatal(err)
	}
	if err = adapter.RemoveVideo(context.Background(), "in.mp4", "out.mp4", "sttn-auto", "PP_OCRv5_SERVER", .75, nil); err != nil {
		t.Fatal(err)
	}
	if oldBackend.calls != 1 || nextBackend.calls != 1 {
		t.Fatalf("calls old=%d next=%d", oldBackend.calls, nextBackend.calls)
	}
	changed := plan
	changed.Remove.Binding.Revision++
	if err = adapter.Replace(&subtitleCenterState{sessionID: "bad", plan: changed, cleaner: nextBackend}); err == nil {
		t.Fatal("replace accepted a different remove binding")
	}
}
