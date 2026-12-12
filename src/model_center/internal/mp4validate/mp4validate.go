// Package mp4validate verifies ISO base-media file framing and real track
// dimensions. It deliberately does not probe codecs or execute media tools.
package mp4validate

import (
	"encoding/binary"
	"errors"
	"io"
)

const (
	MaxBytes  int64 = 1 << 30
	MaxWidth        = 8192
	MaxHeight       = 8192

	maxBoxes = 65536
	maxDepth = 32
)

var ErrInvalid = errors.New("invalid MP4 structure")

type Metadata struct {
	Width  int
	Height int
}

type parser struct {
	r      io.ReaderAt
	boxes  int
	width  int
	height int
}

type box struct {
	typ     string
	start   int64
	payload int64
	end     int64
}

// Validate consumes every box boundary in the file. Extended and to-EOF sizes
// are checked against the actual length; unknown leaf boxes remain opaque while
// known container boxes are traversed recursively.
func Validate(r io.ReaderAt, size int64) (Metadata, error) {
	if r == nil || size < 16 || size > MaxBytes {
		return Metadata{}, ErrInvalid
	}
	p := &parser{r: r}
	var ftyp, moov int
	var mediaBytes int64
	for pos := int64(0); pos < size; {
		b, err := p.readBox(pos, size)
		if err != nil {
			return Metadata{}, err
		}
		switch b.typ {
		case "ftyp":
			if ftyp != 0 || moov != 0 || mediaBytes != 0 || b.start != 0 || !validFTYP(p.r, b) {
				return Metadata{}, ErrInvalid
			}
			ftyp++
		case "moov":
			if moov != 0 || b.payload >= b.end || !p.container(b, 0) {
				return Metadata{}, ErrInvalid
			}
			moov++
		case "mdat":
			if b.payload >= b.end {
				return Metadata{}, ErrInvalid
			}
			mediaBytes += b.end - b.payload
		}
		pos = b.end
	}
	if ftyp != 1 || moov != 1 || mediaBytes <= 0 || p.width <= 0 || p.height <= 0 {
		return Metadata{}, ErrInvalid
	}
	return Metadata{Width: p.width, Height: p.height}, nil
}

func invalid() error { return ErrInvalid }

func (p *parser) readBox(pos, end int64) (box, error) {
	p.boxes++
	if p.boxes > maxBoxes || pos < 0 || end < pos || end-pos < 8 {
		return box{}, invalid()
	}
	var header [16]byte
	if _, err := p.r.ReadAt(header[:8], pos); err != nil {
		return box{}, invalid()
	}
	for _, c := range header[4:8] {
		if c < 0x20 || c == 0x7f {
			return box{}, invalid()
		}
	}
	n := uint64(header[0])<<24 | uint64(header[1])<<16 | uint64(header[2])<<8 | uint64(header[3])
	headerSize := int64(8)
	if n == 1 {
		if end-pos < 16 {
			return box{}, invalid()
		}
		if _, err := p.r.ReadAt(header[8:16], pos+8); err != nil {
			return box{}, invalid()
		}
		n = binary.BigEndian.Uint64(header[8:16])
		headerSize = 16
		if n < 16 {
			return box{}, invalid()
		}
	} else if n == 0 {
		n = uint64(end - pos)
	} else if n < 8 {
		return box{}, invalid()
	}
	if n > uint64(end-pos) {
		return box{}, invalid()
	}
	length := int64(n)
	return box{typ: string(header[4:8]), start: pos, payload: pos + headerSize, end: pos + length}, nil
}

func validFTYP(r io.ReaderAt, b box) bool {
	n := b.end - b.payload
	if n < 8 || n%4 != 0 || n > 4096 {
		return false
	}
	data := make([]byte, n)
	if _, err := r.ReadAt(data, b.payload); err != nil {
		return false
	}
	for pos := 0; pos < len(data); pos += 4 {
		if pos == 4 { // minor_version is arbitrary binary data.
			continue
		}
		for _, c := range data[pos : pos+4] {
			if c < 0x20 || c > 0x7e {
				return false
			}
		}
	}
	return true
}

func (p *parser) container(parent box, depth int) bool {
	if depth >= maxDepth {
		return false
	}
	for pos := parent.payload; pos < parent.end; {
		b, err := p.readBox(pos, parent.end)
		if err != nil {
			return false
		}
		switch b.typ {
		case "trak", "mdia", "minf", "edts", "mvex", "moof", "traf", "stbl":
			if !p.container(b, depth+1) {
				return false
			}
		case "tkhd":
			if !p.trackHeader(b) {
				return false
			}
		}
		pos = b.end
	}
	return true
}

func (p *parser) trackHeader(b box) bool {
	n := b.end - b.payload
	var offset int64
	switch n {
	case 84: // version 0
		offset = 76
	case 96: // version 1
		offset = 88
	default:
		return false
	}
	var first [1]byte
	if _, err := p.r.ReadAt(first[:], b.payload); err != nil || first[0] > 1 || n == 84 && first[0] != 0 || n == 96 && first[0] != 1 {
		return false
	}
	var dimensions [8]byte
	if _, err := p.r.ReadAt(dimensions[:], b.payload+offset); err != nil {
		return false
	}
	w, h := binary.BigEndian.Uint32(dimensions[0:4]), binary.BigEndian.Uint32(dimensions[4:8])
	if w == 0 && h == 0 { // Audio and other non-visual tracks have no dimensions.
		return true
	}
	if w == 0 || h == 0 || w&0xffff != 0 || h&0xffff != 0 {
		return false
	}
	width, height := int(w>>16), int(h>>16)
	if width <= 0 || height <= 0 || width > MaxWidth || height > MaxHeight {
		return false
	}
	if p.width == 0 {
		p.width, p.height = width, height
	}
	return true
}
