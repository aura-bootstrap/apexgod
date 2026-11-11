package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"fengshen-slicer/engine/internal/user/cardkey"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/v3engine"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
)

func faceCapabilityFixture() integration.RuntimeCapabilities {
	return integration.RuntimeCapabilities{Schema: 1, Capabilities: []integration.RuntimeCapability{{Scene: "image.face", State: integration.CapabilityAvailable, Binding: &integration.ExecutionBindingRef{Scene: "image.face", Revision: 1, SHA256: strings.Repeat("a", 64)}, Component: &integration.ExecutionComponentRef{ID: "haar-consumer", Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: "haar/v1"}}}}
}

func TestCenterFacePreflightRejectsInvalidAuthorizationWithCachedConfig(t *testing.T) {
	for _, mode := range []string{"nil", "banned"} {
		t.Run(mode, func(t *testing.T) {
			s := &server{}
			if mode == "banned" {
				s = newGatedServer(t, map[string]any{"ok": false, "code": "CARD_BANNED", "message": "private authorization diagnostic"})
			}
			cfg, _, err := (&httpV3Guard{}).FetchV3(context.Background(), "test")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "cached-config.json")
			raw, err := json.Marshal(map[string]any{"config": cfg, "config_ref": &cardkey.V3ConfigRef{Track: cardkey.V3ConfigTrack, ParamVersion: 1, ContractVersion: cardkey.V3ContractVersion}})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			s.v3Config = cardkey.OpenV3ConfigCache(s.guard, path)
			if config, _, err := s.v3Config.Get(context.Background(), "test", mode == "banned"); err != nil || config == nil {
				t.Fatalf("cached config must remain usable: %v", err)
			}
			// Detect even modelCenter initialization, before Inspect/session/upload.
			if s.modelCenterClient != nil {
				t.Fatal("unexpected initial center client")
			}
			got, err := s.centerFacePreflight(context.Background(), v3engine.FacePreflightRequest{RequestID: "face-denied", ImagePath: "private-path", ImageSHA256: strings.Repeat("c", 64)})
			if err == nil || err.Error() != "center_authorization_required" || got != "" {
				t.Errorf("authorization not stably denied: %q %v", got, err)
			}
			if s.modelCenterClient != nil || s.modelCenterErr != nil {
				t.Fatal("authorization failure initialized center")
			}
			initialized := false
			s.modelCenterOnce.Do(func() { initialized = true })
			if !initialized {
				t.Fatal("authorization failure called modelCenter")
			}
		})
	}
}

func TestFreezeFaceCapability(t *testing.T) {
	for _, mode := range []string{"available", "busy", "missing", "unsupported", "wrong_component", "stale", "duplicate", "failed", "schema"} {
		t.Run(mode, func(t *testing.T) {
			caps := faceCapabilityFixture()
			c := &caps.Capabilities[0]
			switch mode {
			case "busy":
				c.State = integration.CapabilityBusy
			case "missing":
				c.Binding = nil
			case "unsupported":
				c.Component.Protocol = "unknown/v9"
			case "wrong_component":
				c.Component.ID = "llama-runtime"
			case "stale":
				c.Binding.Scene = "highlight.score"
			case "duplicate":
				caps.Capabilities = append(caps.Capabilities, *c)
			case "failed":
				c.State = integration.CapabilityFailed
			case "schema":
				caps.Schema = 9
			}
			b, err := freezeFaceCapability(caps)
			if mode != "available" && mode != "busy" {
				if err == nil {
					t.Fatal("invalid capability accepted")
				}
				return
			}
			if err != nil || b.Binding != *c.Binding || b.Component != *c.Component {
				t.Fatalf("freeze: %v %v", b, err)
			}
			c.Binding.Revision++
			if b.Binding.Revision != 1 {
				t.Fatal("binding not frozen")
			}
		})
	}
}

func TestFacePreflightReceiptRequiredAndResultTyped(t *testing.T) {
	for _, mode := range []string{"frontal", "profile", "no_face", "no_receipt", "unknown_post", "cancelled", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			b, _ := freezeFaceCapability(faceCapabilityFixture())
			calls := 0
			result, err := runFacePreflight(context.Background(), v3engine.FacePreflightRequest{RequestID: "face-test", ImagePath: "private-path", ImageSHA256: strings.Repeat("c", 64)}, b, func(ctx context.Context, record func(mediaclient.Receipt) error) (integration.RuntimeFaceResult, error) {
				calls++
				if mode == "unknown_post" {
					return "", errors.New("unknown POST")
				}
				if mode == "cancelled" {
					return "", context.Canceled
				}
				if mode != "no_receipt" {
					r := mediaJournalFixture("image.face")
					r.TaskID = "face-test"
					r.Binding = b
					r.Body.Component = b.Component
					r = mediaJournalSnapshot(r, "succeeded", 4)
					if mode == "frontal" || mode == "profile" || mode == "no_face" {
						r.Completion = &integration.RuntimeCompletion{Snapshot: *r.Snapshot, Body: r.Body, Result: integration.RuntimeResult{Component: b.Component, Face: integration.RuntimeFaceResult(mode)}}
						r.Snapshot.Acknowledged = true
					}
					if err := record(r); err != nil {
						t.Fatal(err)
					}
				}
				return integration.RuntimeFaceResult(mode), nil
			})
			if calls != 1 {
				t.Fatal("write request retried")
			}
			if mode == "frontal" || mode == "profile" || mode == "no_face" {
				if err != nil || string(result) != mode {
					t.Fatalf("result=%v err=%v", result, err)
				}
			} else if err == nil || result != "" {
				t.Fatalf("failure accepted: %v %v", result, err)
			}
		})
	}
}
