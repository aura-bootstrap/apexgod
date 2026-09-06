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
  // serverManaged=true:核心参数组(concat/clip/params),由授权码服务端按任务下发,
  // 配置页改只读说明页(不落盘、不可编辑)。
  final bool serverManaged;
  const ConfigPage(this.navId, this.title, this.subtitle, this.groups,
      {this.serverManaged = false});
}

/// 与 Go Config 叶字段一一对应(环境项 env.* 为引擎内置默认,不进界面)。
/// 「项目」五字段(project/src_dir/episode_regex/out_dir/out_name)不由配置页编辑:
/// 前四个由任务向导按任务录入;out_name 由引擎按项目名派生(项目名-{task}-{seq:03d}.mp4,{task}=批次号=任务 ID)。
/// 界面开启(UI 左侧栏可见)的配置页集合。
/// 语义:开启的页 = 本地管理该节配置,执行批次任务时本地值覆盖服务端下发的同名字段
/// (合并见后端 config.MergeCore / LocalOverrideSections,两边须保持一致);
/// 关闭的页 = 服务端托管,本地不存不编,侧栏不可见。远端服务器始终保留全配置。
/// 当前只保留「颜色与文案」(texts 页 = colors + texts 两节,本就不在下发范围内);
/// 要开启 concat/clip/dedup(去重参数=params)/encode 页,在此与后端 LocalOverrideSections 同步加项。
const kEnabledConfigNavIds = <String>{'texts'};

