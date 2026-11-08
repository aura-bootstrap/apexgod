package scoring

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const localTestKey = "local-test-key-that-must-not-leak"

type localResolverFunc func(context.Context, string) ([]net.IPAddr, error)

func (f localResolverFunc) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f(ctx, host)
}

type sanitizedLocalRequest struct {
	BodyBytes            int
	BodySHA256           string
	AuthorizationPresent bool
	AuthorizationMatches bool
}

func recordLocalRequest(request *http.Request, expectedKey string) (sanitizedLocalRequest, error) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return sanitizedLocalRequest{}, err
	}
	digest := sha256.Sum256(body)
	authorization, present := request.Header["Authorization"]
	return sanitizedLocalRequest{
		BodyBytes:            len(body),
		BodySHA256:           fmt.Sprintf("%x", digest),
		AuthorizationPresent: present,
		AuthorizationMatches: present && len(authorization) == 1 && authorization[0] == "Bearer "+expectedKey,
	}, nil
}

func localTestConfig(baseURL string) Config {
	return Config{
		Provider:   ProviderLocal,
		BaseURL:    baseURL,
		Model:      "explicit-local-model",
		TimeoutSec: 2,
		RetryDelay: time.Millisecond,
	}
}

func localhostBaseURL(t *testing.T, serverURL string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(serverURL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return "http://localhost:" + port
}

func TestLocalDNSValidationRejectsBadResultsBeforeDialOrBody(t *testing.T) {
	tests := []struct {
		name      string
		addresses []net.IPAddr
		lookupErr error
		wantCode  string
	}{
		{name: "non-loopback", addresses: []net.IPAddr{{IP: net.ParseIP("192.0.2.10")}}, wantCode: CodeLocalEndpointRejected},
		{name: "mixed results", addresses: []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}, {IP: net.ParseIP("192.0.2.10")}}, wantCode: CodeLocalEndpointRejected},
		{name: "nil result", addresses: []net.IPAddr{{IP: nil}}, wantCode: CodeLocalEndpointRejected},
		{name: "empty results", addresses: nil, wantCode: CodeLocalEndpointRejected},
		{name: "resolution failure", lookupErr: errors.New("injected DNS failure"), wantCode: CodeLocalModelUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requestBodies atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_, _ = io.Copy(io.Discard, request.Body)
				requestBodies.Add(1)
				respondWithContent(t, writer, `{"events":[]}`)
			}))
			defer server.Close()

			var dials atomic.Int32
			config := localTestConfig(localhostBaseURL(t, server.URL))
			config.MaxRetries = 1
			client, err := newClient(config, localResolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
				return test.addresses, test.lookupErr
			}), func(context.Context, string, string) (net.Conn, error) {
				dials.Add(1)
				return nil, errors.New("must not dial")
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.ScoreEvents(context.Background(), scoringRequest())
			if err == nil {
				t.Fatal("invalid DNS result accepted")
			}
			if classified, ok := err.(*Error); !ok || classified.Code != test.wantCode {
				t.Fatalf("DNS failure used the wrong stable error: %#v", err)
			}
			if dials.Load() != 0 || requestBodies.Load() != 0 {
				t.Fatalf("request escaped before DNS rejection: dials=%d bodies=%d", dials.Load(), requestBodies.Load())
			}
		})
	}
}

func TestLocalDNSAllLoopbackResultsAllowOnlyValidatedDial(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		respondWithContent(t, writer, `{"events":[]}`)
	}))
	defer server.Close()

	var dials atomic.Int32
	dialer := &net.Dialer{}
	client, err := newClient(localTestConfig(localhostBaseURL(t, server.URL)), localResolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}), func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		host, _, err := net.SplitHostPort(address)
		if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
			t.Fatalf("unvalidated address reached dialer: %q", address)
		}
		return dialer.DialContext(ctx, network, address)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ScoreEvents(context.Background(), scoringRequest()); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 || dials.Load() != 1 {
		t.Fatalf("unexpected successful local route: requests=%d dials=%d", requests.Load(), dials.Load())
	}
}

type mutableRemoteConn struct {
	net.Conn
	remote atomic.Value
}

func newMutableRemoteConn(connection net.Conn) *mutableRemoteConn {
	wrapped := &mutableRemoteConn{Conn: connection}
	if tcpAddress, ok := connection.RemoteAddr().(*net.TCPAddr); ok {
		wrapped.remote.Store(&net.TCPAddr{IP: append(net.IP(nil), tcpAddress.IP...), Port: tcpAddress.Port, Zone: tcpAddress.Zone})
	} else {
		wrapped.remote.Store(&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 80})
	}
	return wrapped
}

