package images

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/artifacts"
)

type sequenceFaceValidator struct {
	calls int
	data  [][]byte
	errs  []error
}

func (f *sequenceFaceValidator) ValidateFace(_ context.Context, data []byte) error {
	f.calls++
	f.data = append(f.data, append([]byte(nil), data...))
	if len(f.errs) == 0 {
		return nil
	}
	err := f.errs[0]
	f.errs = f.errs[1:]
	return err
}

type imageServiceFixture struct {
	service    *Service
	store      *artifacts.MemoryStore
	repository *MemoryRepository
	faces      *sequenceFaceValidator
	now        time.Time
}

func newImageServiceFixture(t *testing.T, faceErrors ...error) *imageServiceFixture {
	t.Helper()
	store := artifacts.NewMemoryStore()
	repository := NewMemoryRepository()
	faces := &sequenceFaceValidator{errs: faceErrors}
	service, err := NewService(store, repository, faces, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	fixture := &imageServiceFixture{service: service, store: store, repository: repository, faces: faces, now: time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)}
	service.now = func() time.Time { return fixture.now }
	store.SetClock(func() time.Time { return fixture.now })
	return fixture
}

func (f *imageServiceFixture) create(t *testing.T, content []byte, principal string, ref contracts.ConfigRef) *Upload {
	t.Helper()
	digest := sha256.Sum256(content)
	upload, err := f.service.CreateUpload(context.Background(), principal, ref, int64(len(content)), hex.EncodeToString(digest[:]))
	if err != nil {
		t.Fatal(err)
	}
	return upload
}

func (f *imageServiceFixture) write(t *testing.T, upload *Upload, content []byte) {
	t.Helper()
	if _, err := f.store.UploadURL(upload.Authorization.URL, content, upload.Authorization.RequiredHeaders); err != nil {
		t.Fatal(err)
	}
}

func testConfigRef() contracts.ConfigRef {
	return contracts.ConfigRef{Track: "v3", ParamVersion: 7, ContractVersion: contracts.ContractVersionV3}
}

func TestImageValidationLifecycleAndSingleConsumption(t *testing.T) {
	fixture := newImageServiceFixture(t)
	content := testImageBytes(t, "png", 3, 2)
	ref := testConfigRef()
	upload := fixture.create(t, content, "principal-a", ref)
	record := upload.Validation
	if record.Status != contracts.ImageUploaded || !record.ExpiresAt.Equal(fixture.now.Add(24*time.Hour)) ||
		record.StorageKey != "images/"+record.ImageID+"/source" || record.Version != 1 {
		t.Fatalf("upload metadata = %#v", record)
	}
	fixture.write(t, upload, content)
	validated, err := fixture.service.Complete(context.Background(), record.ImageID, "principal-a")
	if err != nil || validated.Status != contracts.ImageValidated || validated.Version != 2 {
		t.Fatalf("complete = %#v, %v", validated, err)
	}
	if fixture.faces.calls != 1 || !bytes.Equal(fixture.faces.data[0], content) {
		t.Fatalf("face calls or bytes = %d", fixture.faces.calls)
	}
	duplicate, err := fixture.service.Complete(context.Background(), record.ImageID, "principal-a")
	if err != nil || duplicate.Version != validated.Version || fixture.faces.calls != 1 {
		t.Fatalf("duplicate complete = %#v, calls=%d, err=%v", duplicate, fixture.faces.calls, err)
	}
	for _, test := range []struct {
		name      string
		principal string
		ref       contracts.ConfigRef
		sha256    string
	}{
		{name: "跨主体", principal: "principal-b", ref: ref, sha256: validated.SHA256},
		{name: "跨配置", principal: "principal-a", ref: contracts.ConfigRef{Track: "v3", ParamVersion: 8, ContractVersion: 2}, sha256: validated.SHA256},
		{name: "错 SHA", principal: "principal-a", ref: ref, sha256: strings.Repeat("0", 64)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := fixture.service.Consume(context.Background(), record.ImageID, test.principal, test.ref, test.sha256, "job-1", fixture.now.Add(48*time.Hour)); err == nil {
				t.Fatal("mismatched consumption was accepted")
			}
		})
	}
	consumed, err := fixture.service.Consume(context.Background(), record.ImageID, "principal-a", ref, validated.SHA256, "job-1", fixture.now.Add(48*time.Hour))
	if err != nil || consumed.Status != contracts.ImageConsumed || consumed.JobID != "job-1" || !consumed.ExpiresAt.Equal(fixture.now.Add(48*time.Hour)) {
		t.Fatalf("consume = %#v, %v", consumed, err)
	}
	if _, err := fixture.service.Consume(context.Background(), record.ImageID, "principal-a", ref, validated.SHA256, "job-2", fixture.now.Add(72*time.Hour)); err == nil {
		t.Fatal("one image was consumed by two jobs")
	}
	stored, err := fixture.repository.Get(context.Background(), record.ImageID)
	if err != nil || stored.JobID != "job-1" || stored.Version != 3 {
		t.Fatalf("failed replay mutated validation = %#v, %v", stored, err)
	}
}

