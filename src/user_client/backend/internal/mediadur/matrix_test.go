package mediadur

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func matrixHeader(kind string, version byte, extended bool) []byte {
	offset := map[string]int{"mvhd": 36, "tkhd": 40}[kind]
	if version == 1 {
		offset += 12
	}
	payload := make([]byte, offset+44)
	payload[0] = version
	for i, v := range []uint32{65536, 0, 0, 0, 65536, 0, 0, 0, 0x40000000} {
		binary.BigEndian.PutUint32(payload[offset+i*4:], v)
	}
	if !extended {
		return box(kind, payload)
	}
	b := make([]byte, 16)
	binary.BigEndian.PutUint32(b, 1)
	copy(b[4:], kind)
	binary.BigEndian.PutUint64(b[8:], uint64(len(payload)+16))
	return append(b, payload...)
}

func TestZeroMatrixKeysVersionsAndTracks(t *testing.T) {
	for _, version := range []byte{0, 1} {
		for _, extended := range []bool{false, true} {
			mvhd := matrixHeader("mvhd", version, extended)
			tkhd := matrixHeader("tkhd", version, extended)
			// mdat deliberately contains convincing box names/matrices; never scan it.
			media := box("mdat", append([]byte("moovtkhdmvhd"), tkhd...))
			movie := box("moov", bytes.Join([][]byte{mvhd, box("trak", tkhd), box("trak", tkhd)}, nil))
			data := append(movie, media...)
			before := bytes.Clone(data)
			header, delta := 8, 0
			if extended {
				header = 16
			}
			if version == 1 {
				delta = 12
			}
			offsets := []int{8 + header + 36 + delta, 8 + len(mvhd) + 8 + header + 40 + delta,
				8 + len(mvhd) + len(tkhd) + 16 + header + 40 + delta}
			if err := ZeroMatrixKeysInPlace(data); err != nil {
				t.Fatal(err)
			}
			if err := VerifyZeroMatrixKeys(data); err != nil {
				t.Fatal(err)
			}
			expected := bytes.Clone(before)
			for _, offset := range offsets {
				clear(expected[offset : offset+4])
				clear(expected[offset+16 : offset+20])
			}
			if !bytes.Equal(expected, data) {
				t.Fatalf("unexpected bytes changed (v%d extended=%v)", version, extended)
			}
			if err := ZeroMatrixKeysInPlace(data); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(expected, data) {
				t.Fatal("not idempotent")
			}
		}
	}
}

func TestZeroMatrixKeysPreservesOtherMatrixEntries(t *testing.T) {
	mvhd := matrixHeader("mvhd", 0, false)
	// Translation/other entries must remain untouched, including the 2.30 w value.
	binary.BigEndian.PutUint32(mvhd[8+36+24:], 1234)
	data := box("moov", append(mvhd, box("trak", matrixHeader("tkhd", 1, false))...))
	if err := ZeroMatrixKeysInPlace(data); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(data[8+8+36+24:]) != 1234 {
		t.Fatal("translation changed")
	}
	if binary.BigEndian.Uint32(data[8+8+36+32:]) != 0x40000000 {
		t.Fatal("w changed")
	}
}

func TestZeroMatrixKeysRejectsWithoutMutation(t *testing.T) {
	mvhd, tkhd := matrixHeader("mvhd", 0, false), matrixHeader("tkhd", 0, false)
	badVersion := bytes.Clone(tkhd)
	badVersion[8] = 2
	for _, data := range [][]byte{
		nil,
		box("moov", mvhd),
		box("moov", box("trak", tkhd)),
		box("moov", bytes.Join([][]byte{mvhd, mvhd, box("trak", tkhd)}, nil)),
		box("moov", append(mvhd, box("trak", append(tkhd, tkhd...))...)),
		box("moov", bytes.Join([][]byte{mvhd, box("trak", tkhd), box("trak", badVersion)}, nil)),
		box("moov", append(mvhd, box("trak", box("tkhd", make([]byte, 60)))...)),
		box("moov", append(mvhd, box("trak", box("tkhd", nil))...)),
		append(box("moov", append(mvhd, box("trak", tkhd)...)), 1),
		box("mdat", append(mvhd, tkhd...)),
		append(box("moov", mvhd), box("moov", mvhd)...),
	} {
		before := bytes.Clone(data)
		if err := ZeroMatrixKeysInPlace(data); err == nil {
			t.Fatal("malformed file accepted")
		}
		if !bytes.Equal(before, data) {
			t.Fatal("failure partially mutated input")
		}
	}
}

func TestZeroMatrixKeysAtomicFile(t *testing.T) {
	for _, suffix := range []string{".mp4", ".MOV"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "matrix"+suffix)
		data := box("moov", append(matrixHeader("mvhd", 0, false), box("trak", matrixHeader("tkhd", 1, true))...))
		data = append(data, box("mdat", []byte("media stays byte-identical"))...)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := ZeroMatrixKeys(path); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyZeroMatrixKeys(got); err != nil {
			t.Fatal(err)
		}
		if len(got) != len(data) {
			t.Fatal("file length changed")
		}
		if err := os.WriteFile(path, []byte("bad file"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := ZeroMatrixKeys(path); err == nil {
			t.Fatal("bad file accepted")
		}
		got, _ = os.ReadFile(path)
		if string(got) != "bad file" {
			t.Fatal("failed patch replaced original")
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("temporary file leaked: %v / %v", entries, err)
		}
	}
	if err := ZeroMatrixKeys(filepath.Join(t.TempDir(), "bad.mkv")); err == nil {
		t.Fatal("unsupported extension")
	}
}
