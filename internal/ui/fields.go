package ui

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"fengshen-slicer/internal/config"
)

// FieldDef 声明式字段定义：每个 Config 叶子字段对应一个表单控件。
type FieldDef struct {
	Cat     string   // 分类页
	Key     string   // json 路径，如 "concat.target_length"
	Label   string   // 表单标签
	Kind    string   // string|int|float|select|multiline|range(min~max)
	Options []string // select 选项
}

func fieldDefs() []FieldDef {
	return []FieldDef{
		{"项目", "project", "项目名", "string", nil},
		{"项目", "src_dir", "素材目录", "string", nil},
		{"项目", "episode_regex", "剧集匹配正则", "string", nil},
		{"项目", "out_dir", "输出目录", "string", nil},
		{"项目", "out_name", "输出命名模板", "string", nil},

		{"拼接与重叠", "concat.target_length", "拼接目标长度(秒,≤0拼全剧)", "float", nil},
		{"拼接与重叠", "concat.detect_window", "检测窗口(秒)", "int", nil},
		{"拼接与重叠", "concat.sample_fps", "采样帧率", "int", nil},
		{"拼接与重叠", "concat.hash_size", "哈希图尺寸", "int", nil},
		{"拼接与重叠", "concat.hamming_max", "汉明距离阈值", "int", nil},
		{"拼接与重叠", "concat.min_overlap", "最小重叠(秒)", "float", nil},

		{"裁剪", "clip.mode", "裁剪模式", "select", []string{"full", "window"}},
		{"裁剪", "clip.target_min", "窗口模式截取下限(秒)", "int", nil},
		{"裁剪", "clip.target_max", "窗口模式截取上限(秒)", "int", nil},
		{"裁剪", "clip.head_trim_max", "全长模式片头最大裁剪(秒)", "float", nil},

		{"去重参数", "params.pixel_shift", "像素偏移", "range", nil},
		{"去重参数", "params.scale_jitter", "缩放抖动±", "float", nil},
		{"去重参数", "params.fps_choices", "帧率选项(逗号分隔)", "string", nil},
		{"去重参数", "params.eq_jitter", "色彩抖动±(饱和/对比/亮度/伽马)", "float", nil},
		{"去重参数", "params.hue_max", "色调幅度±", "float", nil},
		{"去重参数", "params.hue_prob", "色调启用概率", "float", nil},
		{"去重参数", "params.color_temp_prob", "色温启用概率", "float", nil},
		{"去重参数", "params.ct_temperature", "色温温度", "range", nil},
		{"去重参数", "params.ct_mix", "色温混合", "range", nil},
		{"去重参数", "params.noise_prob", "噪点启用概率", "float", nil},
		{"去重参数", "params.rotate_max", "旋转幅度±(度)", "float", nil},
		{"去重参数", "params.rotate_prob", "旋转启用概率", "float", nil},
		{"去重参数", "params.bar_alpha", "色带透明度", "range", nil},
		{"去重参数", "params.bar_height", "色带高度(px)", "range", nil},
		{"去重参数", "params.bar_width", "色带宽度(%)", "range", nil},
		{"去重参数", "params.top_font_size", "顶部字号", "range", nil},
		{"去重参数", "params.scroll_font_size", "滚动字号", "range", nil},
		{"去重参数", "params.scroll_speed", "滚动速度(px/s)", "range", nil},
		{"去重参数", "params.atempo_jitter", "音频微变速±", "float", nil},
		{"去重参数", "params.audio_gain", "低/高音增益(dB)", "range", nil},
		{"去重参数", "params.crf_choices", "CRF 选项(逗号分隔)", "string", nil},
		{"去重参数", "params.declared_duration", "随机声明时长(秒,下限≤0关闭)", "range", nil},

		{"颜色与文案", "colors.bar", "色带颜色库(每行一个)", "multiline", nil},
		{"颜色与文案", "colors.top_font", "顶部文字颜色库(每行一个)", "multiline", nil},
		{"颜色与文案", "texts.top", "顶部文案库(每行一条)", "multiline", nil},
		{"颜色与文案", "texts.scroll", "滚动文案库(每行一条)", "multiline", nil},

		{"编码与环境", "encode.codec", "视频编码器", "select", []string{"h264_nvenc", "libx264"}},
		{"编码与环境", "encode.preset", "编码档位", "string", nil},
		{"编码与环境", "encode.bitrate", "码率", "string", nil},
		{"编码与环境", "encode.maxrate", "峰值码率", "string", nil},
		{"编码与环境", "encode.bufsize", "缓冲", "string", nil},
		{"编码与环境", "encode.audio_bitrate", "音频码率", "string", nil},
		{"编码与环境", "encode.audio_sample_rate", "音频采样率", "int", nil},
		{"编码与环境", "encode.timeout", "单条超时(秒)", "int", nil},
		{"编码与环境", "encode.min_size_mb", "最小产物(MB)", "int", nil},
		{"编码与环境", "env.font", "中文字体路径", "string", nil},
		{"编码与环境", "env.proxy", "下载代理", "string", nil},
		{"编码与环境", "env.ffmpeg_url", "ffmpeg 下载地址", "string", nil},
		{"编码与环境", "env.temp_root", "工作目录(相对exe或绝对路径)", "string", nil},

		{"运行", "workers", "并行任务数", "int", nil},
		{"运行", "versions_per_process", "生成目标数", "int", nil},
	}
}

