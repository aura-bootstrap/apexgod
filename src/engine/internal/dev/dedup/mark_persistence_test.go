package dedup

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMarkPersistsBeforeMemory(t *testing.T) {
	for _, name := range []string{"done.txt", "skipped.txt"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			mark := s.MarkDone
			if name == "skipped.txt" {
				mark = s.MarkSkipped
			}
			path := filepath.Join(dir, name)
			if err := os.Mkdir(path, 0755); err != nil {
				t.Fatal(err)
			}
			if err := mark(1); err == nil {
				t.Fatal("expected real append failure")
			}
			if s.IsDone(1) || !reflect.DeepEqual(s.Pending(1), []int{1}) {
				t.Fatal("failed append changed in-memory state")
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(reopened.Pending(1), []int{1}) {
				t.Fatal("failed append persisted completion")
			}
			if err := mark(1); err != nil {
				t.Fatal(err)
			}
			if len(s.Pending(1)) != 0 || s.IsDone(1) != (name == "done.txt") {
				t.Fatal("successful append not reflected in memory")
			}
			reopened, err = OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(reopened.Pending(1)) != 0 || reopened.IsDone(1) != (name == "done.txt") {
				t.Fatal("successful append not retained on reopen")
			}
		})
	}
}
