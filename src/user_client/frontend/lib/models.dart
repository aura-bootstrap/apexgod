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

enum FieldKind { text, integer, decimal, slider, range, chips, dropdown, multiline, path, bool }

class FieldDef {
  final String key; // json 路径
  final String label;
  final FieldKind kind;
  final String? hint;
  final List<String> options; // chips / dropdown
  final double sliderMin, sliderMax; // slider 用
  final String? unit;
  final String? rangeMaxKey; // 非空=与上限键配对渲染双向滑条
  final bool rangeInteger; // 双向滑条取整回写
  final bool expandableRange; // 上限可随输入扩展超出 sliderMax
  const FieldDef(this.key, this.label, this.kind,
      {this.hint,
      this.options = const [],
      this.sliderMin = 0,
      this.sliderMax = 1,
      this.unit,
      this.rangeMaxKey,
      this.rangeInteger = false,
      this.expandableRange = false});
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
/// 当前开放「裁剪」中的窗口截取区间、「颜色与文案」(含色带开关)、「编码」和「并发」;
/// 裁剪与色带本地配置优先于服务器下发,其余 params/clip 字段仍由服务器托管。
/// 并发/编码页语义特殊:开关本地管理,开启自动并发/自动编码时数值由服务器按
/// 上报硬件指派下发(本页其余参数只读),关闭时用本页固化的本地值。
const kEnabledConfigNavIds = <String>{'clip', 'texts', 'encode', 'concurrency'};

final configPages = <ConfigPage>[
  ConfigPage('concat', '母版', '核心参数由服务器按任务下发(只读)', [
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
  ConfigPage('clip', '裁剪', '窗口截取区间由本地配置优先,其余裁剪参数由服务器按任务下发', [
    FieldGroup('裁剪', '本地配置优先于服务器下发', [
      FieldDef('clip.target_min', '窗口模式截取区间', FieldKind.range,
          sliderMin: 0, sliderMax: 900, unit: '秒',
          rangeMaxKey: 'clip.target_max', rangeInteger: true,
          expandableRange: true),
    ]),
  ]),
  ConfigPage('texts', '色带', '色带开关由本地配置优先;颜色/文案库每行一条', [
    FieldGroup('色带', '本地配置优先于服务器下发', [
      FieldDef('params.band_enable', '启用色带', FieldKind.bool,
          hint: '关闭后不显示上下色带'),
    ]),
    FieldGroup('颜色库', '支持英文色名或 0xRRGGBB', [
      FieldDef('colors.bar', '色带颜色库(每行一个)', FieldKind.multiline),
      FieldDef('colors.top_font', '顶部文字颜色库(每行一个)', FieldKind.multiline),
    ]),
    FieldGroup('文案库', '每个版本随机抽取', [
      FieldDef('texts.top', '顶部文案库(每行一条)', FieldKind.multiline),
      FieldDef('texts.scroll', '滚动文案库(每行一条)', FieldKind.multiline),
    ]),
  ]),
  ConfigPage('encode', '编码', '自动编码开启时由服务器按硬件下发,关闭时用本页固化值(ffmpeg 已内置)', [
    FieldGroup('自动编码', '开启后编码参数由服务器按本机硬件下发,本页其余参数只读', [
      FieldDef('encode.auto_encode', '自动编码', FieldKind.bool,
          hint: '开启后由服务器按上报的 CPU/GPU 下发编码方案;关闭则使用本页固化值'),
    ]),
    FieldGroup('编码', 'NVIDIA 硬编或 x264 软编;硬编不可用或失败时自动回退 x264', [
      FieldDef('encode.codec', '视频编码器', FieldKind.dropdown,
          options: ['h264_nvenc', 'h264_mf', 'libx264']),
      FieldDef('encode.preset', '编码档位', FieldKind.text, hint: '如 p6 / slow'),
      FieldDef('encode.bitrate', '码率', FieldKind.text, hint: '如 4000k'),
      FieldDef('encode.maxrate', '峰值码率', FieldKind.text),
      FieldDef('encode.bufsize', '缓冲', FieldKind.text),
      FieldDef('encode.audio_bitrate', '音频码率', FieldKind.text),
      FieldDef('encode.audio_sample_rate', '音频采样率', FieldKind.integer),
      FieldDef('encode.timeout', '单条超时(秒)', FieldKind.integer),
      FieldDef('encode.min_size_mb', '最小产物(MB)', FieldKind.integer),
    ]),
    FieldGroup('GPU 色彩流水线', '把去重的逐像素色彩变换合成单个 OpenCL kernel 在 GPU 上一次算完', [
      FieldDef('encode.gpu_chain', '启用 GPU 色彩流水线', FieldKind.bool,
          hint: '前提:本机探测到可用 OpenCL;探测失败自动回退 CPU 滤镜链'),
    ]),
  ]),
  ConfigPage('concurrency', '并发', '任务调度与 FFmpeg 线程参数(范围 1–64,随任务快照固化)', [
    FieldGroup('自动并发', '开启后由服务器按本机硬件指派并发,本页其余参数只读', [
      FieldDef('concurrency.auto_concurrency', '自动并发', FieldKind.bool,
          hint: '开启后由服务器按上报的 CPU/GPU/内存指派并发;关闭则使用本页固化值'),
    ]),
    FieldGroup('任务调度', '同时运行的任务数与单任务同时生成的版本数', [
      FieldDef('concurrency.task_workers', '任务并发数', FieldKind.integer,
          hint: '1–64;同时运行的任务上限'),
      FieldDef('concurrency.version_workers', '版本并发数', FieldKind.integer,
          hint: '1–64;单个任务同时生成的版本上限'),
    ]),
    FieldGroup('FFmpeg 线程', '每个 FFmpeg 进程的解码、滤镜与编码线程上限', [
      FieldDef('concurrency.ffmpeg_decoder_threads', '解码线程数', FieldKind.integer,
          hint: '1–64;应用于每个输入'),
      FieldDef('concurrency.ffmpeg_filter_threads', '普通滤镜线程数', FieldKind.integer,
          hint: '1–64;对应 -filter_threads'),
      FieldDef('concurrency.ffmpeg_filter_complex_threads', '复杂滤镜线程数',
          FieldKind.integer, hint: '1–64;对应 -filter_complex_threads'),
      FieldDef('concurrency.ffmpeg_encoder_threads', '编码线程数', FieldKind.integer,
          hint: '1–64;应用于输出编码器'),
    ]),
  ]),
];

/// 运行页可配置字段(归运行页顶部,不在配置页里)。
/// 全局默认值:创建任务时快照进任务参数,改它只影响之后新建的任务。
const runFields = [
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