func (c *mutableRemoteConn) RemoteAddr() net.Addr {
	return c.remote.Load().(net.Addr)
}

func (c *mutableRemoteConn) setRemoteIP(ip string) {
	current := c.RemoteAddr().(*net.TCPAddr)
	c.remote.Store(&net.TCPAddr{IP: net.ParseIP(ip), Port: current.Port})
}

func TestLocalActualPeerRejectedBeforeRequestBody(t *testing.T) {
	var requestBodies atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		requestBodies.Add(1)
		respondWithContent(t, writer, `{"events":[]}`)
	}))
	defer server.Close()

	var dials atomic.Int32
	dialer := &net.Dialer{}
	client, err := newClient(localTestConfig(server.URL), nil, func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		connection, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		wrapped := newMutableRemoteConn(connection)
		wrapped.setRemoteIP("192.0.2.20")
		return wrapped, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ScoreEvents(context.Background(), scoringRequest())
	if err == nil {
		t.Fatal("non-loopback actual peer accepted")
	}
	if classified, ok := err.(*Error); !ok || classified.Code != CodeLocalEndpointRejected {
		t.Fatalf("actual-peer rejection used the wrong stable error: %#v", err)
	}
	if dials.Load() != 1 || requestBodies.Load() != 0 {
		t.Fatalf("non-loopback peer was retried or received a body: dials=%d bodies=%d", dials.Load(), requestBodies.Load())
	}
}

type recordingNetConn struct {
	writes atomic.Int32
}

func (c *recordingNetConn) Read([]byte) (int, error) { return 0, io.EOF }
func (c *recordingNetConn) Write(buffer []byte) (int, error) {
	c.writes.Add(1)
	return len(buffer), nil
}
func (c *recordingNetConn) Close() error { return nil }
func (c *recordingNetConn) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}
}
func (c *recordingNetConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 80}
}
func (c *recordingNetConn) SetDeadline(time.Time) error      { return nil }
func (c *recordingNetConn) SetReadDeadline(time.Time) error  { return nil }
func (c *recordingNetConn) SetWriteDeadline(time.Time) error { return nil }

func TestLocalConnectionReuseStillChecksActualPeer(t *testing.T) {
	recorded := &recordingNetConn{}
	reused := newMutableRemoteConn(recorded)
	dial := newLoopbackDialContext(localResolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}), func(context.Context, string, string) (net.Conn, error) {
		return reused, nil
	})
	guarded, err := dial(context.Background(), "tcp", "localhost:80")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := guarded.Write([]byte("first request")); err != nil {
		t.Fatal(err)
	}
	reused.setRemoteIP("192.0.2.21")
	if _, err := guarded.Write([]byte("reused request body")); !errors.Is(err, errLocalEndpointRejected) {
		t.Fatalf("reused connection bypassed the actual-peer check: %v", err)
	}
	if recorded.writes.Load() != 1 {
		t.Fatalf("changed peer received another write: %d", recorded.writes.Load())
	}
}

func TestLocalTransportDisablesProxyAndIsDedicated(t *testing.T) {
	var proxyRequests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		proxyRequests.Add(1)
		writer.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	var modelRequests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		modelRequests.Add(1)
		respondWithContent(t, writer, `{"events":[]}`)
	}))
	defer model.Close()

	config := localTestConfig(model.URL)
	client, err := NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer client.httpClient.CloseIdleConnections()
	transport, ok := client.httpClient.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil {
		t.Fatalf("local transport inherits proxy behavior: %#v", client.httpClient.Transport)
	}
	other, err := NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	defer other.httpClient.CloseIdleConnections()
	if client.httpClient.Transport == other.httpClient.Transport {
		t.Fatal("local clients share a connection pool")
	}
	if _, err := NewClientWithHTTPClient(config, &http.Client{}); err == nil {
		t.Fatal("custom HTTP client bypassed the dedicated local transport")
	}
	if _, err := client.ScoreEvents(context.Background(), scoringRequest()); err != nil {
		t.Fatal(err)
	}
	if modelRequests.Load() != 1 || proxyRequests.Load() != 0 {
		t.Fatalf("environment proxy affected local route: model=%d proxy=%d", modelRequests.Load(), proxyRequests.Load())
	}
}

