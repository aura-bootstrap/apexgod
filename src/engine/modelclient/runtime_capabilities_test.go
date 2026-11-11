package modelclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func capabilityFixture(t *testing.T, includeVAD bool) (*Client, func()) {
	t.Helper()
	transcribeFiles := []BindingFileSelection{{ModelID: "whisper-asr", FileID: "asr1"}}
	if includeVAD {
		transcribeFiles = append(transcribeFiles, BindingFileSelection{ModelID: "whisper-vad", FileID: "vad1"})
	}
	snapshot := BindingSnapshot{
		SchemaVersion: 1,
		Revision:      3,
		Bindings: map[string]BindingView{
			"highlight.transcribe": {
				Ref:         ExecutionBindingRef{Scene: "highlight.transcribe", Revision: 1, SHA256: strings.Repeat("a", 64)},
				Component:   ExecutionComponentRef{ID: "whisper-stream", Version: "4979e04-stream-v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: "fengshen.whispercpp.stream/v1"},
				InventoryID: "inventory1",
				Files:       transcribeFiles,
				Device:      "cpu",
			},
			"highlight.score": {
				Ref:         ExecutionBindingRef{Scene: "highlight.score", Revision: 2, SHA256: strings.Repeat("c", 64)},
				Component:   ExecutionComponentRef{ID: "llama-runtime", Version: "b12182", ManifestSHA256: strings.Repeat("d", 64), Protocol: "llama.cpp.server.http/b12182"},
				InventoryID: "inventory1",
				Files:       []BindingFileSelection{{ModelID: "local-text", FileID: "text1"}},
				Device:      "cpu",
			},
		},
	}
	components := []ComponentRecord{
		{ComponentID: "whisper-stream", Version: "4979e04-stream-v1", FilesState: "complete"},
		{ComponentID: "llama-runtime", Version: "b12182", FilesState: "complete"},
	}
	mux := http.NewServeMux()
	mux.HandleFunc(BindingsPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snapshot)
	})
	mux.HandleFunc(ComponentsPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(components)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return client, server.Close
}

func TestRuntimeCapabilitiesDerivesWhisperVAD(t *testing.T) {
	for _, test := range []struct {
		name             string
		includeVAD, want bool
	}{
		{name: "vad file present", includeVAD: true, want: true},
		{name: "no vad file", includeVAD: false, want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, closeServer := capabilityFixture(t, test.includeVAD)
			defer closeServer()
			capabilities, err := client.RuntimeCapabilities(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var transcribe *RuntimeCapability
			for i := range capabilities.Capabilities {
				switch capabilities.Capabilities[i].Scene {
				case "highlight.transcribe":
					transcribe = &capabilities.Capabilities[i]
				case "highlight.score":
					if capabilities.Capabilities[i].VADEnabled != nil {
						t.Fatal("non-transcribe capability carries vad_enabled")
					}
				}
			}
			if transcribe == nil || transcribe.VADEnabled == nil {
				t.Fatal("transcribe capability is missing vad_enabled")
			}
			if *transcribe.VADEnabled != test.want {
				t.Fatalf("vad_enabled = %v, want %v", *transcribe.VADEnabled, test.want)
			}
			if err := transcribe.Validate(); err != nil {
				t.Fatalf("capability invalid: %v", err)
			}
		})
	}
}
