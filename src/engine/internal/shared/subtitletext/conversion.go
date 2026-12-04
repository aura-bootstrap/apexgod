// Package subtitletext performs deterministic subtitle cleanup, OpenCC
// conversion and conservative rewrite validation/orchestration.
package subtitletext

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"github.com/liuzl/gocc"
)

type Conversion string

const (
	ConvertNone Conversion = "none"
	ConvertS2T  Conversion = "s2t"
	ConvertT2S  Conversion = "t2s"
)

// Cue is an alias so text processing and timeline code share exactly one data
// model rather than parallel DTOs.
type Cue = subtitlecue.Cue

var ErrInvalidConversion = errors.New("简繁转换方向无效")

func (c Conversion) Validate() error {
	switch c {
	case ConvertNone, ConvertS2T, ConvertT2S:
		return nil
	default:
		return fmt.Errorf("%w: %q（仅支持 none/s2t/t2s）", ErrInvalidConversion, c)
	}
}

// UnmarshalJSON is deliberately strict: null, empty strings, unknown aliases
// and non-string JSON values are not silently treated as "none".
func (c *Conversion) UnmarshalJSON(data []byte) error {
	if c == nil {
		return fmt.Errorf("%w: nil 接收器", ErrInvalidConversion)
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: 必须是 JSON 字符串", ErrInvalidConversion)
	}
	candidate := Conversion(value)
	if err := candidate.Validate(); err != nil {
		return err
	}
	*c = candidate
	return nil
}

func ParseConversion(value string) (Conversion, error) {
	conversion := Conversion(value)
	if err := conversion.Validate(); err != nil {
		return "", err
	}
	return conversion, nil
}

// Converter is injectable for deterministic tests and orchestration. The none
// path never calls this interface.
type Converter interface {
	Convert(text string, direction Conversion) (string, error)
}

// OpenCCConverter uses gocc's embedded, fixed-version OpenCC dictionaries. Its
// mutex also protects callers from third-party converter implementations that
// are not safe for concurrent use.
type OpenCCConverter struct {
	mu         sync.Mutex
	converters map[Conversion]*gocc.OpenCC
}

func NewOpenCCConverter() *OpenCCConverter {
	return &OpenCCConverter{converters: make(map[Conversion]*gocc.OpenCC)}
}

func (c *OpenCCConverter) Convert(text string, direction Conversion) (string, error) {
	if err := direction.Validate(); err != nil {
		return "", err
	}
	if direction == ConvertNone {
		return text, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.converters == nil {
		c.converters = make(map[Conversion]*gocc.OpenCC)
	}
	converter := c.converters[direction]
	if converter == nil {
		var err error
		converter, err = gocc.New(string(direction))
		if err != nil {
			return "", fmt.Errorf("初始化 OpenCC %s: %w", direction, err)
		}
		c.converters[direction] = converter
	}
	converted, err := converter.Convert(text)
	if err != nil {
		return "", fmt.Errorf("OpenCC %s 转换失败: %w", direction, err)
	}
	return converted, nil
}

var sharedOpenCC = NewOpenCCConverter()

// Convert updates only FinalText. IDs, both timelines, order, SourceText and
// Origin remain untouched. Conversion is all-or-nothing on error.
func Convert(cues []Cue, direction Conversion) error {
	return ConvertWith(cues, direction, sharedOpenCC)
}

func ConvertWith(cues []Cue, direction Conversion, converter Converter) error {
	if err := direction.Validate(); err != nil {
		return err
	}
	if direction == ConvertNone {
		return nil
	}
	if converter == nil {
		return fmt.Errorf("简繁转换器未配置")
	}
	converted := make([]string, len(cues))
	for i := range cues {
		value, err := converter.Convert(cues[i].FinalText, direction)
		if err != nil {
			return fmt.Errorf("cue %q 简繁转换失败: %w", cues[i].ID, err)
		}
		converted[i] = value
	}
	for i := range cues {
		cues[i].FinalText = converted[i]
	}
	return nil
}
