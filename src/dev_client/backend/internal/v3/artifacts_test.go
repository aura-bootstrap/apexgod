package v3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/sliceplan"
)

type trackingStream struct {
	reader    io.Reader
	closes    int
	readBytes int
	closeErr  error
}

func (s *trackingStream) Read(p []byte) (int, error) {
	n, err := s.reader.Read(p)
	s.readBytes += n
	return n, err
}

func (s *trackingStream) Close() error {
	s.closes++
	return s.closeErr
}

type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for index := range p {
		p[index] = 'x'
	}
	return len(p), nil
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("injected read failure") }

func makeSource(kind contracts.ArtifactKind, schema int, data []byte, stream *trackingStream) contracts.ArtifactSource {
	digest := sha256.Sum256(data)
	if stream == nil {
		stream = &trackingStream{reader: bytes.NewReader(data)}
	}
	return contracts.ArtifactSource{
		SourceID: "source_1", Kind: kind, SchemaVersion: schema, Size: int64(len(data)),
		SHA256: hex.EncodeToString(digest[:]), Content: stream,
	}
}

func artifactJob(root string, kind contracts.ArtifactKind) *Job {
	cfg := DefaultConfig()
	cfg.Fake.ArtifactKind = string(kind)
	cfg.Generation.Width, cfg.Generation.Height, cfg.Generation.FPS = 64, 64, 10
	job := &Job{ID: "job_test", Config: cfg}
	if kind == contracts.ArtifactSlicePlan {
		job.Materials = []LocalMaterial{{ID: "source", Path: filepath.Join(root, "input.mp4"), DurationMS: 1}}
	}
	return job
}

func TestVideoArtifactIntegrityAndDirectDelivery(t *testing.T) {
	root := t.TempDir()
	manager := NewArtifactManager(filepath.Join(root, "artifacts"), Toolchain{})
	job := artifactJob(root, contracts.ArtifactVideo)
	stream := &trackingStream{reader: bytes.NewReader([]byte("video-bytes"))}
	source := makeSource(contracts.ArtifactVideo, contracts.VideoSchemaV1, []byte("video-bytes"), stream)
	record, err := manager.Deliver(context.Background(), job, []contracts.ArtifactSource{source})
	if err != nil {
		t.Fatal(err)
	}
	if stream.closes != 1 {
		t.Fatalf("stream closed %d times, want exactly once", stream.closes)
	}
	if record.DeliveryPath != filepath.Join(root, "artifacts", job.ID, "delivery.mp4") || record.SourcePath != record.DeliveryPath {
		t.Fatalf("video was not directly delivered to a local-only path: %+v", record)
	}
	data, err := os.ReadFile(record.DeliveryPath)
	if err != nil || string(data) != "video-bytes" {
		t.Fatalf("unexpected direct video delivery: %q, %v", data, err)
	}
	if record.DeliverySHA256 != record.SHA256 || record.DeliverySize != int64(len(data)) {
		t.Fatal("delivery digest/size was not measured")
	}
}

