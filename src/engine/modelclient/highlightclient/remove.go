package highlightclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"strconv"

	integration "fengshen-slicer/engine/modelclient"
)

const maxMP4Bytes = 1 << 30

func validRemoveOptions(mode, ocr string, bandStart float64) bool {
	switch mode {
	case "sttn-auto", "sttn-det", "lama", "propainter", "opencv":
	default:
		return false
	}
	return (ocr == "PP_OCRv5_MOBILE" || ocr == "PP_OCRv5_SERVER") && !math.IsNaN(bandStart) && !math.IsInf(bandStart, 0) && bandStart >= 0 && bandStart < 1
}

func validateMP4File(path string, size int64, digest string) error {
	file, actual, err := openRegular(path, maxMP4Bytes)
	if err != nil {
		return err
	}
	defer file.Close()
	if actual != size {
		return errMedia
	}
	hash := sha256.New()
	if err = integration.ValidateMP4(io.TeeReader(file, hash), size); err != nil {
		return errMedia
	}
	if digest != "" && hex.EncodeToString(hash.Sum(nil)) != digest {
		return errMedia
	}
	return nil
}

func (c *Client) uploadMP4(ctx context.Context, path string) (integration.RuntimeAsset, error) {
	file, size, err := openRegular(path, maxMP4Bytes)
	if err != nil {
		return integration.RuntimeAsset{}, err
	}
	defer file.Close()
	hash := sha256.New()
	if err = integration.ValidateMP4(io.TeeReader(contextReader{ctx, file}, hash), size); err != nil {
		if ctx.Err() != nil {
			return integration.RuntimeAsset{}, ctx.Err()
		}
		return integration.RuntimeAsset{}, errMedia
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return integration.RuntimeAsset{}, errMedia
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	uploaded := sha256.New()
	asset, err := c.transport.Upload(ctx, "video/mp4", size, io.TeeReader(contextReader{ctx, file}, uploaded))
	if err != nil {
		return integration.RuntimeAsset{}, err
	}
	metadata := asset.Metadata
	if asset.ID == "" || metadata.Kind != "video" || metadata.Bytes != itoa(size) || metadata.SHA256 != digest || hex.EncodeToString(uploaded.Sum(nil)) != digest {
		return integration.RuntimeAsset{}, errMedia
	}
	return asset, nil
}

// SubtitleRemoveIdentity freezes the complete binding and component manifest,
// including its protocol, for subtitle output cache identity.
func (c *Client) SubtitleRemoveIdentity() string {
	binding, err := c.binding(integration.SceneSubtitleRemove, "vsr-runner")
	if err != nil {
		return ""
	}
	raw, _ := json.Marshal(binding)
	sum := sha256.Sum256(raw)
	return "model-center:vsr-runner:" + hex.EncodeToString(sum[:])
}

// RemoveVideo uploads the prepared clip once and reuses the standard durable
// submit/events/query/result/completion/ack lifecycle. Output is fully published
// before completion and acknowledgement; failures never resubmit the job.
func (c *Client) RemoveVideo(ctx context.Context, input, output, inpaintMode, ocrModel string, bandStart float64, progress func(float64) error) error {
	if sameSource(input, output) || output == "" || !validRemoveOptions(inpaintMode, ocrModel, bandStart) {
		return errors.New("center_subtitle_remove_input_invalid")
	}
	binding, err := c.binding(integration.SceneSubtitleRemove, "vsr-runner")
	if err != nil {
		return err
	}
	if binding.Component.Protocol != integration.SubtitleRemoveProtocol {
		return errors.New("center_protocol_unsupported")
	}
	asset, err := c.uploadMP4(ctx, input)
	if err != nil {
		return err
	}
	id, err := requestID()
	if err != nil {
		return err
	}
	body := integration.RuntimeBody{Component: binding.Component, Remove: &integration.RuntimeRemoveInput{
		AssetID: asset.ID, InpaintMode: inpaintMode, OCRModel: ocrModel, BandStart: bandStart,
	}}
	_, err = c.runJob(ctx, binding, id, body, func(event integration.RuntimeEvent) (bool, error) {
		if event.Commit != nil {
			return false, errResult
		}
		if progress == nil || event.Progress == nil {
			return false, nil
		}
		fraction := 0.0
		if event.Progress.Total > 0 {
			fraction = float64(event.Progress.Completed) / float64(event.Progress.Total)
		}
		if fraction < 0 {
			fraction = 0
		} else if fraction > 1 {
			fraction = 1
		}
		return false, progress(fraction)
	}, func(job *job, result integration.RuntimeResult) error {
		video := result.Video
		if video == nil || result.Items != nil || result.Stream != nil || result.Events != nil || result.Media != nil || result.Face != "" || result.Rewrite != nil {
			return errResult
		}
		if err := c.transport.DownloadMP4(ctx, job, video.ID, output); err != nil {
			return err
		}
		size, parseErr := strconv.ParseInt(video.Bytes, 10, 64)
		if parseErr != nil || validateMP4File(output, size, video.SHA256) != nil {
			_ = os.Remove(output)
			return errResult
		}
		return nil
	})
	return err
}
