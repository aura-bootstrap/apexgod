package mediadur

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// matrixSpans validates all target headers before any bytes are changed.
// Only moov/mvhd and moov/trak/tkhd are targets, including non-video tracks.
func matrixSpans(data []byte) ([]int, error) {
	root, err := IterBoxes(data, 0, len(data))
	if err != nil {
		return nil, err
	}
	var movies []Box
	for _, b := range root {
		if b.Kind == "moov" {
			movies = append(movies, b)
		}
	}
	if len(movies) != 1 {
		return nil, fmt.Errorf("显示矩阵需要且只能有一个 moov")
	}
	movie := movies[0]
	children, err := IterBoxes(data, movie.Start+movie.HeaderSize, movie.End)
	if err != nil {
		return nil, err
	}
	var offsets []int
	add := func(b Box) error {
		payload := b.Start + b.HeaderSize
		if payload+4 > b.End {
			return fmt.Errorf("%s 版本字段不完整", b.Kind)
		}
		offset := 36 // mvhd version 0
		if b.Kind == "tkhd" {
			offset = 40
		}
		switch data[payload] {
		case 0:
		case 1:
			offset += 12
		default:
			return fmt.Errorf("%s 显示矩阵版本不支持: %d", b.Kind, data[payload])
		}
		start := payload + offset
		if start+36 > b.End {
			return fmt.Errorf("%s 显示矩阵不完整", b.Kind)
		}
		offsets = append(offsets, start)
		return nil
	}
	movieHeaders, tracks := 0, 0
	for _, b := range children {
		switch b.Kind {
		case "mvhd":
			movieHeaders++
			if err := add(b); err != nil {
				return nil, err
			}
		case "trak":
			tracks++
			headers, err := IterBoxes(data, b.Start+b.HeaderSize, b.End)
			if err != nil {
				return nil, err
			}
			count := 0
			for _, h := range headers {
				if h.Kind == "tkhd" {
					count++
					if err := add(h); err != nil {
						return nil, err
					}
				}
			}
			if count != 1 {
				return nil, fmt.Errorf("轨道需要且只能有一个 tkhd")
			}
		}
	}
	if movieHeaders != 1 || tracks == 0 {
		return nil, fmt.Errorf("显示矩阵缺少唯一 mvhd 或有效轨道")
	}
	return offsets, nil
}

// ZeroMatrixKeysInPlace sets the a/d scale entries (16.16 fixed point) to zero.
// Other matrix entries, durations, sample tables and encoded media are untouched.
// For identity matrices this yields [0,0,0,0,0,0,0,0,0x40000000], matching CSJ output.
func ZeroMatrixKeysInPlace(data []byte) error {
	offsets, err := matrixSpans(data)
	if err != nil {
		return err
	}
	for _, offset := range offsets {
		binary.BigEndian.PutUint32(data[offset:offset+4], 0)
		binary.BigEndian.PutUint32(data[offset+16:offset+20], 0)
	}
	return nil
}

func VerifyZeroMatrixKeys(data []byte) error {
	offsets, err := matrixSpans(data)
	if err != nil {
		return err
	}
	for _, offset := range offsets {
		if binary.BigEndian.Uint32(data[offset:offset+4]) != 0 ||
			binary.BigEndian.Uint32(data[offset+16:offset+20]) != 0 {
			return fmt.Errorf("显示矩阵关键值校验失败")
		}
	}
	return nil
}

// ZeroMatrixKeys follows the same atomic replacement contract as PatchFile:
// failure leaves the original intact; a reread verifies all output bytes.
func ZeroMatrixKeys(path string) error {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".mp4" && ext != ".mov" {
		return fmt.Errorf("只支持 MP4 和 MOV 文件: %s", path)
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > maxFileSize {
		return fmt.Errorf("媒体文件无效或超过 4GiB 防御上限: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := ZeroMatrixKeysInPlace(data); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".matrix-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	written, err := os.ReadFile(tmpPath)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, written) {
		return fmt.Errorf("显示矩阵文件回读校验失败")
	}
	if err := VerifyZeroMatrixKeys(written); err != nil {
		return err
	}
	if err := replaceFile(tmpPath, path); err != nil {
		return fmt.Errorf("原子替换失败: %w", err)
	}
	return nil
}
