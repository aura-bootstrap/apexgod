package v3

import (
	"context"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/fake"
)

func fakeSubmitError(mode string) *contracts.Error {
	switch mode {
	case FakeErrorFailure:
		return &contracts.Error{Code: contracts.CodeProviderFailure, Message: "injected definite fake submit failure", NotSubmitted: true}
	case FakeErrorUnknown:
		return &contracts.Error{Code: contracts.CodeSubmitUnknown, Message: "injected unknown fake submit outcome", Retryable: true, SubmissionUnknown: true}
	default:
		return nil
	}
}

func fakeStatusError(mode string) *contracts.Error {
	switch mode {
	case FakeErrorFailure:
		return &contracts.Error{Code: contracts.CodeProviderFailure, Message: "injected fake status failure"}
	case FakeErrorTemporary:
		return &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "injected temporary fake status failure", Retryable: true}
	default:
		return nil
	}
}

func fakeFinalError(mode string) *contracts.Error {
	switch mode {
	case FakeErrorFailure:
		return &contracts.Error{Code: contracts.CodeProviderFailure, Message: "injected asynchronous fake failure"}
	case FakeErrorTemporary:
		return &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "injected asynchronous fake failure", Retryable: true}
	default:
		return nil
	}
}

func validateFakePortrait(_ context.Context, job *Job) error {
	if job.Config.Fake.ImageError == FakeErrorFailure {
		return &contracts.Error{Code: contracts.CodeImageNoFace, Message: "injected offline fake portrait validation failure"}
	}
	return nil
}

type fakeTextRefiner struct {
	policy FakePolicy
}

func NewFakeRefiner(job *Job) (contracts.TextRefiner, error) {
	return &fakeTextRefiner{policy: job.Config.Fake}, nil
}

func (r *fakeTextRefiner) Refine(_ context.Context, request contracts.RefineRequest) (contracts.RefineResult, error) {
	if err := request.Validate(); err != nil {
		return contracts.RefineResult{}, err
	}
	if r.policy.RefineError == FakeErrorFailure {
		return contracts.RefineResult{}, &contracts.Error{Code: contracts.CodeProviderFailure, Message: "injected offline fake text refinement failure"}
	}
	return contracts.RefineResult{
		RefinedVisual:   "[离线 fake 微调画面] " + request.VisualRequirement,
		RefinedDialogue: "[离线 fake 微调台词] " + request.DialogueText,
	}, nil
}

// NewFakeProvider builds one secret-free, video-only provider for a job run.
func NewFakeProvider(job *Job) (contracts.Provider, error) {
	policy := job.Config.Fake
	pendingPolls := 0
	if policy.SubmitMode == SubmitPending {
		pendingPolls = policy.PendingPolls
	}
	var cancelError *contracts.Error
	if policy.CancelMode == CancelError {
		cancelError = &contracts.Error{Code: contracts.CodeProviderFailure, Message: "injected fake cancellation failure"}
	}
	return fake.New(fake.Config{
		Name: "fake", PendingPolls: pendingPolls, SubmitPending: policy.SubmitMode == SubmitPending,
		ArtifactKind: contracts.ArtifactVideo, ArtifactSchemaVersion: contracts.VideoSchemaV1,
		ArtifactData:    []byte("offline-fake-v3-video-not-live-validation"),
		SubmitErrors:    []*contracts.Error{fakeSubmitError(policy.SubmitError)},
		StatusErrors:    []*contracts.Error{fakeStatusError(policy.StatusError)},
		FinalError:      fakeFinalError(policy.FinalError),
		CancelSupported: policy.CancelMode != CancelUnsupported, CancelError: cancelError,
	}), nil
}