func TestImagePrecheckOwnershipExpiryAndFailures(t *testing.T) {
	t.Run("跨主体不检测", func(t *testing.T) {
		fixture := newImageServiceFixture(t)
		content := testImageBytes(t, "png", 2, 2)
		upload := fixture.create(t, content, "principal-a", testConfigRef())
		fixture.write(t, upload, content)
		if _, err := fixture.service.Complete(context.Background(), upload.Validation.ImageID, "principal-b"); err == nil {
			t.Fatal("cross-principal completion was accepted")
		}
		if fixture.faces.calls != 0 {
			t.Fatal("cross-principal request reached face detection")
		}
	})
	t.Run("过期不检测", func(t *testing.T) {
		fixture := newImageServiceFixture(t)
		content := testImageBytes(t, "png", 2, 2)
		upload := fixture.create(t, content, "principal-a", testConfigRef())
		fixture.write(t, upload, content)
		fixture.now = fixture.now.Add(25 * time.Hour)
		err := completeError(fixture.service, upload.Validation.ImageID, "principal-a")
		assertImageErrorCode(t, err, contracts.CodeImageUploadExpired)
		if fixture.faces.calls != 0 {
			t.Fatal("expired request reached face detection")
		}
	})
	t.Run("损坏图片直接拒绝", func(t *testing.T) {
		fixture := newImageServiceFixture(t)
		content := []byte("damaged-image")
		upload := fixture.create(t, content, "principal-a", testConfigRef())
		fixture.write(t, upload, content)
		err := completeError(fixture.service, upload.Validation.ImageID, "principal-a")
		assertImageErrorCode(t, err, contracts.CodeImageInvalid)
		if fixture.faces.calls != 0 {
			t.Fatal("damaged image reached face detection")
		}
		stored, _ := fixture.repository.Get(context.Background(), upload.Validation.ImageID)
		if stored.Status != contracts.ImageRejected || stored.RejectionCode != string(contracts.CodeImageInvalid) {
			t.Fatalf("rejection metadata = %#v", stored)
		}
	})
	t.Run("无人脸拒绝且重放不重复检测", func(t *testing.T) {
		fixture := newImageServiceFixture(t, imageError(contracts.CodeImageNoFace, "no face"))
		content := testImageBytes(t, "jpeg", 2, 2)
		upload := fixture.create(t, content, "principal-a", testConfigRef())
		fixture.write(t, upload, content)
		assertImageErrorCode(t, completeError(fixture.service, upload.Validation.ImageID, "principal-a"), contracts.CodeImageNoFace)
		assertImageErrorCode(t, completeError(fixture.service, upload.Validation.ImageID, "principal-a"), contracts.CodeImageNoFace)
		if fixture.faces.calls != 1 {
			t.Fatalf("rejected completion repeated detection %d times", fixture.faces.calls)
		}
	})
	t.Run("检测服务失败可重试且不会误通过", func(t *testing.T) {
		detectionFailure := &contracts.Error{Code: contracts.CodeImageFaceDetection, Retryable: true}
		fixture := newImageServiceFixture(t, detectionFailure, nil)
		content := testImageBytes(t, "png", 2, 2)
		upload := fixture.create(t, content, "principal-a", testConfigRef())
		fixture.write(t, upload, content)
		assertImageErrorCode(t, completeError(fixture.service, upload.Validation.ImageID, "principal-a"), contracts.CodeImageFaceDetection)
		stored, _ := fixture.repository.Get(context.Background(), upload.Validation.ImageID)
		if stored.Status != contracts.ImageUploaded {
			t.Fatalf("temporary detection failure changed status = %#v", stored)
		}
		if _, err := fixture.service.Complete(context.Background(), upload.Validation.ImageID, "principal-a"); err != nil {
			t.Fatal(err)
		}
		if fixture.faces.calls != 2 {
			t.Fatalf("detection retry calls = %d", fixture.faces.calls)
		}
	})
}

func TestImageChecksumMismatchIsRejectedBeforeFaceDetection(t *testing.T) {
	fixture := newImageServiceFixture(t)
	content := testImageBytes(t, "png", 2, 2)
	now := fixture.now
	record := &contracts.ImageValidation{
		ImageID: "image-checksum", Principal: "principal-a", StorageKey: "images/image-checksum/source",
		SHA256: strings.Repeat("0", 64), Size: int64(len(content)), Status: contracts.ImageUploaded,
		ConfigRef: testConfigRef(), ExpiresAt: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now, Version: 1,
	}
	if err := fixture.repository.Create(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.Put(context.Background(), record.StorageKey, bytes.NewReader(content)); err != nil {
		t.Fatal(err)
	}
	assertImageErrorCode(t, completeError(fixture.service, record.ImageID, record.Principal), contracts.CodeImageChecksumMismatch)
	if fixture.faces.calls != 0 {
		t.Fatal("checksum mismatch reached face detection")
	}
}

func completeError(service *Service, imageID, principal string) error {
	_, err := service.Complete(context.Background(), imageID, principal)
	return err
}

func assertImageErrorCode(t *testing.T, err error, code contracts.ErrorCode) {
	t.Helper()
	var normalized *contracts.Error
	if !errors.As(err, &normalized) || normalized.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}
