package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/shared/sysinfo"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/store"
	"fengshen-slicer/engine/internal/user/timbre"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
	"fengshen-slicer/engine/modelclient/safefs"
)

func taskOverlayEnabled(cfg *config.Config) bool {
	return cfg.Overlay.TopBand.Enabled || cfg.Overlay.BottomBand.Enabled ||
		cfg.Overlay.Title.TopEnabled || cfg.Overlay.Title.BottomEnabled ||
		cfg.Overlay.ScrollingText.TopEnabled || cfg.Overlay.ScrollingText.BottomEnabled
}

func freezeCenterTimbre(selection domain.CenterTimbreConfig, caps integration.RuntimeCapabilities) (config.FrozenCenterTimbre, error) {
	frozen := config.FrozenCenterTimbre{Schema: 1, Separate: selection.Separate, Convert: selection.Convert, Bindings: []config.CenterExecutionBinding{}}
	if selection.Separate || selection.Convert {
		if caps.Schema != 1 {
			return frozen, errors.New("center_identity_unconfirmed")
		}
		for _, scene := range []string{"timbre.separate", "timbre.convert"} {
			if scene == "timbre.separate" && !selection.Separate || scene == "timbre.convert" && !selection.Convert {
				continue
			}
			var found *integration.RuntimeCapability
			for i := range caps.Capabilities {
				if caps.Capabilities[i].Scene == scene {
					if found != nil {
						return frozen, errors.New("center_binding_stale")
					}
					found = &caps.Capabilities[i]
				}
			}
			if found == nil || found.Binding == nil {
				return frozen, errors.New("center_binding_missing")
			}
			if found.Binding.Scene != scene || found.Binding.Validate() != nil {
				return frozen, errors.New("center_binding_stale")
			}
			if found.State != integration.CapabilityAvailable && found.State != integration.CapabilityBusy {
				return frozen, errors.New("center_runtime_unavailable")
			}
			if found.Component == nil || found.Component.Validate(scene) != nil {
				return frozen, errors.New("center_component_missing")
			}
			frozen.Bindings = append(frozen.Bindings, config.CenterExecutionBinding{Binding: *found.Binding, Component: *found.Component})
		}
	}
	return frozen, frozen.Validate()
}

func (s *server) prepareCenterTimbre(w http.ResponseWriter, r *http.Request, cfg *config.Config) (*config.FrozenCenterTimbre, bool) {
	if s.guard != nil {
		if err := s.guard.Check(r.Context()); err != nil {
			modelCenterError(w, 403, "center_authorization_required", "设备授权失败")
			return nil, false
		}
	} else if s.centerTimbreReader == nil {
		modelCenterError(w, 403, "center_authorization_required", "设备授权缺失")
		return nil, false
	}
	metrics := sysinfo.Collect(r.Context())
	if s.runner != nil {
		metrics.Encoder = encoderTier(s.runner, cfg.Encoding.Encoder.Codec)
		metrics.OpenCL = s.openclAvailable()
	}
	info := withClientVer(map[string]any{"band": taskOverlayEnabled(cfg), "target": cfg.VersionsPerProcess, "hw": sysinfo.TaskInfo(metrics)})
	selection, err := s.readCenterTimbre(r.Context(), info)
	if err != nil {
		modelCenterError(w, 403, "center_authorization_required", "授权参数下发失败")
		return nil, false
	}
	var caps integration.RuntimeCapabilities
	if selection.Separate || selection.Convert {
		if err := s.ensureCenter(r.Context()); err != nil {
			code, message := modelCenterDiagnostic(err)
			modelCenterError(w, 503, code, message)
			return nil, false
		}
		caps, err = s.readCenterCapabilities(r.Context())
		if err != nil {
			code, message := modelCenterDiagnostic(err)
			modelCenterError(w, 503, code, message)
			return nil, false
		}
	}
	frozen, err := freezeCenterTimbre(selection, caps)
	if err != nil {
		modelCenterError(w, 503, "center_timbre_invalid", "中心音色执行契约或所需能力不可用")
		return nil, false
	}
	return &frozen, true
}

func openCenterTimbreJournal(workDir, taskID string, snapshot config.FrozenCenterTimbre) (*centerJobJournal, error) {
	return openCenterTimbreSubtitleJournal(workDir, taskID, snapshot, nil)
}

func openCenterTimbreSubtitleJournal(workDir, taskID string, snapshot config.FrozenCenterTimbre, subtitles *subtitleCenterPlan) (*centerJobJournal, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	baseHash, err := catalog.PublicConfigSHA256(snapshot)
	if err != nil {
		return nil, err
	}
	hash, err := subtitleCenterJournalHash(baseHash, subtitles, true)
	if err != nil {
		return nil, err
	}
	j, err := openCenterJobJournalFile(workDir, "center_timbre_jobs.json", taskID, hash)
	if err != nil {
		return nil, err
	}
	// Media receipts are written before submission, including lost POST responses.
	if err := j.beforeSourceCleanup(); err != nil {
		return nil, err
	}
	if subtitles == nil && len(j.data.Jobs) != 0 {
		return nil, errors.New("center_job_receipt_invalid")
	}
	for _, receipt := range j.data.MediaRequests {
		matched := false
		for _, binding := range snapshot.Bindings {
			if receipt.Binding.Binding == binding.Binding && receipt.Binding.Component == binding.Component {
				matched = true
				break
			}
		}
		if !matched {
			return nil, errors.New("center_job_receipt_invalid")
		}
	}
	return j, nil
}

