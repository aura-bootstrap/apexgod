package userapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"fengshen-slicer/engine/modelclient/safefs"

	"fengshen-slicer/engine/internal/user/v3engine"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
)

// haar/v1 is the typed image.face contract in integration/runtime_client tests.
// Metadata availability permits an attempt; only Face returns a detection result.
func freezeFaceCapability(caps integration.RuntimeCapabilities) (mediaclient.Binding, error) {
	var empty mediaclient.Binding
	if caps.Schema != 1 {
		return empty, errors.New("center_identity_unconfirmed")
	}
	var found *integration.RuntimeCapability
	for i := range caps.Capabilities {
		c := &caps.Capabilities[i]
		if c.Scene != "image.face" {
			continue
		}
		if found != nil {
			return empty, errors.New("center_binding_stale")
		}
		found = c
	}
	if found == nil || found.State == integration.CapabilityMissingBinding || found.Binding == nil {
		return empty, errors.New("center_binding_missing")
	}
	if found.Binding.Scene != "image.face" || found.Binding.Validate() != nil {
		return empty, errors.New("center_binding_stale")
	}
	if found.State == integration.CapabilityMissingComponent || found.Component == nil || found.Component.Validate("image.face") != nil {
		return empty, errors.New("center_component_missing")
	}
	if found.Component.Protocol != "haar/v1" {
		return empty, errors.New("center_protocol_unsupported")
	}
	if found.State == integration.CapabilityIncompatible {
		return empty, errors.New("center_model_incompatible")
	}
	if found.State != integration.CapabilityAvailable && found.State != integration.CapabilityBusy {
		return empty, errors.New("center_runtime_unavailable")
	}
	if found.Validate() != nil {
		return empty, errors.New("center_capability_invalid")
	}
	return mediaclient.Binding{Binding: *found.Binding, Component: *found.Component}, nil
}

type faceAttempt func(context.Context, func(mediaclient.Receipt) error) (integration.RuntimeFaceResult, error)

// Each one-shot preflight owns a new private attempt directory. Its durable
// receipts survive an unknown response; no existing directory is removed.
func runFacePreflight(ctx context.Context, request v3engine.FacePreflightRequest, binding mediaclient.Binding, attempt faceAttempt) (v3engine.FacePreflightResult, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !centerReceiptID.MatchString(request.RequestID) {
		return "", errors.New("center_job_receipt_invalid")
	}
	parent := filepath.Join(os.TempDir(), "fengshen-face-attempts")
	if err := safefs.SecureDir(parent); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(parent, "attempt-")
	if err != nil {
		return "", err
	}
	if err = safefs.SecureDir(dir); err != nil {
		return "", err
	}
	journal, err := openCenterJobJournal(dir, request.RequestID, request.ImageSHA256)
	if err != nil {
		return "", err
	}
	record := func(receipt mediaclient.Receipt) error {
		if receipt.Binding != binding {
			return errors.New("center_job_receipt_invalid")
		}
		return journal.recordMedia(receipt)
	}
	result, err := attempt(ctx, record)
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	journal.mu.Lock()
	recorded := len(journal.data.MediaRequests) == 1 && journal.data.MediaRequests[0].Snapshot != nil && journal.data.MediaRequests[0].Snapshot.Acknowledged
	if recorded {
		completion, e := journal.loadCompletion(*journal.data.MediaRequests[0].Snapshot)
		recorded = e == nil && completion.Result.Face == result
	}
	journal.mu.Unlock()
	if !recorded {
		return "", errors.New("center_job_receipt_missing")
	}
	// Keep the durable result after returning; no caller-owned path is cleaned.
	switch result {
	case integration.RuntimeFrontal:
		return v3engine.FaceFrontal, nil
	case integration.RuntimeProfile:
		return v3engine.FaceProfile, nil
	case integration.RuntimeNoFace:
		return v3engine.FaceNoFace, nil
	default:
		return "", errors.New("center_result_invalid")
	}
}

func (s *server) centerFacePreflight(ctx context.Context, request v3engine.FacePreflightRequest) (v3engine.FacePreflightResult, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.guard == nil {
		return "", errors.New("center_authorization_required")
	}
	if err := s.guard.Check(ctx); err != nil {
		return "", errors.New("center_authorization_required")
	}
	if err := s.ensureCenter(ctx); err != nil {
		return "", err
	}
	shared, err := s.modelCenter()
	if err != nil {
		return "", errors.New("center_identity_unconfirmed")
	}
	client, ok := shared.(*integration.Client)
	if !ok {
		return "", errors.New("center_identity_unconfirmed")
	}
	status, err := client.Inspect(ctx)
	if err != nil {
		return "", errors.Join(ctx.Err(), errors.New("center_identity_unconfirmed"))
	}
	caps, err := client.RuntimeCapabilities(ctx)
	if err != nil {
		return "", errors.Join(ctx.Err(), errors.New("center_capabilities_unavailable"))
	}
	if caps.InstanceID != status.InstanceID || caps.Build != status.Build {
		return "", errors.New("center_identity_unconfirmed")
	}
	binding, err := freezeFaceCapability(caps)
	if err != nil {
		return "", err
	}
	result, err := runFacePreflight(ctx, request, binding, func(ctx context.Context, record func(mediaclient.Receipt) error) (integration.RuntimeFaceResult, error) {
		var face integration.RuntimeFaceResult
		err := withCenterTaskSession(ctx, client, request.RequestID, []integration.ExecutionBindingRef{binding.Binding}, func(runCtx context.Context, session *integration.RuntimeSessionHandle) error {
			runtime := integration.NewRuntimeClient(client)
			defer runtime.CloseIdleConnections()
			adapter, err := mediaclient.New(runtime, session, []mediaclient.Binding{binding}, record, safefs.PersistParent)
			if err != nil {
				return err
			}
			face, err = adapter.Face(runCtx, request.ImagePath, request.ImageSHA256)
			return err
		})
		return face, err
	})
	if err != nil {
		// Never expose transport diagnostics, paths or credentials to the draft API.
		s.logWarn("center_face_preflight_failed")
		return "", errors.Join(ctx.Err(), errors.New("center_face_preflight_failed"))
	}
	s.logInfo("center_face_preflight_" + string(result))
	return result, nil
}
