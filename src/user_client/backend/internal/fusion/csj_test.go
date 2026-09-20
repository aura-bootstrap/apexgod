package fusion

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const knownCSJHex = "43534a4d4f563100000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f00000000000000299f91e0ca1e19224a2fb32d6e621294d1de5d194c43dacd2c2fa9b9b2b813f4ada695ba8a9e78f14a361c6a71282b2ecc289ce9e99c30e84b5c75079371d43d010d3d2dc70f24723660"
const knownPlainHex = "000000146674797071742020000002007174202053796e7468657469632043534a2066697874757265"

func decodeHex(t *testing.T, value string) []byte {
	t.Helper()
	valueBytes, err := hex.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return valueBytes
}

func writeFixture(t *testing.T, directory, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertNoTemporaryFiles(t *testing.T, directory string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(directory, ".csj-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("temporary plaintext remains: %v", files)
	}
}

func assertNoOutput(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected output %s: %v", path, err)
	}
}

func TestDecryptCSJPythonKnownVector(t *testing.T) {
	// Generated independently with Python hashlib.pbkdf2_hmac/shake_256/hmac.
	directory := t.TempDir()
	encrypted := decodeHex(t, knownCSJHex)
	source := writeFixture(t, directory, "template.csj", encrypted)
	destination := filepath.Join(directory, "decoded.mov")
	if err := DecryptCSJ(context.Background(), source, destination); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, decodeHex(t, knownPlainHex)) {
		t.Fatalf("wrong plaintext: %x", actual)
	}
	sourceAfter, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sourceAfter, encrypted) {
		t.Fatal("source changed")
	}
	assertNoTemporaryFiles(t, directory)
}

func syntheticLargeFixture(t *testing.T) ([]byte, []byte) {
	t.Helper()
	plain := make([]byte, csjChunkSize+137)
	for i := range plain {
		plain[i] = byte((i*31 + 7) % 251)
	}
	header := make([]byte, csjHeaderSize)
	copy(header, csjMagic)
	for i := 0; i < 16; i++ {
		header[8+i] = byte(i)
		header[24+i] = byte(i + 16)
	}
	binary.BigEndian.PutUint64(header[40:], uint64(len(plain)))
	key, err := pbkdf2.Key(sha256.New, csjPassword, header[8:24], csjIterations, 64)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := append([]byte(nil), header...)
	for index, offset := uint64(0), 0; offset < len(plain); index, offset = index+1, offset+csjChunkSize {
		end := offset + csjChunkSize
		if end > len(plain) {
			end = len(plain)
		}
		seed := append(append([]byte(nil), key[:32]...), header[24:40]...)
		seed = binary.BigEndian.AppendUint64(seed, index)
		mask := sha3.SumSHAKE256(seed, end-offset)
		for j := range mask {
			mask[j] ^= plain[offset+j]
		}
		encrypted = append(encrypted, mask...)
	}
	auth := hmac.New(sha256.New, key[32:])
	auth.Write(encrypted)
	encrypted = append(encrypted, auth.Sum(nil)...)
	// These independent Python hashes detect a mirrored implementation error,
	// especially byte order and the SHAKE reset at the 4 MiB boundary.
	if actual := fmt.Sprintf("%x", sha256.Sum256(plain)); actual != "da02bcdc4e2971aa09ce082ee1202fb8ecb8276baa3cfda11899c6742efe97ef" {
		t.Fatalf("plaintext fixture differs from Python: %s", actual)
	}
	if actual := fmt.Sprintf("%x", sha256.Sum256(encrypted)); actual != "74bac3a0006f5334745515e43fa31a91208784fef7fc85f78898ed9460f0d5a5" {
		t.Fatalf("encrypted fixture differs from Python: %s", actual)
	}
	return encrypted, plain
}

func TestDecryptCSJChunkBoundary(t *testing.T) {
	encrypted, plain := syntheticLargeFixture(t)
	directory := t.TempDir()
	source := writeFixture(t, directory, "large.csj", encrypted)
	destination := filepath.Join(directory, "large.mov")
	if err := DecryptCSJ(context.Background(), source, destination); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, plain) {
		t.Fatal("cross-chunk plaintext differs")
	}
	assertNoTemporaryFiles(t, directory)
}

