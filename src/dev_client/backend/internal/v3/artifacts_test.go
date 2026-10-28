package v3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/contracts"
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

func artifactJob() *Job {
	return &Job{ID: "job_test", Config: DefaultConfig(), OfflineFake: true}
}

func TestVideoArtifactIntegrityAndDirectDelivery(t *testing.T) {
	root := t.TempDir()
	manager := NewArtifactManager(filepath.Join(root, "artifacts"))
	job := artifactJob()
	stream := &trackingStream{reader: bytes.NewReader([]byte("video-bytes"))}
	source := makeSource(contracts.ArtifactVideo, contracts.VideoSchemaV1, []byte("video-bytes"), stream)
	record, err := manager.Deliver(context.Background(), job, []contracts.ArtifactSource{source})
	if err != nil {
		t.Fatal(err)
	}
	if stream.closes != 1 {
		t.Fatalf("stream closed %d times, want exactly once", stream.closes)
	}
	if record.Kind != contracts.ArtifactVideo || record.SchemaVersion != contracts.VideoSchemaV1 {
		t.Fatalf("non-video artifact was delivered: %+v", record)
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
		{"slice plan wrong kind", func() ([]contracts.ArtifactSource, []*trackingStream) {
			a := &trackingStream{reader: bytes.NewReader(valid)}
			source := makeSource(contracts.ArtifactSlicePlan, contracts.SlicePlanSchemaV1, valid, a)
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
			manager := NewArtifactManager(filepath.Join(root, "artifacts"))
			sources, streams := test.sources()
			_, err := manager.Deliver(context.Background(), artifactJob(), sources)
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
	manager := NewArtifactManager(filepath.Join(root, "artifacts"))
	stream := &trackingStream{reader: endlessReader{}}
	source := makeSource(contracts.ArtifactVideo, 1, []byte("1234"), stream)
	_, err := manager.Deliver(context.Background(), artifactJob(), []contracts.ArtifactSource{source})
	if err == nil {
		t.Fatal("endless artifact was accepted")
	}
	if stream.readBytes != 5 || stream.closes != 1 {
		t.Fatalf("read was not declaration-bound or stream not closed: reads=%d closes=%d", stream.readBytes, stream.closes)
	}
}
