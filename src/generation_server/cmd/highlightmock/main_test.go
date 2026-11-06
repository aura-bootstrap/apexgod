package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRunReadyHealthAndGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdoutReader, stdoutWriter := io.Pipe()
	defer stdoutReader.Close()
	defer stdoutWriter.Close()
	result := make(chan error, 1)
	go func() {
		result <- run(ctx, []string{"-scenario", "single"}, stdoutWriter, io.Discard)
	}()

	ready, err := bufio.NewReader(stdoutReader).ReadString('\n')
	if err != nil {
		t.Fatalf("read READY: %v", err)
	}
	if !strings.HasPrefix(ready, "READY http://") {
		t.Fatalf("READY line = %q", ready)
	}
	baseURL := strings.TrimSpace(strings.TrimPrefix(ready, "READY "))
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("health check: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", response.StatusCode)
	}

	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("run() shutdown error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run() did not shut down after cancellation")
	}
}

func TestRunRejectsNonLoopbackAndMalformedAddresses(t *testing.T) {
	for _, address := range []string{"0.0.0.0:0", "192.0.2.1:0", "not-an-address"} {
		t.Run(address, func(t *testing.T) {
			if err := run(context.Background(), []string{"-addr", address}, io.Discard, io.Discard); err == nil {
				t.Fatalf("run(-addr %q) error = nil", address)
			}
		})
	}
}

func TestRunReportsPortConflict(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := run(context.Background(), []string{"-addr", listener.Addr().String()}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "listen failed") {
		t.Fatalf("port conflict error = %v", err)
	}
}

func TestLoopbackAddress(t *testing.T) {
	for _, address := range []string{"127.0.0.1:0", "localhost:8080", "[::1]:8080"} {
		if !loopbackAddress(address) {
			t.Errorf("loopbackAddress(%q) = false", address)
		}
	}
	for _, address := range []string{"[::]:8080", "example.com:8080", "127.0.0.1"} {
		if loopbackAddress(address) {
			t.Errorf("loopbackAddress(%q) = true", address)
		}
	}
}