final configPages = <ConfigPage>[
  ConfigPage('concat', '拼接与重叠', '核心参数由服务器按任务下发(只读)', [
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
  ], serverManaged: true),
  ConfigPage('clip', '裁剪', '核心参数由服务器按任务下发(只读)', [
    FieldGroup('裁剪', '全长或窗口模式', [
      FieldDef('clip.mode', '裁剪模式', FieldKind.dropdown,
          options: ['full', 'window'], hint: 'full=全长 / window=窗口'),
      FieldDef('clip.target_min', '窗口模式截取下限(秒)', FieldKind.integer),
      FieldDef('clip.target_max', '窗口模式截取上限(秒)', FieldKind.integer),
      FieldDef('clip.head_trim_max', '全长模式片头最大裁剪(秒)', FieldKind.decimal),
    ]),
  ], serverManaged: true),
  ConfigPage('dedup', '去重参数', '核心参数由服务器按任务下发(只读)· 28 维深度去重', [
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
    FieldGroup('容器时长改写', '只改声明时长(mvhd/tkhd/mdhd),不动画面与文件内容', [
      FieldDef('params.declared_duration', '随机声明时长', FieldKind.range,
          sliderMin: 0, sliderMax: 25200, unit: '秒',
          hint: '下限拖到 0 = 关闭;开启后每个版本在 [下限,上限] 内独立随机'),
    ]),
  ], serverManaged: true),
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
  ConfigPage('encode', '编码', '编码参数与产物体积要求(ffmpeg 已内置)', [
    FieldGroup('编码', 'NVIDIA 硬编或 x264 软编;硬编不可用或失败时自动回退 x264', [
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
  ]),
];

/// 运行页两个字段(归运行页顶部,不在配置页里)。
/// 全局默认值:创建任务时快照进任务参数,改它只影响之后新建的任务。
const runFields = [
  FieldDef('workers', '并行任务数', FieldKind.integer),
  FieldDef('versions_per_process', '生成目标数', FieldKind.integer),
];

/// GET /api/tasks 的一页窗口(滚动加载用):tasks 为 id 倒序的一窗,
/// hasNewer/hasOlder 报告窗口上下方向是否还有任务,total 为库内总数。
class TaskWindow {
  final List<TaskInfo> tasks;
  final int total;
  final bool hasNewer, hasOlder;
  const TaskWindow(this.tasks, this.total, this.hasNewer, this.hasOlder);
}

/// 任务(项目信息 + 参数快照 + 运行状态;对应引擎 tasks 表一行)。
class TaskInfo {
  final int id;
  final String name;
  final String srcDir;
  final String episodeRegex;
  final List<String> episodeFiles; // 非空=手动指定模式
  final String outDir;
  final String outName;
  final String status; // created|queued|running|done|failed|stopped
  final int target, done, failed;
  final int createdAt, startedAt, finishedAt;
  final String workdir;
  final int workers; // 并行任务数快照(从 params_json 提取,0=未知)
  final String masterFile; // 自定义母版路径(非空=跳过拼接与重叠检测)
  const TaskInfo(this.id, this.name, this.srcDir, this.episodeRegex,
      this.episodeFiles, this.outDir, this.outName, this.status,
      this.target, this.done, this.failed,
      this.createdAt, this.startedAt, this.finishedAt, this.workdir,
      [this.workers = 0, this.masterFile = '']);

  factory TaskInfo.fromJson(Map<String, dynamic> j) => TaskInfo(
        (j['id'] as num?)?.toInt() ?? 0,
        j['name'] as String? ?? '',
        j['src_dir'] as String? ?? '',
        j['episode_regex'] as String? ?? '',
        _parseFiles(j['episode_files']),
        j['out_dir'] as String? ?? '',
        j['out_name'] as String? ?? '',
        j['status'] as String? ?? 'created',
        (j['target'] as num?)?.toInt() ?? 0,
        (j['done'] as num?)?.toInt() ?? 0,
        (j['failed'] as num?)?.toInt() ?? 0,
        (j['created_at'] as num?)?.toInt() ?? 0,
        (j['started_at'] as num?)?.toInt() ?? 0,
        (j['finished_at'] as num?)?.toInt() ?? 0,
        j['workdir'] as String? ?? '',
        _parseWorkers(j['params_json']),
        j['master_file'] as String? ?? '',
      );

  /// 并行任务数在 params_json(JSON 字符串)快照里,容错解析。
  static int _parseWorkers(Object? v) {
    if (v is String && v.isNotEmpty) {
      try {
        final d = jsonDecode(v);
        if (d is Map) return (d['workers'] as num?)?.toInt() ?? 0;
      } catch (_) {}
    }
    return 0;
  }

  /// episode_files 在库里是 JSON 数组字符串,容错解析。
  static List<String> _parseFiles(Object? v) {
    if (v is List) return v.map((e) => e.toString()).toList();
    if (v is String && v.isNotEmpty) {
      try {
        final d = jsonDecode(v);
        if (d is List) return d.map((e) => e.toString()).toList();
      } catch (_) {}
    }
    return const [];
  }

  /// 手动指定模式 = 显式文件列表非空。
  bool get manual => episodeFiles.isNotEmpty;

  /// 自定义母版模式 = 用户自备母带文件非空(跳过扫描/拼接/重叠)。
  bool get customMaster => masterFile.isNotEmpty;

  String get modeLabel => customMaster
      ? '自定义母版'
      : manual
          ? '手动指定'
          : '自动识别';

  double get progress => target > 0 ? (done / target).clamp(0.0, 1.0) : 0;

  String get statusLabel => switch (status) {
        'queued' => '排队中',
        'running' => '运行中',
        'done' => '已完成',
        'failed' => '失败',
        'stopped' => '已暂停',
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

/// 引擎事件(SSE)。level: debug/info/warn/error(仅 log/error 事件携带)。
class EngineEvent {
  final String type;
  final String level;
  final int taskId;
  final double pct;
  final String msg;
  final String ts;
  EngineEvent(this.type, this.level, this.taskId, this.pct, this.msg, this.ts);

  factory EngineEvent.fromJson(Map<String, dynamic> j) => EngineEvent(
        j['type'] as String? ?? 'log',
        j['level'] as String? ?? '',
        (j['taskId'] as num?)?.toInt() ?? 0,
        (j['pct'] as num?)?.toDouble() ?? 0,
        j['msg'] as String? ?? '',
        j['ts'] as String? ?? '',
      );
}

Map<String, dynamic> decodeJsonObject(String body) =>
    jsonDecode(body) as Map<String, dynamic>;
