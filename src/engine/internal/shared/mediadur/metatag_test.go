package mediadur

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// metaBoxWithEncoder 构造含 moov/udta/meta/ilst/©too/data 链路的最小 MP4 字节。
func metaBoxWithEncoder(enc string) []byte {
	dataPayload := make([]byte, 8+len(enc))
	binary.BigEndian.PutUint32(dataPayload[0:], 1) // UTF-8 文本类型标识
	copy(dataPayload[8:], enc)
	too := box("\xa9too", box("data", dataPayload))
	ilst := box("ilst", too)
	meta := box("meta", append([]byte{0, 0, 0, 0}, ilst...))
	moov := box("moov", append(mvhdV0(1000, 5000), box("udta", meta)...))
	return append(box("ftyp", []byte("isom\x00\x00\x02\x00isom")), moov...)
}

func TestPatchEncoderInPlace(t *testing.T) {
	data := metaBoxWithEncoder("Lavf62.3.100")
	if err := PatchEncoderInPlace(data, "DJI Pocket 3"); err != nil {
		t.Fatal(err)
	}
	if err := VerifyEncoder(data, "DJI Pocket 3"); err != nil {
		t.Fatal(err)
	}
	start, end, err := encoderTagSpan(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data[start:end]); got != "DJI Pocket 3" {
		t.Fatalf("等长替换结果不符: %q", got)
	}

	short := metaBoxWithEncoder("Lavf62.3.100")
	if err := PatchEncoderInPlace(short, "GoPro"); err != nil {
		t.Fatal(err)
	}
	if err := VerifyEncoder(short, "GoPro"); err != nil {
		t.Fatal(err)
	}
	s, e, _ := encoderTagSpan(short)
	if got := string(short[s:e]); got != "GoPro       " {
		t.Fatalf("短串应空格补齐: %q", got)
	}

	long := metaBoxWithEncoder("Lavf62.3.100")
	if err := PatchEncoderInPlace(long, "Adobe Premiere Pro 2024"); err != nil {
		t.Fatal(err)
	}
	l, m, _ := encoderTagSpan(long)
	if got := string(long[l:m]); got != "Adobe Premie" {
		t.Fatalf("长串应截断: %q", got)
	}
}

func TestPatchEncoderInPlaceRejects(t *testing.T) {
	if err := PatchEncoderInPlace(metaBoxWithEncoder("Lavf62.3.100"), ""); err == nil {
		t.Fatal("空串必须拒绝")
	}
	if err := PatchEncoderInPlace(metaBoxWithEncoder("Lavf62.3.100"), "a\nb"); err == nil {
		t.Fatal("含换行串必须拒绝")
	}
	nonLavf := metaBoxWithEncoder("Custom!!!!!!")
	if err := PatchEncoderInPlace(nonLavf, "DJI Pocket 3"); err == nil {
		t.Fatal("非 Lavf 默认串必须拒绝(产物结构非预期)")
	}
	noUdta := box("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	noUdta = append(noUdta, box("moov", mvhdV0(1000, 5000))...)
	if err := PatchEncoderInPlace(noUdta, "DJI Pocket 3"); err == nil {
		t.Fatal("缺 udta 必须报错")
	}
}

func TestPatchEncoderFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.mp4")
	if err := os.WriteFile(path, metaBoxWithEncoder("Lavf62.3.100"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := PatchEncoder(path, "Canon EOS R5"); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyEncoder(written, "Canon EOS R5"); err != nil {
		t.Fatal(err)
	}
	// 非媒体扩展名拒绝
	txt := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(txt, metaBoxWithEncoder("Lavf62.3.100"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := PatchEncoder(txt, "Canon EOS R5"); err == nil {
		t.Fatal("非 MP4/MOV 必须拒绝")
	}
}
