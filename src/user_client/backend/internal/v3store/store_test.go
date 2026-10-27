package v3store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/generationapi"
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

func createTestJob(t *testing.T, store *Store) *Job {
	t.Helper()
	job, err := store.CreateJob(context.Background(), CreateParams{
		Name: "test", Input: json.RawMessage(`{"prompt":"hello","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`), OutputDir: t.TempDir(),
		Materials:    []LocalMaterial{{ID: "m1", DurationMS: 1000, Path: filepath.Join(t.TempDir(), "input.mp4")}},
		ConfigRef:    contracts.ConfigRef{Track: "v3", ParamVersion: 8, ContractVersion: 2},
		RunRequested: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return job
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
		Input:     json.RawMessage(`{"prompt":"hello","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`),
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

func TestStoreDraftRequiresExplicitRun(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	params := CreateParams{
		Name: "draft", Input: json.RawMessage(`{"prompt":"draft","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`),
		OutputDir: t.TempDir(), ConfigRef: contracts.ConfigRef{Track: "v3", ParamVersion: 1, ContractVersion: 2},
	}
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

func TestStoreConfigRefRefreshRequiresUnsubmittedQueuedJob(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	defer store.Close()
	job := createTestJob(t, store)
	next := job.ConfigRef
	next.ParamVersion++
	refreshed, err := store.RefreshConfigRef(context.Background(), job.ID, job.ConfigRef, next)
	if err != nil || refreshed.ConfigRef != next {
		t.Fatalf("queued ConfigRef refresh failed: job=%+v err=%v", refreshed, err)
	}
	if _, err := store.RefreshConfigRef(context.Background(), job.ID, job.ConfigRef, next); !errors.Is(err, ErrOwnership) {
		t.Fatalf("stale expected ConfigRef was accepted: %v", err)
	}
	remoteID, token := prepareTestRemote(t, store, job.ID)
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobQueued, time.Now()); err != nil {
		t.Fatal(err)
	}
	later := next
	later.ParamVersion++
	if _, err := store.RefreshConfigRef(context.Background(), job.ID, next, later); !errors.Is(err, ErrOwnership) {
		t.Fatalf("attached job ConfigRef changed: %v", err)
	}
	unknown := createTestJob(t, store)
	if err := store.MarkCreateUnknown(context.Background(), unknown.ID, nil); err != nil {
		t.Fatal(err)
	}
	unknownNext := unknown.ConfigRef
	unknownNext.ParamVersion++
	if _, err := store.RefreshConfigRef(context.Background(), unknown.ID, unknown.ConfigRef, unknownNext); !errors.Is(err, ErrOwnership) {
		t.Fatalf("unknown creation ConfigRef changed: %v", err)
	}
}

func TestStoreV1MigrationPreservesOnlyProvenRunIntent(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, DefaultFilename))
	if err != nil {
		t.Fatal(err)
	}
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
		wantRun                            bool
	}{
		{id: "attached", remoteID: "remote-attached", status: "running", remoteStatus: "running", wantRun: true},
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
	if _, err := db.Exec(`PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store := openTestStore(t, root)
	var version int
	if err := store.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 4 {
		t.Fatalf("schema version=%d err=%v", version, err)
	}
	for _, row := range rows {
		job, err := store.Get(context.Background(), row.id)
		if err != nil || job.RunRequested != row.wantRun || job.plannedRemoteID != row.remoteID || !job.AutoDownload || job.DownloadRequested {
			t.Fatalf("migrated job %s run intent=%v want=%v planned=%q auto=%v download=%v err=%v",
				row.id, job.RunRequested, row.wantRun, job.plannedRemoteID, job.AutoDownload, job.DownloadRequested, err)
		}
	}
	recovery, err := store.RecoveryJobs(context.Background())
	if err != nil || len(recovery) != 1 || recovery[0].ID != "attached" {
		t.Fatalf("legacy recovery set=%+v err=%v", recovery, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, root)
	defer store.Close()
	unknown, err := store.Get(context.Background(), "unknown")
	if err != nil || unknown.RunRequested || !unknown.CreateUnknown {
		t.Fatalf("unknown legacy creation changed across restart: job=%+v err=%v", unknown, err)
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
