package highlightapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/finalize"
	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/pipeline"
	"fengshen-slicer/generation_server/highlight/plan"
	"fengshen-slicer/generation_server/highlight/scoring"
	"fengshen-slicer/generation_server/highlight/scoring/scoringtest"
	"fengshen-slicer/generation_server/highlight/transcript"
)

type equivalenceMedia struct{}

func (equivalenceMedia) Duration(context.Context, string) (float64, error) { return 150, nil }
func (equivalenceMedia) SceneBoundaries(context.Context, string, float64) ([]float64, error) {
	return []float64{0, 150}, nil
}
func (equivalenceMedia) ContactSheet(_ context.Context, request media.SheetRequest) error {
	return os.WriteFile(request.OutputPath, []byte{0xff, 0xd8, 0xff, 0xd9}, 0o600)
}
func (equivalenceMedia) ExportClip(_ context.Context, request media.ExportRequest) error {
	return os.WriteFile(request.OutputPath, []byte("video"), 0o600)
}

type equivalenceTranscriber struct {
	value domain.Transcript
}

func (f equivalenceTranscriber) Transcribe(context.Context, domain.Episode, transcript.ProgressFunc) (domain.Transcript, error) {
	return f.value, nil
}

func TestRemoteAndDevelopmentScoringProduceEquivalentCatalogAndManifest(t *testing.T) {
	duplicate := scoring.ContractEvents()[0]
	duplicateStart, duplicateEnd := "U00004", "U00005"
	duplicate.StartUnitID, duplicate.EndUnitID = &duplicateStart, &duplicateEnd
	mock := scoringtest.New(scoringtest.Options{
		APIKey:  "sk-test-highlight",
		Default: scoringtest.Scenario{Preset: scoringtest.PresetSuccess},
		Scenarios: map[string]scoringtest.Scenario{
			"0": {Events: []*scoring.RawEvent{duplicate}},
			"1": {Events: []*scoring.RawEvent{duplicate}},
		},
	})
	var digestMu sync.Mutex
	channel := "remote"
	digests := map[string]map[string]string{"remote": {}, "development": {}}
	provider := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		sum := sha256.Sum256(body)
		digestMu.Lock()
		digests[channel][request.Header.Get("X-Request-ID")] = hex.EncodeToString(sum[:])
		digestMu.Unlock()
		request.Body = io.NopCloser(bytes.NewReader(body))
		mock.ServeHTTP(writer, request)
	}))
	defer provider.Close()

	config := DefaultPublicConfig()
	config.BaseURL = provider.URL + "/api/v3"
	ref := contractRef()
	server, err := NewServer(&fakeAuthorizer{config: config, ref: ref}, &fakeSecrets{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(server)
	defer api.Close()
	client, err := NewClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.Attempts = 1
	remote := &RemoteScorer{
		Client: client, TaskID: "equivalence-task", ClientVersion: "3.14.0", ConfigRef: ref,
		RequestEnvelopeFactory: func(context.Context, string) (json.RawMessage, error) { return testEnvelope(context.Background()) },
	}
	local, err := scoring.NewService(scoring.Config{
		Provider: config.Provider, BaseURL: config.BaseURL, APIKey: "sk-test-highlight",
		Model: config.Model, TimeoutSec: config.TimeoutSec, VisionEnabled: config.VisionEnabled,
	})
	if err != nil {
		t.Fatal(err)
	}

	sourceDir := t.TempDir()
	episodePath := filepath.Join(sourceDir, "E01.mp4")
	if err := os.WriteFile(episodePath, []byte("fixed-source"), 0o600); err != nil {
		t.Fatal(err)
	}
	items := make([]domain.TranscriptItem, 0, 14)
	for index := 0; index < 14; index++ {
		start := float64(index*10 + 5)
		probability := 0.99
		items = append(items, domain.TranscriptItem{
			StartSec: start, EndSec: start + 5, Text: "固定语句。",
			Words: []domain.TranscriptWord{{StartSec: start, EndSec: start + 5, Text: "固定语句。", Probability: &probability}},
		})
	}
	fixture := domain.Transcript{Source: "fixture-transcript", Items: items}
	run := func(scorer scoring.Scorer, execution catalog.Execution) plan.Result {
		result, err := plan.Run(context.Background(), plan.Request{
			TaskID: "equivalence-task", WorkDir: t.TempDir(), SourceFolder: sourceDir, Target: 3,
			Execution: execution, Episodes: []domain.Episode{{EpisodeNumber: 1, VideoPath: episodePath}},
			Options: pipeline.Options{
				CandidateWorkers: 1, MinHighlightScore: config.MinHighlightScore,
				MinCompletenessScore: config.MinCompletenessScore, MaxHighlightsPerEpisode: config.MaxHighlightsPerEpisode,
			},
			Dependencies: pipeline.Dependencies{
				Scorer: scorer, VisionEnabled: true, Media: equivalenceMedia{}, Transcriber: equivalenceTranscriber{value: fixture},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	catalogRef := catalog.ConfigRef(ref)
	remoteResult := run(remote, catalog.Execution{ServerConfigRef: &catalogRef})
	digestMu.Lock()
	channel = "development"
	digestMu.Unlock()
	developmentResult := run(local, catalog.Execution{DevelopmentConfigVersion: ref.Version, SecretRevision: ref.SecretRevision})

	digestMu.Lock()
	if !reflect.DeepEqual(digests["remote"], digests["development"]) {
		t.Fatalf("远程与进程内候选请求不一致:\nremote=%v\ndevelopment=%v", digests["remote"], digests["development"])
	}
	digestMu.Unlock()
	if len(digests["remote"]) != 4 {
		t.Fatalf("候选请求数量=%d，期望 4", len(digests["remote"]))
	}
	if remoteResult.Catalog.AnalysisSummary.DuplicateEvents == 0 {
		t.Fatalf("等价夹具没有覆盖重复事件去除: summary=%+v selected=%+v records=%+v", remoteResult.Catalog.AnalysisSummary, remoteResult.Selected, mock.Records())
	}
	if !reflect.DeepEqual(remoteResult.Selected, developmentResult.Selected) ||
		!reflect.DeepEqual(remoteResult.Catalog.AnalysisSummary, developmentResult.Catalog.AnalysisSummary) ||
		remoteResult.Catalog.InputFingerprint != developmentResult.Catalog.InputFingerprint {
		t.Fatalf("远程与进程内目录不等价:\nremote=%+v\ndevelopment=%+v", remoteResult.Catalog, developmentResult.Catalog)
	}
	for index, selected := range remoteResult.Selected {
		if selected.Seq != index+1 {
			t.Fatalf("高光序号不稳定: %+v", remoteResult.Selected)
		}
	}

	remoteManifest := writeEquivalenceManifest(t, remoteResult.Selected)
	developmentManifest := writeEquivalenceManifest(t, developmentResult.Selected)
	if !reflect.DeepEqual(remoteManifest, developmentManifest) {
		t.Fatalf("远程与进程内最终清单不等价:\nremote=%+v\ndevelopment=%+v", remoteManifest, developmentManifest)
	}
}

func writeEquivalenceManifest(t *testing.T, selected []catalog.Selected) []finalize.Highlight {
	t.Helper()
	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	store, err := finalize.NewStore("equivalence-task", root, outDir, selected)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range selected {
		output := filepath.Join(outDir, item.RawRelativePath)
		if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(output, []byte("traditional-output"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := store.Record(context.Background(), item.Seq, output); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(outDir, "highlights.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest finalize.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest.Highlights
}
