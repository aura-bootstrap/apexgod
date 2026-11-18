// Package integration is the local client for the separately deployed model
// center started by fengshen_model_center/scripts/run.bat.
//
// The center is an external, read-only service on a loopback address: nothing
// here spawns it, verifies its binary, or shares a descriptor with it. The
// package is called "integration" only to keep the engine call sites stable
// while the in-tree model_center module is retired.
package modelclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is the address scripts/run.bat listens on.
const DefaultBaseURL = "http://127.0.0.1:18120"

// BaseURLEnv overrides the address for tests and for a non-default listen port.
const BaseURLEnv = "FENGSHEN_MODEL_CENTER_URL"

// ChannelPort 按端独立中心的监听端口:客户端共用二进制但进程不共用,各端独立端口。
// admin 本轮仍连 run.bat 独立实例(18120),迁移后同构。
func ChannelPort(ch string) int {
	switch ch {
	case "user":
		return 18121
	case "dev":
		return 18122
	default:
		return 18120
	}
}

// ChannelBaseURL 解析按端独立中心地址;env 覆盖优先(测试/沙盒)。
func ChannelBaseURL(ch string) string {
	if v := strings.TrimSpace(os.Getenv(BaseURLEnv)); v != "" {
		return v
	}
	return "http://127.0.0.1:" + strconv.Itoa(ChannelPort(ch))
}

type processIdentity struct {
	PID                    uint32
	Created, Image, FileID string
	Size, Modified         int64
}

// Client speaks the center's loopback JSON API. A zero Client is invalid.
type Client struct {
	mu   sync.Mutex
	base Descriptor
	url  string
}

// BaseURL resolves the configured address; the center must already be running.
func BaseURL() string {
	if v := strings.TrimSpace(os.Getenv(BaseURLEnv)); v != "" {
		return v
	}
	return DefaultBaseURL
}

// New builds a client for an explicit base address.
func New(baseURL string) (*Client, error) {
	canonicalURL, err := canonicalBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	return &Client{
		url:  canonicalURL,
		base: Descriptor{Schema: 1, LoopbackAddress: canonicalURL},
	}, nil
}

// NewFromEnv builds a client for the configured address.
func NewFromEnv() (*Client, error) { return New(BaseURL()) }

// connect returns the fixed service descriptor. There is no descriptor file to
// read: the address is configuration, not discovery.
func (c *Client) connect(context.Context) (Descriptor, error) { return c.base, nil }

// address returns the literal loopback "host:port" form the runtime and bindings
// clients expect; they add the scheme themselves.
func (c *Client) address(context.Context) (string, error) {
	return strings.TrimSuffix(strings.TrimPrefix(c.url, "http://"), "/"), nil
}

func fetch(ctx context.Context, d Descriptor, path string, v any, timeout time.Duration) error {
	return fetchLimited(ctx, d, path, v, timeout, MaxResponse)
}

func fetchLimited(ctx context.Context, d Descriptor, path string, v any, timeout time.Duration, limit int64) error {
	base, err := canonicalDescriptor(d.LoopbackAddress)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base[:len(base)-1]+path, nil)
	if err != nil {
		return err
	}
	client := newHTTPClient(timeout)
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("center_unavailable: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("center_http_status_%d", response.StatusCode)
	}
	return decode(response.Body, limit, v)
}

// centerState is the subset of GET /api/state this client needs. The state
// document is large and evolves, so only these fields are typed.
type centerState struct {
	ProjectRoot  string `json:"project_root"`
	StorageError string `json:"storage_error"`
	Registry     struct {
		Revision json.Number `json:"revision"`
	} `json:"registry"`
	LastCompleteInventory string `json:"last_complete_inventory"`
}

