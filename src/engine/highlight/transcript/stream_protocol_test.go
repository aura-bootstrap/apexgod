package transcript

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNDJSONStreamRejectsUnknownTrailingAndOversizedMessages(t *testing.T) {
	valid := `{"protocol":"fengshen.whispercpp.stream/v1","type":"ready","request_id":"E001-test"}`
	tests := []struct {
		name  string
		input string
	}{
		{name: "unknown field", input: strings.TrimSuffix(valid, "}") + `,"transcript":"secret raw text"}` + "\n"},
		{name: "trailing json", input: valid + `{}` + "\n"},
		{name: "empty message", input: "\n"},
		{name: "wrong version", input: strings.Replace(valid, StreamProtocolVersion, "other", 1) + "\n"},
		{name: "oversized", input: `{"protocol":"fengshen.whispercpp.stream/v1","type":"audio","request_id":"E001-test","pcm":"` + strings.Repeat("A", 5000) + `"}` + "\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			codec, err := newNDJSONStream(strings.NewReader(test.input), io.Discard, 4096)
			if err != nil {
				t.Fatal(err)
			}
			_, err = codec.Receive()
			if !errors.Is(err, ErrStreamProtocol) {
				t.Fatalf("invalid NDJSON error = %v", err)
			}
			if strings.Contains(err.Error(), "secret raw text") {
				t.Fatalf("protocol error leaked raw content: %v", err)
			}
		})
	}
}

func TestNDJSONStreamRoundTripAndOutboundLimit(t *testing.T) {
	var output bytes.Buffer
	codec, err := newNDJSONStream(strings.NewReader(""), &output, 4096)
	if err != nil {
		t.Fatal(err)
	}
	message := streamWireMessage{Protocol: StreamProtocolVersion, Type: "ready", RequestID: "E001-test"}
	if err := codec.Send(message); err != nil {
		t.Fatal(err)
	}
	reader, err := newNDJSONStream(bytes.NewReader(output.Bytes()), io.Discard, 4096)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := reader.Receive()
	if err != nil || decoded.Type != "ready" || decoded.RequestID != message.RequestID {
		t.Fatalf("NDJSON round trip = %+v, %v", decoded, err)
	}
	message.PCM = strings.Repeat("A", 5000)
	if err := codec.Send(message); !errors.Is(err, ErrStreamProtocol) {
		t.Fatalf("oversized outbound message error = %v", err)
	}
}

func TestStreamHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_STREAM_HELPER") != "1" {
		return
	}
	codec, err := newNDJSONStream(os.Stdin, os.Stdout, DefaultMaxStreamMessageBytes)
	if err != nil {
		return
	}
	message, err := codec.Receive()
	if err != nil {
		return
	}
	_ = codec.Send(streamWireMessage{Protocol: StreamProtocolVersion, Type: "ready", RequestID: message.RequestID})
	for {
		if _, err := codec.Receive(); err != nil {
			return
		}
	}
}

func TestExecStreamProcessCancellation(t *testing.T) {
	t.Setenv("GO_WANT_STREAM_HELPER", "1")
	ctx, cancel := context.WithCancel(context.Background())
	process, err := startExecStreamProcess(ctx, os.Args[0], "-test.run=^TestStreamHelperProcess$")
	if err != nil {
		t.Fatal(err)
	}
	defer process.Close()
	if err := process.Send(streamWireMessage{Protocol: StreamProtocolVersion, Type: "start", RequestID: "E001-cancel"}); err != nil {
		t.Fatal(err)
	}
	ready, err := process.Receive()
	if err != nil || ready.Type != "ready" {
		t.Fatalf("helper process ready = %+v, %v", ready, err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := process.Receive()
		result <- err
	}()
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("canceled process receive returned no error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native stream process did not stop after cancellation")
	}
}
