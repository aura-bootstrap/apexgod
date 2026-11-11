package v3store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/engine/internal/dev/generationapi"
)

func testProtect(plain []byte) ([]byte, error) {
	out := append([]byte("test-dpapi\x00"), plain...)
	for index := len("test-dpapi\x00"); index < len(out); index++ {
		out[index] ^= 0xa5
	}
	return out, nil
}

func testUnprotect(ciphertext []byte) ([]byte, error) {
	if !bytes.HasPrefix(ciphertext, []byte("test-dpapi\x00")) {
		return nil, errors.New("wrong user")
	}
	out := append([]byte(nil), ciphertext[len("test-dpapi\x00"):]...)
	for index := range out {
		out[index] ^= 0xa5
	}
	return out, nil
}

func openTestStore(t *testing.T, root string) *Store {
	t.Helper()
	store, err := Open(Options{Root: root, Protect: testProtect, Unprotect: testUnprotect})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func testTemplateHash(t *testing.T, name string) string {
	t.Helper()
	canonical, err := json.Marshal(contracts.TextTemplate{
		ID: "portrait-template", Version: 1, Name: name,
		VisualRequirement: "自然光人像", CameraRequirement: "缓慢推近", DialogueText: "你好，世界",
	})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:])
}

func testCreateParams(t *testing.T) CreateParams {
	t.Helper()
	portrait := image.NewRGBA(image.Rect(0, 0, 2, 2))
	portrait.Set(0, 0, color.RGBA{R: 0x20, G: 0x40, B: 0x60, A: 0xff})
	portrait.Set(1, 0, color.RGBA{R: 0x80, G: 0x60, B: 0x40, A: 0xff})
	portrait.Set(0, 1, color.RGBA{R: 0x40, G: 0x80, B: 0x20, A: 0xff})
	portrait.Set(1, 1, color.RGBA{R: 0x60, G: 0x20, B: 0x80, A: 0xff})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, portrait); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	path := filepath.Join(t.TempDir(), "portrait.png")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return CreateParams{
		Name: "test",
		Input: contracts.PortraitVideoInput{
			Image:      contracts.ImageRef{SHA256: hex.EncodeToString(digest[:])},
			TemplateID: "portrait-template", TemplateVersion: 1,
			Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
		},
		LocalImagePath: path,
		ImageSize:      int64(len(data)),
		TemplateHash:   testTemplateHash(t, "测试模板"),
		OutputDir:      t.TempDir(),
		ConfigRef:      contracts.ConfigRef{Track: "v3", ParamVersion: 8, ContractVersion: contracts.ContractVersionV3},
		RunRequested:   true,
	}
}

