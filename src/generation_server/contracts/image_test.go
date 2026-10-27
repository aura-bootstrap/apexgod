package contracts

import (
	"strings"
	"testing"
	"time"
)

func testImageValidation() ImageValidation {
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)
	return ImageValidation{
		ImageID: "image-1", Principal: "principal-a", StorageKey: "images/image-1/source",
		SHA256: strings.Repeat("a", 64), Size: 1024, Status: ImageUploaded,
		ConfigRef: ConfigRef{Track: "v3", ParamVersion: 1, ContractVersion: ContractVersionV3},
		ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now, UpdatedAt: now, Version: 1,
	}
}

func TestImageValidationTransitionBinding(t *testing.T) {
	old := testImageValidation()
	validated := old
	validated.Status = ImageValidated
	validated.Version++
	validated.UpdatedAt = validated.UpdatedAt.Add(time.Minute)
	if err := ValidateImageTransition(&old, &validated); err != nil {
		t.Fatal(err)
	}
	consumed := validated
	consumed.Status = ImageConsumed
	consumed.JobID = "job-1"
	consumed.ExpiresAt = consumed.ExpiresAt.Add(24 * time.Hour)
	consumed.Version++
	consumed.UpdatedAt = consumed.UpdatedAt.Add(time.Minute)
	if err := ValidateImageTransition(&validated, &consumed); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*ImageValidation)
	}{
		{name: "替换对象", mutate: func(next *ImageValidation) { next.StorageKey = "images/other/source" }},
		{name: "替换 SHA", mutate: func(next *ImageValidation) { next.SHA256 = strings.Repeat("b", 64) }},
		{name: "替换主体", mutate: func(next *ImageValidation) { next.Principal = "principal-b" }},
		{name: "替换配置", mutate: func(next *ImageValidation) { next.ConfigRef.ParamVersion++ }},
		{name: "缩短保留", mutate: func(next *ImageValidation) { next.ExpiresAt = old.ExpiresAt.Add(-time.Hour) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			next := consumed
			test.mutate(&next)
			if err := ValidateImageTransition(&validated, &next); err == nil {
				t.Fatal("invalid image transition was accepted")
			}
		})
	}
	replay := consumed
	replay.JobID = "job-2"
	replay.Version++
	if err := ValidateImageTransition(&consumed, &replay); err == nil {
		t.Fatal("consumed image was bound again")
	}
}
