package integration

import "testing"

func TestDialectSichuanNaturalStyleContract(t *testing.T) {
	if !dialectStyleValid("sichuan_natural") {
		t.Fatal("sichuan_natural style not allowed by integration dialectStyleValid")
	}
	if dialectStyleValid("sichuan_unknown") {
		t.Fatal("sichuan_unknown style unexpectedly allowed")
	}
}

func dialectExpectedSceneAssetCounts() (int, int) {
	baseModels := map[string]bool{
		"whisper-asr": true, "whisper-vad": true, "local-text": true, "local-vision": true,
		"demucs": true, "demucs-ft": true, "seed-vc": true, "seed-whisper": true, "campplus": true, "bigvgan": true,
		"haar-frontal": true, "haar-profile": true, "vsr-sttn-auto": true, "vsr-sttn-det": true, "vsr-lama": true,
		"vsr-propainter": true, "pp-ocrv5-mobile": true, "pp-ocrv5-server": true,
	}
	extraModels := map[string]bool{}
	wantScenes := 8
	seenScene := map[string]bool{}
	for _, fn := range dialectSceneProviders {
		for _, def := range fn() {
			if !seenScene[def.ID] {
				seenScene[def.ID] = true
				wantScenes++
			}
			for _, id := range def.RequiredModels {
				if !baseModels[id] {
					extraModels[id] = true
				}
			}
		}
	}
	return wantScenes, 18 + len(extraModels)
}
