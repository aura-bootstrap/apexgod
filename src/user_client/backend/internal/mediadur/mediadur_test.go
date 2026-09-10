package mediadur

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- 最小 MP4 构造助手 ----

func box(kind string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out, uint32(8+len(payload)))
	copy(out[4:], kind)
	copy(out[8:], payload)
	return out
}

// mvhdLike v0: timescale@+12, duration@+16(payload 20 字节)
func mvhdV0(timescale, duration uint32) []byte {
	p := make([]byte, 20)
	binary.BigEndian.PutUint32(p[12:], timescale)
	binary.BigEndian.PutUint32(p[16:], duration)
	return box("mvhd", p)
}

// v1: timescale@+20, duration(8B)@+24(payload 32 字节)
func mvhdV1(timescale uint32, duration uint64) []byte {
	p := make([]byte, 32)
	p[0] = 1
	binary.BigEndian.PutUint32(p[20:], timescale)
	binary.BigEndian.PutUint64(p[24:], duration)
	return box("mvhd", p)
}

func tkhdV0(duration uint32) []byte {
	p := make([]byte, 24)
	binary.BigEndian.PutUint32(p[20:], duration)
	return box("tkhd", p)
}

func tkhdV1(duration uint64) []byte {
	p := make([]byte, 36)
	p[0] = 1
	binary.BigEndian.PutUint64(p[28:], duration)
	return box("tkhd", p)
}

// mdhd 与 mvhd 布局相同
func mdhdV0(timescale, duration uint32) []byte {
	p := make([]byte, 20)
	binary.BigEndian.PutUint32(p[12:], timescale)
	binary.BigEndian.PutUint32(p[16:], duration)
	return box("mdhd", p)
}

func mdhdV1(timescale uint32, duration uint64) []byte {
	p := make([]byte, 32)
	p[0] = 1
	binary.BigEndian.PutUint32(p[20:], timescale)
	binary.BigEndian.PutUint64(p[24:], duration)
	return box("mdhd", p)
}

// sampleMP4V0: ftyp + moov{mvhd, trak{tkhd, mdia{mdhd}}}
// tkhd 的 duration 以电影 timescale(1000)计 → 120s = 120000
func sampleMP4V0() []byte {
	mdia := box("mdia", mdhdV0(44100, 44100*120))
	trak := box("trak", append(tkhdV0(120*1000), mdia...))
	moov := box("moov", append(mvhdV0(1000, 120*1000), trak...))
	return append(box("ftyp", []byte("isom0000")), moov...)
}

func sampleMP4V1() []byte {
	mdia := box("mdia", mdhdV1(90000, 90000*300))
	trak := box("trak", append(tkhdV1(300), mdia...))
	moov := box("moov", append(mvhdV1(600, 300*600), trak...))
	return append(box("ftyp", []byte("isom0000")), moov...)
}

// ---- 解析与改写 ----

func TestFindDurationFieldsV0(t *testing.T) {
	fields, err := FindDurationFields(sampleMP4V0())
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 {
		t.Fatalf("want 3 fields, got %d", len(fields))
	}
	want := map[string]float64{"mvhd": 120, "tkhd": 120, "mdhd": 120}
	for _, f := range fields {
		if got := f.Seconds(); got != want[f.Kind] {
			t.Fatalf("%s seconds = %v, want %v", f.Kind, got, want[f.Kind])
		}
		delete(want, f.Kind)
	}
	if len(want) != 0 {
		t.Fatalf("missing kinds: %v", want)
	}
}

func TestPatchAndVerifyV0(t *testing.T) {
	data := sampleMP4V0()
	changes, err := PatchDurationInPlace(data, 3723)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 3 {
		t.Fatalf("want 3 changes, got %d", len(changes))
	}
	for _, ch := range changes {
		if ch.OldValue != ch.NewValue && ch.NewValue != 3723*ch.Scale {
			t.Fatalf("%s new value wrong: %d (scale %d)", ch.Kind, ch.NewValue, ch.Scale)
		}
	}
	if err := VerifyDuration(data, 3723, changes); err != nil {
		t.Fatal(err)
	}
	fields, _ := FindDurationFields(data)
	for _, f := range fields {
		if f.Seconds() != 3723 {
			t.Fatalf("%s seconds = %v, want 3723", f.Kind, f.Seconds())
		}
	}
}

