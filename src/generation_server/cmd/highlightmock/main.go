// highlightmock is a local deterministic model server for development tests.
// It never reads real provider credentials and refuses non-loopback listeners.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"fengshen-slicer/generation_server/highlight/scoring/scoringtest"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("highlightmock", flag.ContinueOnError)
	flags.SetOutput(stderr)
	address := flags.String("addr", "127.0.0.1:0", "loopback listen address (or use -port)")
	port := flags.Int("port", 0, "loopback port; overrides the port in -addr")
	preset := flags.String("scenario", scoringtest.PresetSuccess, "success, low_score, incomplete, boundary_error, zero_output, mixed, single")
	delay := flags.Duration("delay", 0, "response delay")
	status := flags.Int("status", 0, "orchestrated HTTP status")
	failures := flags.Int("failures", 0, "number of failed attempts before success")
	truncated := flags.Bool("truncate", false, "return a truncated response")
	invalidJSON := flags.Bool("invalid-json", false, "return invalid model JSON")
	scenarios := make(map[string]scoringtest.Scenario)
	flags.Func("set", "request-id=preset scenario override (repeatable)", func(value string) error {
		parts := strings.SplitN(value, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return fmt.Errorf("expected request-id=preset")
		}
		scenarios[parts[0]] = scoringtest.Scenario{Preset: parts[1]}
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *port != 0 {
		host, _, err := net.SplitHostPort(*address)
		if err != nil {
			return fmt.Errorf("invalid listen address")
		}
		*address = net.JoinHostPort(host, fmt.Sprint(*port))
	}
	if !loopbackAddress(*address) {
		return fmt.Errorf("highlightmock only accepts a loopback listen address")
	}
	listener, err := net.Listen("tcp", *address)
	if err != nil {
		return fmt.Errorf("highlightmock listen failed: %w", err)
	}
	defer listener.Close()
	mock := scoringtest.New(scoringtest.Options{
		Default:   scoringtest.Scenario{Preset: *preset, Delay: *delay, StatusCode: *status, Failures: *failures, Truncated: *truncated, InvalidJSON: *invalidJSON},
		Scenarios: scenarios,
	})
	server := &http.Server{Handler: mock, ReadHeaderTimeout: 5 * time.Second}
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- server.Serve(listener) }()
	fmt.Fprintf(stdout, "READY http://%s\n", listener.Addr().String())
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("highlightmock shutdown failed")
		}
		if err := <-serveErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("highlightmock serve failed")
		}
		return nil
	case err := <-serveErrors:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("highlightmock serve failed")
	}
}

func loopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
