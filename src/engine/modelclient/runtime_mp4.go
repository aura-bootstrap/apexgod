package modelclient

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"fengshen-slicer/engine/modelclient/safefs"
)

// ValidateMP4 consumes exactly size bytes and checks the bounded top-level ISO
// BMFF structure. Codec and duration validation belongs to ffprobe/ffmpeg.
func ValidateMP4(src io.Reader, size int64) error {
	if src == nil || size < 24 || size > 1<<30 {
		return errRuntimeInvalid
	}
	var offset int64
	var ftyp, moov, mdat bool
	for offset < size {
		var header [16]byte
		if _, err := io.ReadFull(src, header[:8]); err != nil {
			return errRuntimeInvalid
		}
		boxSize := int64(binary.BigEndian.Uint32(header[:4]))
		headerSize := int64(8)
		kind := string(header[4:8])
		if boxSize == 1 {
			if _, err := io.ReadFull(src, header[8:16]); err != nil {
				return errRuntimeInvalid
			}
			extended := binary.BigEndian.Uint64(header[8:16])
			if extended > 1<<62 {
				return errRuntimeInvalid
			}
			boxSize = int64(extended)
			headerSize = 16
		} else if boxSize == 0 {
			boxSize = size - offset
		}
		if boxSize < headerSize || boxSize > size-offset || boxSize == 0 && offset+boxSize != size {
			return errRuntimeInvalid
		}
		payload := boxSize - headerSize
		switch kind {
		case "ftyp":
			if ftyp || payload < 8 {
				return errRuntimeInvalid
			}
			var brand [8]byte
			if _, err := io.ReadFull(src, brand[:]); err != nil || string(brand[:4]) == "\x00\x00\x00\x00" {
				return errRuntimeInvalid
			}
			payload -= 8
			ftyp = true
		case "moov":
			if moov || payload == 0 {
				return errRuntimeInvalid
			}
			moov = true
		case "mdat":
			if mdat || payload == 0 {
				return errRuntimeInvalid
			}
			mdat = true
		}
		if _, err := io.CopyN(io.Discard, src, payload); err != nil {
			return errRuntimeInvalid
		}
		offset += boxSize
	}
	if offset != size || !ftyp || !moov || !mdat {
		return errRuntimeInvalid
	}
	var extra [1]byte
	n, err := src.Read(extra[:])
	if n != 0 || err != io.EOF {
		return errRuntimeInvalid
	}
	return nil
}

// DownloadMP4 publishes a result only after identity, headers, length, hash and
// MP4 structure all validate. The destination is atomically replaced last.
func (c *RuntimeClient) DownloadMP4(ctx context.Context, s *RuntimeSessionHandle, j *RuntimeJob, resultID, target string) error {
	if !opaqueRuntimeID(resultID) || target == "" {
		return errRuntimeInvalid
	}
	result, err := c.Result(ctx, s, j)
	if err != nil {
		return err
	}
	video := result.Video
	if video == nil || video.ID != resultID || !video.valid() {
		return errRuntimeInvalid
	}
	response, err := c.request(ctx, s, "GET", RuntimeJobsPath+"/"+j.snapshot.ID+"/results/"+resultID, nil, 0, "", "")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return runtimeResponseError(response)
	}
	size, _ := strconv.ParseInt(video.Bytes, 10, 64)
	if len(response.Header.Values("Content-Type")) != 1 || response.Header.Get("Content-Type") != "video/mp4" ||
		response.ContentLength != size || len(response.Header.Values("X-Content-SHA256")) != 1 ||
		response.Header.Get("X-Content-SHA256") != video.SHA256 {
		return errRuntimeInvalid
	}
	dir := filepath.Dir(target)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("center_result_path_invalid")
	}
	temp, err := os.CreateTemp(dir, ".subtitle-remove-*.tmp")
	if err != nil {
		return errors.New("center_result_write_failed")
	}
	tempPath := temp.Name()
	published := false
	defer func() {
		_ = temp.Close()
		if !published {
			_ = os.Remove(tempPath)
		}
	}()
	hash := sha256.New()
	reader := io.TeeReader(&runtimeContextReader{ctx: ctx, r: response.Body}, io.MultiWriter(temp, hash))
	if err = ValidateMP4(reader, size); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != video.SHA256 {
		return errRuntimeInvalid
	}
	if err = temp.Sync(); err != nil {
		return errors.New("center_result_write_failed")
	}
	if err = temp.Close(); err != nil {
		return errors.New("center_result_write_failed")
	}
	if err = safefs.Replace(tempPath, target); err != nil {
		return errors.New("center_result_write_failed")
	}
	published = true
	if err = safefs.PersistParent(target); err != nil {
		return errors.New("center_result_write_failed")
	}
	return nil
}