func TestPatchV1Fields(t *testing.T) {
	data := sampleMP4V1()
	changes, err := PatchDurationInPlace(data, 10800)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyDuration(data, 10800, changes); err != nil {
		t.Fatal(err)
	}
	for _, f := range changes {
		if f.Size != 8 {
			t.Fatalf("%s v1 field should be 8 bytes, got %d", f.Kind, f.Size)
		}
	}
}

func TestPatchRejectsMultipleMoov(t *testing.T) {
	data := append(sampleMP4V0(), sampleMP4V0()...) // 两个 moov
	if _, err := PatchDurationInPlace(data, 60); err == nil ||
		!strings.Contains(err.Error(), "多个 moov") {
		t.Fatalf("want multi-moov error, got %v", err)
	}
}

func TestPatchRejectsMisplacedHeader(t *testing.T) {
	// mvhd 塞进 trak 里(非法层级)→ 拒绝误改
	bad := box("trak", mvhdV0(1000, 5000))
	moov := box("moov", append(mvhdV0(1000, 120000), bad...))
	data := append(box("ftyp", []byte("isom0000")), moov...)
	if _, err := PatchDurationInPlace(data, 60); err == nil ||
		!strings.Contains(err.Error(), "不支持的容器层级") {
		t.Fatalf("want hierarchy error, got %v", err)
	}
}

func TestPatchOverflowLeavesDataUntouched(t *testing.T) {
	data := sampleMP4V0()
	orig := append([]byte(nil), data...)
	// 5000000s * 44100 = 2.2e11 超出 mdhd v0 的 32 位
	if _, err := PatchDurationInPlace(data, 5000000); err == nil ||
		!strings.Contains(err.Error(), "无法写入") {
		t.Fatalf("want overflow error, got %v", err)
	}
	for i := range data {
		if data[i] != orig[i] {
			t.Fatal("溢出失败不应改动任何字节")
		}
	}
}

func TestPatchNoMoov(t *testing.T) {
	data := box("ftyp", []byte("isom0000"))
	if _, err := PatchDurationInPlace(data, 60); err == nil {
		t.Fatal("want error for file without moov")
	}
}

func TestPatchTruncatedBox(t *testing.T) {
	data := sampleMP4V0()[:13] // 截断在 box 头中间
	if _, err := PatchDurationInPlace(data, 60); err == nil {
		t.Fatal("want error for truncated box header")
	}
}

func TestPatchInvalidTarget(t *testing.T) {
	for _, target := range []int64{0, -5} {
		if _, err := PatchDurationInPlace(sampleMP4V0(), target); err == nil {
			t.Fatalf("target %d should be rejected", target)
		}
	}
}

// ---- 编辑列表(elst)同步 ----

// elstV0 构造 version 0 编辑列表:每项 [segDur, mediaTime],rate 恒 1.0。
func elstV0(entries ...[2]int64) []byte {
	p := make([]byte, 8)
	binary.BigEndian.PutUint32(p[4:], uint32(len(entries)))
	for _, e := range entries {
		b := make([]byte, 12)
		binary.BigEndian.PutUint32(b, uint32(e[0]))
		binary.BigEndian.PutUint32(b[4:], uint32(int32(e[1])))
		binary.BigEndian.PutUint32(b[8:], 0x00010000)
		p = append(p, b...)
	}
	return box("elst", p)
}

// sampleMP4Elst 模拟 ffmpeg 产物:视频轨带 空编辑72+内容108763 的 elst。
func sampleMP4Elst() []byte {
	mdia := box("mdia", mdhdV0(90000, 90000*109))
	edts := box("edts", elstV0([2]int64{72, -1}, [2]int64{108763, 0}))
	trak := box("trak", append(append(tkhdV0(108763), edts...), mdia...))
	moov := box("moov", append(mvhdV0(1000, 108763), trak...))
	return append(box("ftyp", []byte("isom0000")), moov...)
}

