package mp4validate

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func testBox(typ string, payload ...[]byte) []byte {
	n := 8
	for _, p := range payload {
		n += len(p)
	}
	out := make([]byte, n)
	binary.BigEndian.PutUint32(out, uint32(n))
	copy(out[4:8], typ)
	pos := 8
	for _, p := range payload {
		copy(out[pos:], p)
		pos += len(p)
	}
	return out
}

func testMP4(width, height uint32) []byte {
	ftyp := testBox("ftyp", []byte("isom"), []byte{0, 0, 0, 0}, []byte("isom"), []byte("mp42"))
	track := make([]byte, 84)
	track[0] = 0
	binary.BigEndian.PutUint32(track[76:80], width<<16)
	binary.BigEndian.PutUint32(track[80:84], height<<16)
	moov := testBox("moov", testBox("trak", testBox("tkhd", track)))
	mdat := testBox("mdat", []byte{1, 2, 3, 4})
	return bytes.Join([][]byte{ftyp, moov, mdat}, nil)
}

func TestValidate(t *testing.T) {
	good := testMP4(1920, 1080)
	meta, err := Validate(bytes.NewReader(good), int64(len(good)))
	if err != nil || meta.Width != 1920 || meta.Height != 1080 {
		t.Fatalf("valid MP4 rejected: %+v %v", meta, err)
	}
}

func TestRejectMalformed(t *testing.T) {
	good := testMP4(1280, 720)
	ftypLen := len(testBox("ftyp", []byte("isom"), []byte{0, 0, 0, 0}, []byte("isom"), []byte("mp42")))
	emptyMoov := append(append([]byte{}, good[:ftypLen]...), testBox("moov")...)
	emptyMoov = append(emptyMoov, testBox("mdat", []byte{1})...)
	zeroDims := testMP4(0, 0)
	tooLarge := testMP4(MaxWidth+1, 720)
	trailing := append(append([]byte{}, good...), 0)
	truncated := append([]byte{}, good[:len(good)-1]...)
	badExtended := append([]byte{}, good...)
	binary.BigEndian.PutUint32(badExtended[:4], 1)
	badExtended = append(badExtended[:8], append(make([]byte, 8), badExtended[8:]...)...)
	binary.BigEndian.PutUint64(badExtended[8:16], uint64(len(good)+100))
	for name, data := range map[string][]byte{
		"empty": {}, "suffix": []byte("not an mp4"), "truncated": truncated,
		"trailing": trailing, "zero dimensions": zeroDims, "large dimensions": tooLarge,
		"empty moov": emptyMoov, "empty mdat": append(append([]byte{}, good[:len(good)-4]...), make([]byte, 0)...),
		"extended overflow": badExtended,
	} {
		t.Run(name, func(t *testing.T) {
			if name == "empty mdat" {
				binary.BigEndian.PutUint32(data[len(data)-8:len(data)-4], 8)
			}
			if _, err := Validate(bytes.NewReader(data), int64(len(data))); err == nil {
				t.Fatal("malformed MP4 accepted")
			}
		})
	}
}