func TestArtifactRejectsMalformedMetadataAndClosesEverything(t *testing.T) {
	valid := []byte("artifact")
	cases := []struct {
		name    string
		sources func() ([]contracts.ArtifactSource, []*trackingStream)
		code    contracts.ErrorCode
	}{
		{"zero artifacts", func() ([]contracts.ArtifactSource, []*trackingStream) { return nil, nil }, contracts.CodeArtifactInvalid},
		{"multiple artifacts", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a, b := &trackingStream{reader: bytes.NewReader(valid)}, &trackingStream{reader: bytes.NewReader(valid)}
			return []contracts.ArtifactSource{makeSource(contracts.ArtifactVideo, 1, valid, a), makeSource(contracts.ArtifactVideo, 1, valid, b)}, []*trackingStream{a, b}
		}, contracts.CodeArtifactInvalid},
		{"wrong kind", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid)}
			source := makeSource(contracts.ArtifactSlicePlan, 1, valid, a)
			return []contracts.ArtifactSource{source}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"wrong schema", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid)}
			return []contracts.ArtifactSource{makeSource(contracts.ArtifactVideo, 99, valid, a)}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"declared size too small", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid)}
			source := makeSource(contracts.ArtifactVideo, 1, valid, a)
			source.Size--
			return []contracts.ArtifactSource{source}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"declared size too large", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid)}
			source := makeSource(contracts.ArtifactVideo, 1, valid, a)
			source.Size++
			return []contracts.ArtifactSource{source}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"bad SHA", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid)}
			source := makeSource(contracts.ArtifactVideo, 1, valid, a)
			source.SHA256 = strings.Repeat("0", 64)
			return []contracts.ArtifactSource{source}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"declared over limit", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid)}
			source := makeSource(contracts.ArtifactVideo, 1, valid, a)
			source.Size = DefaultConfig().Render.MaxArtifactBytes + 1
			return []contracts.ArtifactSource{source}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"read failure", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: failingReader{}}
			return []contracts.ArtifactSource{makeSource(contracts.ArtifactVideo, 1, valid, a)}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"close failure", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid), closeErr: errors.New("close injected")}
			return []contracts.ArtifactSource{makeSource(contracts.ArtifactVideo, 1, valid, a)}, []*trackingStream{a}
		}, contracts.CodeArtifactInvalid},
		{"nil stream", func() ([]contracts.ArtifactSource, []*trackingStream) {
			source := makeSource(contracts.ArtifactVideo, 1, valid, nil)
			source.Content = nil
			return []contracts.ArtifactSource{source}, nil
		}, contracts.CodeArtifactInvalid},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			manager := NewArtifactManager(filepath.Join(root, "artifacts"), Toolchain{})
			sources, streams := test.sources()
			_, err := manager.Deliver(context.Background(), artifactJob(root, contracts.ArtifactVideo), sources)
			if err == nil || contracts.NormalizeError(err).Code != test.code {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, stream := range streams {
				if stream.closes != 1 {
					t.Fatalf("stream closed %d times on failure", stream.closes)
				}
			}
			if _, statErr := os.Stat(filepath.Join(root, "artifacts", "job_test")); !os.IsNotExist(statErr) {
				t.Fatal("invalid artifact published a local delivery directory")
			}
		})
	}
}

func TestArtifactReadIsBounded(t *testing.T) {
	root := t.TempDir()
	manager := NewArtifactManager(filepath.Join(root, "artifacts"), Toolchain{})
	stream := &trackingStream{reader: endlessReader{}}
	source := makeSource(contracts.ArtifactVideo, 1, []byte("1234"), stream)
	_, err := manager.Deliver(context.Background(), artifactJob(root, contracts.ArtifactVideo), []contracts.ArtifactSource{source})
	if err == nil {
		t.Fatal("endless artifact was accepted")
	}
	if stream.readBytes != 5 || stream.closes != 1 {
		t.Fatalf("read was not declaration-bound or stream not closed: reads=%d closes=%d", stream.readBytes, stream.closes)
	}
}

type staticProber struct {
	durations map[string]int64
	calls     int
}

func (p *staticProber) ProbeDuration(_ context.Context, path string) (int64, error) {
	p.calls++
	duration := p.durations[path]
	if duration == 0 {
		return 0, errors.New("no measured duration")
	}
	return duration, nil
}

type rendererSpy struct {
	calls  int
	plan   *sliceplan.Plan
	inputs map[string]string
	output string
	err    error
}

func (r *rendererSpy) Render(_ context.Context, plan *sliceplan.Plan, inputs map[string]string, output string, _ sliceplan.Limits) error {
	r.calls++
	r.plan, r.inputs, r.output = plan, inputs, output
	if r.err != nil {
		return r.err
	}
	return os.WriteFile(output, []byte("rendered-mp4"), 0o600)
}

func validPlanJSON() []byte {
	data, _ := json.Marshal(sliceplan.Plan{
		SchemaVersion: 1, Materials: []sliceplan.Material{{ID: "source"}},
		Operations: []sliceplan.Operation{{Type: sliceplan.OperationCopy, MaterialID: "source", StartMS: 0, EndMS: 5000}},
		Output:     sliceplan.Output{Width: 64, Height: 64, FPS: 10, Format: "mp4"},
	})
	return data
}

