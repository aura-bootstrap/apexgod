package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
)

func TestCenterTimbreMissingModelsStopsBeforeLegacySidecar(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		cfg := sourceTestConfig()
		cfg.Dedup.AudioTimbre = config.DefaultCoreProfile().Dedup.AudioTimbre
		cfg.Dedup.AudioTimbre.Enabled = true
		cfg.Dedup.AudioTimbre.StemSeparation.Enabled = !conversion
		cfg.Dedup.AudioTimbre.VoiceConversion.Enabled = conversion
		ops := newFakeSourceOps()
		_, stage, err := prepareSourceVersion(context.Background(), cfg, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw.mp4"}, SourceOptions{RequireCenterModels: true}, ops.sourceVersionOperations, make(chan Event, 128))
		if err == nil || stage != SourceStagePrepare || !strings.Contains(err.Error(), "models") {
			t.Fatalf("stage=%s err=%v", stage, err)
		}
		if len(ops.validates) != 0 || len(ops.probeCalls) != 0 {
			t.Fatal("failed center model gate reached master validation")
		}
	}
}

type centerTimbreSpy struct {
	calls int
}

func (s *centerTimbreSpy) Separate(context.Context, string, string, string) (string, error) {
	s.calls++
	return "", errors.New("unexpected separate")
}

func (s *centerTimbreSpy) Convert(context.Context, string, string, string) error {
	s.calls++
	return errors.New("unexpected convert")
}

func TestCenterTimbreCancellationStopsBeforeModelCalls(t *testing.T) {
	cfg := sourceTestConfig()
	cfg.Dedup.AudioTimbre = config.DefaultCoreProfile().Dedup.AudioTimbre
	cfg.Dedup.AudioTimbre.Enabled = true
	cfg.Dedup.AudioTimbre.StemSeparation.Enabled = true
	models := &centerTimbreSpy{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ops := newFakeSourceOps()
	_, stage, err := prepareSourceVersion(ctx, cfg, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw.mp4"}, SourceOptions{RequireCenterModels: true, TimbreModels: models}, ops.sourceVersionOperations, make(chan Event, 128))
	if !errors.Is(err, context.Canceled) || stage != SourceStagePrepare || models.calls != 0 || len(ops.validates) != 0 || len(ops.probeCalls) != 0 {
		t.Fatalf("stage=%s err=%v calls=%d", stage, err, models.calls)
	}
}

func TestCenterTimbreDisabledNeedsNoModelBinding(t *testing.T) {
	cfg := sourceTestConfig()
	ops := newFakeSourceOps()
	ops.probeDur["raw.mp4"] = 60
	prepared, stage, err := prepareSourceVersion(context.Background(), cfg, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw.mp4"}, SourceOptions{RequireCenterModels: true}, ops.sourceVersionOperations, make(chan Event, 128))
	if err != nil || stage != "" || prepared.source.Path != "raw.mp4" {
		t.Fatalf("stage=%s err=%v prepared=%+v", stage, err, prepared.source)
	}
}
