package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func mkFiles(t *testing.T, names ...string) string {
	dir := t.TempDir()
	for _, n := range names {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	return dir
}

func TestEpisodesNumericSort(t *testing.T) {
	dir := mkFiles(t, "第10集.mp4", "第2集.mp4", "第1集.mp4", "第20集.mp4", "海报.jpg", "第3集.txt")
	eps, err := Episodes(dir, `^第(\d+)集\.mp4$`)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 4 {
		t.Fatalf("want 4 episodes, got %d", len(eps))
	}
	for i, want := range []int{1, 2, 10, 20} {
		if eps[i].Num != want {
			t.Fatalf("eps[%d] = %d, want %d", i, eps[i].Num, want)
		}
	}
}

func TestEpisodesZeroPadded(t *testing.T) {
	dir := mkFiles(t, "第01集.mp4", "第52集.mp4", "第07集.mp4")
	eps, err := Episodes(dir, `^第(\d+)集\.mp4$`)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{1, 7, 52} {
		if eps[i].Num != want {
			t.Fatalf("eps[%d] = %d, want %d", i, eps[i].Num, want)
		}
	}
}

func TestEpisodesRequiresCaptureGroup(t *testing.T) {
	dir := mkFiles(t, "第1集.mp4")
	if _, err := Episodes(dir, `^第\d+集\.mp4$`); err == nil {
		t.Fatal("regex without capture group should error")
	}
}

func TestPlan(t *testing.T) {
	eps := []Episode{{Num: 1}, {Num: 2}, {Num: 3}, {Num: 5}}
	durs := map[int]float64{1: 100, 2: 100, 3: 100, 5: 100}
	plan := Plan(eps, durs, 250)
	if len(plan) != 3 {
		t.Fatalf("want 3 episodes (stop at >=250), got %d", len(plan))
	}
	plan = Plan(eps, durs, 0) // 拼全部
	if len(plan) != 4 {
		t.Fatalf("target=0 should plan all, got %d", len(plan))
	}
	plan = Plan(eps, durs, 100.0) // 正好等于
	if len(plan) != 1 {
		t.Fatalf("exact hit should stop at first, got %d", len(plan))
	}
	// 缺时长（探测失败）的集被跳过
	delete(durs, 2)
	plan = Plan(eps, durs, 250)
	if len(plan) != 3 || plan[1].Num != 3 {
		t.Fatalf("missing duration episode should be skipped: %+v", plan)
	}
	if p := Plan(nil, durs, 100); len(p) != 0 {
		t.Fatal("empty input should give empty plan")
	}
}
