package license

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingReturnsTrial(t *testing.T) {
	st := Load(t.TempDir())
	if st.Plan != "trial" || st.Seats != 0 || st.Used != 0 || st.Expires != "" {
		t.Fatalf("缺失文件应返回试用零值, 得到 %+v", st)
	}
}

func TestLoadFullFile(t *testing.T) {
	dir := t.TempDir()
	want := Status{Plan: "pro", Seats: 5, Used: 3, Expires: "2027-08"}
	data := []byte(`{"plan":"pro","seats":5,"used":3,"expires":"2027-08"}`)
	if err := os.WriteFile(filepath.Join(dir, "license.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got := Load(dir)
	if got != want {
		t.Fatalf("期望 %+v, 得到 %+v", want, got)
	}
}

func TestLoadCorruptReturnsTrial(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "license.json"), []byte(`{bad json`), 0o644); err != nil {
		t.Fatal(err)
	}
	st := Load(dir)
	if st.Plan != "trial" {
		t.Fatalf("损坏文件应回退试用态, 得到 %+v", st)
	}
}

func TestLoadEmptyPlanDefaultsTrial(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "license.json"), []byte(`{"seats":5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	st := Load(dir)
	if st.Plan != "trial" || st.Seats != 5 {
		t.Fatalf("空 plan 应归一为 trial, 得到 %+v", st)
	}
}
