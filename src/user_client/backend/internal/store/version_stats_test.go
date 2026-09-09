package store

import (
	"path/filepath"
	"testing"
)

// 版本级耗时落库与按形态聚合吞吐:并发策略据此选"这台机器哪档最快"。
func TestVersionStatsThroughput(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	add := func(codec string, workers int, elapsedMS int64, ok bool) {
		if err := db.AddVersionStat(VersionStat{
			TaskID: 1, Codec: codec, VersionWorkers: workers,
			DecoderThreads: 4, FilterThreads: 2, FilterComplexThreads: 2, EncoderThreads: 1,
			TargetSec: 600, ElapsedMS: elapsedMS, OK: ok,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 3 路:单版本 120s → 每小时 30×3 = 90
	for i := 0; i < 3; i++ {
		add("h264_nvenc", 3, 120_000, true)
	}
	// 5 路:单版本 240s(并发高单版本更慢)→ 每小时 15×5 = 75,反而更差
	for i := 0; i < 3; i++ {
		add("h264_nvenc", 5, 240_000, true)
	}
	// 样本不足的形态应被过滤
	add("h264_nvenc", 6, 100_000, true)
	// 失败样本单独计数,不参与平均耗时
	add("h264_nvenc", 3, 999_000, false)

	shapes, err := db.ThroughputByShape(3)
	if err != nil {
		t.Fatal(err)
	}
	byWorkers := map[int]ShapeThroughput{}
	for _, s := range shapes {
		byWorkers[s.VersionWorkers] = s
	}
	if _, present := byWorkers[6]; present {
		t.Fatal("样本不足的形态应被过滤")
	}
	three, five := byWorkers[3], byWorkers[5]
	if three.Samples != 3 || three.Failures != 1 {
		t.Fatalf("3 路样本/失败计数错: %+v", three)
	}
	if three.AvgElapsedMS != 120_000 {
		t.Fatalf("失败样本不应拉高平均耗时: %+v", three)
	}
	// 关键:吞吐要按"每小时出片数"比,不能只看单版本耗时
	if three.PerHour <= five.PerHour {
		t.Fatalf("3 路吞吐应高于 5 路: 3路=%.0f/h 5路=%.0f/h", three.PerHour, five.PerHour)
	}
	if int(three.PerHour) != 90 || int(five.PerHour) != 75 {
		t.Fatalf("每小时出片数换算错: 3路=%.1f 5路=%.1f", three.PerHour, five.PerHour)
	}
}

// 空库不应报错,返回空结果(首次运行还没有任何样本)。
func TestThroughputByShapeEmpty(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	shapes, err := db.ThroughputByShape(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(shapes) != 0 {
		t.Fatalf("空库应无形态: %+v", shapes)
	}
}
