package componentprotocol

import (
	"path/filepath"
	"strings"
)

const (
	DialectHTTPv1           = "apexgod.dialect.http/v1"
	DialectMaxResponseBytes = 64 << 20
)

var dialectAllowedEngines = map[string]bool{}

var dialectExtraDirKeys = map[string]bool{"hubert": true, "whisper_tok": true, "astral": true, "campplus": true, "s3tok": true}

type DialectStartRequest struct {
	Protocol    string            `json:"protocol"`
	Engine      string            `json:"engine"`
	Device      string            `json:"device"`
	Interpreter string            `json:"interpreter"`
	ModelDir    string            `json:"model_dir"`
	ConfigPath  string            `json:"config_path,omitempty"`
	ExtraDirs   map[string]string `json:"extra_dirs,omitempty"`
}

func DecodeDialectStart(data []byte) (DialectStartRequest, error) {
	var req DialectStartRequest
	if len(data) == 0 || len(data) > MaxControlJSON || StrictJSON(data, &req) != nil {
		return req, ErrInvalid
	}
	if req.Protocol != DialectHTTPv1 || !dialectAllowedEngines[req.Engine] {
		return req, ErrInvalid
	}
	if req.Device != "cuda" && req.Device != "cpu" {
		return req, ErrInvalid
	}
	if !ValidAbsPath(req.Interpreter) || !strings.EqualFold(filepath.Ext(req.Interpreter), ".exe") || !ValidAbsPath(req.ModelDir) {
		return req, ErrInvalid
	}
	if req.ConfigPath != "" && !ValidAbsPath(req.ConfigPath) {
		return req, ErrInvalid
	}
	if len(req.ExtraDirs) > 8 {
		return req, ErrInvalid
	}
	for k, v := range req.ExtraDirs {
		if !dialectExtraDirKeys[k] || !ValidAbsPath(v) {
			return req, ErrInvalid
		}
	}
	return req, nil
}

type DialectJobSegment struct {
	ID       string `json:"id"`
	StartMS  int64  `json:"start_ms"`
	EndMS    int64  `json:"end_ms"`
	Text     string `json:"text,omitempty"`
	OrigText string `json:"orig_text,omitempty"`
}

type DialectConvertRequest struct {
	Protocol      string              `json:"protocol"`
	SourcePath    string              `json:"source_path"`
	ReferencePath string              `json:"reference_path,omitempty"`
	Dialect       string              `json:"dialect"`
	Speaker       string              `json:"speaker,omitempty"`
	Style         string              `json:"style,omitempty"`
	Segments      []DialectJobSegment `json:"segments"`
}

type DialectConvertResponse struct {
	Protocol  string         `json:"protocol"`
	WavBase64 string         `json:"wav_b64"`
	Stats     map[string]any `json:"stats,omitempty"`
}
