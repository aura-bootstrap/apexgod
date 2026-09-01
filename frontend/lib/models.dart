import 'dart:convert';

/// 与 Go 侧 config.json 完全一致的字典模型 + 声明式字段定义。
/// 不做强类型镜像,保证与 internal/config 格式零偏差(round-trip 无损)。

Object? getPath(Map<String, dynamic> cfg, String path) {
  dynamic node = cfg;
  for (final part in path.split('.')) {
    if (node is! Map<String, dynamic>) return null;
    node = node[part];
  }
  return node;
}

void setPath(Map<String, dynamic> cfg, String path, Object? value) {
  final parts = path.split('.');
  Map<String, dynamic> node = cfg;
  for (var i = 0; i < parts.length - 1; i++) {
    final next = node[parts[i]];
    if (next is Map<String, dynamic>) {
      node = next;
    } else {
      final created = <String, dynamic>{};
      node[parts[i]] = created;
      node = created;
    }
  }
  node[parts.last] = value;
}

/// 数值解析容错:int/double/string 互通。
double? asDouble(Object? v) {
  if (v is num) return v.toDouble();
  if (v is String) return double.tryParse(v);
  return null;
}

enum FieldKind { text, integer, decimal, slider, range, chips, dropdown, multiline, path }

class FieldDef {
  final String key; // json 路径
  final String label;
  final FieldKind kind;
  final String? hint;
  final List<String> options; // chips / dropdown
  final double sliderMin, sliderMax; // slider 用
  final String? unit;
  const FieldDef(this.key, this.label, this.kind,
      {this.hint,
      this.options = const [],
      this.sliderMin = 0,
      this.sliderMax = 1,
      this.unit});
}

class FieldGroup {
  final String title;
  final String caption;
  final List<FieldDef> fields;
  const FieldGroup(this.title, this.caption, this.fields);
}

class ConfigPage {
  final String navId;
  final String title;
  final String subtitle;
  final List<FieldGroup> groups;
  const ConfigPage(this.navId, this.title, this.subtitle, this.groups);
}

