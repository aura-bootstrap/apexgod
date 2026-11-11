package userapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"fengshen-slicer/engine/modelclient/safefs"

	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
)

// Snapshots live only in MediaRequests, not in Jobs, so each request counts once.
type centerMediaReceipt struct {
	TaskID    string
	SessionID string
	RequestID string
	Binding   mediaclient.Binding
	Body      integration.RuntimeBody
	Snapshot  *integration.RuntimeSnapshot `json:"Snapshot,omitempty"`
}

// Check aggregate limits and cross-domain collisions for every journal writer.
// The existing writer enforces the encoded byte cap and the legacy Jobs cap.
func (d centerJobJournalData) MarshalJSON() ([]byte, error) {
	if len(d.MediaRequests) > 0 {
		if len(d.Jobs)+len(d.MediaRequests) > 32768 {
			return nil, errors.New("center_job_receipt_full")
		}
		if !validCenterMediaJournal(d) {
			return nil, errors.New("center_job_receipt_invalid")
		}
	}
	type wire centerJobJournalData
	return json.Marshal(wire(d))
}

func centerMediaBodyHash(r centerMediaReceipt) (string, error) {
	// RuntimeClient.Submit/Resume hash this capitalized frozen envelope, not
	// the lower-case HTTP request envelope or the media component wrapper.
	raw, err := json.Marshal(struct {
		Binding integration.ExecutionBindingRef
		Body    integration.RuntimeBody
	}{r.Binding.Binding, r.Body})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func validCenterMediaReceipt(r centerMediaReceipt, taskID string) bool {
	if r.TaskID != taskID || !centerReceiptID.MatchString(r.TaskID) || !centerReceiptID.MatchString(r.SessionID) || !centerReceiptID.MatchString(r.RequestID) || r.Binding.Binding.Validate() != nil || r.Binding.Component.Validate(r.Binding.Binding.Scene) != nil || r.Body.Component != r.Binding.Component {
		return false
	}
	b := r.Body
	if b.Transcribe != nil || b.Score != nil || b.Vision != nil {
		return false
	}
	switch r.Binding.Binding.Scene {
	case "timbre.separate":
		if b.Separate == nil || b.Convert != nil || b.Face != nil || !centerReceiptID.MatchString(b.Separate.AssetID) {
			return false
		}
	case "timbre.convert":
		if b.Convert == nil || b.Separate != nil || b.Face != nil || !centerReceiptID.MatchString(b.Convert.AssetID) || !centerReceiptID.MatchString(b.Convert.ReferenceAssetID) || b.Convert.Pitch < -24 || b.Convert.Pitch > 24 {
			return false
		}
	case "image.face":
		if b.Face == nil || b.Separate != nil || b.Convert != nil || !centerReceiptID.MatchString(b.Face.AssetID) {
			return false
		}
	default:
		return false
	}
	if r.Snapshot == nil {
		return true
	}
	s := *r.Snapshot
	hash, err := centerMediaBodyHash(r)
	return err == nil && validCenterReceipt(s, taskID) && s.SessionID == r.SessionID && s.RequestID == r.RequestID && s.Binding == r.Binding.Binding && s.BodySHA256 == hash
}

func validCenterMediaJournal(d centerJobJournalData) bool {
	if len(d.Jobs)+len(d.MediaRequests) > 32768 {
		return false
	}
	jobs, requests := map[string]bool{}, map[string]bool{}
	for _, s := range d.Jobs {
		jobs[s.ID], requests[s.SessionID+":"+s.RequestID] = true, true
	}
	for _, r := range d.MediaRequests {
		key := r.SessionID + ":" + r.RequestID
		if !validCenterMediaReceipt(r, d.TaskID) || requests[key] || r.Snapshot != nil && jobs[r.Snapshot.ID] {
			return false
		}
		requests[key] = true
		if r.Snapshot != nil {
			jobs[r.Snapshot.ID] = true
		}
	}
	return true
}

const centerCompletionLimit = 4 << 20

type centerCompletionFile struct {
	Schema         int
	TaskID         string
	SnapshotSHA256 string
	SHA256         string
	Completion     integration.RuntimeCompletion
}

func (j *centerJobJournal) completionPath(id string) (string, error) {
	if !centerReceiptID.MatchString(id) {
		return "", errors.New("center_job_receipt_invalid")
	}
	dir := filepath.Join(filepath.Dir(j.path), "center_results")
	if err := safefs.SecureDir(dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, "job-"+id+".json"), nil
}

func (j *centerJobJournal) loadCompletion(s integration.RuntimeSnapshot) (integration.RuntimeCompletion, error) {
	var empty integration.RuntimeCompletion
	path, err := j.completionPath(s.ID)
	if err != nil {
		return empty, err
	}
	scope, err := safefs.Open(filepath.Dir(path))
	if err != nil {
		return empty, err
	}
	defer scope.Close()
	file, _, err := scope.OpenFile(filepath.Base(path))
	if err != nil {
		return empty, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, centerCompletionLimit+1))
	var saved centerCompletionFile
	if err != nil || len(raw) > centerCompletionLimit || json.Unmarshal(raw, &saved) != nil || saved.Schema != 1 || saved.TaskID != j.data.TaskID || saved.SnapshotSHA256 != j.data.SnapshotSHA256 || saved.Completion.Validate() != nil {
		return empty, errors.New("center_job_receipt_invalid")
	}
	canonical, err := json.Marshal(saved)
	if err != nil || !bytes.Equal(raw, canonical) {
		return empty, errors.New("center_job_receipt_invalid")
	}
	payload, _ := json.Marshal(saved.Completion)
	h := sha256.Sum256(payload)
	a, b := saved.Completion.Snapshot, s
	if saved.SHA256 != hex.EncodeToString(h[:]) || a.ID != b.ID || a.TaskID != b.TaskID || a.SessionID != b.SessionID || a.RequestID != b.RequestID || a.Binding != b.Binding || a.BodySHA256 != b.BodySHA256 || !a.CreatedAt.Equal(b.CreatedAt) || !a.StartedAt.Equal(b.StartedAt) || !a.FinishedAt.Equal(b.FinishedAt) || a.State != b.State || a.Code != b.Code || b.Cursor < a.Cursor {
		return empty, errors.New("center_job_receipt_invalid")
	}
	return saved.Completion, nil
}