func (s *server) runCenterTimbreTask(ctx context.Context, tk *store.Task, cfg *config.Config, vf engine.Verifier, taskInfo json.RawMessage, events chan<- engine.Event, snapshot config.FrozenCenterTimbre) error {
	if err := snapshot.Validate(); err != nil {
		return err
	}
	if prefetched, ok := vf.(*prefetchedVerifier); ok {
		defer prefetched.zeroize(cfg)
	}
	if vf == nil {
		return errors.New("center_authorization_required")
	}
	if err := vf.Check(ctx); err != nil {
		return err
	}
	core, version, err := vf.Fetch(ctx, taskInfo)
	if err != nil {
		return err
	}
	if core == nil {
		return errors.New("center_authorization_required")
	}
	prepared := &prefetchedVerifier{delegate: vf, core: core, version: version}
	defer prepared.zeroize(cfg)
	if centerTimbreSelection(core.Dedup) != (domain.CenterTimbreConfig{Separate: snapshot.Separate, Convert: snapshot.Convert}) {
		return errors.New("center_timbre_configuration_changed")
	}
	var subtitlePlan *subtitleCenterPlan
	if mode := cfg.Subtitle.ProcessorConfig().Mode; mode == "remove" || mode == "remaster" {
		if err := s.ensureCenter(ctx); err != nil {
			return err
		}
		caps, err := s.readCenterCapabilities(ctx)
		if err != nil {
			return err
		}
		subtitlePlan, err = standardSubtitleCenterPlan(cfg, caps)
		if err != nil {
			return err
		}
	}
	journal, err := openCenterTimbreSubtitleJournal(tk.WorkDir, fmt.Sprint(tk.ID), snapshot, subtitlePlan)
	if err != nil {
		return err
	}
	run := func(runCtx context.Context, models timbre.Models, subtitles engine.SubtitleOptions) error {
		if err := journal.begin(); err != nil {
			return err
		}
		if strings.TrimSpace(cfg.OutName) == "" {
			cfg.OutName = config.OutNameFromProject(cfg.Project)
		}
		if err := engine.RunWithOptions(runCtx, cfg, s.runner, tk.WorkDir, fmt.Sprint(tk.ID), prepared, taskInfo, events, engine.RunOptions{RequireCenterModels: true, TimbreModels: models, Subtitles: subtitles, BeforeCleanup: journal.beforeSourceCleanup}); err != nil {
			return err
		}
		return journal.finish()
	}
	if len(snapshot.Bindings) == 0 && subtitlePlan == nil {
		return run(ctx, nil, engine.SubtitleOptions{})
	}
	if err := s.ensureCenter(ctx); err != nil {
		return err
	}
	shared, err := s.modelCenter()
	if err != nil {
		return err
	}
	client, ok := shared.(*integration.Client)
	if !ok {
		return errors.New("center_identity_unconfirmed")
	}
	refs := make([]integration.ExecutionBindingRef, 0, len(snapshot.Bindings)+2)
	bindings := make([]mediaclient.Binding, 0, len(snapshot.Bindings))
	for _, binding := range snapshot.Bindings {
		refs = append(refs, binding.Binding)
		bindings = append(bindings, mediaclient.Binding{Binding: binding.Binding, Component: binding.Component})
	}
	if subtitlePlan != nil {
		refs = append(refs, subtitlePlan.Remove.Binding)
		if subtitlePlan.Transcribe.Binding.Scene != "" {
			refs = append(refs, subtitlePlan.Transcribe.Binding)
		}
		if subtitlePlan.Rewrite != nil {
			refs = append(refs, subtitlePlan.Rewrite.Binding)
		}
	}
	return withCenterTaskSession(ctx, client, fmt.Sprint(tk.ID), refs, func(runCtx context.Context, session *integration.RuntimeSessionHandle) error {
		runtime := integration.NewRuntimeClient(client)
		defer runtime.CloseIdleConnections()
		var models timbre.Models
		if len(bindings) > 0 {
			mediaModels, err := mediaclient.New(runtime, session, bindings, journal.recordMedia, func(path string) error { return safefs.PersistParents(path, tk.WorkDir) })
			if err != nil {
				return err
			}
			models = mediaModels
		}
		subtitles := engine.SubtitleOptions{}
		if subtitlePlan != nil {
			centerBindings := []highlightclient.Binding{subtitlePlan.Remove}
			if subtitlePlan.Transcribe.Binding.Scene != "" {
				centerBindings = append(centerBindings, subtitlePlan.Transcribe)
			}
			highlightAdapter, err := highlightclient.New(runtime, session, centerBindings, journal.record, journal.recordCompletion, journal.recordRejection)
			if err != nil {
				return err
			}
			state, err := newSubtitleCenterState(runtime, session, highlightAdapter, subtitlePlan, false, journal)
			if err != nil {
				return err
			}
			ffmpegPath, ffprobePath, _ := s.runner.Snapshot()
			preparer, _ := s.highlightAudio(ffmpegPath, ffprobePath, domain.AnalysisChainAudioTextV1)
			adapter, err := newReplaceableSubtitleCenter(state, preparer, tk.WorkDir)
			if err != nil {
				return err
			}
			subtitles = adapter.options()
		}
		return run(runCtx, models, subtitles)
	})
}
