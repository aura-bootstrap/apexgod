package runtimehttp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimejobs"
)

// One session must survive far more than 32 upload→submit→terminal→ack cycles:
// consumed inputs of terminal jobs are reclaimed, while pre-staged uploads stay
// reserved (covered by TestUploadCancellationReclaimsReservation).
func TestLongSessionReclaimsConsumedInputs(t *testing.T) {
	h, auth, ex, _ := setup(t)
	close(ex.release)
	for i := 0; i < 40; i++ {
		id := upload(t, h)
		raw := bytes.Replace(payload(auth, id), []byte(`"request_id":"request"`), []byte(fmt.Sprintf(`"request_id":"request-%d"`, i)), 1)
		s := submit(t, h, raw)
		s = waitTerminal(t, h, s)
		if s.State != runtimejobs.Succeeded {
			t.Fatalf("iteration %d: %s", i, s.State)
		}
		path := integration.RuntimeJobsPath + "/" + s.ID
		w := request(h, http.MethodPost, path+"/ack", "application/json", []byte(`{}`))
		var acked runtimejobs.Snapshot
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &acked) != nil || !acked.Acknowledged {
			t.Fatalf("iteration %d ack: %d %s", i, w.Code, w.Body)
		}
		if w = request(h, http.MethodGet, path+"/results/"+s.ID, "", nil); w.Code != http.StatusOK {
			t.Fatalf("iteration %d result after reclaim: %d", i, w.Code)
		}
		h.mu.Lock()
		inputs, consumed := len(h.inputs), len(h.consumed)
		h.mu.Unlock()
		if inputs != 0 || consumed != 0 {
			t.Fatalf("iteration %d spool not reclaimed: inputs=%d consumed=%d", i, inputs, consumed)
		}
	}
	if ex.count.Load() != 40 {
		t.Fatalf("executions: %d", ex.count.Load())
	}
}

func TestReclaimKeepsPublishedResultsDownloadable(t *testing.T) {
	h, auth, ex, _ := setup(t)
	auth.grant.Bindings[0].Scene = "timbre.convert"
	ex.media = true
	id := upload(t, h)
	s := submit(t, h, payload(auth, id))
	<-ex.start
	close(ex.release)
	s = waitTerminal(t, h, s)
	if s.State != runtimejobs.Succeeded {
		t.Fatal(s.State)
	}
	path := integration.RuntimeJobsPath + "/" + s.ID
	w := request(h, http.MethodGet, path+"/results/"+s.ID, "", nil)
	var result runtimejobs.Result
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Media) != 1 {
		t.Fatalf("result: %d %s", w.Code, w.Body)
	}
	if w = request(h, http.MethodPost, path+"/ack", "application/json", []byte(`{}`)); w.Code != http.StatusOK {
		t.Fatalf("ack: %d %s", w.Code, w.Body)
	}
	h.mu.Lock()
	inputs := len(h.inputs)
	h.mu.Unlock()
	if inputs != 0 {
		t.Fatalf("input not reclaimed: %d", inputs)
	}
	if w = request(h, http.MethodGet, path+"/results/"+result.Media[0].ID, "", nil); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), wav()) {
		t.Fatalf("media download after reclaim: %d", w.Code)
	}
}