func validateTestImage(t *testing.T, store *Store, localID, imageID string) *Job {
	t.Helper()
	if err := store.RecordImageUpload(context.Background(), localID, imageID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkImageUploaded(context.Background(), localID, imageID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkImageValidated(context.Background(), localID, imageID, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	job, err := store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func createTestJob(t *testing.T, store *Store) *Job {
	t.Helper()
	job, err := store.CreateJob(context.Background(), testCreateParams(t))
	if err != nil {
		t.Fatal(err)
	}
	return validateTestImage(t, store, job.ID, "image-"+job.ID)
}

func prepareTestRemote(t *testing.T, store *Store, localID string) (string, []byte) {
	t.Helper()
	remoteID, token, err := store.PrepareRemote(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	return remoteID, token
}

func TestStoreIndependentSchemaAndEncryptedTokenAtRest(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	job := createTestJob(t, store)
	remoteID, token := prepareTestRemote(t, store, job.ID)
	created := time.Now().UTC()
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobRunning, created); err != nil {
		t.Fatal(err)
	}
	keyBefore, err := store.IdempotencyKey(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	randomKey, err := hex.DecodeString(keyBefore)
	if err != nil || len(randomKey) != 32 {
		t.Fatalf("idempotency key is not an encoded 256-bit value: %q", keyBefore)
	}
	if _, err := generationapi.ValidateCreateParams(generationapi.CreateParams{
		IdempotencyKey: keyBefore, JobID: remoteID, JobAccessToken: string(token),
		Input:     job.Input,
		ConfigRef: job.ConfigRef, ClientVersion: "3.1.0",
	}); err != nil {
		t.Fatalf("generated idempotency key violates the generation contract: %v", err)
	}
	serialized, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(serialized, token) || bytes.Contains(serialized, []byte("token_dpapi")) {
		t.Fatalf("local job JSON contains credential material: %s", serialized)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, token) {
			t.Fatalf("plaintext job token found in %s", entry.Name())
		}
	}

	store = openTestStore(t, root)
	defer store.Close()
	keyAfter, err := store.IdempotencyKey(context.Background(), job.ID)
	if err != nil || keyAfter != keyBefore {
		t.Fatalf("idempotency key changed across restart: %v", err)
	}
	plaintext, err := store.AccessToken(context.Background(), job.ID, remoteID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plaintext, token) {
		t.Fatal("token round trip failed")
	}
	for index := range plaintext {
		plaintext[index] = 0
	}
	if _, err := store.AccessToken(context.Background(), job.ID, "another-job"); !errors.Is(err, ErrOwnership) {
		t.Fatalf("cross-job token access must fail: %v", err)
	}
	if err := store.AttachRemote(context.Background(), job.ID, "another-job", token, contracts.JobRunning, created); !errors.Is(err, ErrOwnership) {
		t.Fatalf("remote job ownership change must fail: %v", err)
	}
	var legacyTables int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('tasks','config_history','kv')`).Scan(&legacyTables); err != nil {
		t.Fatal(err)
	}
	if legacyTables != 0 {
		t.Fatal("V3 store contains V2 tables")
	}
}

func TestPrepareRemoteIsStableAndAttachDoesNotRotateToken(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	job := createTestJob(t, store)
	remoteID, token := prepareTestRemote(t, store, job.ID)
	var before []byte
	if err := store.db.QueryRow(`SELECT token_dpapi FROM jobs WHERE id=?`, job.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	replayedID, replayedToken, err := store.PrepareRemote(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if replayedID != remoteID || !bytes.Equal(replayedToken, token) {
		t.Fatal("PrepareRemote changed the planned remote identity")
	}
	wrongToken := append([]byte(nil), token...)
	if wrongToken[0] == 'A' {
		wrongToken[0] = 'B'
	} else {
		wrongToken[0] = 'A'
	}
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, wrongToken, contracts.JobQueued, time.Now()); !errors.Is(err, ErrOwnership) {
		t.Fatalf("response token substitution was accepted: %v", err)
	}
	if err := store.AttachRemote(context.Background(), job.ID, "different-remote", token, contracts.JobQueued, time.Now()); !errors.Is(err, ErrOwnership) {
		t.Fatalf("response job substitution was accepted: %v", err)
	}
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobQueued, time.Now()); err != nil {
		t.Fatal(err)
	}
	var after []byte
	if err := store.db.QueryRow(`SELECT token_dpapi FROM jobs WHERE id=?`, job.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("AttachRemote rewrote the DPAPI token ciphertext")
	}
}

func TestStoreRemoteOwnershipArtifactImmutabilityAndRecovery(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	job := createTestJob(t, store)
	remoteID, token := prepareTestRemote(t, store, job.ID)
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobRunning, time.Now()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	view := &contracts.JobView{
		ID: remoteID, Status: contracts.JobSucceeded, ConfigRef: job.ConfigRef,
		Artifacts: []contracts.ArtifactView{{
			ID: "artifact", Kind: contracts.ArtifactVideo, SchemaVersion: 1, Size: 4,
			SHA256:    "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
			ExpiresAt: now.Add(time.Hour),
		}}, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.ApplyRemote(context.Background(), job.ID, view); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != contracts.JobRunning || loaded.RemoteStatus != contracts.JobSucceeded || len(loaded.Artifacts) != 1 {
		t.Fatalf("remote success must wait for local delivery: %+v", loaded)
	}
	changed := *view
	changed.ConfigRef.ParamVersion++
	if err := store.ApplyRemote(context.Background(), job.ID, &changed); !errors.Is(err, ErrOwnership) {
		t.Fatalf("wrong ConfigRef must fail: %v", err)
	}
	changed = *view
	changed.Artifacts = append([]contracts.ArtifactView(nil), view.Artifacts...)
	changed.Artifacts[0].SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	if err := store.ApplyRemote(context.Background(), job.ID, &changed); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("artifact metadata mutation must fail: %v", err)
	}

	unknown := createTestJob(t, store)
	if err := store.MarkCreateUnknown(context.Background(), unknown.ID, nil); err != nil {
		t.Fatal(err)
	}
	review := createTestJob(t, store)
	reviewRemoteID, reviewToken := prepareTestRemote(t, store, review.ID)
	if err := store.AttachRemote(context.Background(), review.ID, reviewRemoteID, reviewToken, contracts.JobNeedsReview, now); err != nil {
		t.Fatal(err)
	}
	recovery, err := store.RecoveryJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, candidate := range recovery {
		found[candidate.ID] = true
	}
	if !found[job.ID] || !found[unknown.ID] || found[review.ID] {
		t.Fatalf("wrong recovery set: %v", found)
	}
	cancelled, err := store.RequestCancel(context.Background(), unknown.ID)
	if err != nil || cancelled.Status != contracts.JobCancelRequested || !cancelled.RunRequested {
		t.Fatalf("unknown create did not retain its cancellation recovery intent: job=%+v err=%v", cancelled, err)
	}
	if err := store.Delete(context.Background(), unknown.ID); err == nil {
		t.Fatal("unresolved creation must retain its idempotency record")
	}
}

func TestStoreDefaultJobNamesUseLocalSequence(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	expectNextName := func(want string) {
		t.Helper()
		actual, err := store.NextJobName(context.Background())
		if err != nil || actual != want {
			t.Fatalf("unexpected next default name: got=%q want=%q err=%v", actual, want, err)
		}
	}
	params := testCreateParams(t)
	params.Name = ""
	params.RunRequested = false
	expectNextName("任务1")
	first, err := store.CreateJob(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateJob(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	if first.Name != "任务1" || second.Name != "任务2" {
		t.Fatalf("unexpected default names: %q, %q", first.Name, second.Name)
	}
	if len(first.ID) != 32 || len(second.ID) != 32 || first.ID == second.ID {
		t.Fatalf("default naming changed job identifiers: %q, %q", first.ID, second.ID)
	}
	expectNextName("任务3")
	if err := store.Delete(context.Background(), second.ID); err != nil {
		t.Fatal(err)
	}
	expectNextName("任务3")
	third, err := store.CreateJob(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	if third.Name != "任务3" {
		t.Fatalf("deleted job caused a duplicate default name: %q", third.Name)
	}
	params.Name = "自定义任务"
	custom, err := store.CreateJob(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	if custom.Name != params.Name {
		t.Fatalf("custom name was replaced: %q", custom.Name)
	}
}

func TestStoreDraftRequiresExplicitRun(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	params := testCreateParams(t)
	params.Name = "draft"
	params.RunRequested = false
	draft, err := store.CreateJob(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	if draft.RunRequested {
		t.Fatal("create-only draft was marked as requested")
	}
	recovery, err := store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 0 {
		t.Fatalf("create-only draft entered recovery: jobs=%+v err=%v", recovery, err)
	}
	requested, err := store.RequestRun(context.Background(), draft.ID)
	if err != nil || !requested.RunRequested {
		t.Fatalf("explicit run was not persisted: job=%+v err=%v", requested, err)
	}
	recovery, err = store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 1 || recovery[0].ID != draft.ID {
		t.Fatalf("requested draft missing from recovery: jobs=%+v err=%v", recovery, err)
	}
	cancelled, err := store.RequestCancel(context.Background(), draft.ID)
	if err != nil || cancelled.Status != contracts.JobCancelled || cancelled.RunRequested {
		t.Fatalf("local draft cancellation is inconsistent: job=%+v err=%v", cancelled, err)
	}
	if _, err := store.RequestRun(context.Background(), draft.ID); err == nil {
		t.Fatal("cancelled draft must not be runnable")
	}

	disposable, err := store.CreateJob(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(context.Background(), disposable.ID); err != nil {
		t.Fatalf("unrequested draft should be deletable: %v", err)
	}
	if _, err := store.Get(context.Background(), disposable.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted draft remains: %v", err)
	}
}

func TestStoreImageStatePersistsAcrossRestartAndRecoversUploaded(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	defer func() { _ = store.Close() }()
	params := testCreateParams(t)
	job, err := store.CreateJob(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	assertImage := func(job *Job, state string) {
		t.Helper()
		if job.ImageState != state || job.LocalImagePath != params.LocalImagePath || job.ImageSize != params.ImageSize ||
			job.TemplateHash != params.TemplateHash || job.Input.Image.SHA256 != params.Input.Image.SHA256 ||
			state == ImageValidated && job.ImageExpiresAt.IsZero() || state != ImageValidated && !job.ImageExpiresAt.IsZero() {
			t.Fatalf("image metadata was not persisted: %+v", job)
		}
		if state == "" && job.Input.Image.ImageID != "" {
			t.Fatalf("draft unexpectedly has an image ID: %+v", job.Input.Image)
		}
		if state != "" && job.Input.Image.ImageID != "image-recovery" {
			t.Fatalf("image ID was not persisted: %+v", job.Input.Image)
		}
	}
	assertImage(job, "")
	if err := store.RecordImageUpload(context.Background(), job.ID, "image-recovery"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, root)
	job, err = store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertImage(job, ImageUploading)
	if err := store.MarkImageUploaded(context.Background(), job.ID, "image-recovery"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, root)
	job, err = store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertImage(job, ImageUploaded)
	// A restart after upload completion must not repeat the upload or lose its ID.
	if err := store.MarkImageValidated(context.Background(), job.ID, "image-recovery", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatalf("complete-upload recovery could not validate the image: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, root)
	job, err = store.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertImage(job, ImageValidated)
}

func TestStoreBeginCreateRequiresValidatedImage(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	job, err := store.CreateJob(context.Background(), testCreateParams(t))
	if err != nil {
		t.Fatal(err)
	}
	assertBlocked := func(stage string) {
		t.Helper()
		allowed, err := store.BeginCreate(context.Background(), job.ID)
		if allowed || !errors.Is(err, ErrIntegrity) {
			t.Fatalf("BeginCreate allowed %s image: allowed=%v err=%v", stage, allowed, err)
		}
	}
	assertBlocked("draft")
	if err := store.RecordImageUpload(context.Background(), job.ID, "image-create"); err != nil {
		t.Fatal(err)
	}
	assertBlocked(ImageUploading)
	if err := store.MarkImageUploaded(context.Background(), job.ID, "image-create"); err != nil {
		t.Fatal(err)
	}
	assertBlocked(ImageUploaded)
	if err := store.MarkImageValidated(context.Background(), job.ID, "image-create", time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	allowed, err := store.BeginCreate(context.Background(), job.ID)
	if err != nil || !allowed {
		t.Fatalf("BeginCreate rejected validated image: allowed=%v err=%v", allowed, err)
	}
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil || loaded.Status != contracts.JobSubmitting {
		t.Fatalf("validated creation did not enter submitting state: job=%+v err=%v", loaded, err)
	}
}

func TestStoreAttachRemoteRequiresValidatedImage(t *testing.T) {
	for _, state := range []string{"", ImageUploading, ImageUploaded, ImageValidated} {
		name := state
		if name == "" {
			name = "draft"
		}
		t.Run(name, func(t *testing.T) {
			store := openTestStore(t, t.TempDir())
			defer store.Close()
			job, err := store.CreateJob(context.Background(), testCreateParams(t))
			if err != nil {
				t.Fatal(err)
			}
			if state != "" {
				if err := store.RecordImageUpload(context.Background(), job.ID, "image-attach"); err != nil {
					t.Fatal(err)
				}
			}
			if state == ImageUploaded || state == ImageValidated {
				if err := store.MarkImageUploaded(context.Background(), job.ID, "image-attach"); err != nil {
					t.Fatal(err)
				}
			}
			if state == ImageValidated {
				if err := store.MarkImageValidated(context.Background(), job.ID, "image-attach", time.Now().UTC().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			remoteID, token := prepareTestRemote(t, store, job.ID)
			err = store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobQueued, time.Now())
			if state != ImageValidated {
				if !errors.Is(err, ErrIntegrity) {
					t.Fatalf("AttachRemote accepted %s image: %v", name, err)
				}
				loaded, getErr := store.Get(context.Background(), job.ID)
				if getErr != nil || loaded.RemoteID != "" {
					t.Fatalf("rejected remote attachment was persisted: job=%+v err=%v", loaded, getErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("AttachRemote rejected validated image: %v", err)
			}
		})
	}
}

func TestStoreConfigRefRefreshRequiresUnsubmittedQueuedJob(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	job := createTestJob(t, store)
	next := job.ConfigRef
	next.ParamVersion++
	nextHash := testTemplateHash(t, "更新后的模板")
	refreshed, err := store.RefreshConfigRef(context.Background(), job.ID, job.ConfigRef, next, nextHash)
	if err != nil {
		t.Fatalf("queued ConfigRef refresh failed: %v", err)
	}
	if refreshed.ConfigRef != next || refreshed.TemplateHash != nextHash {
		t.Fatalf("ConfigRef or template hash was not refreshed: %+v", refreshed)
	}
	if refreshed.Input.Image.ImageID != "" || refreshed.ImageState != "" {
		t.Fatalf("ConfigRef refresh retained a stale uploaded image: %+v", refreshed)
	}
	if refreshed.Input.Image.SHA256 != job.Input.Image.SHA256 || refreshed.LocalImagePath != job.LocalImagePath || refreshed.ImageSize != job.ImageSize {
		t.Fatalf("ConfigRef refresh changed local image metadata: %+v", refreshed)
	}
	if _, err := store.RefreshConfigRef(context.Background(), job.ID, job.ConfigRef, next, nextHash); !errors.Is(err, ErrOwnership) {
		t.Fatalf("stale expected ConfigRef was accepted: %v", err)
	}
	job = validateTestImage(t, store, job.ID, "replacement-"+job.ID)
	remoteID, token := prepareTestRemote(t, store, job.ID)
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobQueued, time.Now()); err != nil {
		t.Fatal(err)
	}
	later := next
	later.ParamVersion++
	if _, err := store.RefreshConfigRef(context.Background(), job.ID, next, later, testTemplateHash(t, "不允许的更新")); !errors.Is(err, ErrOwnership) {
		t.Fatalf("attached job ConfigRef changed: %v", err)
	}
	unknown := createTestJob(t, store)
	if err := store.MarkCreateUnknown(context.Background(), unknown.ID, nil); err != nil {
		t.Fatal(err)
	}
	unknownNext := unknown.ConfigRef
	unknownNext.ParamVersion++
	if _, err := store.RefreshConfigRef(context.Background(), unknown.ID, unknown.ConfigRef, unknownNext, testTemplateHash(t, "不允许的更新")); !errors.Is(err, ErrOwnership) {
		t.Fatalf("unknown creation ConfigRef changed: %v", err)
	}
}

func createLegacyV1Database(t *testing.T, root string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(root, DefaultFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE jobs(
	  seq INTEGER PRIMARY KEY AUTOINCREMENT,
	  id TEXT NOT NULL UNIQUE,
	  remote_id TEXT NOT NULL DEFAULT '',
	  idempotency_key TEXT NOT NULL UNIQUE,
	  name TEXT NOT NULL,
	  input_json TEXT NOT NULL,
	  materials_json TEXT NOT NULL,
	  output_dir TEXT NOT NULL,
	  track TEXT NOT NULL,
	  param_version INTEGER NOT NULL,
	  contract_version INTEGER NOT NULL,
	  status TEXT NOT NULL,
	  remote_status TEXT NOT NULL DEFAULT '',
	  create_unknown INTEGER NOT NULL DEFAULT 0,
	  token_dpapi BLOB,
	  last_error_code TEXT NOT NULL DEFAULT '',
	  last_error_message TEXT NOT NULL DEFAULT '',
	  created_at TEXT NOT NULL,
	  updated_at TEXT NOT NULL,
	  remote_created_at TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	rows := []struct {
		id, remoteID, status, remoteStatus string
		createUnknown                      int
	}{
		{id: "attached", remoteID: "remote-attached", status: "running", remoteStatus: "running"},
		{id: "succeeded", remoteID: "remote-succeeded", status: "running", remoteStatus: "succeeded"},
		{id: "unknown", status: "needs_review", createUnknown: 1},
		{id: "draft", status: "queued"},
	}
	for _, row := range rows {
		remoteCreated := ""
		if row.remoteID != "" {
			remoteCreated = now
		}
		_, err := db.Exec(`INSERT INTO jobs(id,remote_id,idempotency_key,name,input_json,materials_json,output_dir,
		  track,param_version,contract_version,status,remote_status,create_unknown,created_at,updated_at,remote_created_at)
		  VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, row.id, row.remoteID, "key-"+row.id, row.id,
			`{"prompt":"legacy","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`, "[]", root,
			"v3", 1, 1, row.status, row.remoteStatus, row.createUnknown, now, now, remoteCreated)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(`CREATE TABLE artifacts(
	  job_id TEXT NOT NULL, artifact_id TEXT NOT NULL, kind TEXT NOT NULL, schema_version INTEGER NOT NULL,
	  size INTEGER NOT NULL, sha256 TEXT NOT NULL, expires_at TEXT NOT NULL, state TEXT NOT NULL,
	  cache_path TEXT NOT NULL DEFAULT '', delivery_path TEXT NOT NULL DEFAULT '', delivery_size INTEGER NOT NULL DEFAULT 0,
	  delivery_sha256 TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL,
	  PRIMARY KEY(job_id,artifact_id))`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO artifacts(job_id,artifact_id,kind,schema_version,size,sha256,expires_at,state,updated_at)
	  VALUES('succeeded','legacy-video','video',1,3,?,?, 'pending',?)`,
		"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano), now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
}

func TestStoreV1MigrationPreservesRemoteRecoveryAndBlocksLegacyDrafts(t *testing.T) {
	root := t.TempDir()
	createLegacyV1Database(t, root)
	store := openTestStore(t, root)
	assertMigrated := func() {
		t.Helper()
		var version int
		if err := store.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 7 {
			t.Fatalf("schema version=%d err=%v", version, err)
		}
		attached, err := store.Get(context.Background(), "attached")
		if err != nil || attached.Status != contracts.JobRunning || attached.RemoteStatus != contracts.JobRunning ||
			attached.RemoteID != "remote-attached" || !attached.RunRequested || attached.ImageState != ImageLegacy || attached.OutputResolution != "original" {
			t.Fatalf("attached legacy job lost recovery: job=%+v err=%v", attached, err)
		}
		succeeded, err := store.Get(context.Background(), "succeeded")
		if err != nil || succeeded.RemoteStatus != contracts.JobSucceeded || !succeeded.RunRequested ||
			len(succeeded.Artifacts) != 1 || succeeded.Artifacts[0].Kind != contracts.ArtifactVideo {
			t.Fatalf("successful legacy job lost video delivery: job=%+v err=%v", succeeded, err)
		}
		unknown, err := store.Get(context.Background(), "unknown")
		if err != nil || unknown.Status != contracts.JobNeedsReview || !unknown.CreateUnknown || unknown.RemoteID != "" {
			t.Fatalf("unknown legacy creation was resolved or discarded: job=%+v err=%v", unknown, err)
		}
		if _, err := store.RequestRun(context.Background(), unknown.ID); err == nil {
			t.Fatal("legacy unknown creation was allowed to create a replacement job")
		}
		draft, err := store.Get(context.Background(), "draft")
		if err != nil || draft.Status != contracts.JobFailed || draft.RunRequested || draft.CreateUnknown ||
			draft.LastError == nil || draft.LastError.Code != string(contracts.CodeUnsupported) {
			t.Fatalf("unsubmitted legacy draft was not closed: job=%+v err=%v", draft, err)
		}
		recovery, err := store.RecoveryJobs(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, job := range recovery {
			found[job.ID] = true
		}
		if !found["attached"] || !found["succeeded"] || found["draft"] || found["unknown"] {
			t.Fatalf("wrong migrated recovery set: %v", found)
		}
	}
	assertMigrated()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, root)
	defer store.Close()
	assertMigrated()
	cancelled, err := store.RequestCancel(context.Background(), "attached")
	if err != nil || cancelled.Status != contracts.JobCancelRequested || cancelled.RemoteID != "remote-attached" {
		t.Fatalf("migrated active remote job cannot be cancelled: job=%+v err=%v", cancelled, err)
	}
	download, err := store.RequestDownload(context.Background(), "succeeded")
	if err != nil || !download.DownloadRequested || !download.RunRequested || download.Artifacts[0].Kind != contracts.ArtifactVideo {
		t.Fatalf("migrated video cannot be downloaded: job=%+v err=%v", download, err)
	}
}

func TestStoreMigrationRollsBackSchemaAndDataOnFailure(t *testing.T) {
	root := t.TempDir()
	createLegacyV1Database(t, root)
	db, err := sql.Open("sqlite", filepath.Join(root, DefaultFilename))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER interrupt_migration BEFORE UPDATE ON jobs WHEN NEW.status='failed' BEGIN SELECT RAISE(ABORT,'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	store, err := Open(Options{Root: root, Protect: testProtect, Unprotect: testUnprotect})
	if err == nil || store != nil {
		t.Fatalf("interrupted migration unexpectedly opened: store=%+v err=%v", store, err)
	}
	var version, addedColumns int
	var input string
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name IN
	  ('run_requested','planned_remote_id','auto_download','download_requested','local_image_path','image_size','image_state','image_expires_at','template_hash','output_resolution')`).Scan(&addedColumns); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT input_json FROM jobs WHERE id='attached'`).Scan(&input); err != nil {
		t.Fatal(err)
	}
	if version != 1 || addedColumns != 0 || !strings.Contains(input, `"prompt":"legacy"`) {
		t.Fatalf("migration was partially committed: version=%d columns=%d input=%s", version, addedColumns, input)
	}
	if _, err := db.Exec(`DROP TRIGGER interrupt_migration`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, root)
	defer store.Close()
	if _, err := store.Get(context.Background(), "attached"); err != nil {
		t.Fatalf("database did not reopen after rolled-back migration: %v", err)
	}
}

func TestStoreOutputResolutionDefaultsPersistsAndRejectsUnknownValues(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	params := testCreateParams(t)
	params.OutputResolution = "1080P"
	job, err := store.CreateJob(context.Background(), params)
	if err != nil || job.OutputResolution != "1080P" {
		t.Fatalf("custom output resolution was not persisted: job=%+v err=%v", job, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, root)
	defer store.Close()
	loaded, err := store.Get(context.Background(), job.ID)
	if err != nil || loaded.OutputResolution != "1080P" {
		t.Fatalf("output resolution did not survive restart: job=%+v err=%v", loaded, err)
	}
	legacy, err := store.CreateJob(context.Background(), testCreateParams(t))
	if err != nil || legacy.OutputResolution != "original" {
		t.Fatalf("empty output resolution must retain original behavior: job=%+v err=%v", legacy, err)
	}
	invalid := testCreateParams(t)
	invalid.OutputResolution = "8K"
	if _, err := store.CreateJob(context.Background(), invalid); err == nil {
		t.Fatal("unknown output resolution was accepted")
	}
}

func TestStoreDeliveryPathOwnership(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	job := createTestJob(t, store)
	remoteID, token := prepareTestRemote(t, store, job.ID)
	now := time.Now().UTC()
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobSucceeded, now); err != nil {
		t.Fatal(err)
	}
	view := &contracts.JobView{ID: remoteID, Status: contracts.JobSucceeded, ConfigRef: job.ConfigRef,
		Artifacts: []contracts.ArtifactView{{ID: "a", Kind: contracts.ArtifactVideo, SchemaVersion: 1, Size: 3,
			SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", ExpiresAt: now.Add(time.Hour)}},
		CreatedAt: now, UpdatedAt: now}
	if err := store.ApplyRemote(context.Background(), job.ID, view); err != nil {
		t.Fatal(err)
	}
	_, cache, _ := store.SourcePaths(job.ID, "a")
	if err := store.MarkSourceReady(context.Background(), job.ID, "a", cache); err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeliveryDigest(context.Background(), job.ID, "a", filepath.Join(t.TempDir(), "arbitrary.mp4"), 3, view.Artifacts[0].SHA256); !errors.Is(err, ErrOwnership) {
		t.Fatalf("arbitrary delivery path must fail: %v", err)
	}
	path, _ := store.DeliveryPath(job, "a")
	if err := store.SetDeliveryDigest(context.Background(), job.ID, "a", path, 3, view.Artifacts[0].SHA256); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDelivered(context.Background(), job.ID, "a"); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Get(context.Background(), job.ID)
	if loaded.Status != contracts.JobSucceeded || loaded.Artifacts[0].State != ArtifactDone {
		t.Fatalf("delivery was not recorded: %+v", loaded)
	}
}
