package adminapp

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

func TestResourceUsageEndpoint(t *testing.T) {
	s, local := testEngine(t, http.NotFoundHandler())

	res := localRequest(t, s, local, http.MethodGet, "/api/resource-usage", "", nil)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("resource-usage status = %d", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	var usage map[string]any
	if err := json.Unmarshal(body, &usage); err != nil {
		t.Fatalf("resource-usage 非 JSON: %s", body)
	}
	for _, key := range []string{"cpu_usage", "gpu_usage", "mem_usage", "process_count"} {
		v, ok := usage[key]
		if !ok {
			t.Fatalf("缺少字段 %s: %s", key, body)
		}
		if key == "process_count" {
			continue
		}
		pct, ok := v.(float64)
		if !ok || pct < 0 || pct > 100 {
			t.Fatalf("%s 应在 [0,100]: %v", key, v)
		}
	}
}

func TestResourceUsageRequiresLocalToken(t *testing.T) {
	_, local := testEngine(t, http.NotFoundHandler())
	req, _ := http.NewRequest(http.MethodGet, local.URL+"/api/resource-usage", nil)
	res, err := local.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("缺本地令牌应 401, got %d", res.StatusCode)
	}
}

func TestResourceUsageRejectsNonGet(t *testing.T) {
	s, local := testEngine(t, http.NotFoundHandler())
	res := localRequest(t, s, local, http.MethodPost, "/api/resource-usage", "", map[string]string{})
	defer res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("非 GET 应 405, got %d", res.StatusCode)
	}
}