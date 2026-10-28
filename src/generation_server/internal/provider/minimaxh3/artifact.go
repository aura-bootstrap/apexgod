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

func validateArtifactRedirect(value *url.URL) error {
	if value == nil || value.Scheme != "https" || value.User != nil || value.Hostname() == "" || value.Fragment != "" {
		return errors.New("artifact redirect must be an absolute HTTPS URL without credentials or fragments")
	}
	if value.Port() != "" && value.Port() != "443" {
		return errors.New("artifact redirect port is not allowed")
	}
	return nil
}

func sameOrigin(first, second *url.URL) bool {
	if first == nil || second == nil || !strings.EqualFold(first.Scheme, second.Scheme) ||
		!strings.EqualFold(first.Hostname(), second.Hostname()) {
		return false
	}
	port := func(value *url.URL) string {
		if value.Port() != "" {
			return value.Port()
		}
		if value.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return port(first) == port(second)
}

func (p *Provider) downloadArtifact(ctx context.Context, providerRef string) (contracts.ArtifactSource, error) {
	token, err := p.upstreamToken(ctx, operationStatus)
	if err != nil {
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeTemporarilyUnavailable, Message: "artifact credential is unavailable", Retryable: true}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.taskURL(providerRef, "/content"), nil)
	if err != nil {
		return contracts.ArtifactSource{}, &contracts.Error{Code: contracts.CodeArtifactInvalid, Message: "could not construct artifact request"}
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "video/*, application/octet-stream")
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
		SourceID: providerRef, Kind: contracts.ArtifactVideo, SchemaVersion: contracts.VideoSchemaV1,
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
