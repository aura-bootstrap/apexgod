package pidfile

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestWriteCreatesParentAndRecordsPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slicer", "user", "pids", "engine.pid")
	if err := Write(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); got != strconv.Itoa(os.Getpid())+"\n" {
		t.Fatalf("pid file content = %q", got)
	}
}

func TestRemoveDeletesOwnPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine-dev.pid")
	if err := Write(path); err != nil {
		t.Fatal(err)
	}
	Remove(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("pid file survived Remove: %v", err)
	}
}

func TestRemoveKeepsSuccessorPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine-admin.pid")
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid()+1)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	Remove(path)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Remove deleted a successor instance pid: %v", err)
	}
}

func TestRemoveMissingFileIsNoop(t *testing.T) {
	Remove(filepath.Join(t.TempDir(), "absent.pid"))
}
