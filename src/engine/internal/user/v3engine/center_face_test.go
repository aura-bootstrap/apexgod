package v3engine

import (
	"context"
	"errors"
	"testing"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/engine/internal/user/generationapi"
)

func TestFacePreflightRejectsBeforePersistence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result FacePreflightResult
		err    error
		code   contracts.ErrorCode
	}{
		{name: "profile", result: FaceProfile, code: contracts.CodeImageNotFrontal},
		{name: "no_face", result: FaceNoFace, code: contracts.CodeImageNoFace},
		{name: "missing_binding", err: errors.New("center_binding_missing")},
		{name: "unsupported", err: errors.New("center_protocol_unsupported")},
		{name: "cancelled", err: context.Canceled},
		{name: "invalid_result", result: "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openEngineStore(t, t.TempDir())
			defer store.Close()
			remote := newFakeGeneration(t)
			e := newTestEngine(t, store, remote, nil)
			calls := 0
			e.FacePreflight = func(ctx context.Context, request FacePreflightRequest) (FacePreflightResult, error) {
				calls++
				if request.RequestID == "" || request.ImagePath == "" || request.ImageSHA256 == "" {
					t.Fatal("missing preflight identity")
				}
				if e.Guard.(*fakeGuard).fetchCalls != 1 {
					t.Fatal("preflight before authorization")
				}
				return tc.result, tc.err
			}
			job, err := e.Create(context.Background(), portraitDraft(t, t.TempDir()))
			if job != nil || err == nil || calls != 1 {
				t.Fatalf("job=%v err=%v calls=%d", job, err, calls)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("lost error: %v", err)
			}
			if tc.code != "" {
				var api *generationapi.Error
				if !errors.As(err, &api) || api.Code != tc.code {
					t.Fatalf("wrong error: %v", err)
				}
			}
			latest, getErr := store.Latest(context.Background())
			if getErr != nil || latest != nil {
				t.Fatalf("persisted rejected draft: %v %v", latest, getErr)
			}
			if remote.imageCreateAttempts != 0 || remote.createAttempts != 0 {
				t.Fatal("remote side effects")
			}
		})
	}
}

func TestFacePreflightFrontalStillRequiresRemoteValidation(t *testing.T) {
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	remote := newFakeGeneration(t)
	remote.imageRejectCode = contracts.CodeImageNoFace
	e := newTestEngine(t, store, remote, nil)
	calls := 0
	e.FacePreflight = func(context.Context, FacePreflightRequest) (FacePreflightResult, error) {
		calls++
		return FaceFrontal, nil
	}
	job := createEngineJob(t, e, t.TempDir())
	if err := e.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Get(context.Background(), job.ID)
	if err != nil || saved.Status != contracts.JobFailed || calls != 1 || remote.imageCreateAttempts != 1 || remote.imageUploadAttempts != 1 || remote.imageCompleteAttempts != 1 || remote.createAttempts != 0 {
		t.Fatalf("remote validation bypassed: %v %v", saved, err)
	}
}

func TestFacePreflightDoesNotBlockExistingDraftRecovery(t *testing.T) {
	store := openEngineStore(t, t.TempDir())
	defer store.Close()
	remote := newFakeGeneration(t)
	remote.imageRejectCode = contracts.CodeImageNoFace
	e := newTestEngine(t, store, remote, nil)
	job := createEngineJob(t, e, t.TempDir()) // Legacy/mock has no hook.
	e.FacePreflight = func(context.Context, FacePreflightRequest) (FacePreflightResult, error) {
		t.Fatal("recovery invoked new preflight")
		return "", errors.New("blocked")
	}
	if err := e.Run(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if remote.imageCompleteAttempts != 1 {
		t.Fatal("recovery lost remote validation")
	}
}

func TestFacePreflightCancellationAndInvalidImage(t *testing.T) {
	for _, mode := range []string{"cancel_before", "cancel_in_hook", "checksum", "authorization"} {
		t.Run(mode, func(t *testing.T) {
			store := openEngineStore(t, t.TempDir())
			defer store.Close()
			remote := newFakeGeneration(t)
			e := newTestEngine(t, store, remote, nil)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			e.FacePreflight = func(context.Context, FacePreflightRequest) (FacePreflightResult, error) {
				calls++
				cancel()
				return FaceFrontal, nil
			}
			draft := portraitDraft(t, t.TempDir())
			switch mode {
			case "cancel_before":
				cancel()
			case "checksum":
				draft.ImageSHA256 = "bad"
			case "authorization":
				e.Guard.(*fakeGuard).fetchErr = errors.New("denied")
			}
			job, err := e.Create(ctx, draft)
			if job != nil || err == nil {
				t.Fatalf("job=%v err=%v", job, err)
			}
			if mode != "cancel_in_hook" && calls != 0 {
				t.Fatal("preflight before admission")
			}
			latest, _ := store.Latest(context.Background())
			if latest != nil {
				t.Fatal("cancelled draft persisted")
			}
		})
	}
}
