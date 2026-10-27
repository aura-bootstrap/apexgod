package v3

import (
	"encoding/json"
	"errors"
	"fmt"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/fake"
	"fengshen-slicer/generation_server/sliceplan"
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

func fakePlan(job *Job, actual map[string]int64) ([]byte, error) {
	if len(job.Materials) == 0 {
		return nil, errors.New("fake slice plan needs a local material")
	}
	declarations := make([]sliceplan.Material, 0, len(job.Materials))
	for _, material := range job.Materials {
		if actual[material.ID] <= 0 {
			return nil, fmt.Errorf("actual duration for %q is unavailable", material.ID)
		}
		declarations = append(declarations, sliceplan.Material{ID: material.ID})
	}
	end := actual[job.Materials[0].ID]
	if end > 1000 {
		end = 1000
	}
	if end > job.Config.Render.MaxOutputDurationMS {
		end = job.Config.Render.MaxOutputDurationMS
	}
	plan := sliceplan.Plan{
		SchemaVersion: sliceplan.SchemaVersion,
		Materials:     declarations,
		Operations: []sliceplan.Operation{{
			Type: sliceplan.OperationTrim, MaterialID: job.Materials[0].ID, StartMS: 0, EndMS: end,
		}},
		Output: sliceplan.Output{
			Width: job.Config.Generation.Width, Height: job.Config.Generation.Height,
			FPS: job.Config.Generation.FPS, Format: "mp4",
		},
	}
	if err := plan.Validate(actual, sliceplan.LimitsFromPolicy(job.Config.Policy())); err != nil {
		return nil, err
	}
	return json.Marshal(plan)
}

// NewFakeProvider builds the single provider instance used by one job run.
// actual durations come from local ffprobe, never from plan JSON or client hints.
func NewFakeProvider(job *Job, actual map[string]int64) (contracts.Provider, error) {
	policy := job.Config.Fake
	kind := contracts.ArtifactKind(policy.ArtifactKind)
	artifactData := []byte("fake-v3-video")
	schema := contracts.VideoSchemaV1
	if kind == contracts.ArtifactSlicePlan {
		var err error
		artifactData, err = fakePlan(job, actual)
		if err != nil {
			return nil, err
		}
		schema = contracts.SlicePlanSchemaV1
	}
	pendingPolls := 0
	if policy.SubmitMode == SubmitPending {
		pendingPolls = policy.PendingPolls
	}
	durations := make(map[string]int64, len(actual))
	for id, duration := range actual {
		durations[id] = duration
	}
	var cancelError *contracts.Error
	if policy.CancelMode == CancelError {
		cancelError = &contracts.Error{Code: contracts.CodeProviderFailure, Message: "injected fake cancellation failure"}
	}
	return fake.New(fake.Config{
		Name: "fake", PendingPolls: pendingPolls, SubmitPending: policy.SubmitMode == SubmitPending,
		ArtifactKind: kind, ArtifactSchemaVersion: schema, ArtifactData: artifactData,
		SubmitErrors:    []*contracts.Error{fakeSubmitError(policy.SubmitError)},
		StatusErrors:    []*contracts.Error{fakeStatusError(policy.StatusError)},
		FinalError:      fakeFinalError(policy.FinalError),
		CancelSupported: policy.CancelMode != CancelUnsupported, CancelError: cancelError,
		ActualMaterialDurations: durations,
	}), nil
}
