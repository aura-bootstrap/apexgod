package modelclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testInventoryDoc = `{"id":"0123456789abcdef0123456789abcdef","registry_revision":9,"finished_at":"2026-11-13T00:00:00Z","complete":true,"stale":false,"models":[{"id":"whisper-asr","discovery_status":"found","identity_status":"recognized_by_rule","composition_status":"complete","dependency_status":"not_applicable","file_count":1,"size":{"bytes":"466000000","complete":true}},{"id":"whisper-vad","discovery_status":"missing","identity_status":"unknown","composition_status":"unknown","dependency_status":"unknown","file_count":0,"size":{"complete":false}}]}`

const testComponentRecords = `[{"component_id":"whisper-batch","version":"v1","packaging":"native","platform":"matched","files_state":"complete","integrity":"matched","startup_test":"passed","protocol_evidence":"declared_not_tested","manifest_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","startup_report":{"component_id":"whisper-batch","version":"v1","manifest_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","startup_test":"passed"},"inference":"not_tested"}]`

func inventoryTestServer(t *testing.T, state, inventory string) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/components", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(testComponentRecords))
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(state))
	})
	mux.HandleFunc("/api/inventories/0123456789abcdef0123456789abcdef", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(inventory))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDependenciesComposesPersistedInventory(t *testing.T) {
	c := inventoryTestServer(t, `{"registry":{"revision":9},"last_complete_inventory":"0123456789abcdef0123456789abcdef"}`, testInventoryDoc)
	snap, err := c.Dependencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.InventoryID != "0123456789abcdef0123456789abcdef" || snap.RegistryRevision != 9 || snap.InventoryRevision != 9 || !snap.Complete || snap.Stale || snap.FinishedAt.IsZero() {
		t.Fatalf("%+v", snap)
	}
	if len(snap.Components) != 1 || snap.Components[0].ID != "whisper-batch" {
		t.Fatalf("%+v", snap.Components)
	}
	component := snap.Components[0]
	if component.StartupTest != "passed" || component.ProtocolEvidence != "declared_not_tested" || !component.StartupBuildBound {
		t.Fatalf("startup/protocol evidence not composed: %+v", component)
	}
	if len(snap.Models) != 2 || !snap.Models[0].NonEmpty || snap.Models[0].Discovery != "found" || snap.Models[1].NonEmpty {
		t.Fatalf("%+v", snap.Models)
	}
}

func TestDependenciesWithoutInventoryStaysUnknown(t *testing.T) {
	c := inventoryTestServer(t, `{"registry":{"revision":9},"last_complete_inventory":""}`, testInventoryDoc)
	snap, err := c.Dependencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.InventoryID != "" || len(snap.Models) != 0 || snap.RegistryRevision != 9 {
		t.Fatalf("%+v", snap)
	}
	if len(snap.Components) != 1 {
		t.Fatalf("%+v", snap.Components)
	}
}

func TestDependenciesInventoryRevisionMismatchSurfaces(t *testing.T) {
	c := inventoryTestServer(t, `{"registry":{"revision":10},"last_complete_inventory":"0123456789abcdef0123456789abcdef"}`, testInventoryDoc)
	snap, err := c.Dependencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.RegistryRevision != 10 || snap.InventoryRevision != 9 {
		t.Fatalf("%+v", snap)
	}
}

func TestDependenciesRegistryRevisionBeyondInt64(t *testing.T) {
	// 中心 revision 是随机 uint64,约半数取值超 int64 上限;解析必须覆盖全域,
	// 否则 RegistryRevision 留 0 与盘点 revision 不等,权重检查恒判失效。
	const rev = "13306725039242732729"
	inv := strings.Replace(testInventoryDoc, `"registry_revision":9`, `"registry_revision":`+rev, 1)
	c := inventoryTestServer(t, `{"registry":{"revision":`+rev+`},"last_complete_inventory":"0123456789abcdef0123456789abcdef"}`, inv)
	snap, err := c.Dependencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.RegistryRevision != 13306725039242732729 || snap.InventoryRevision != 13306725039242732729 {
		t.Fatalf("%+v", snap)
	}
}

func TestStartupBuildBoundBinding(t *testing.T) {
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	base := ComponentRecord{
		ComponentID: "whisper-stream", Version: "v1", Packaging: "native",
		Platform: "matched", FilesState: "complete", Integrity: "matched",
		StartupTest: "passed", ManifestSHA256: sha,
		StartupReport: &StartupReport{ComponentID: "whisper-stream", Version: "v1", ManifestSHA256: sha, StartupTest: "passed"},
	}
	if !base.startupBuildBound() {
		t.Fatal("fully bound report must compute StartupBuildBound=true")
	}
	upper := base
	upper.StartupReport = &StartupReport{ComponentID: "whisper-stream", Version: "v1", ManifestSHA256: strings.ToUpper(sha), StartupTest: "passed"}
	if !upper.startupBuildBound() {
		t.Fatal("manifest sha comparison must be case-insensitive")
	}
	for name, mutate := range map[string]func(*ComponentRecord){
		"sha_mismatch":       func(r *ComponentRecord) { r.StartupReport.ManifestSHA256 = strings.Repeat("b", 64) },
		"integrity_stale":    func(r *ComponentRecord) { r.Integrity = "stale" },
		"report_missing":     func(r *ComponentRecord) { r.StartupReport = nil },
		"version_mismatch":   func(r *ComponentRecord) { r.StartupReport.Version = "v2" },
		"component_mismatch": func(r *ComponentRecord) { r.StartupReport.ComponentID = "whisper-batch" },
		"report_not_passed":  func(r *ComponentRecord) { r.StartupReport.StartupTest = "failed" },
		"startup_not_passed": func(r *ComponentRecord) { r.StartupTest = "not_tested" },
		"files_incomplete":   func(r *ComponentRecord) { r.FilesState = "incomplete" },
		"platform_mismatch":  func(r *ComponentRecord) { r.Platform = "mismatch" },
		"manifest_sha_empty": func(r *ComponentRecord) { r.ManifestSHA256 = "" },
	} {
		record := base
		record.StartupReport = &StartupReport{ComponentID: base.ComponentID, Version: base.Version, ManifestSHA256: sha, StartupTest: "passed"}
		mutate(&record)
		if record.startupBuildBound() {
			t.Fatalf("%s must not bind the startup report", name)
		}
	}
}
