package modelclient

import (
	"strings"
	"testing"
)

// runtimeRouteAllowed mirrors the center's own route predicate
// (internal/integration.RuntimeRouteAllowed). It is duplicated here on purpose:
// the external service is read-only, so the contract can only be pinned from
// this side. A path the client invents fails this test instead of timing out at
// runtime against a 404.
func runtimeRouteAllowed(method, path string) bool {
	if path == RuntimeAssetsPath || path == RuntimeJobsPath {
		return method == "POST"
	}
	if !strings.HasPrefix(path, RuntimeJobsPath+"/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, RuntimeJobsPath+"/"), "/")
	if len(parts[0]) == 0 || len(parts[0]) > 128 {
		return false
	}
	for _, c := range parts[0] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	if len(parts) == 1 {
		return method == "GET"
	}
	if len(parts) == 2 {
		return parts[1] == "events" && method == "GET" || (parts[1] == "cancel" || parts[1] == "ack") && method == "POST"
	}
	return len(parts) == 3 && parts[1] == "results" && parts[2] != "" && method == "GET"
}

func TestRuntimeRoutesMatchCenterAllowList(t *testing.T) {
	const job = "job-1"
	const result = "result-1"
	for _, route := range []struct{ method, path string }{
		{"POST", RuntimeAssetsPath},
		{"POST", RuntimeJobsPath},
		{"GET", RuntimeJobsPath + "/" + job},
		{"GET", RuntimeJobsPath + "/" + job + "/events"},
		{"GET", RuntimeJobsPath + "/" + job + "/results/" + result},
		{"POST", RuntimeJobsPath + "/" + job + "/ack"},
		{"POST", RuntimeJobsPath + "/" + job + "/cancel"},
	} {
		if !runtimeRouteAllowed(route.method, route.path) {
			t.Fatalf("client route rejected by the center: %s %s", route.method, route.path)
		}
	}
	// The session route was removed from the external center; the client must not
	// keep talking to it.
	if runtimeRouteAllowed("POST", "/api/runtime/sessions/current") {
		t.Fatal("session route is no longer part of the center contract")
	}
	if runtimeRouteAllowed("GET", RuntimeJobsPath) {
		t.Fatal("job creation must be POST only")
	}
	if runtimeRouteAllowed("POST", RuntimeJobsPath+"/"+job) {
		t.Fatal("job read must be GET only")
	}
}

func TestBaseURLDefaultsToRunBATListen(t *testing.T) {
	t.Setenv(BaseURLEnv, "")
	if got := BaseURL(); got != DefaultBaseURL {
		t.Fatalf("default base url = %q, want %q", got, DefaultBaseURL)
	}
	t.Setenv(BaseURLEnv, "http://127.0.0.1:19000")
	if got := BaseURL(); got != "http://127.0.0.1:19000" {
		t.Fatalf("override base url = %q", got)
	}
	for _, bad := range []string{"", "http://example.com:18120", "https://127.0.0.1:18120", "http://127.0.0.1", "http://127.0.0.1:18120/api"} {
		if _, err := New(bad); err == nil {
			t.Fatalf("accepted invalid base url %q", bad)
		}
	}
}

func TestCapabilityDerivation(t *testing.T) {
	bound := ExecutionComponentRef{ID: "llama-runtime", Version: "v1"}
	ref := ExecutionBindingRef{Scene: "highlight.score", Revision: 1, SHA256: strings.Repeat("a", 64)}
	if !componentDelivered([]ComponentRecord{{ComponentID: "llama-runtime", Version: "v1", FilesState: "complete", Integrity: "not_checked"}}, bound) {
		t.Fatal("delivered component not recognized")
	}
	for _, record := range []ComponentRecord{
		{ComponentID: "llama-runtime", Version: "v1", FilesState: "missing", Integrity: "verified"},
		{ComponentID: "llama-runtime", Version: "v1", FilesState: "incomplete", Integrity: "verified"},
		{ComponentID: "llama-runtime", Version: "v2", FilesState: "complete", Integrity: "verified"},
	} {
		if componentDelivered([]ComponentRecord{record}, bound) {
			t.Fatalf("accepted undelivered component %+v", record)
		}
	}
	if ref.Validate() != nil {
		t.Fatal("test binding ref must be valid")
	}
}