// inventoryDoc 是持久化盘点文档的读取子集。盘点是持久状态:新鲜度绑定登记版本
// 与文档自身 stale 标志,不以挂钟时间窗口判过期(静止环境权重不变)。
type inventoryDoc struct {
	ID               string    `json:"id"`
	RegistryRevision uint64    `json:"registry_revision"`
	FinishedAt       time.Time `json:"finished_at"`
	Complete         bool      `json:"complete"`
	Stale            bool      `json:"stale"`
	Models           []struct {
		ID                string `json:"id"`
		DiscoveryStatus   string `json:"discovery_status"`
		IdentityStatus    string `json:"identity_status"`
		CompositionStatus string `json:"composition_status"`
		DependencyStatus  string `json:"dependency_status"`
		FileCount         int    `json:"file_count"`
		Size              struct {
			Bytes    *string `json:"bytes"`
			Complete bool    `json:"complete"`
		} `json:"size"`
	} `json:"models"`
}

// ComponentRecord is one entry of GET /api/components. It is the center's own
// evidence shape, which is not the same as Evidence.
type ComponentRecord struct {
	ComponentID      string         `json:"component_id"`
	Version          string         `json:"version"`
	Packaging        string         `json:"packaging"`
	Platform         string         `json:"platform"`
	FilesState       string         `json:"files_state"`
	Integrity        string         `json:"integrity"`
	StartupTest      string         `json:"startup_test"`
	ProtocolEvidence string         `json:"protocol_evidence"`
	ManifestSHA256   string         `json:"manifest_sha256"`
	StartupReport    *StartupReport `json:"startup_report"`
	Inference        string         `json:"inference"`
}

// StartupReport is the read subset of the center's build-bound startup report.
type StartupReport struct {
	ComponentID    string `json:"component_id"`
	Version        string `json:"version"`
	ManifestSHA256 string `json:"manifest_sha256"`
	StartupTest    string `json:"startup_test"`
}

// startupBuildBound mirrors the center's integration_snapshot binding formula.
// The center additionally requires CachedCurrent freshness, which only the
// center can judge; stale integrity is the client-visible boundary for it.
func (r ComponentRecord) startupBuildBound() bool {
	rep := r.StartupReport
	return r.Integrity == "matched" && r.StartupTest == "passed" && r.Platform == "matched" && r.FilesState == "complete" &&
		rep != nil && rep.StartupTest == "passed" && rep.ComponentID == r.ComponentID && rep.Version == r.Version &&
		r.ManifestSHA256 != "" && strings.EqualFold(rep.ManifestSHA256, r.ManifestSHA256)
}

func (r ComponentRecord) evidence() Evidence {
	return Evidence{
		ID: r.ComponentID, Packaging: r.Packaging, Platform: r.Platform, Files: r.FilesState,
		Integrity: r.Integrity, StartupTest: r.StartupTest, ProtocolEvidence: r.ProtocolEvidence,
		StartupBuildBound: r.startupBuildBound(), Inference: r.Inference,
	}
}

// Inspect reports whether the external service answers. It never starts it.
func (c *Client) Inspect(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inspect(ctx)
}

// EnsureRunning has no spawn path for an external service: an explicit "open"
// only re-reads the running instance, which is what the UI's refresh does.
func (c *Client) EnsureRunning(ctx context.Context) (Status, error) { return c.Inspect(ctx) }

func (c *Client) inspect(ctx context.Context) (Status, error) {
	status := Status{ObservedAt: time.Now().UTC(), ProcessState: "not_running", IdentityState: "unconfirmed", HealthState: "unknown"}
	descriptor, err := c.connect(ctx)
	if err != nil {
		status.Reason = "center_unavailable"
		return status, err
	}
	var state centerState
	if err = fetch(ctx, descriptor, StatePath, &state, 3*time.Second); err != nil {
		status.Reason = "center_unavailable"
		return status, err
	}
	status.ProcessState = "running"
	status.IdentityState = "confirmed"
	status.HealthState = "ready"
	status.Installed = true
	// The external center ships no web UI, so it never advertises a browser URL.
	status.UIAssetsReady = true
	if state.StorageError != "" {
		status.HealthState = "degraded"
	}
	return status, nil
}

