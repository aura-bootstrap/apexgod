// Package fusion provides authenticated CSJ templates and shuffled template selection.
package fusion

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

const (
	csjMagic      = "CSJMOV1\x00"
	csjHeaderSize = 48
	csjTagSize    = sha256.Size
	csjChunkSize  = 4 * 1024 * 1024
	csjPassword   = "csj2026..."
	csjIterations = 240000
)

var (
	ErrInvalidCSJ        = errors.New("invalid CSJ template")
	ErrAuthentication    = errors.New("CSJ template authentication failed")
	ErrDestinationExists = errors.New("CSJ destination already exists")
)

// DecryptCSJ authenticates and decrypts a CSJMOV1 template. The destination must
// not exist. Plaintext is streamed into a private temporary file in the
// destination directory and is published only after its HMAC has been verified.
// Cancellation and failures remove the temporary file. Source is never changed.
func DecryptCSJ(ctx context.Context, source, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := localPath(source)
	if err != nil {
		return fmt.Errorf("CSJ source: %w", err)
	}
	destination, err = localPath(destination)
	if err != nil {
		return fmt.Errorf("CSJ destination: %w", err)
	}
	if _, err := os.Lstat(destination); err == nil {
		return ErrDestinationExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check CSJ destination: %w", err)
	}
	info, err := os.Lstat(source)
	if err != nil {
		return fmt.Errorf("inspect CSJ source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: source must be a regular file", ErrInvalidCSJ)
	}
	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open CSJ source: %w", err)
	}
	defer input.Close()
	info, err = input.Stat()
	if err != nil {
		return fmt.Errorf("inspect open CSJ source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: source must be a regular file", ErrInvalidCSJ)
	}

	header := make([]byte, csjHeaderSize)
	if _, err := io.ReadFull(input, header); err != nil {
		return fmt.Errorf("%w: incomplete header: %v", ErrInvalidCSJ, err)
	}
	if string(header[:8]) != csjMagic {
		return fmt.Errorf("%w: unsupported header", ErrInvalidCSJ)
	}
	size := binary.BigEndian.Uint64(header[40:48])
	if size > math.MaxInt64-csjHeaderSize-csjTagSize ||
		info.Size() != int64(size)+csjHeaderSize+csjTagSize {
		return fmt.Errorf("%w: payload length does not match header", ErrInvalidCSJ)
	}
	key, err := pbkdf2.Key(sha256.New, csjPassword, header[8:24], csjIterations, 64)
	if err != nil {
		return fmt.Errorf("derive CSJ keys: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	output, err := os.CreateTemp(filepath.Dir(destination), ".csj-*.tmp")
	if err != nil {
		return fmt.Errorf("create CSJ temporary file: %w", err)
	}
	temporary := output.Name()
	defer func() {
		output.Close()
		os.Remove(temporary)
	}()
	auth := hmac.New(sha256.New, key[32:])
	auth.Write(header)
	buffer := make([]byte, csjChunkSize)
	stream := make([]byte, csjChunkSize)
	seed := make([]byte, 32+16+8)
	copy(seed, key[:32])
	copy(seed[32:], header[24:40])
	remaining := size
	for index := uint64(0); remaining > 0; index++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		count := uint64(len(buffer))
		if remaining < count {
			count = remaining
		}
		ciphertext := buffer[:int(count)]
		if _, err := io.ReadFull(input, ciphertext); err != nil {
			return fmt.Errorf("%w: incomplete payload: %v", ErrInvalidCSJ, err)
		}
		auth.Write(ciphertext)
		binary.BigEndian.PutUint64(seed[48:], index)
		shake := sha3.NewSHAKE256()
		shake.Write(seed)
		shake.Read(stream[:int(count)])
		for i := range ciphertext {
			ciphertext[i] ^= stream[i]
		}
		if _, err := output.Write(ciphertext); err != nil {
			return fmt.Errorf("write CSJ plaintext: %w", err)
		}
		remaining -= count
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var tag [csjTagSize]byte
	if _, err := io.ReadFull(input, tag[:]); err != nil {
		return fmt.Errorf("%w: incomplete authentication tag: %v", ErrInvalidCSJ, err)
	}
	if !hmac.Equal(tag[:], auth.Sum(nil)) {
		return ErrAuthentication
	}
	// Detect a concurrent append rather than accepting an unauthenticated tail.
	var trailing [1]byte
	if n, err := input.Read(trailing[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing data", ErrInvalidCSJ)
	}
	if err := output.Sync(); err != nil {
		return fmt.Errorf("sync CSJ plaintext: %w", err)
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("close CSJ plaintext: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Linking is atomic and cannot replace an existing destination, unlike
	// os.Rename on some platforms. The temporary file is on the same volume.
	if err := os.Link(temporary, destination); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrDestinationExists
		}
		return fmt.Errorf("publish CSJ plaintext: %w", err)
	}
	return nil
}

func localPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("path is required")
	}
	// Reject UNC/device paths, including their forward-slash spellings.
	if strings.HasPrefix(strings.ReplaceAll(path, "\\", "/"), "//") {
		return "", errors.New("network and device paths are not supported")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(strings.ReplaceAll(absolute, "\\", "/"), "//") {
		return "", errors.New("network and device paths are not supported")
	}
	return absolute, nil
}