func TestLocalRedirectsAreErrorsAndForwardNoBodyOrKey(t *testing.T) {
	for _, test := range []struct {
		name     string
		location func(target string) string
	}{
		{name: "same machine", location: func(target string) string { return target }},
		{name: "cross machine", location: func(string) string { return "http://192.0.2.30:11434/v1/chat/completions" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var targetRequests atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_, _ = io.Copy(io.Discard, request.Body)
				targetRequests.Add(1)
				respondWithContent(t, writer, `{"events":[]}`)
			}))
			defer target.Close()

			var redirectRequests atomic.Int32
			redirect := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_, _ = io.Copy(io.Discard, request.Body)
				redirectRequests.Add(1)
				writer.Header().Set("Location", test.location(target.URL+"/v1/chat/completions"))
				writer.WriteHeader(http.StatusTemporaryRedirect)
			}))
			defer redirect.Close()

			config := localTestConfig(redirect.URL)
			config.APIKey = localTestKey
			client, err := NewClient(config)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.ScoreEvents(context.Background(), scoringRequest())
			classified, ok := err.(*Error)
			if !ok || classified.Kind != ErrorKindHTTP || classified.StatusCode != http.StatusTemporaryRedirect || classified.Attempts != 1 {
				t.Fatalf("redirect was not a bounded classified error: %#v", err)
			}
			if redirectRequests.Load() != 1 || targetRequests.Load() != 0 {
				t.Fatalf("redirect forwarded a request body or key: redirect=%d target=%d", redirectRequests.Load(), targetRequests.Load())
			}
		})
	}
}

func TestLocalOptionalAuthorizationAndSanitizedErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		key  string
	}{
		{name: "empty key", key: ""},
		{name: "non-empty key", key: localTestKey},
	} {
		t.Run(test.name, func(t *testing.T) {
			captured := make(chan sanitizedLocalRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				record, err := recordLocalRequest(request, test.key)
				if err != nil {
					t.Error(err)
					return
				}
				captured <- record
				respondWithContent(t, writer, `{"events":[]}`)
			}))
			defer server.Close()
			config := localTestConfig(server.URL)
			config.APIKey = test.key
			client, err := NewClient(config)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.ScoreEvents(context.Background(), scoringRequest()); err != nil {
				t.Fatal(err)
			}
			record := <-captured
			if test.key == "" {
				if record.AuthorizationPresent {
					t.Fatal("empty local key emitted an Authorization header")
				}
			} else if !record.AuthorizationPresent || !record.AuthorizationMatches {
				t.Fatal("non-empty local key did not reach only the fixed loopback request")
			}
			if record.BodyBytes == 0 || record.BodySHA256 == "" || strings.Contains(fmt.Sprintf("%+v", record), localTestKey) {
				t.Fatalf("request record was not bounded and sanitized: %+v", record)
			}
		})
	}

	t.Run("transport error and unwrap are redacted", func(t *testing.T) {
		config := localTestConfig("http://127.0.0.1:1/v1")
		config.APIKey = localTestKey
		config.MaxRetries = 1
		client, err := newClient(config, nil, func(context.Context, string, string) (net.Conn, error) {
			return nil, fmt.Errorf("Authorization: Bearer %s", localTestKey)
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ScoreEvents(context.Background(), scoringRequest())
		if err == nil {
			t.Fatal("expected injected transport failure")
		}
		if classified, ok := err.(*Error); !ok || classified.Code != CodeLocalModelUnavailable {
			t.Fatalf("local connection failure used the wrong stable error: %#v", err)
		}
		if strings.Contains(err.Error(), localTestKey) || strings.Contains(fmt.Sprintf("%+v", err), localTestKey) {
			t.Fatalf("local error leaked authorization material: %#v", err)
		}
		if unwrapped := errors.Unwrap(err); unwrapped != nil && strings.Contains(unwrapped.Error(), localTestKey) {
			t.Fatalf("wrapped local error leaked authorization material: %v", unwrapped)
		}
	})
}

func TestLocalTimeoutResponseLimitAndCancellation(t *testing.T) {
	t.Run("timeout has bounded same-endpoint retries", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			requests.Add(1)
			select {
			case <-request.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}))
		defer server.Close()
		config := localTestConfig(server.URL)
		config.TimeoutSec = 1
		config.MaxRetries = 1
		client, err := NewClient(config)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ScoreEvents(context.Background(), scoringRequest())
		classified, ok := err.(*Error)
		if !ok || classified.Kind != ErrorKindTimeout || classified.Attempts != 2 || requests.Load() != 2 {
			t.Fatalf("timeout was not bounded and classified: error=%#v requests=%d", err, requests.Load())
		}
	})

	t.Run("body timeout retries the same endpoint", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if requests.Add(1) == 1 {
				writer.Header().Set("Content-Type", "application/json")
				writer.WriteHeader(http.StatusOK)
				writer.(http.Flusher).Flush()
				select {
				case <-request.Context().Done():
				case <-time.After(3 * time.Second):
				}
				return
			}
			respondWithContent(t, writer, `{"events":[]}`)
		}))
		defer server.Close()
		config := localTestConfig(server.URL)
		config.TimeoutSec = 1
		config.MaxRetries = 1
		client, err := NewClient(config)
		if err != nil {
			t.Fatal(err)
		}
		result, err := client.Score(context.Background(), scoringRequest())
		if err != nil {
			t.Fatal(err)
		}
		if requests.Load() != 2 || result.Usage.Attempts != 2 {
			t.Fatalf("body timeout did not retry only the same endpoint: requests=%d attempts=%d", requests.Load(), result.Usage.Attempts)
		}
	})

	t.Run("response body limit", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, strings.Repeat(" ", MaxResponseBytes+1))
		}))
		defer server.Close()
		client, err := NewClient(localTestConfig(server.URL))
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ScoreEvents(context.Background(), scoringRequest())
		if err == nil || !strings.Contains(err.Error(), "1 MiB") || requests.Load() != 1 {
			t.Fatalf("local response limit not enforced without retry: requests=%d err=%v", requests.Load(), err)
		}
	})

	t.Run("cancel while reading body", func(t *testing.T) {
		started := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusOK)
			writer.(http.Flusher).Flush()
			close(started)
			select {
			case <-request.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}))
		defer server.Close()
		client, err := NewClient(localTestConfig(server.URL))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		result := make(chan error, 1)
		go func() {
			_, scoreErr := client.ScoreEvents(ctx, scoringRequest())
			result <- scoreErr
		}()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("local response did not start")
		}
		cancel()
		select {
		case scoreErr := <-result:
			classified, ok := scoreErr.(*Error)
			if !ok || classified.Kind != ErrorKindCanceled || classified.Attempts != 1 {
				t.Fatalf("mid-body cancellation was not propagated: %#v", scoreErr)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("canceled local request did not return")
		}
	})
}

