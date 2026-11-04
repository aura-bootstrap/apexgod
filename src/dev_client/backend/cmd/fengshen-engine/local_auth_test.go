package main

// 开发版本地授权接线回归(T4.02/T4.04):启动自绑后就绪、非 internal 构建报无密钥、
// 清除后报未激活。全程本地、零远端(开发版无 cardkey 云往返)。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/v3"
)

const localAuthTestKey = "3FvuHMfyKWwFeoukeOK3ra2EeRVeQoIXn2jEC9ZLvgk="

func newLocalAuthTestServer(t *testing.T, key string) *server {
	t.Helper()
	t.Setenv("FENGSHEN_DEVELOPMENT_KEY", key)
	root := t.TempDir()
	srv, err := newServer(root, filepath.Join(root, "v3"), v3.Toolchain{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.close)
	return srv
}

func TestLocalAuthReadyAfterStartupBind(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	if err := srv.localAuthReady(context.Background()); err != nil {
		t.Fatalf("internal 构建启动后本地授权应就绪: %v", err)
	}
	if _, err := os.Stat(cardkey.LocalLicensePath(srv.dataRoot)); err != nil {
		t.Fatalf("启动自绑应落 license.json: %v", err)
	}
	if _, err := os.Stat(cardkey.IdentityPath(srv.dataRoot)); err != nil {
		t.Fatalf("启动自绑应落 device_identity.json: %v", err)
	}
}

func TestLocalAuthReadyWithoutKeyIsNoKey(t *testing.T) {
	srv := newLocalAuthTestServer(t, "")
	if err := srv.localAuthReady(context.Background()); !errors.Is(err, cardkey.ErrLocalAuthNoKey) {
		t.Fatalf("非 internal 构建应报 ErrLocalAuthNoKey got %v", err)
	}
	if _, err := os.Stat(cardkey.LocalLicensePath(srv.dataRoot)); !os.IsNotExist(err) {
		t.Fatalf("无密钥不应写 license.json: %v", err)
	}
}

func TestLocalAuthReadyAfterClearIsNotActivated(t *testing.T) {
	srv := newLocalAuthTestServer(t, localAuthTestKey)
	if err := srv.localAuthReady(context.Background()); err != nil {
		t.Fatalf("precondition ready: %v", err)
	}
	if err := cardkey.ClearLocalLicense(srv.dataRoot); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if err := srv.localAuthReady(context.Background()); !errors.Is(err, cardkey.ErrLocalAuthNotActivated) {
		t.Fatalf("清除后应报 ErrLocalAuthNotActivated got %v", err)
	}
}