func (j *centerJobJournal) writeCompletion(c integration.RuntimeCompletion) error {
	if c.Validate() != nil || c.Snapshot.TaskID != j.data.TaskID {
		return errors.New("center_job_receipt_invalid")
	}
	path, err := j.completionPath(c.Snapshot.ID)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(c)
	h := sha256.Sum256(payload)
	value := centerCompletionFile{1, j.data.TaskID, j.data.SnapshotSHA256, hex.EncodeToString(h[:]), c}
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > centerCompletionLimit {
		return errors.New("center_job_receipt_full")
	}
	if _, err := os.Lstat(path); err == nil {
		old, err := j.loadCompletion(c.Snapshot)
		if err != nil || !reflect.DeepEqual(old, c) {
			return errors.New("center_job_receipt_invalid")
		}
		return j.persist(path, filepath.Dir(j.path))
	} else if !os.IsNotExist(err) {
		return err
	}
	// Compact bytes keep the on-disk bound identical to the checked byte count.
	file, err := os.CreateTemp(filepath.Dir(path), ".result-*.tmp")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	defer file.Close()
	if _, err = file.Write(raw); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	if err = j.persist(path, filepath.Dir(j.path)); err != nil {
		return err
	}
	_, err = j.loadCompletion(c.Snapshot)
	return err
}

