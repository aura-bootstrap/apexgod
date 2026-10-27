//go:build windows

package v3store

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

func TestWindowsDPAPIProtectsJobTokenInDatabase(t *testing.T) {
	root := t.TempDir()
	store, err := Open(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.CreateJob(context.Background(), CreateParams{
		Input:        []byte(`{"prompt":"DPAPI","resolution":"768P","duration_seconds":8,"ratio":"16:9"}`),
		OutputDir:    root,
		ConfigRef:    contracts.ConfigRef{Track: "v3", ParamVersion: 1, ContractVersion: 2},
		RunRequested: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	remoteID, token, err := store.PrepareRemote(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AttachRemote(context.Background(), job.ID, remoteID, token, contracts.JobRunning, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	database, err := os.ReadFile(store.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(database, token) {
		t.Fatal("plaintext bearer token found in V3 SQLite database")
	}
	store, err = Open(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	plaintext, err := store.AccessToken(context.Background(), job.ID, remoteID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plaintext, token) {
		t.Fatal("DPAPI token did not round trip")
	}
	for index := range plaintext {
		plaintext[index] = 0
	}
}
