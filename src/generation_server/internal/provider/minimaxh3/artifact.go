package minimaxh3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

var errArtifactRedirect = errors.New("artifact redirect is not allowed")

func validateArtifactURL(value *url.URL) error {
	if value == nil || value.Scheme != "https" || value.User != nil || value.Hostname() == "" || value.Fragment != "" {
		return errors.New("artifact URL must be an absolute HTTPS URL without credentials or fragments")
	}
	if value.Port() != "" && value.Port() != "443" {
		return errors.New("artifact URL port is not allowed")
	}
	host := strings.TrimSuffix(strings.ToLower(value.Hostname()), ".")
	if host != "cdn.hailuoai.com" && !strings.HasSuffix(host, ".cdn.hailuoai.com") {
		return errors.New("artifact URL host is not allowed")
	}
	return nil
}

func (p *Provider) downloadArtifact(ctx context.Context, task upstreamTask) (contracts.ArtifactSource, error) {
	artifactURL, err := url.Parse(task.Content.URL)
	if err != nil || validateArtifactURL(artifactURL) != nil {
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "upstream artifact URL is not allowed"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, artifactURL.String(), nil)
	if err != nil {
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "could not construct artifact request"}
	}
	response, err := p.artifactClient.Do(request)
	if err != nil {
		if errors.Is(err, errArtifactRedirect) {
			return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact redirect is not allowed"}
		}
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact download failed", Retryable: true, Cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 32<<10))
		retryable := response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusNotFound ||
			response.StatusCode == http.StatusGone || response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500
		code := contracts.CodeArtifactInvalid
		if retryable {
			code = contracts.CodeTemporarilyUnavailable
		}
		return contracts.ArtifactSource{}, &contracts.Error{Code: code, Message: fmt.Sprintf("artifact download returned HTTP %d", response.StatusCode), Retryable: retryable}
	}
	if response.ContentLength > p.maxArtifactBytes {
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact exceeds the download bound"}
	}
	file, err := os.CreateTemp("", "fengshen-minimax-h3-*.video")
	if err != nil {
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact spool could not be created", Retryable: true, Cause: err}
	}
	path := file.Name()
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(path)
	}
	digest := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, digest), io.LimitReader(response.Body, p.maxArtifactBytes+1))
	if copyErr != nil {
		cleanup()
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact download was interrupted", Retryable: true, Cause: copyErr}
	}
	if written == 0 || written > p.maxArtifactBytes {
		cleanup()
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "artifact size is outside the download bound"}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact spool could not be reopened", Retryable: true, Cause: err}
	}
	return contracts.ArtifactSource{
		SourceID: task.ID, Kind: contracts.ArtifactVideo, SchemaVersion: contracts.VideoSchemaV1,
		Size: written, SHA256: hex.EncodeToString(digest.Sum(nil)),
		Content: &spooledArtifact{file: file, path: path}, OpenedAt: time.Now().UTC(),
	}, nil
}

type spooledArtifact struct {
	file *os.File
	path string
}

func (s *spooledArtifact) Read(data []byte) (int, error) { return s.file.Read(data) }

func (s *spooledArtifact) Close() error {
	closeErr := s.file.Close()
	removeErr := os.Remove(s.path)
	if closeErr != nil {
		return closeErr
	}
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return removeErr
	}
	return nil
}
