package config

// 开发版本地投影层:与用户版 internal/user/config 的 localShape/MarshalLocal/DecodeLocal
// 同构。高光执行档以 highlight 域原始 JSON 随投影落 config.json(唯一本地文件),
// 严格解码与改写由 dev/highlight 管理器负责;旧 highlight-config.json 档案一次性并入后删除。
//
// 分工:config.json 只存本机可见字段(任务级标量 + env + clip 局部 + overlay 整组 + highlight);
// 完整七域参数存本地参数库(tasks.db config_history),运行时经 Verifier 取回 MergeCore。
// 秘方域(master/dedup/encoding/spec/concurrency)绝不落 config.json 与任务快照。

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"fengshen-slicer/engine/internal/dev/store"
)

var localShape = map[string]any{
	"project":              nil,
	"src_dir":              nil,
	"out_dir":              nil,
	"episode_regex":        nil,
	"episode_files":        nil,
	"master_file":          nil,
	"out_name":             nil,
	"versions_per_process": nil,
	"master": map[string]any{
		"bookends": map[string]any{"intro_enabled": nil, "intro_path": nil, "outro_enabled": nil, "outro_path": nil},
		"cropping": map[string]any{"mode": nil, "window_duration_sec": rangeShape},
	},
	"overlay":  coreShape["overlay"],
	"subtitle": optionalShape(subtitleLocalShape),
	"env":      map[string]any{"font": nil, "proxy": nil},
	// highlight 是可选执行档:非高光任务缺省,高光任务由 dev/highlight 管理器写入。
	// 嵌套字段含 omitempty,键集不固定,故用宽松形状;严格解码由管理器负责。
	"highlight": optionalShape(devHighlightShape),
}

// devHighlightShape 是开发版高光执行档(config.json highlight 域)的顶层键门。
// 与 dev/highlight.Config 的 JSON 键一一对应;嵌套内容的严格校验由管理器的
// DisallowUnknownFields 解码承担,这里只拒绝未知顶层键。
// media/quality/window/stream/local_audio 是权威嵌套分组,与存储/下发同构。
// analysis/scoring/local_vision 只为读取并一次性迁移旧档案放行,保存时不再写出。
var devHighlightShape = map[string]any{
	"version": nil, "local": nil, "media": nil, "analysis": nil, "export": nil,
	"quality": nil, "window": nil, "stream": nil, "local_audio": nil,
	"scoring": nil, "secret_revision": nil,
	"analysis_chain": nil, "audio_feature_schema": nil, "prompt_version": nil,
	"model_execution": nil, "score_route": nil, "local_vision": nil, "center_execution": nil,
}

type localProjection struct {
	Project            string   `json:"project"`
	SrcDir             string   `json:"src_dir"`
	OutDir             string   `json:"out_dir"`
	EpisodeRegex       string   `json:"episode_regex"`
	EpisodeFiles       []string `json:"episode_files"`
	MasterFile         string   `json:"master_file"`
	OutName            string   `json:"out_name"`
	VersionsPerProcess int      `json:"versions_per_process"`
	Master             struct {
		Bookends BookendsCfg `json:"bookends"`
		Cropping struct {
			Mode              string `json:"mode"`
			WindowDurationSec RangeF `json:"window_duration_sec"`
		} `json:"cropping"`
	} `json:"master"`
	Overlay  OverlayCfg       `json:"overlay"`
	Subtitle *SubtitleOverlay `json:"subtitle,omitempty"`
	Env      EnvCfg           `json:"env"`
	// Highlight 是可选高光执行档原始 JSON,由 dev/highlight 管理器严格解码与改写。
	Highlight json.RawMessage `json:"highlight,omitempty"`
}

func makeLocalProjection(c *Config) localProjection {
	p := localProjection{Project: c.Project, SrcDir: c.SrcDir, OutDir: c.OutDir, EpisodeRegex: c.EpisodeRegex, EpisodeFiles: c.EpisodeFiles, MasterFile: c.MasterFile, OutName: c.OutName, VersionsPerProcess: c.VersionsPerProcess, Overlay: c.Overlay, Env: c.Env}
	p.Master.Bookends = c.Master.Bookends
	p.Master.Cropping.Mode = c.Master.Cropping.Mode
	p.Master.Cropping.WindowDurationSec = c.Master.Cropping.WindowDurationSec
	p.Subtitle = subtitleOverlayProjection(c)
	p.Highlight = c.Highlight
	return p
}

func MarshalLocal(c *Config) ([]byte, error) { return json.Marshal(makeLocalProjection(c)) }

