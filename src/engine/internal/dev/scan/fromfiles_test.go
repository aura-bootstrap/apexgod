package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEpisodesFromFiles(t *testing.T) {
	dir := t.TempDir()
	names := []string{"第2集.mp4", "第1集.mp4", "第10集.mp4", "特别篇.mp4", "第1集.mp4"}
	var paths []string
	for _, n := range names {
		p := filepath.Join(dir, n)
		os.WriteFile(p, []byte("x"), 0o644)
		paths = append(paths, p)
	}
	paths = append(paths, filepath.Join(dir, "真不存在.mp4")) // 这个不写盘
	eps, skipped := EpisodesFromFiles(paths)
	// 可解析: 1,2,10;重复第1集跳过;真不存在跳过;特别篇编号=11
	if len(eps) != 4 {
		t.Fatalf("eps=%+v skipped=%+v", eps, skipped)
	}
	for i, want := range []int{1, 2, 10, 11} {
		if eps[i].Num != want {
			t.Fatalf("eps[%d].Num=%d want %d (%+v)", i, eps[i].Num, want, eps)
		}
	}
	if len(skipped) != 2 {
		t.Fatalf("skipped=%+v", skipped)
	}
}

func TestEpisodesFromFilesAllUnparsable(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, n := range []string{"b.mp4", "a.mp4"} {
		p := filepath.Join(dir, n)
		os.WriteFile(p, []byte("x"), 0o644)
		paths = append(paths, p)
	}
	eps, skipped := EpisodesFromFiles(paths)
	if len(skipped) != 0 || len(eps) != 2 {
		t.Fatalf("eps=%+v skipped=%+v", eps, skipped)
	}
	// 按文件名序 a=1, b=2
	if eps[0].Num != 1 || filepath.Base(eps[0].Path) != "a.mp4" ||
		eps[1].Num != 2 || filepath.Base(eps[1].Path) != "b.mp4" {
		t.Fatalf("eps=%+v", eps)
	}
}

func TestListVideoFilesNaturalSort(t *testing.T) {
	dir := t.TempDir()
	// 字符串序会得到 第100集<第10集<第1集<第2集,自然序应为 1<2<10<100
	names := []string{"第100集.mp4", "第10集.mp4", "第2集.mp4", "第1集.mp4", "说明.txt"}
	for _, n := range names {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	files, err := ListVideoFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, f.Name)
	}
	want := []string{"第1集.mp4", "第2集.mp4", "第10集.mp4", "第100集.mp4"}
	if len(got) != len(want) {
		t.Fatalf("got=%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got=%v want=%v", got, want)
		}
	}
}

func TestParseEpisodeNum(t *testing.T) {
	if n, ok := ParseEpisodeNum("捕蟹王第三季-第01集.mp4"); !ok || n != 1 {
		t.Fatalf("got %d %v", n, ok)
	}
	if _, ok := ParseEpisodeNum("海报.jpg"); ok {
		t.Fatal("non-video should not parse")
	}
}
