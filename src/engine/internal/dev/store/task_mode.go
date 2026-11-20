package store

import (
	"encoding/json"
	"fmt"
)

// TaskMode identifies the traditional task execution path. It is deliberately
// independent from the AI/V3 work mode and from master.cropping.mode.
type TaskMode string

const (
	TaskModeStandard  TaskMode = "standard"
	TaskModeHighlight TaskMode = "highlight"
)

// ParseTaskMode applies the backwards-compatible default: an omitted or empty
// value is a standard task. External values use the same exact, case-sensitive
// contract as the user client and billing service.
func ParseTaskMode(value string) (TaskMode, error) {
	switch value {
	case "", string(TaskModeStandard):
		return TaskModeStandard, nil
	case string(TaskModeHighlight):
		return TaskModeHighlight, nil
	default:
		return "", fmt.Errorf("未知任务模式 %q", value)
	}
}

func (m TaskMode) Normalize() TaskMode {
	parsed, err := ParseTaskMode(string(m))
	if err != nil {
		return m
	}
	return parsed
}

func (m TaskMode) IsHighlight() bool { return m.Normalize() == TaskModeHighlight }

func (m TaskMode) MarshalJSON() ([]byte, error) {
	parsed, err := ParseTaskMode(string(m))
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(parsed))
}

func (m *TaskMode) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	parsed, err := ParseTaskMode(value)
	if err != nil {
		return err
	}
	*m = parsed
	return nil
}

// UnmarshalJSON also defaults a missing task_mode in old JSON task records.
func (t *Task) UnmarshalJSON(data []byte) error {
	type taskAlias Task
	var decoded taskAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	parsed, err := ParseTaskMode(string(decoded.Mode))
	if err != nil {
		return err
	}
	decoded.Mode = parsed
	*t = Task(decoded)
	return nil
}