func (j *centerJobJournal) recordCompletion(c integration.RuntimeCompletion) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, s := range j.data.Jobs {
		if reflect.DeepEqual(s, c.Snapshot) {
			return j.writeCompletion(c)
		}
	}
	return errors.New("center_job_receipt_invalid")
}

func (j *centerJobJournal) beforeSourceCleanup() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if centerMediaUnresolved(j.data.MediaRequests) {
		return errors.New("center_job_outcome_unresolved")
	}
	return nil
}

func centerMediaUnresolved(receipts []centerMediaReceipt) bool {
	for _, r := range receipts {
		if r.Snapshot == nil || !r.Snapshot.State.Terminal() || r.Snapshot.State == "succeeded" && !r.Snapshot.Acknowledged {
			return true
		}
	}
	return false
}

func (j *centerJobJournal) recordMedia(receipt mediaclient.Receipt) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	// Copy before validation/commit so no caller-owned pointers enter the journal.
	raw, err := json.Marshal(receipt)
	if err != nil {
		return errors.New("center_job_receipt_invalid")
	}
	var incoming mediaclient.Receipt
	if json.Unmarshal(raw, &incoming) != nil {
		return errors.New("center_job_receipt_invalid")
	}
	var owned centerMediaReceipt
	if json.Unmarshal(raw, &owned) != nil || !validCenterMediaReceipt(owned, j.data.TaskID) {
		return errors.New("center_job_receipt_invalid")
	}
	next := j.data
	next.MediaRequests = append([]centerMediaReceipt(nil), j.data.MediaRequests...)
	index := -1
	for i, old := range next.MediaRequests {
		if old.SessionID != owned.SessionID || old.RequestID != owned.RequestID {
			continue
		}
		oldBody, _ := json.Marshal(old.Body)
		newBody, _ := json.Marshal(owned.Body)
		if old.TaskID != owned.TaskID || old.Binding != owned.Binding || !bytes.Equal(oldBody, newBody) {
			return errors.New("center_job_receipt_invalid")
		}
		if old.Snapshot != nil {
			a, b := old.Snapshot, owned.Snapshot
			if b == nil || a.ID != b.ID || !a.CreatedAt.Equal(b.CreatedAt) || b.Cursor < a.Cursor || a.State.Terminal() && a.State != b.State || a.Acknowledged && !b.Acknowledged {
				return errors.New("center_job_receipt_invalid")
			}
		}
		index = i
		break
	}
	if index < 0 {
		next.MediaRequests = append(next.MediaRequests, owned)
	} else {
		next.MediaRequests[index] = owned
	}
	if len(next.Jobs)+len(next.MediaRequests) > 32768 {
		return errors.New("center_job_receipt_full")
	}
	if !validCenterMediaJournal(next) {
		return errors.New("center_job_receipt_invalid")
	}
	if incoming.Completion != nil {
		c := *incoming.Completion
		if owned.Snapshot == nil || c.Snapshot.ID != owned.Snapshot.ID || c.Snapshot.SessionID != owned.SessionID || c.Snapshot.RequestID != owned.RequestID || c.Snapshot.Binding != owned.Binding.Binding || !reflect.DeepEqual(c.Body, owned.Body) {
			return errors.New("center_job_receipt_invalid")
		}
		a, b := c.Snapshot, *owned.Snapshot
		a.Acknowledged, b.Acknowledged = false, false
		if b.Cursor < a.Cursor {
			return errors.New("center_job_receipt_invalid")
		}
		b.Cursor = a.Cursor
		if !reflect.DeepEqual(a, b) {
			return errors.New("center_job_receipt_invalid")
		}
		if err := j.writeCompletion(c); err != nil {
			return err
		}
	}
	if owned.Snapshot != nil && owned.Snapshot.Acknowledged {
		if _, err := j.loadCompletion(*owned.Snapshot); err != nil {
			return err
		}
	}
	// write commits to disk before swapping data; never call record under mu.
	return j.write(next)
}
