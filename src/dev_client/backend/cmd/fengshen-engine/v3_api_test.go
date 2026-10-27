package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/v3"
)

type guardedTransport struct {
	base      http.RoundTripper
	mu        sync.Mutex
	loopback  int
	forbidden []string
}

func (t *guardedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	host := request.URL.Hostname()
	ip := net.ParseIP(host)
	loopback := strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
	t.mu.Lock()
	if loopback {
		t.loopback++
	} else {
		t.forbidden = append(t.forbidden, request.URL.String())
	}
	t.mu.Unlock()
	if !loopback || strings.Contains(strings.ToLower(host), "minimax") || strings.Contains(strings.ToLower(host), "billing") || strings.Contains(strings.ToLower(host), "generation") {
		return nil, fmt.Errorf("non-loopback/upstream request blocked by test: %s", request.URL)
	}
	return t.base.RoundTrip(request)
}

func (t *guardedTransport) counts() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.loopback, len(t.forbidden)
}

type executionSpy struct {
	processor v3.ArtifactProcessor
	deliver   int
	master    int
	dedup     int
	compose   int
}

func (s *executionSpy) Deliver(ctx context.Context, job *v3.Job, sources []contracts.ArtifactSource) (v3.ArtifactRecord, error) {
	s.deliver++
	return s.processor.Deliver(ctx, job, sources)
}

func (s *executionSpy) Master()  { s.master++ }
func (s *executionSpy) Dedup()   { s.dedup++ }
func (s *executionSpy) Compose() { s.compose++ }

func localRequest(t *testing.T, client *http.Client, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Fengshen-Token", token)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, data
}

func TestV3HTTPAuthTasksArtifactsAndZeroUpstreamNetwork(t *testing.T) {
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	srv.token = "local-test-token"
	spy := &executionSpy{processor: srv.orchestrator.Processor}
	srv.orchestrator.Processor = spy
	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	guard := &guardedTransport{base: http.DefaultTransport}
	oldDefault := http.DefaultTransport
	http.DefaultTransport = guard
	defer func() { http.DefaultTransport = oldDefault }()
	client := &http.Client{Transport: guard, Timeout: 3 * time.Second}

	request, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/api/config", nil)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("local API accepted a request without TOKEN: %d", response.StatusCode)
	}
	status, configData := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/config", srv.token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET config failed: %d %s", status, configData)
	}
	lowerConfig := strings.ToLower(string(configData))
	for _, forbidden := range []string{"endpoint", "token", "master", "dedup", "compose", "episode_regex"} {
		if strings.Contains(lowerConfig, forbidden) {
			t.Fatalf("V3 config exposes forbidden field %q: %s", forbidden, configData)
		}
	}
	status, _ = localRequest(t, client, http.MethodPut, httpServer.URL+"/api/config", srv.token, map[string]any{
		"contract_version": 1, "endpoint": "https://generation.invalid", "token": "upstream-secret",
	})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("upstream configuration was not rejected: %d", status)
	}
	status, createData := localRequest(t, client, http.MethodPost, httpServer.URL+"/api/tasks", srv.token, map[string]any{
		"name": "HTTP V3", "prompt": "offline only", "materials": []any{}, "run_now": true,
	})
	if status != http.StatusCreated {
		t.Fatalf("create task failed: %d %s", status, createData)
	}
	var created struct {
		Task v3.Job `json:"task"`
	}
	if err := json.Unmarshal(createData, &created); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var job v3.Job
	for time.Now().Before(deadline) {
		status, data := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks/"+created.Task.ID, srv.token, nil)
		if status != http.StatusOK {
			t.Fatalf("task detail failed: %d %s", status, data)
		}
		if err := json.Unmarshal(data, &job); err != nil {
			t.Fatal(err)
		}
		if job.Status == contracts.JobSucceeded || job.Status == contracts.JobFailed {
			break
		}
		time.Sleep(3 * time.Millisecond)
	}
	if job.Status != contracts.JobSucceeded || len(job.Artifacts) != 1 {
		t.Fatalf("HTTP vertical task failed: %+v", job)
	}
	status, artifactData := localRequest(t, client, http.MethodGet, httpServer.URL+"/api/tasks/"+job.ID+"/artifacts", srv.token, nil)
	if status != http.StatusOK || !strings.Contains(string(artifactData), "delivery_path") {
		t.Fatalf("artifact API missing local delivery: %d %s", status, artifactData)
	}
	if _, err := os.Stat(job.Artifacts[0].DeliveryPath); err != nil {
		t.Fatal(err)
	}
	if spy.deliver != 1 || spy.master != 0 || spy.dedup != 0 || spy.compose != 0 {
		t.Fatalf("execution spy observed a V2 pipeline call: %+v", spy)
	}
	for _, oldRoute := range []string{"/api/scan", "/api/run", "/api/stop", "/api/ffmpeg/download", "/api/config/history"} {
		status, _ := localRequest(t, client, http.MethodPost, httpServer.URL+oldRoute, srv.token, map[string]any{})
		if status != http.StatusNotFound {
			t.Fatalf("legacy route %s still exists: %d", oldRoute, status)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "v3", "jobs.json")); err != nil {
		t.Fatal("independent V3 jobs file was not created")
	}
	if _, err := os.Stat(filepath.Join(root, "v3", "tasks.db")); !os.IsNotExist(err) {
		t.Fatal("V3 HTTP path created a V2 tasks.db")
	}
	loopback, forbidden := guard.counts()
	if loopback == 0 || forbidden != 0 {
		t.Fatalf("unexpected network requests: loopback=%d forbidden=%d (%v)", loopback, forbidden, guard.forbidden)
	}
}