func TestSlicePlanUsesActualDurationsAndLocalOnlyPaths(t *testing.T) {
	root := t.TempDir()
	job := artifactJob(root, contracts.ArtifactSlicePlan)
	prober := &staticProber{durations: map[string]int64{job.Materials[0].Path: 5000}}
	spy := &rendererSpy{}
	manager := &ArtifactManager{Root: filepath.Join(root, "artifacts"), Prober: prober, Renderer: spy}
	data := validPlanJSON()
	stream := &trackingStream{reader: bytes.NewReader(data)}
	record, err := manager.Deliver(context.Background(), job, []contracts.ArtifactSource{makeSource(contracts.ArtifactSlicePlan, 1, data, stream)})
	if err != nil {
		t.Fatal(err)
	}
	if stream.closes != 1 || spy.calls != 1 || prober.calls != 1 {
		t.Fatalf("unexpected close/probe/render counts: %d %d %d", stream.closes, prober.calls, spy.calls)
	}
	if spy.output != filepath.Join(root, "artifacts", job.ID, "delivery.mp4") {
		t.Fatalf("plan influenced output path: %s", spy.output)
	}
	if len(spy.inputs) != 1 || spy.inputs["source"] != job.Materials[0].Path {
		t.Fatalf("renderer inputs were not locally controlled: %+v", spy.inputs)
	}
	if record.SourcePath != filepath.Join(root, "artifacts", job.ID, "source-plan.json") || record.DeliveryPath != spy.output {
		t.Fatalf("unexpected plan/delivery record: %+v", record)
	}
}

func TestMaliciousSlicePlansFailBeforeRendering(t *testing.T) {
	base := func() map[string]any {
		var value map[string]any
		_ = json.Unmarshal(validPlanJSON(), &value)
		return value
	}
	cases := map[string]func(map[string]any){
		"arbitrary path": func(value map[string]any) { value["path"] = `C:\\Windows\\System32\\cmd.exe` },
		"shell field":    func(value map[string]any) { value["shell"] = "calc.exe" },
		"free filter":    func(value map[string]any) { value["filter"] = "system(...)" },
		"unknown operation": func(value map[string]any) {
			value["operations"].([]any)[0].(map[string]any)["operation"] = "delete"
		},
		"illegal time range": func(value map[string]any) {
			value["operations"].([]any)[0].(map[string]any)["end_ms"] = 5001
		},
		"missing declaration": func(value map[string]any) { value["materials"] = []any{} },
		"extra declaration": func(value map[string]any) {
			value["materials"] = append(value["materials"].([]any), map[string]any{"id": "other"})
		},
		"non-mp4 output": func(value map[string]any) { value["output"].(map[string]any)["format"] = "webm" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			job := artifactJob(root, contracts.ArtifactSlicePlan)
			prober := &staticProber{durations: map[string]int64{job.Materials[0].Path: 5000}}
			spy := &rendererSpy{}
			manager := &ArtifactManager{Root: filepath.Join(root, "artifacts"), Prober: prober, Renderer: spy}
			value := base()
			mutate(value)
			data, _ := json.Marshal(value)
			stream := &trackingStream{reader: bytes.NewReader(data)}
			_, err := manager.Deliver(context.Background(), job, []contracts.ArtifactSource{makeSource(contracts.ArtifactSlicePlan, 1, data, stream)})
			if err == nil || contracts.NormalizeError(err).Code != contracts.CodeSlicePlanInvalid {
				t.Fatalf("malicious plan was not rejected with normalized plan error: %v", err)
			}
			if spy.calls != 0 || stream.closes != 1 {
				t.Fatalf("unsafe plan reached renderer or leaked stream: renders=%d closes=%d", spy.calls, stream.closes)
			}
			if _, statErr := os.Stat(filepath.Join(root, "artifacts", job.ID)); !os.IsNotExist(statErr) {
				t.Fatal("malicious plan left published artifacts")
			}
		})
	}
}