func SaveLocal(path string, c *Config) error { return store.SaveJSON(path, makeLocalProjection(c)) }

// DefaultLocal 本地出厂态:可见域取内置默认,秘方域清零(运行时才由参数库注入)。
func DefaultLocal() *Config {
	c := Default()
	c.ZeroizeCore()
	return c
}

// stripTaskSnapshotFields 剥除只属于任务快照、不属于本地投影的键。
// task_mode 是任务列印记,只随任务固化,不进 config.json。highlight 执行档现在
// 是本地投影的合法可选域(唯一落点 config.json),不再剥除。
func stripTaskSnapshotFields(data []byte) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	delete(object, "task_mode")
	return json.Marshal(object)
}

func DecodeLocal(data []byte) (*Config, error) {
	var err error
	data, err = stripTaskSnapshotFields(data)
	if err != nil {
		return nil, err
	}
	data, err = normalizeOptionalFeatures(data, false)
	if err != nil {
		return nil, err
	}
	data, err = normalizeLocalCropMode(data)
	if err != nil {
		return nil, err
	}
	if err := validateShape(data, localShape, "localProjection"); err != nil {
		return nil, err
	}
	var p localProjection
	if err := DecodeStrict(data, &p); err != nil {
		return nil, err
	}
	c := Default()
	c.Project, c.SrcDir, c.OutDir = p.Project, p.SrcDir, p.OutDir
	c.EpisodeRegex, c.EpisodeFiles = p.EpisodeRegex, p.EpisodeFiles
	c.MasterFile, c.OutName, c.VersionsPerProcess = p.MasterFile, p.OutName, p.VersionsPerProcess
	c.Master.Bookends = p.Master.Bookends
	c.Master.Cropping.Mode = p.Master.Cropping.Mode
	c.Master.Cropping.WindowDurationSec = p.Master.Cropping.WindowDurationSec
	c.Overlay = p.Overlay
	if p.Subtitle != nil {
		c.subtitleOverlayMask = 0
		c.ApplySubtitleOverlay(p.Subtitle)
	}
	c.Env = p.Env
	c.Highlight = p.Highlight
	c.ZeroizeCore()
	return c, nil
}

// LoadReport 描述一次加载的磁盘副作用(供上层记非致命日志)。
type LoadReport struct {
	LegacyFull bool   // 磁盘仍是旧全量七域形态,待上层 seeding 参数库后改写
	BackupPath string // 原文件无法识别,已备份到此路径(空=未备份)
}

// LoadLocalWithReport 加载本地投影并报告形态:
//   - 文件不存在 → DefaultLocal()(全新安装起点);
//   - 本地投影解析成功 → 原样返回;
//   - 识别为旧全量七域 → 就地拆出投影返回,LegacyFull=true(落盘与备份由上层迁移负责,
//     因为必须先把完整参数 seeding 进参数库,不能先改写磁盘);
//   - 既非投影也非旧全量 → 备份原文件 + DefaultLocal() + 非致命 error。
func LoadLocalWithReport(path string) (*Config, LoadReport, error) {
	var rep LoadReport
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return DefaultLocal(), rep, nil
	}
	if err != nil {
		return DefaultLocal(), rep, err
	}
	if c, derr := DecodeLocal(data); derr == nil {
		return c, rep, nil
	}
	if LooksLikeLegacyFull(data) {
		local, _, serr := SplitLegacyFull(data)
		if serr == nil {
			if c, cerr := DecodeLocal(local); cerr == nil {
				rep.LegacyFull = true
				return c, rep, nil
			}
		}
		// 旧全量但拆不开:保留原文件不动,按默认态运行并如实报错(不备份,避免反复启动刷备份)
		return DefaultLocal(), rep, fmt.Errorf("配置 %s 是旧全量形态但无法拆分: %v", path, serr)
	}
	rep.BackupPath = BackupConfigFile(path, data)
	return DefaultLocal(), rep, fmt.Errorf("配置 %s 不符合本地投影 Schema,已备份原文件", path)
}

// BackupConfigFile 原样备份一份字节到 path.bak-<时间戳>,返回备份路径(失败返回空串)。
// 时间戳取秒(与用户版同口径):同一秒内的重复加载覆盖同一份备份,不会刷出无数文件。
func BackupConfigFile(path string, data []byte) string {
	bak := fmt.Sprintf("%s.bak-%d", path, time.Now().Unix())
	if err := os.WriteFile(bak, data, 0o600); err != nil {
		return ""
	}
	return bak
}