func TestV3SSEUsesLocalTokenAndPublishesJobEvents(t *testing.T) {
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	srv.token = "sse-token"
	httpServer := httptest.NewServer(srv.routes())
	defer httpServer.Close()
	request, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/events", nil)
	request.Header.Set("Authorization", "Bearer "+srv.token)
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("SSE status=%d", response.StatusCode)
	}
	deadline := time.Now().Add(time.Second)
	for {
		srv.hub.mu.Lock()
		count := len(srv.hub.clients)
		srv.hub.mu.Unlock()
		if count == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	srv.hub.publish(v3.Event{Type: "job", JobID: "dev_test", Message: "snapshot", Time: time.Now()})
	reader := bufio.NewReader(response.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, `"job_id":"dev_test"`) {
				t.Fatalf("unexpected SSE frame: %s", line)
			}
			break
		}
	}
}

func TestProductionEntrypointDependencyBoundary(t *testing.T) {
	command := exec.Command("go", "list", "-deps", ".")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("go list failed: %v\n%s", err, output)
	}
	allowedGeneration := map[string]bool{
		"fengshen-slicer/generation_server/contracts": true,
		"fengshen-slicer/generation_server/fake":      true,
		"fengshen-slicer/generation_server/sliceplan": true,
		"fengshen-slicer/generation_server/renderer":  true,
	}
	for _, dependency := range strings.Fields(string(output)) {
		if strings.HasPrefix(dependency, "fengshen-slicer/generation_server/") && !allowedGeneration[dependency] {
			t.Fatalf("sidecar imports an unapproved generation_server package: %s", dependency)
		}
		for _, forbidden := range []string{
			"fengshen-slicer/internal/engine", "fengshen-slicer/internal/master", "fengshen-slicer/internal/dedup",
			"fengshen-slicer/internal/compose", "fengshen-slicer/internal/timbre", "fengshen-slicer/internal/fingerprint",
			"generation_server/internal/worker", "minimax", "generationapi", "billing_server", "aws-sdk",
		} {
			if strings.Contains(strings.ToLower(dependency), forbidden) {
				t.Fatalf("forbidden production dependency %s contains %s", dependency, forbidden)
			}
		}
	}
}

func TestHeadlessCannotShareLockedServerDataRoot(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "v3")
	srv, err := newServer(root, dataRoot, v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	if err := runHeadless(root, dataRoot, v3.Toolchain{}, "must not overwrite jobs", ""); err == nil {
		t.Fatal("headless mode opened the same data root while serve mode held it")
	}
}

type blockingDelivery struct {
	started  chan struct{}
	returned chan struct{}
}

func (p *blockingDelivery) Deliver(ctx context.Context, _ *v3.Job, sources []contracts.ArtifactSource) (v3.ArtifactRecord, error) {
	close(p.started)
	<-ctx.Done()
	for index := range sources {
		if sources[index].Content != nil {
			_ = sources[index].Content.Close()
		}
	}
	close(p.returned)
	return v3.ArtifactRecord{}, ctx.Err()
}

func TestServerCloseCancelsAndWaitsForActiveDelivery(t *testing.T) {
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	delivery := &blockingDelivery{started: make(chan struct{}), returned: make(chan struct{})}
	srv.orchestrator.Processor = delivery
	job, err := srv.jobs.Create(v3.CreateJobRequest{Prompt: "close must wait"}, v3.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.orchestrator.Start(job.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-delivery.started:
	case <-time.After(2 * time.Second):
		t.Fatal("delivery did not reach the shutdown gate")
	}
	closed := make(chan struct{})
	go func() {
		srv.close()
		close(closed)
	}()
	select {
	case <-closed:
		select {
		case <-delivery.returned:
		default:
			_, _ = srv.orchestrator.Cancel(job.ID)
			<-srv.orchestrator.Done(job.ID)
			t.Fatal("server close returned before the active delivery exited")
		}
	case <-time.After(2 * time.Second):
		_, _ = srv.orchestrator.Cancel(job.ID)
		t.Fatal("server close did not cancel and wait for active delivery")
	}
}