func TestDecryptCSJRejectsCorruption(t *testing.T) {
	cases := []struct {
		name string
		edit func([]byte) []byte
		want error
	}{
		{"magic", func(b []byte) []byte { b[0] ^= 1; return b }, ErrInvalidCSJ},
		{"header", func(b []byte) []byte { b[24] ^= 1; return b }, ErrAuthentication},
		{"ciphertext", func(b []byte) []byte { b[48] ^= 1; return b }, ErrAuthentication},
		{"tag", func(b []byte) []byte { b[len(b)-1] ^= 1; return b }, ErrAuthentication},
		{"truncated_header", func(b []byte) []byte { return b[:20] }, ErrInvalidCSJ},
		{"truncated_payload", func(b []byte) []byte { return b[:len(b)-1] }, ErrInvalidCSJ},
		{"trailing", func(b []byte) []byte { return append(b, 0) }, ErrInvalidCSJ},
		{"oversized", func(b []byte) []byte { binary.BigEndian.PutUint64(b[40:], ^uint64(0)); return b }, ErrInvalidCSJ},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			source := writeFixture(t, directory, "bad.csj", test.edit(decodeHex(t, knownCSJHex)))
			destination := filepath.Join(directory, "bad.mov")
			if err := DecryptCSJ(context.Background(), source, destination); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
			assertNoOutput(t, destination)
			assertNoTemporaryFiles(t, directory)
		})
	}
}

func TestDecryptCSJNeverOverwrites(t *testing.T) {
	directory := t.TempDir()
	encrypted := decodeHex(t, knownCSJHex)
	source := writeFixture(t, directory, "source.csj", encrypted)
	destination := writeFixture(t, directory, "existing.mov", []byte("keep this"))
	for _, path := range []string{source, destination} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := DecryptCSJ(context.Background(), source, path); !errors.Is(err, ErrDestinationExists) {
			t.Fatalf("got %v, want destination-exists", err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("overwrote %s", path)
		}
	}
	assertNoTemporaryFiles(t, directory)
}

type cancelOnCheck struct {
	context.Context
	cancel context.CancelFunc
	checks int
	limit  int
}

func (c *cancelOnCheck) Err() error {
	c.checks++
	if c.checks == c.limit {
		c.cancel()
	}
	return c.Context.Err()
}

func TestDecryptCSJCancellation(t *testing.T) {
	encrypted, _ := syntheticLargeFixture(t)
	for _, checks := range []int{1, 2, 4, 5, 6} {
		t.Run(fmt.Sprintf("check_%d", checks), func(t *testing.T) {
			directory := t.TempDir()
			source := writeFixture(t, directory, "source.csj", encrypted)
			destination := filepath.Join(directory, "cancelled.mov")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			counted := &cancelOnCheck{Context: ctx, cancel: cancel, limit: checks}
			if err := DecryptCSJ(counted, source, destination); !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want cancellation", err)
			}
			assertNoOutput(t, destination)
			assertNoTemporaryFiles(t, directory)
		})
	}
}

func TestDecryptCSJActualFixture(t *testing.T) {
	source := os.Getenv("CSJ_FIXTURE")
	if source == "" {
		t.Skip("set CSJ_FIXTURE to test a real CSJ template")
	}
	destination := filepath.Join(t.TempDir(), "actual.mov")
	before, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := DecryptCSJ(context.Background(), source, destination); err != nil {
		t.Fatal(err)
	}
	output, err := os.Open(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	info, err := output.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != before.Size()-csjHeaderSize-csjTagSize {
		t.Fatalf("unexpected MOV size %d", info.Size())
	}
	var prefix [12]byte
	if _, err := output.Read(prefix[:]); err != nil {
		t.Fatal(err)
	}
	if string(prefix[4:8]) != "ftyp" || string(prefix[8:12]) != "qt  " {
		t.Fatalf("invalid QuickTime signature: %x", prefix)
	}
	t.Logf("authenticated real CSJ: %d bytes of QuickTime plaintext", info.Size())
}