func TestPatchSyncsEditList(t *testing.T) {
	data := sampleMP4Elst()
	changes, err := PatchDurationInPlace(data, 3600)
	if err != nil {
		t.Fatal(err)
	}
	var elstChange *DurationChange
	for i := range changes {
		if changes[i].Kind == "elst" {
			elstChange = &changes[i]
		}
	}
	if elstChange == nil {
		t.Fatal("want elst change, got none")
	}
	if elstChange.NewValue != 3600*1000-72 {
		t.Fatalf("elst content = %d, want %d(目标-间隙)", elstChange.NewValue, 3600*1000-72)
	}
	if err := VerifyDuration(data, 3600, changes); err != nil {
		t.Fatal(err)
	}
	_, edits, err := parseAll(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(edits) != 1 || len(edits[0]) != 2 {
		t.Fatalf("edits = %v", edits)
	}
	if edits[0][0].SegDur != 72 {
		t.Fatalf("空编辑间隙被改动: %d", edits[0][0].SegDur)
	}
	if total := edits[0][0].SegDur + edits[0][1].SegDur; total != 3600*1000 {
		t.Fatalf("编辑列表总时长 = %d, want %d", total, 3600*1000)
	}
}

func TestPatchRejectsMultiContentElst(t *testing.T) {
	mdia := box("mdia", mdhdV0(90000, 90000*109))
	edts := box("edts", elstV0([2]int64{5000, 0}, [2]int64{6000, 0}))
	trak := box("trak", append(append(tkhdV0(11000), edts...), mdia...))
	moov := box("moov", append(mvhdV0(1000, 11000), trak...))
	data := append(box("ftyp", []byte("isom0000")), moov...)
	if _, err := PatchDurationInPlace(data, 3600); err == nil ||
		!strings.Contains(err.Error(), "多段内容条目") {
		t.Fatalf("want multi-content elst error, got %v", err)
	}
}

func TestPatchRejectsMisplacedElst(t *testing.T) {
	// elst 直接挂在 trak 下(缺 edts 层级)→ 拒绝误改
	mdia := box("mdia", mdhdV0(44100, 44100*120))
	trak := box("trak", append(tkhdV0(120000), append(elstV0([2]int64{120000, 0}), mdia...)...))
	moov := box("moov", append(mvhdV0(1000, 120000), trak...))
	data := append(box("ftyp", []byte("isom0000")), moov...)
	if _, err := PatchDurationInPlace(data, 60); err == nil ||
		!strings.Contains(err.Error(), "不支持的容器层级") {
		t.Fatalf("want hierarchy error, got %v", err)
	}
}

// ---- 区间随机 ----
func TestChooseSecondsFixedRange(t *testing.T) {
	v, err := ChooseSeconds(180, 180)
	if err != nil || v != 180 {
		t.Fatalf("fixed range = %d, %v", v, err)
	}
}

func TestChooseSecondsInRange(t *testing.T) {
	for i := 0; i < 500; i++ {
		v, err := ChooseSeconds(90, 12600)
		if err != nil {
			t.Fatal(err)
		}
		if v < 90 || v > 12600 {
			t.Fatalf("out of range: %d", v)
		}
	}
}

func TestChooseSecondsInvalid(t *testing.T) {
	for _, mm := range [][2]int64{{0, 10}, {-3, 10}, {20, 10}} {
		if _, err := ChooseSeconds(mm[0], mm[1]); err == nil {
			t.Fatalf("%v should be rejected", mm)
		}
	}
}

// ---- 文件级端到端 ----

func TestPatchFileEndToEnd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mp4")
	orig := sampleMP4V0()
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err := PatchFile(path, 205)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 3 {
		t.Fatalf("want 3 changes, got %d", len(changes))
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := FindDurationFields(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		if f.Seconds() != 205 {
			t.Fatalf("%s = %vs, want 205s", f.Kind, f.Seconds())
		}
	}
	// 临时文件已清理
	left, _ := filepath.Glob(filepath.Join(dir, ".mediadur-*"))
	if len(left) != 0 {
		t.Fatalf("临时文件残留: %v", left)
	}
	// 文件尺寸不变(只改字段)
	if len(got) != len(orig) {
		t.Fatalf("size changed: %d -> %d", len(orig), len(got))
	}
}

func TestPatchFileRejectsBadSuffix(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mkv")
	if err := os.WriteFile(path, sampleMP4V0(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PatchFile(path, 60); err == nil ||
		!strings.Contains(err.Error(), "MP4 和 MOV") {
		t.Fatalf("want suffix error, got %v", err)
	}
}

func TestPatchFileRejectsEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mp4")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PatchFile(path, 60); err == nil {
		t.Fatal("want error for empty file")
	}
}
