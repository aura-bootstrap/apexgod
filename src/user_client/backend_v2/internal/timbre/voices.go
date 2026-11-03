package timbre

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
)

// Voice 音色库条目(manifest.json 一行)。
type Voice struct {
	ID          string  `json:"id"`
	File        string  `json:"file"`
	Gender      string  `json:"gender"`
	Style       string  `json:"style"`
	DurationSec float64 `json:"duration_sec"`
}

type voiceManifest struct {
	Voices []Voice `json:"voices"`
}

// library 音色库:目录 + 条目 + round_robin 游标(每次出片推进一位)。
// 实例按目录进程级缓存(loadLibraryCached),否则游标随每次重载归零,round_robin 永不前进。
type library struct {
	dir    string
	voices []Voice
	rr     int
	mu     sync.Mutex
}

var (
	libCacheMu sync.Mutex
	libCache   = map[string]*library{}
)

// loadLibraryCached 按目录缓存音色库:round_robin 游标随多次出片持续推进。
// 音色库随安装包固化,进程内不感知清单变化,重启后回到首位。
func loadLibraryCached(dir string) (*library, error) {
	libCacheMu.Lock()
	defer libCacheMu.Unlock()
	if l, ok := libCache[dir]; ok {
		return l, nil
	}
	l, err := loadLibrary(dir)
	if err != nil {
		return nil, err
	}
	libCache[dir] = l
	return l, nil
}

// loadLibrary 读取 dir/manifest.json;清单缺失/为空/条目文件不存在均报错(VC 层禁用)。
func loadLibrary(dir string) (*library, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("音色库清单缺失: %v", err)
	}
	var m voiceManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("音色库清单解析失败: %v", err)
	}
	if len(m.Voices) == 0 {
		return nil, fmt.Errorf("音色库为空: %s", dir)
	}
	for _, v := range m.Voices {
		if v.ID == "" || v.File == "" {
			return nil, fmt.Errorf("音色库条目缺 id/file")
		}
		if _, err := os.Stat(filepath.Join(dir, v.File)); err != nil {
			return nil, fmt.Errorf("音色 %s 文件不存在: %v", v.ID, err)
		}
	}
	return &library{dir: dir, voices: m.Voices}, nil
}

// pick 按策略选取音色:random / round_robin / fixed(fixed 须命中 fixedVoice id)。
func (l *library) pick(rng *rand.Rand, mode, fixedVoice string) (Voice, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch mode {
	case "round_robin":
		v := l.voices[l.rr%len(l.voices)]
		l.rr++
		return v, nil
	case "fixed":
		for _, v := range l.voices {
			if v.ID == fixedVoice {
				return v, nil
			}
		}
		return Voice{}, fmt.Errorf("固定音色 %q 不在库中", fixedVoice)
	default: // random
		return l.voices[rng.Intn(len(l.voices))], nil
	}
}