/// 与 internal/ui/fields.go 声明完全一致(41 个字段),按设计稿分组。
final configPages = <ConfigPage>[
  ConfigPage('project', '项目', '素材来源与输出命名', [
    FieldGroup('基本信息', '项目名称与素材目录', [
      FieldDef('project', '项目名', FieldKind.text),
      FieldDef('src_dir', '素材目录', FieldKind.path),
      FieldDef('episode_regex', '剧集匹配正则', FieldKind.text,
          hint: '需包含一个捕获组提取集数,如 ^第(\\d+)集\\.mp4\$'),
      FieldDef('out_dir', '输出目录', FieldKind.path, hint: '选定素材目录后自动生成「<素材目录>\\切片」,可改'),
      FieldDef('out_name', '输出命名模板', FieldKind.text,
          hint: '支持 {prefix} {seq:03d} 占位'),
    ]),
  ]),
  ConfigPage('concat', '拼接与重叠', '母带拼接与相邻集重复段检测', [
    FieldGroup('拼接', '按序拼接为目标长度的母带', [
      FieldDef('concat.target_length', '拼接目标长度(秒)', FieldKind.decimal,
          hint: '≤0 拼全剧'),
      FieldDef('concat.min_overlap', '最小重叠(秒)', FieldKind.decimal),
    ]),
    FieldGroup('重叠检测', '抽帧 aHash + 后缀=前缀对齐', [
      FieldDef('concat.detect_window', '检测窗口(秒)', FieldKind.integer),
      FieldDef('concat.sample_fps', '采样帧率', FieldKind.integer),
      FieldDef('concat.hash_size', '哈希图尺寸', FieldKind.integer),
      FieldDef('concat.hamming_max', '汉明距离阈值', FieldKind.integer),
    ]),
  ]),
  ConfigPage('clip', '裁剪', '成片截取窗口', [
    FieldGroup('裁剪', '全长或窗口模式', [
      FieldDef('clip.mode', '裁剪模式', FieldKind.dropdown,
          options: ['full', 'window'], hint: 'full=全长 / window=窗口'),
      FieldDef('clip.target_min', '窗口模式截取下限(秒)', FieldKind.integer),
      FieldDef('clip.target_max', '窗口模式截取上限(秒)', FieldKind.integer),
      FieldDef('clip.head_trim_max', '全长模式片头最大裁剪(秒)', FieldKind.decimal),
    ]),
  ]),
  ConfigPage('dedup', '去重参数', '28 维深度去重 · 参数哈希 + 内容哈希全局查重', [
    FieldGroup('画面微调', '像素 / 缩放 / 帧率 / 色彩', [
      FieldDef('params.pixel_shift', '像素偏移', FieldKind.range,
          sliderMin: 0, sliderMax: 4, unit: 'px'),
      FieldDef('params.scale_jitter', '缩放抖动 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.01),
      FieldDef('params.fps_choices', '帧率选项', FieldKind.chips,
          options: ['23.976', '24', '25', '29.97', '30'],
          hint: '每个版本随机抽选'),
      FieldDef('params.eq_jitter', '色彩抖动 ±(饱和/对比/亮度/伽马)', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.1),
      FieldDef('params.hue_max', '色调幅度 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 5),
      FieldDef('params.hue_prob', '色调启用概率', FieldKind.slider),
      FieldDef('params.color_temp_prob', '色温启用概率', FieldKind.slider),
      FieldDef('params.ct_temperature', '色温温度', FieldKind.range,
          sliderMin: 1000, sliderMax: 10000, unit: 'K'),
      FieldDef('params.ct_mix', '色温混合', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('params.noise_prob', '噪点启用概率', FieldKind.slider),
      FieldDef('params.rotate_max', '旋转幅度 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 2, unit: '°'),
      FieldDef('params.rotate_prob', '旋转启用概率', FieldKind.slider),
    ]),
    FieldGroup('色带与字幕', '顶部文字 · 滚动字幕 · 色带', [
      FieldDef('params.bar_alpha', '色带透明度', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('params.bar_height', '色带高度', FieldKind.range,
          sliderMin: 10, sliderMax: 50, unit: 'px'),
      FieldDef('params.bar_width', '色带宽度', FieldKind.range,
          sliderMin: 50, sliderMax: 100, unit: '%'),
      FieldDef('params.top_font_size', '顶部字号', FieldKind.range,
          sliderMin: 12, sliderMax: 36),
      FieldDef('params.scroll_font_size', '滚动字号', FieldKind.range,
          sliderMin: 12, sliderMax: 40),
      FieldDef('params.scroll_speed', '滚动速度', FieldKind.range,
          sliderMin: 20, sliderMax: 300, unit: 'px/s'),
    ]),
    FieldGroup('音频微调', '微变速 · 增益 · CRF', [
      FieldDef('params.atempo_jitter', '音频微变速 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.01),
      FieldDef('params.audio_gain', '低/高音增益', FieldKind.range,
          sliderMin: -6, sliderMax: 6, unit: 'dB'),
      FieldDef('params.crf_choices', 'CRF 选项', FieldKind.chips,
          options: ['26', '27', '28', '29', '30'], hint: '数值越小画质越高'),
    ]),
  ]),
  ConfigPage('texts', '颜色与文案', '色带/文字颜色库与文案库,每行一条', [
    FieldGroup('颜色库', '支持英文色名或 0xRRGGBB', [
      FieldDef('colors.bar', '色带颜色库(每行一个)', FieldKind.multiline),
      FieldDef('colors.top_font', '顶部文字颜色库(每行一个)', FieldKind.multiline),
    ]),
    FieldGroup('文案库', '每个版本随机抽取', [
      FieldDef('texts.top', '顶部文案库(每行一条)', FieldKind.multiline),
      FieldDef('texts.scroll', '滚动文案库(每行一条)', FieldKind.multiline),
    ]),
  ]),
  ConfigPage('encode', '编码与环境', '编码参数、字体、代理与 ffmpeg 运行时', [
    FieldGroup('编码', 'NVIDIA 硬编或 x264 软编', [
      FieldDef('encode.codec', '视频编码器', FieldKind.dropdown,
          options: ['h264_nvenc', 'libx264']),
      FieldDef('encode.preset', '编码档位', FieldKind.text, hint: '如 p6 / slow'),
      FieldDef('encode.bitrate', '码率', FieldKind.text, hint: '如 4000k'),
      FieldDef('encode.maxrate', '峰值码率', FieldKind.text),
      FieldDef('encode.bufsize', '缓冲', FieldKind.text),
      FieldDef('encode.audio_bitrate', '音频码率', FieldKind.text),
      FieldDef('encode.audio_sample_rate', '音频采样率', FieldKind.integer),
      FieldDef('encode.timeout', '单条超时(秒)', FieldKind.integer),
      FieldDef('encode.min_size_mb', '最小产物(MB)', FieldKind.integer),
    ]),
    FieldGroup('环境', '字体 / 代理 / 工作目录', [
      FieldDef('env.font', '中文字体路径', FieldKind.text),
      FieldDef('env.proxy', '下载代理', FieldKind.text, hint: '留空直连'),
      FieldDef('env.ffmpeg_url', 'ffmpeg 下载地址', FieldKind.text),
      FieldDef('env.temp_root', '工作目录', FieldKind.text,
          hint: '相对 exe 或绝对路径'),
    ]),
  ]),
];

/// 运行页两个字段(归运行页顶部,不在配置页里)。
const runFields = [
  FieldDef('workers', '并行任务数', FieldKind.integer),
  FieldDef('versions_per_process', '生成目标数', FieldKind.integer),
];

/// 批次(一次生成:参数快照+项目+输出目录的绑定)。
class BatchInfo {
  final int id;
  final String projectName;
  final String outDir;
  final String status; // created|running|done|failed|stopped
  final int target, done, failed;
  final int createdAt, startedAt, finishedAt;
  final String workdir;
  const BatchInfo(this.id, this.projectName, this.outDir, this.status,
      this.target, this.done, this.failed,
      this.createdAt, this.startedAt, this.finishedAt, this.workdir);

  factory BatchInfo.fromJson(Map<String, dynamic> j) => BatchInfo(
        (j['id'] as num?)?.toInt() ?? 0,
        j['project_name'] as String? ?? '',
        j['out_dir'] as String? ?? '',
        j['status'] as String? ?? 'created',
        (j['target'] as num?)?.toInt() ?? 0,
        (j['done'] as num?)?.toInt() ?? 0,
        (j['failed'] as num?)?.toInt() ?? 0,
        (j['created_at'] as num?)?.toInt() ?? 0,
        (j['started_at'] as num?)?.toInt() ?? 0,
        (j['finished_at'] as num?)?.toInt() ?? 0,
        j['workdir'] as String? ?? '',
      );

  double get progress => target > 0 ? (done / target).clamp(0.0, 1.0) : 0;

  String get statusLabel => switch (status) {
        'running' => '运行中',
        'done' => '已完成',
        'failed' => '失败',
        'stopped' => '已停止',
        _ => '待启动',
      };

  String get createdLabel {
    if (createdAt == 0) return '';
    final d = DateTime.fromMillisecondsSinceEpoch(createdAt * 1000);
    String two(int v) => v.toString().padLeft(2, '0');
    return '${d.month}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}';
  }
}

/// 智能扫描识别出的一部连续剧候选。
class ScanCandidate {
  final String name;
  final String regex;
  final int count;
  final int first;
  final int last;
  final int sizeBytes;
  final List<String> samples;
  const ScanCandidate(this.name, this.regex, this.count, this.first, this.last,
      this.sizeBytes, this.samples);

  factory ScanCandidate.fromJson(Map<String, dynamic> j) => ScanCandidate(
        j['name'] as String? ?? '未命名剧集',
        j['regex'] as String? ?? '',
        (j['count'] as num?)?.toInt() ?? 0,
        (j['first'] as num?)?.toInt() ?? 0,
        (j['last'] as num?)?.toInt() ?? 0,
        (j['size_bytes'] as num?)?.toInt() ?? 0,
        (j['samples'] as List?)?.map((e) => e.toString()).toList() ?? const [],
      );

  String get sizeLabel {
    final gb = sizeBytes / 1024 / 1024 / 1024;
    return gb >= 1 ? '${gb.toStringAsFixed(1)} GB' : '${(sizeBytes / 1024 / 1024).round()} MB';
  }
}

/// 引擎事件(SSE)。
class EngineEvent {
  final String type;
  final int taskId;
  final double pct;
  final String msg;
  final String ts;
  EngineEvent(this.type, this.taskId, this.pct, this.msg, this.ts);

  factory EngineEvent.fromJson(Map<String, dynamic> j) => EngineEvent(
        j['type'] as String? ?? 'log',
        (j['taskId'] as num?)?.toInt() ?? 0,
        (j['pct'] as num?)?.toDouble() ?? 0,
        j['msg'] as String? ?? '',
        j['ts'] as String? ?? '',
      );
}

/// 授权状态(internal/license 桩)。
class LicenseStatus {
  final String plan;
  final int seats;
  final int used;
  final String expires;
  const LicenseStatus(this.plan, this.seats, this.used, this.expires);

  static const trial = LicenseStatus('trial', 0, 0, '');

  factory LicenseStatus.fromJson(Map<String, dynamic> j) => LicenseStatus(
        j['plan'] as String? ?? 'trial',
        (j['seats'] as num?)?.toInt() ?? 0,
        (j['used'] as num?)?.toInt() ?? 0,
        j['expires'] as String? ?? '',
      );

  String get planLabel => switch (plan) {
        'pro' => '专业版',
        'enterprise' => '企业版',
        _ => '试用版',
      };
}

Map<String, dynamic> decodeJsonObject(String body) =>
    jsonDecode(body) as Map<String, dynamic>;