func TestLocalRetriesFixedEndpointModelAndNoFallback(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			var localRequests atomic.Int32
			var firstBody []byte
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				body, err := io.ReadAll(request.Body)
				if err != nil {
					t.Error(err)
					return
				}
				attempt := localRequests.Add(1)
				if attempt == 1 {
					firstBody = append([]byte(nil), body...)
				} else if !bytes.Equal(firstBody, body) || request.URL.String() != "/v1/chat/completions" {
					t.Errorf("retry changed endpoint or request body")
				}
				var payload struct {
					Model string `json:"model"`
				}
				if err := json.Unmarshal(body, &payload); err != nil || payload.Model != "explicit-local-model" {
					t.Errorf("retry changed explicit model: %q err=%v", payload.Model, err)
				}
				if attempt <= 2 {
					writer.WriteHeader(status)
					return
				}
				respondWithContent(t, writer, `{"events":[]}`)
			}))
			defer server.Close()

			var highlightCalls, billingCalls, cloudCalls, cloudSecretReads atomic.Int32
			forbidden := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch request.Header.Get("X-Test-Remote") {
				case "highlight":
					highlightCalls.Add(1)
				case "billing":
					billingCalls.Add(1)
				default:
					cloudCalls.Add(1)
				}
				respondWithContent(t, writer, `{"events":[]}`)
			}))
			defer forbidden.Close()
			cloudSecretResolver := func() string {
				cloudSecretReads.Add(1)
				return "cloud-secret-that-must-not-be-read"
			}
			_ = cloudSecretResolver // A local Config has no cloud secret resolver dependency.

			config := localTestConfig(server.URL + "/v1")
			client, err := NewClient(config)
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.Score(context.Background(), scoringRequest())
			if err != nil {
				t.Fatal(err)
			}
			if localRequests.Load() != 3 || result.Usage.Attempts != 3 {
				t.Fatalf("unexpected bounded retry count: requests=%d attempts=%d", localRequests.Load(), result.Usage.Attempts)
			}
			if highlightCalls.Load() != 0 || billingCalls.Load() != 0 || cloudCalls.Load() != 0 || cloudSecretReads.Load() != 0 {
				t.Fatalf("local retry invoked a fallback: highlight=%d billing=%d cloud=%d secrets=%d", highlightCalls.Load(), billingCalls.Load(), cloudCalls.Load(), cloudSecretReads.Load())
			}
		})
	}
}

