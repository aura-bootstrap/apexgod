package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func makeTestWAV(format PCMFormat, samples []int16) []byte {
	dataSize := len(samples) * 2
	result := make([]byte, 44+dataSize)
	copy(result[0:4], "RIFF")
	binary.LittleEndian.PutUint32(result[4:8], uint32(len(result)-8))
	copy(result[8:12], "WAVE")
	copy(result[12:16], "fmt ")
	binary.LittleEndian.PutUint32(result[16:20], 16)
	binary.LittleEndian.PutUint16(result[20:22], 1)
	binary.LittleEndian.PutUint16(result[22:24], uint16(format.Channels))
	binary.LittleEndian.PutUint32(result[24:28], uint32(format.SampleRate))
	binary.LittleEndian.PutUint32(result[28:32], uint32(format.SampleRate*format.Channels*format.BitsPerSample/8))
	binary.LittleEndian.PutUint16(result[32:34], uint16(format.Channels*format.BitsPerSample/8))
	binary.LittleEndian.PutUint16(result[34:36], uint16(format.BitsPerSample))
	copy(result[36:40], "data")
	binary.LittleEndian.PutUint32(result[40:44], uint32(dataSize))
	for index, sample := range samples {
		binary.LittleEndian.PutUint16(result[44+index*2:46+index*2], uint16(sample))
	}
	return result
}

func writeTestWAV(path string, samples []int16) error {
	return os.WriteFile(path, makeTestWAV(AnalysisFormat(), samples), 0o600)
}

func validPrepared(path string, duration float64) PreparedAudio {
	return PreparedAudio{
		SourceVideoPath: "episode.mp4", WAVPath: path, EpisodeNumber: 1,
		DurationSec: duration, MediaDurationSec: duration,
		SampleCount: int64(duration * AnalysisSampleRate), Format: AnalysisFormat(),
		ContentSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func TestReadWAVValidPCM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "analysis.wav")
	samples := []int16{0, 1, -1, 32767, -32768}
	if err := writeTestWAV(path, samples); err != nil {
		t.Fatal(err)
	}
	pcm, err := ReadWAV(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pcm.Samples, samples) || pcm.Format != AnalysisFormat() {
		t.Fatalf("decoded PCM mismatch: %+v", pcm)
	}
	if pcm.DurationSec != float64(len(samples))/AnalysisSampleRate || len(pcm.ContentSHA256) != 64 || pcm.FileSize != int64(44+len(samples)*2) {
		t.Fatalf("duration/identity mismatch: %+v", pcm)
	}
}

func TestReadWAVRejectsMalformedOrUnexpectedInput(t *testing.T) {
	valid := makeTestWAV(AnalysisFormat(), []int16{1, 2, 3, 4})
	wrongRate := makeTestWAV(PCMFormat{SampleRate: 8000, Channels: 1, BitsPerSample: 16}, []int16{1})
	wrongChannels := makeTestWAV(PCMFormat{SampleRate: 16000, Channels: 2, BitsPerSample: 16}, []int16{1})
	wrongBits := makeTestWAV(PCMFormat{SampleRate: 16000, Channels: 1, BitsPerSample: 8}, []int16{1})
	nonPCM := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint16(nonPCM[20:22], 3)
	wrongBlockAlign := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint16(wrongBlockAlign[32:34], 4)
	oddData := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint32(oddData[40:44], 3)
	oddData = oddData[:len(oddData)-1]
	binary.LittleEndian.PutUint32(oddData[4:8], uint32(len(oddData)-8))
	missingData := append([]byte(nil), valid[:36]...)
	binary.LittleEndian.PutUint32(missingData[4:8], uint32(len(missingData)-8))

	tests := []struct {
		name string
		data []byte
	}{
		{name: "empty", data: nil},
		{name: "not RIFF", data: []byte("not a wave file")},
		{name: "truncated", data: valid[:len(valid)-2]},
		{name: "trailing bytes", data: append(append([]byte(nil), valid...), 0)},
		{name: "wrong sample rate", data: wrongRate},
		{name: "wrong channels", data: wrongChannels},
		{name: "wrong bit depth", data: wrongBits},
		{name: "non PCM encoding", data: nonPCM},
		{name: "inconsistent block alignment", data: wrongBlockAlign},
		{name: "odd PCM byte count", data: oddData},
		{name: "missing data chunk", data: missingData},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad.wav")
			if err := os.WriteFile(path, test.data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadWAV(context.Background(), path); !errors.Is(err, ErrWAVFormat) {
				t.Fatalf("ReadWAV error = %v, want ErrWAVFormat", err)
			}
		})
	}
}

func TestReadWAVBoundsFileAndStream(t *testing.T) {
	data := makeTestWAV(AnalysisFormat(), []int16{1, 2})
	path := filepath.Join(t.TempDir(), "limited.wav")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWAV(context.Background(), path, ReadOptions{MaxBytes: int64(len(data) - 1)}); !errors.Is(err, ErrWAVTooLarge) {
		t.Fatalf("file limit error = %v", err)
	}
	if _, err := readAllContext(context.Background(), bytes.NewReader(data), int64(len(data)-1)); !errors.Is(err, ErrWAVTooLarge) {
		t.Fatalf("stream limit error = %v", err)
	}
}

func TestReadWAVHonorsContextDuringRead(t *testing.T) {
	t.Run("before open", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := ReadWAV(ctx, filepath.Join(t.TempDir(), "missing.wav")); !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadWAV error = %v", err)
		}
	})
	t.Run("blocked reader", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		reader := &blockingTestReader{ctx: ctx, entered: make(chan struct{})}
		done := make(chan error, 1)
		go func() {
			_, err := readAllContext(ctx, reader, 1024)
			done <- err
		}()
		<-reader.entered
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked read error = %v", err)
		}
	})
}

type blockingTestReader struct {
	ctx     context.Context
	entered chan struct{}
	once    sync.Once
}

func (r *blockingTestReader) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}
