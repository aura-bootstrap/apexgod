package scoring

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func audioGoldenUnit(id string, start, end float64) domain.SpeechUnit {
	return domain.SpeechUnit{ID: id, StartSec: start, EndSec: end, Text: "完整台词。", AlignmentReliable: true}
}

func audioGoldenFeatures() domain.CandidateAudioFeatures {
	unavailableChange := func() (domain.LoudnessMetrics, domain.SpeechRateMetrics, domain.PitchMetrics) {
		return domain.LoudnessMetrics{Available: false, Reason: "context_unavailable"},
			domain.SpeechRateMetrics{Available: false, Reason: "transcript_unavailable"},
			domain.PitchMetrics{Available: false, Reason: "insufficient_voiced_frames"}
	}
	loudness, speechRate, pitch := unavailableChange()
	unit := func(id string, start, end float64) domain.UnitAudioMetrics {
		loudness, speechRate, pitch := unavailableChange()
		return domain.UnitAudioMetrics{UnitID: id, StartSec: start, EndSec: end, Loudness: loudness, SpeechRate: speechRate, Pitch: pitch}
	}
	return domain.CandidateAudioFeatures{
		Schema: domain.AudioFeatureSchemaV1, Window: domain.AudioInterval{StartSec: 10, EndSec: 20},
		VAD:     domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Speech:  []domain.AudioInterval{{StartSec: 10, EndSec: 12}, {StartSec: 13, EndSec: 15}},
		Silence: []domain.AudioInterval{{StartSec: 12, EndSec: 13}, {StartSec: 15, EndSec: 16}},
		Pauses:  []domain.AudioInterval{{StartSec: 12, EndSec: 13}}, Overlaps: []domain.OverlapInterval{},
		Loudness: loudness, SpeechRate: speechRate, Pitch: pitch,
		UnitMetrics: []domain.UnitAudioMetrics{unit("U00001", 10, 12), unit("U00002", 13, 15)}, SoundEvents: []domain.SoundEvent{},
	}
}

func audioGoldenCandidate() CandidateInput {
	features := audioGoldenFeatures()
	return CandidateInput{
		RequestID: "audio-golden-request", TaskID: "audio-golden-task", AnalysisChain: domain.AnalysisChainAudioTextV1,
		EpisodeNumber: 1, CandidateIndex: 0, StartSec: 10, EndSec: 20,
		SourceSignals: []string{"speech_pause", "statement_boundary"},
		EligibleUnits: []domain.SpeechUnit{audioGoldenUnit("U00001", 10, 12), audioGoldenUnit("U00002", 13, 15)},
		ContextUnits:  []domain.SpeechUnit{}, AudioFeatures: &features,
		MinHighlightScore: DefaultMinHighlightScore, MinCompletenessScore: DefaultMinCompletenessScore,
	}
}

func audioGoldenWindow() domain.AudioFeatureValidationWindow {
	return domain.AudioFeatureValidationWindow{
		StartSec: 10, EndSec: 20, MediaDurationSec: 100,
		EligibleUnits: []domain.SpeechUnit{audioGoldenUnit("U00001", 10, 12), audioGoldenUnit("U00002", 13, 15)}, ContextUnits: []domain.SpeechUnit{},
	}
}

func TestAudioFeatureLocalServerRequestBodyGolden(t *testing.T) {
	input := audioGoldenCandidate()
	config := ModelConfig{Model: "shared-text-model"}
	localRequest, err := BuildTextRequest(input, config)
	if err != nil {
		t.Fatal(err)
	}
	serverRequest, err := BuildTextRequest(input, config)
	if err != nil {
		t.Fatal(err)
	}
	localBody, err := json.Marshal(localRequest)
	if err != nil {
		t.Fatal(err)
	}
	serverBody, err := json.Marshal(serverRequest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(localBody, serverBody) {
		t.Fatalf("local/server request bodies diverged:\nlocal=%s\nserver=%s", localBody, serverBody)
	}
	digest := sha256.Sum256(localBody)
	const wantSHA256 = "a3bfff3b73ec18f3537df08eba4ac52bbc8ddaaa334d08d0ae962a4edfb8dff0"
	if got := hex.EncodeToString(digest[:]); got != wantSHA256 {
		t.Fatalf("shared request golden changed: got %s want %s", got, wantSHA256)
	}
	for _, forbidden := range []string{"image_url", "data:image", "contact_sheet", "pcm", "spectrum", "wav_path", "audio_base64"} {
		if strings.Contains(string(localBody), forbidden) {
			t.Fatalf("shared request contains forbidden media field %q", forbidden)
		}
	}
}

func TestAudioFeatureLocalServerStrictJSONGoldenFixtures(t *testing.T) {
	valid := audioGoldenFeatures()
	invalidSchema := valid
	invalidSchema.Schema = "audio_features_v2"
	invalidInterval := valid
	invalidInterval.Pauses = append([]domain.AudioInterval(nil), valid.Pauses...)
	invalidInterval.Pauses[0].StartSec = invalidInterval.Pauses[0].EndSec
	invalidMetric := valid
	invalidMetric.UnitMetrics = append([]domain.UnitAudioMetrics(nil), valid.UnitMetrics...)
	invalidMetric.UnitMetrics[0].Loudness = domain.LoudnessMetrics{Available: true}
	for _, test := range []struct {
		name     string
		features domain.CandidateAudioFeatures
		valid    bool
	}{
		{name: "valid", features: valid, valid: true},
		{name: "invalid schema", features: invalidSchema},
		{name: "invalid interval", features: invalidInterval},
		{name: "invalid metric", features: invalidMetric},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(test.features)
			if err != nil {
				t.Fatal(err)
			}
			localFeatures, localErr := domain.DecodeAudioFeaturesJSON(data, audioGoldenWindow())
			serverFeatures, serverErr := domain.DecodeCandidateAudioFeaturesJSON(data, audioGoldenWindow())
			if (localErr == nil) != test.valid || (serverErr == nil) != test.valid {
				t.Fatalf("golden validity diverged: local=%v server=%v", localErr, serverErr)
			}
			if test.valid {
				if localFeatures.Schema != serverFeatures.Schema || localFeatures.Window != serverFeatures.Window {
					t.Fatalf("valid golden decoded differently: local=%+v server=%+v", localFeatures, serverFeatures)
				}
				return
			}
			if !errors.Is(localErr, domain.ErrInvalidAudioFeatures) || !errors.Is(serverErr, domain.ErrInvalidAudioFeatures) {
				t.Fatalf("invalid golden classification diverged: local=%v server=%v", localErr, serverErr)
			}
		})
	}
}