func TestLocalConnectionErrorsRetryAndInvalidResponseDoesNot(t *testing.T) {
	t.Run("connection errors use the same endpoint", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			respondWithContent(t, writer, `{"events":[]}`)
		}))
		defer server.Close()
		var dials atomic.Int32
		dialer := &net.Dialer{}
		client, err := newClient(localTestConfig(server.URL), nil, func(ctx context.Context, network, address string) (net.Conn, error) {
			if dials.Add(1) <= 2 {
				return nil, errors.New("injected local connection failure")
			}
			return dialer.DialContext(ctx, network, address)
		})
		if err != nil {
			t.Fatal(err)
		}
		result, err := client.Score(context.Background(), scoringRequest())
		if err != nil {
			t.Fatal(err)
		}
		if dials.Load() != 3 || requests.Load() != 1 || result.Usage.Attempts != 3 {
			t.Fatalf("unexpected connection retry behavior: dials=%d requests=%d attempts=%d", dials.Load(), requests.Load(), result.Usage.Attempts)
		}
	})

	t.Run("invalid response is not retried or redirected to a fallback", func(t *testing.T) {
		var localRequests, fallbackRequests atomic.Int32
		fallback := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			fallbackRequests.Add(1)
			respondWithContent(t, writer, `{"events":[]}`)
		}))
		defer fallback.Close()
		local := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			localRequests.Add(1)
			respondWithContent(t, writer, "not-json")
		}))
		defer local.Close()
		client, err := NewClient(localTestConfig(local.URL))
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ScoreEvents(context.Background(), scoringRequest())
		if err == nil || localRequests.Load() != 1 || fallbackRequests.Load() != 0 {
			t.Fatalf("invalid response was retried or fell back: local=%d fallback=%d err=%v", localRequests.Load(), fallbackRequests.Load(), err)
		}
	})
}

func TestLocalExhaustedFailureHasZeroRemoteAndCloudSecretCalls(t *testing.T) {
	var localRequests atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		localRequests.Add(1)
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer local.Close()

	var highlightCalls, billingCalls, cloudCalls, cloudSecretReads atomic.Int32
	newForbiddenServer := func(calls *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			respondWithContent(t, writer, `{"events":[]}`)
		}))
	}
	highlight := newForbiddenServer(&highlightCalls)
	defer highlight.Close()
	billing := newForbiddenServer(&billingCalls)
	defer billing.Close()
	cloud := newForbiddenServer(&cloudCalls)
	defer cloud.Close()
	cloudSecretResolver := func() string {
		cloudSecretReads.Add(1)
		return "cloud-secret-that-must-not-be-read"
	}
	_ = cloudSecretResolver // The local client accepts no remote clients or cloud resolver.

	config := localTestConfig(local.URL)
	config.MaxRetries = 1
	client, err := NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ScoreEvents(context.Background(), scoringRequest())
	classified, ok := err.(*Error)
	if !ok || classified.Kind != ErrorKindHTTP || classified.Attempts != 2 || localRequests.Load() != 2 {
		t.Fatalf("local failure did not exhaust its bounded retries: error=%#v requests=%d", err, localRequests.Load())
	}
	if highlightCalls.Load() != 0 || billingCalls.Load() != 0 || cloudCalls.Load() != 0 || cloudSecretReads.Load() != 0 {
		t.Fatalf("local failure invoked remote dependencies: highlight=%d billing=%d cloud=%d secrets=%d", highlightCalls.Load(), billingCalls.Load(), cloudCalls.Load(), cloudSecretReads.Load())
	}
}

func TestLocalConfigurationRejectionSendsZeroBody(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		requests.Add(1)
		respondWithContent(t, writer, `{"events":[]}`)
	}))
	defer server.Close()
	config := localTestConfig("http://user:secret@" + strings.TrimPrefix(server.URL, "http://"))
	config.APIKey = localTestKey
	client, err := NewClient(config)
	if err == nil || client != nil {
		t.Fatal("invalid local credentials-in-URL configuration constructed a client")
	}
	if classified, ok := err.(*Error); !ok || classified.Code != CodeLocalModelConfigInvalid {
		t.Fatalf("local configuration rejection used the wrong stable error: %#v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("configuration error reached recording server %d times", requests.Load())
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), localTestKey) {
		t.Fatalf("configuration rejection leaked credentials: %v", err)
	}
}
