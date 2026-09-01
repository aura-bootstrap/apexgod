package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// LoadJSON 读取 JSON 文件到 v；文件不存在或损坏时返回 defaultVal（不写回）。
func LoadJSON[T any](path string, defaultVal T) (T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return defaultVal, nil
		}
		return defaultVal, err
	}
	if err := json.Unmarshal(data, &defaultVal); err != nil {
		return defaultVal, err
	}
	return defaultVal, nil
}

// SaveJSON 原子写 JSON（写临时文件后 rename，避免并发损坏）。
func SaveJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return renameRetry(tmp, path)
}

// renameRetry rename 失败时退避重试:Windows 上杀软/索引器会短暂占用
// 新写的临时文件,撞 Access denied 属瞬时错误,稍等即释放。
func renameRetry(old, newPath string) error {
	var err error
	for i := 0; ; i++ {
		if err = os.Rename(old, newPath); err == nil || i >= 9 {
			return err
		}
		time.Sleep(time.Duration(10*(i+1)) * time.Millisecond)
	}
}

// LoadTokenSet 读取每行一个 token 的文本文件为集合。
func LoadTokenSet(path string) (map[string]struct{}, error) {
	s := map[string]struct{}{}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return s, err
	}
	for _, line := range splitLines(string(data)) {
		if line != "" {
			s[line] = struct{}{}
		}
	}
	return s, nil
}

// AppendToken 向文本文件追加一行 token。
func AppendToken(path, token string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(token + "\n")
	return err
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			line := s[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			out = append(out, line)
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// MarshalBase 将结构体序列化为 JSON 字节（供 map 中转合并用）。
func MarshalBase(v any) ([]byte, error) { return json.Marshal(v) }

// Unmarshal 反序列化（store 包内统一入口，便于替换实现）。
func Unmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

// Remarshal 将 map 重新序列化并填进结构体（缺字段保留结构体原值）。
func Remarshal(m map[string]any, out any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
