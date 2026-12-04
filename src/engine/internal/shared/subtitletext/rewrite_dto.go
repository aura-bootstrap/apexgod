package subtitletext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
)

var (
	ErrRewriteInvalid = errors.New("字幕改写结果无效")
	ErrRewriteFailed  = errors.New("字幕改写失败")
)

// Rewriter is implemented by the model-center adapter; this package contains
// no network or model runtime implementation.
type Rewriter interface {
	Rewrite(ctx context.Context, cues []subtitlecue.Cue) ([]string, error)
}

// RewriteCue is the subtitle_rewrite/v1 request item. Context fields contain
// adjacent dialogue only; no task secrets, paths or provider configuration are
// part of this DTO.
type RewriteCue struct {
	ID            string  `json:"id"`
	Text          string  `json:"text"`
	StartSec      float64 `json:"start_sec"`
	EndSec        float64 `json:"end_sec"`
	ContextBefore string  `json:"context_before"`
	ContextAfter  string  `json:"context_after"`
}

type RewriteRequest struct {
	Cues []RewriteCue `json:"cues"`
}

// RewriteItem timestamps are optional on the center wire for compatibility
// with the minimal {items:[{id,text}]} protocol. When present, validation
// requires exact equality with the input timeline.
type RewriteItem struct {
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	StartSec *float64 `json:"start_sec,omitempty"`
	EndSec   *float64 `json:"end_sec,omitempty"`
}

type RewriteResponse struct {
	Items []RewriteItem `json:"items"`
}

func NewRewriteRequest(cues []Cue) (RewriteRequest, error) {
	request := RewriteRequest{Cues: make([]RewriteCue, len(cues))}
	ids := make(map[string]struct{}, len(cues))
	for i, cue := range cues {
		text := cueForText(cue)
		if strings.TrimSpace(cue.ID) == "" || strings.TrimSpace(text) == "" {
			return RewriteRequest{}, fmt.Errorf("%w: 第 %d 条 cue 缺少 ID 或文本", ErrRewriteInvalid, i+1)
		}
		if _, exists := ids[cue.ID]; exists {
			return RewriteRequest{}, fmt.Errorf("%w: cue ID %q 重复", ErrRewriteInvalid, cue.ID)
		}
		ids[cue.ID] = struct{}{}
		start, end := cue.Start, cue.End
		if end <= start {
			start, end = cue.SourceStart, cue.SourceEnd
		}
		if !finiteNonnegative(start) || !finiteNonnegative(end) || end <= start {
			return RewriteRequest{}, fmt.Errorf("%w: cue %q 时间轴无效", ErrRewriteInvalid, cue.ID)
		}
		request.Cues[i] = RewriteCue{ID: cue.ID, Text: text, StartSec: start, EndSec: end}
		if i > 0 {
			request.Cues[i].ContextBefore = cueForText(cues[i-1])
		}
		if i+1 < len(cues) {
			request.Cues[i].ContextAfter = cueForText(cues[i+1])
		}
	}
	return request, nil
}

func DecodeRewriteRequest(data []byte) (RewriteRequest, error) {
	var request RewriteRequest
	if err := decodeStrictJSON(data, &request); err != nil {
		return RewriteRequest{}, fmt.Errorf("%w: 请求 JSON: %v", ErrRewriteInvalid, err)
	}
	if request.Cues == nil {
		return RewriteRequest{}, fmt.Errorf("%w: cues 必须为数组", ErrRewriteInvalid)
	}
	ids := make(map[string]struct{}, len(request.Cues))
	for i, cue := range request.Cues {
		if strings.TrimSpace(cue.ID) == "" || strings.TrimSpace(cue.Text) == "" {
			return RewriteRequest{}, fmt.Errorf("%w: 请求第 %d 条缺少 ID 或文本", ErrRewriteInvalid, i+1)
		}
		if _, exists := ids[cue.ID]; exists {
			return RewriteRequest{}, fmt.Errorf("%w: 请求 cue ID %q 重复", ErrRewriteInvalid, cue.ID)
		}
		ids[cue.ID] = struct{}{}
		if !finiteNonnegative(cue.StartSec) || !finiteNonnegative(cue.EndSec) || cue.EndSec <= cue.StartSec {
			return RewriteRequest{}, fmt.Errorf("%w: 请求 cue %q 时间轴无效", ErrRewriteInvalid, cue.ID)
		}
	}
	return request, nil
}

func DecodeRewriteResponse(data []byte) (RewriteResponse, error) {
	var response RewriteResponse
	if err := decodeStrictJSON(data, &response); err != nil {
		return RewriteResponse{}, fmt.Errorf("%w: 响应 JSON: %v", ErrRewriteInvalid, err)
	}
	if response.Items == nil {
		return RewriteResponse{}, fmt.Errorf("%w: items 必须为数组", ErrRewriteInvalid)
	}
	ids := make(map[string]struct{}, len(response.Items))
	for i, item := range response.Items {
		if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Text) == "" {
			return RewriteResponse{}, fmt.Errorf("%w: 响应第 %d 条缺少 ID 或文本", ErrRewriteInvalid, i+1)
		}
		if _, exists := ids[item.ID]; exists {
			return RewriteResponse{}, fmt.Errorf("%w: 响应 cue ID %q 重复", ErrRewriteInvalid, item.ID)
		}
		ids[item.ID] = struct{}{}
		if item.StartSec != nil && !finiteNonnegative(*item.StartSec) {
			return RewriteResponse{}, fmt.Errorf("%w: 响应 cue %q 开始时间无效", ErrRewriteInvalid, item.ID)
		}
		if item.EndSec != nil && !finiteNonnegative(*item.EndSec) {
			return RewriteResponse{}, fmt.Errorf("%w: 响应 cue %q 结束时间无效", ErrRewriteInvalid, item.ID)
		}
		if (item.StartSec == nil) != (item.EndSec == nil) || (item.StartSec != nil && *item.EndSec <= *item.StartSec) {
			return RewriteResponse{}, fmt.Errorf("%w: 响应 cue %q 时间轴不完整或无效", ErrRewriteInvalid, item.ID)
		}
	}
	return response, nil
}

func decodeStrictJSON(data []byte, target any) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return fmt.Errorf("不得为 null")
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("只能包含一个 JSON 文档")
		}
		return fmt.Errorf("尾部内容无效: %w", err)
	}
	return nil
}

func rejectDuplicateJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := scanJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("只能包含一个 JSON 文档")
		}
		return fmt.Errorf("尾部内容无效: %w", err)
	}
	return nil
}

func scanJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		keys := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("JSON 对象键不是字符串")
			}
			if _, exists := keys[key]; exists {
				return fmt.Errorf("JSON 字段 %q 重复", key)
			}
			keys[key] = struct{}{}
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return fmt.Errorf("JSON 对象未正确结束")
		}
	case '[':
		for decoder.More() {
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return fmt.Errorf("JSON 数组未正确结束")
		}
	default:
		return fmt.Errorf("非预期 JSON 分隔符 %q", delimiter)
	}
	return nil
}

func cueForText(cue Cue) string {
	if cue.FinalText != "" {
		return cue.FinalText
	}
	return cue.SourceText
}

func finiteNonnegative(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
