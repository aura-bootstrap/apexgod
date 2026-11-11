package highlight

import (
	"context"
	"testing"
)

func TestDevelopmentScorerRouteMatrix(t *testing.T) {
	for _, test := range []struct {
		name   string
		config Config
		valid  bool
	}{
		{name: "local loopback", config: localTestConfig(), valid: true},
		{name: "cloud direct", config: validTestConfig(), valid: true},
		{name: "legacy cloud direct", config: func() Config {
			config := legacyConfigDefaults()
			config.Version = 1
			return config
		}(), valid: true},
		{name: "local with direct route", config: func() Config {
			config := localTestConfig()
			config.ScoreRoute = "direct"
			return config
		}()},
		{name: "cloud with loopback route", config: func() Config {
			config := validTestConfig()
			config.ScoreRoute = "loopback"
			return config
		}()},
		{name: "user-only highlight api route", config: func() Config {
			config := validTestConfig()
			config.ScoreRoute = "highlight_api"
			return config
		}()},
		{name: "ambiguous audio-text snapshot", config: func() Config {
			config := localTestConfig()
			config.ModelExecution = ""
			return config
		}()},
		{name: "mixed legacy snapshot", config: func() Config {
			config := legacyConfigDefaults()
			config.Version = 1
			config.AudioFeatureSchema = "audio_features_v1"
			return config
		}()},
	} {
		t.Run(test.name, func(t *testing.T) {
			var plaintext []byte
			if test.config.Scoring.Provider != ProviderLocal {
				plaintext = []byte("sk-route-test")
			}
			scorer, err := NewScorer(test.config, plaintext)
			if test.valid && (err != nil || scorer == nil) {
				t.Fatalf("valid route rejected: scorer=%v err=%v", scorer, err)
			}
			if !test.valid && (err == nil || scorer != nil) {
				t.Fatalf("invalid route accepted: scorer=%v err=%v", scorer, err)
			}
		})
	}
}

type countingSecretStore struct {
	*MemorySecretStore
	gets   int
	status int
	puts   int
}

func (s *countingSecretStore) Put(ctx context.Context, revision string, plaintext []byte) error {
	s.puts++
	return s.MemorySecretStore.Put(ctx, revision, plaintext)
}

func (s *countingSecretStore) Get(ctx context.Context, revision string) ([]byte, error) {
	s.gets++
	return s.MemorySecretStore.Get(ctx, revision)
}

func (s *countingSecretStore) Status(ctx context.Context, revision string) (bool, error) {
	s.status++
	return s.MemorySecretStore.Status(ctx, revision)
}

func TestLocalEmptyKeySnapshotReadsNoSecretOrRemoteDependency(t *testing.T) {
	secrets := &countingSecretStore{MemorySecretStore: NewMemorySecretStore()}
	manager := NewConfigManager(t.TempDir(), secrets)
	if _, set, err := manager.Save(context.Background(), localTestConfig(), ""); err != nil || set {
		t.Fatalf("save: set=%v err=%v", set, err)
	}
	secrets.gets, secrets.status, secrets.puts = 0, 0, 0
	snapshot, err := manager.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := manager.ResolveSecret(context.Background(), snapshot)
	if err != nil || len(plaintext) != 0 {
		t.Fatalf("resolve: %q %v", plaintext, err)
	}
	if _, err := NewScorer(snapshot, plaintext); err != nil {
		t.Fatal(err)
	}
	if secrets.gets != 0 || secrets.status != 0 || secrets.puts != 0 {
		t.Fatalf("empty local key touched secret dependencies: gets=%d status=%d puts=%d", secrets.gets, secrets.status, secrets.puts)
	}
}
