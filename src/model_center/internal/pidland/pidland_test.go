package pidland

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestExplicitRootsStayInStateDir(t *testing.T) {
	state := t.TempDir()
	r := New(state, true, "")
	if got := r.Roots(); len(got) != 1 || got[0] != state {
		t.Fatalf("explicit roots = %v, want [%s]", got, state)
	}
}

func TestNormalRootsUseUserPidsAndPreserveOtherChannels(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	r := New(t.TempDir(), false, "")
	want := []string{
		filepath.Join(home, ".fengshen", "slicer", "user", "pids"),
		filepath.Join(home, ".fengshen", "slicer", "dev"),
		filepath.Join(home, ".fengshen", "slicer", "admin"),
	}
	got := r.Roots()
	if len(got) != len(want) {
		t.Fatalf("roots = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("roots[%d] = %s, want %s", i, got[i], want[i])
		}
	}
}

func TestSharedModeWritesLegacyNamesToFinalRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	r := New(t.TempDir(), false, "")
	if got := r.CenterPIDName(); got != "model_center.pid" {
		t.Fatalf("center name = %s", got)
	}
	if got := r.ShimPIDName("llama", 4242); got != "shim-llama-4242.pid" {
		t.Fatalf("shim name = %s", got)
	}
	if err := r.Write(r.ShimPIDName("llama", 4242), 4242); err != nil {
		t.Fatal(err)
	}
	for _, root := range r.Roots() {
		raw, err := os.ReadFile(filepath.Join(root, "shim-llama-4242.pid"))
		if err != nil {
			t.Fatalf("root %s: %v", root, err)
		}
		if string(raw) != "4242\n" {
			t.Fatalf("root %s content = %q", root, raw)
		}
	}
}

func TestChannelNamingAndSingleRoot(t *testing.T) {
	for _, tc := range []struct {
		channel    string
		centerName string
		shimName   string
		pids       bool
	}{
		{channel: "user", centerName: "model-center.pid", shimName: "model-shim.pid", pids: true},
		{channel: "dev", centerName: "model-center-dev.pid", shimName: "model-shim-dev.pid"},
		{channel: "admin", centerName: "model-center-admin.pid", shimName: "model-shim-admin.pid"},
	} {
		t.Run(tc.channel, func(t *testing.T) {
			state := t.TempDir()
			r := New(state, false, tc.channel)
			wantRoot := state
			if tc.pids {
				wantRoot = filepath.Join(state, "pids")
			}
			if got := r.Roots(); len(got) != 1 || got[0] != wantRoot {
				t.Fatalf("channel roots = %v, want [%s]", got, wantRoot)
			}
			if got := r.CenterPIDName(); got != tc.centerName {
				t.Fatalf("center name = %s", got)
			}
			if got := r.ShimPIDName("llama", 42); got != tc.shimName {
				t.Fatalf("shim name = %s", got)
			}
			for _, item := range []struct {
				name string
				pid  int
			}{{r.CenterPIDName(), 7}, {r.ShimPIDName("llama", 42), 8}, {"component-llama-99.pid", 99}} {
				if err := r.Write(item.name, item.pid); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(wantRoot, item.name)); err != nil {
					t.Fatal(err)
				}
				r.Remove(item.name, item.pid)
				if _, err := os.Stat(filepath.Join(wantRoot, item.name)); !os.IsNotExist(err) {
					t.Fatal("pid file not removed")
				}
			}
		})
	}
}

func TestUserDoesNotWriteOldRootOrSuffixedNames(t *testing.T) {
	state := t.TempDir()
	r := New(state, true, "user")
	if err := r.Write(r.CenterPIDName(), 7); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(state, "model-center-user.pid"),
		filepath.Join(state, "pids", "model-center-user.pid"),
		filepath.Join(state, "model-center.pid"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("old pid path exists: %s (%v)", path, err)
		}
	}
}

func TestRemoveKeepsSuccessorPID(t *testing.T) {
	state := t.TempDir()
	r := New(state, true, "")
	if err := r.Write("model_center.pid", 78); err != nil {
		t.Fatal(err)
	}
	r.Remove("model_center.pid", 77)
	raw, err := os.ReadFile(filepath.Join(state, "model_center.pid"))
	if err != nil || string(raw) != strconv.Itoa(78)+"\n" {
		t.Fatalf("successor pid clobbered: %q %v", raw, err)
	}
}

func TestFromRootsUsesExactRootsWithoutAppendingPids(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	roots := []string{filepath.Join(t.TempDir(), "user", "pids"), filepath.Join(t.TempDir(), "dev")}
	r := FromRoots(roots)
	got := r.Roots()
	if len(got) != len(roots) {
		t.Fatalf("roots = %v, want %v", got, roots)
	}
	for i := range roots {
		if got[i] != roots[i] {
			t.Fatalf("roots[%d] = %s, want %s", i, got[i], roots[i])
		}
	}
	if err := r.Write("component-llama-99.pid", 99); err != nil {
		t.Fatal(err)
	}
	for _, root := range roots {
		if raw, err := os.ReadFile(filepath.Join(root, "component-llama-99.pid")); err != nil || string(raw) != "99\n" {
			t.Fatalf("root %s content = %q %v", root, raw, err)
		}
	}
}

func TestLegacyNamingWithoutChannel(t *testing.T) {
	r := New(t.TempDir(), true, "")
	if got := r.CenterPIDName(); got != "model_center.pid" {
		t.Fatalf("center name = %s", got)
	}
	if got := r.ShimPIDName("llama", 42); got != "shim-llama-42.pid" {
		t.Fatalf("shim name = %s", got)
	}
}