// Dependencies composes component records with the persisted inventory document
// from /api/state. It never scans, hashes or starts the center.
func (c *Client) Dependencies(ctx context.Context) (DependencySnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	records, err := c.ComponentRecords(ctx)
	if err != nil {
		return DependencySnapshot{}, err
	}
	descriptor, err := c.connect(ctx)
	if err != nil {
		return DependencySnapshot{}, err
	}
	var state centerState
	if err = fetch(ctx, descriptor, StatePath, &state, 3*time.Second); err != nil {
		return DependencySnapshot{}, err
	}
	snapshot := DependencySnapshot{Schema: 1, ObservedAt: time.Now().UTC()}
	for _, record := range records {
		snapshot.Components = append(snapshot.Components, record.evidence())
	}
	// revision 是全域 uint64;Int64() 超上限会静默失败留 0,导致盘点恒判失效。
	if rev, err := strconv.ParseUint(state.Registry.Revision.String(), 10, 64); err == nil {
		snapshot.RegistryRevision = rev
	}
	var inv inventoryDoc
	if id := state.LastCompleteInventory; id != "" && safeInventoryID(id) {
		if err = fetch(ctx, descriptor, InventoriesPath+id, &inv, 3*time.Second); err != nil {
			return DependencySnapshot{}, err
		}
		snapshot.InventoryID = inv.ID
		snapshot.InventoryRevision = inv.RegistryRevision
		snapshot.FinishedAt = inv.FinishedAt
		snapshot.Complete = inv.Complete
		snapshot.Stale = inv.Stale
		for _, m := range inv.Models {
			nonempty := m.DiscoveryStatus == "found" && m.IdentityStatus == "recognized_by_rule" && m.CompositionStatus == "complete" && m.FileCount > 0 && m.Size.Complete
			if nonempty && m.Size.Bytes != nil {
				n, err := strconv.ParseInt(*m.Size.Bytes, 10, 64)
				nonempty = err == nil && n > 0
			}
			snapshot.Models = append(snapshot.Models, Evidence{ID: m.ID, Discovery: m.DiscoveryStatus, Composition: m.CompositionStatus, Dependency: m.DependencyStatus, NonEmpty: nonempty, Inference: "not_tested"})
		}
	}
	return snapshot, nil
}

func safeInventoryID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// BaseURLValue exposes the resolved address for diagnostics.
func (c *Client) BaseURLValue() string { return c.url }

// canonicalDescriptor accepts the already-canonical "http://ip:port/" form the
// client stores, and rejects anything else.
func canonicalDescriptor(address string) (string, error) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(address), "/")
	host, port, err := net.SplitHostPort(strings.TrimPrefix(trimmed, "http://"))
	if err != nil || !strings.HasPrefix(trimmed, "http://") {
		return "", errors.New("center_address_invalid")
	}
	ip := net.ParseIP(host)
	number, convErr := strconv.Atoi(port)
	if ip == nil || !ip.IsLoopback() || convErr != nil || number < 1 || number > 65535 {
		return "", errors.New("center_address_invalid")
	}
	return "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(number)) + "/", nil
}

func canonicalBaseURL(address string) (string, error) {
	trimmed := strings.TrimSpace(address)
	if trimmed == "" {
		return "", errors.New("center_address_invalid")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", errors.New("center_address_invalid")
	}
	host := parsed.Hostname()
	port := parsed.Port()
	if net.ParseIP(host) == nil || port == "" {
		return "", errors.New("center_address_invalid")
	}
	ip := net.ParseIP(host)
	if !ip.IsLoopback() {
		return "", errors.New("center_address_invalid")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", errors.New("center_address_invalid")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", errors.New("center_address_invalid")
	}
	return "http://" + net.JoinHostPort(ip.String(), port) + "/", nil
}