// leafKeys 用反射收集 Config 全部叶子字段的 json 路径（测试用：校验表单覆盖完整）。
// episode_files 是手动指定模式的选择结果(系统管理,不是表单编辑项),跳过。
var leafSkip = map[string]bool{"episode_files": true}

func leafKeys() []string {
	var keys []string
	var walk func(prefix string, t reflect.Type)
	walk = func(prefix string, t reflect.Type) {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := strings.Split(f.Tag.Get("json"), ",")[0]
			if tag == "" || tag == "-" {
				continue
			}
			key := tag
			if prefix != "" {
				key = prefix + "." + tag
			}
			ft := f.Type
			if ft.Kind() == reflect.Struct && ft.Name() != "RangeF" { // RangeF 视为叶子（min~max 编辑）
				walk(key, ft)
			} else if !leafSkip[key] {
				keys = append(keys, key)
			}
		}
	}
	walk("", reflect.TypeOf(config.Config{}))
	return keys
}

// getField 按 json 路径读取配置值为字符串表示。
func getField(cfg *config.Config, key string) (string, error) {
	v, err := navigate(cfg, key)
	if err != nil {
		return "", err
	}
	switch val := v.(type) {
	case string:
		return val, nil
	case int:
		return strconv.Itoa(val), nil
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64), nil
	case []string:
		return strings.Join(val, "\n"), nil
	case []int:
		parts := make([]string, len(val))
		for i, n := range val {
			parts[i] = strconv.Itoa(n)
		}
		return strings.Join(parts, ","), nil
	case config.RangeF:
		return fmt.Sprintf("%v~%v", val.Min, val.Max), nil
	}
	return "", fmt.Errorf("不支持的字段类型 %T (%s)", v, key)
}

// setField 按 json 路径把字符串值写回配置。
func setField(cfg *config.Config, key, raw string) error {
	m, err := toMap(cfg)
	if err != nil {
		return err
	}
	parts := strings.Split(key, ".")
	node := m
	for i := 0; i < len(parts)-1; i++ {
		next, ok := node[parts[i]].(map[string]any)
		if !ok {
			return fmt.Errorf("路径不存在: %s", key)
		}
		node = next
	}
	leaf := parts[len(parts)-1]
	old := node[leaf]
	node[leaf], err = convertValue(key, raw, old)
	if err != nil {
		return err
	}
	return fromMap(m, cfg)
}

func convertValue(key, raw string, old any) (any, error) {
	raw = strings.TrimSpace(raw)
	switch old.(type) {
	case string:
		return raw, nil
	case int:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("%s 需要整数: %q", key, raw)
		}
		return n, nil
	case float64:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("%s 需要数字: %q", key, raw)
		}
		return f, nil
	case []any: // JSON map 中的列表统一为 []any，按字段名区分类型
		if strings.Contains(key, "crf_choices") {
			parts := splitComma(raw)
			out := make([]int, 0, len(parts))
			for _, p := range parts {
				n, err := strconv.Atoi(p)
				if err != nil {
					return nil, fmt.Errorf("%s 需要整数列表: %q", key, raw)
				}
				out = append(out, n)
			}
			return out, nil
		}
		if strings.Contains(key, "choices") { // fps_choices：逗号或换行分隔
			return splitCommaOrLines(raw), nil
		}
		return splitLinesNonEmpty(raw), nil
	case map[string]any: // RangeF 在 map 中是 {min,max}
		segs := strings.Split(raw, "~")
		if len(segs) != 2 {
			return nil, fmt.Errorf("%s 需要 min~max 格式: %q", key, raw)
		}
		lo, err1 := strconv.ParseFloat(strings.TrimSpace(segs[0]), 64)
		hi, err2 := strconv.ParseFloat(strings.TrimSpace(segs[1]), 64)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("%s 区间格式错误: %q", key, raw)
		}
		return map[string]any{"min": lo, "max": hi}, nil
	}
	return nil, fmt.Errorf("不支持的字段类型 (%s)", key)
}

func splitComma(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitCommaOrLines(s string) []string {
	if strings.Contains(s, "\n") {
		return splitLinesNonEmpty(s)
	}
	return splitComma(s)
}

func splitLinesNonEmpty(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "\n") {
		p = strings.TrimRight(p, "\r")
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}
