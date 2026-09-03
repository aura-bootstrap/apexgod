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
