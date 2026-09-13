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

enum FieldKind { text, integer, decimal, slider, range, chips, dropdown, multiline, path, bool, colorlist, fontfile }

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
  final double? hardMin, hardMax; // 编辑框极限保护(空=用滑杆行程)
  const FieldDef(this.key, this.label, this.kind,
      {this.hint,
      this.options = const [],
      this.sliderMin = 0,
      this.sliderMax = 1,
      this.unit,
      this.rangeMaxKey,
      this.rangeInteger = false,
      this.expandableRange = false,
      this.hardMin,
      this.hardMax});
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

/// 字段联动置灰规则(配置页逐字段求值):
/// 色带关→该侧色带控件置灰;标题两开关全关→标题组样式/文案库置灰;滚动两开关全关→
/// 滚动组样式/文案库置灰;自动厚度开→厚度滑杆置灰;
/// 自动并发开→并发固化值置灰;自动编码开→编码器组置灰。
bool fieldDisabled(Map<String, dynamic> cfg, String key) {
  final topOn = getPath(cfg, 'params.band_top_enable') != false;
  final bottomOn = getPath(cfg, 'params.band_bottom_enable') != false;
  final titleOn = getPath(cfg, 'params.top_title_enable') != false ||
      getPath(cfg, 'params.bottom_title_enable') != false;
  final scrollOn = getPath(cfg, 'params.top_scroll_enable') != false ||
      getPath(cfg, 'params.bottom_scroll_enable') != false;
  const topKeys = {
    'params.bar_top_height_auto', 'params.bar_top_height',
    'params.bar_top_alpha', 'colors.bar_top',
  };
  const bottomKeys = {
    'params.bar_bottom_height_auto', 'params.bar_bottom_height',
    'params.bar_bottom_alpha', 'colors.bar_bottom',
  };
  const titleKeys = {
    'params.top_font_size', 'params.top_font_file',
    'params.top_font_bold', 'params.top_font_stroke', 'colors.top_font',
    'params.top_scroll_speed', 'texts.top',
  };
  const scrollKeys = {
    'params.scroll_font_size', 'params.scroll_font_file',
    'params.scroll_font_bold', 'params.scroll_font_stroke',
    'colors.scroll_font', 'params.scroll_speed', 'texts.scroll',
  };
  if (!topOn && topKeys.contains(key)) return true;
  if (!bottomOn && bottomKeys.contains(key)) return true;
  if (!titleOn && titleKeys.contains(key)) return true;
  if (!scrollOn && scrollKeys.contains(key)) return true;
  if (key == 'params.bar_top_height' &&
      getPath(cfg, 'params.bar_top_height_auto') == true) {
    return true;
  }
  if (key == 'params.bar_bottom_height' &&
      getPath(cfg, 'params.bar_bottom_height_auto') == true) {
    return true;
  }
  if (key.startsWith('concurrency.') &&
      key != 'concurrency.auto_concurrency' &&
      getPath(cfg, 'concurrency.auto_concurrency') == true) {
    return true;
  }
  if (key.startsWith('encode.') &&
      key != 'encode.auto_encode' &&
      getPath(cfg, 'encode.auto_encode') == true) {
    return true;
  }
  return false;
}

/// 与 Go Config 叶字段一一对应(环境项 env.* 为引擎内置默认,不进界面)。
/// 「项目」五字段(project/src_dir/episode_regex/out_dir/out_name)不由配置页编辑:
/// 前四个由任务向导按任务录入;out_name 由引擎按项目名派生(项目名-{task}-{seq:03d}.mp4,{task}=批次号=任务 ID)。
final configPages = <ConfigPage>[
  ConfigPage('concat', '母版', '拼接母带与重叠检测参数(本机可调,随任务快照固化)', [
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
  ConfigPage('clip', '裁剪', '母带裁剪区间与模式(本机可调,随任务快照固化)', [
    FieldGroup('裁剪', '全长 / 窗口 / 乱序重组', [
      FieldDef('clip.mode', '裁剪模式', FieldKind.dropdown,
          options: ['full', 'window', 'shuffle'],
          hint: 'full=全长 / window=窗口 / shuffle=乱序重组'),
      FieldDef('clip.target_min', '窗口模式截取区间', FieldKind.range,
          sliderMin: 0, sliderMax: 900, unit: '秒',
          rangeMaxKey: 'clip.target_max', rangeInteger: true,
          expandableRange: true, hardMax: 86400),
      FieldDef('clip.head_trim_max', '全长模式片头最大裁剪(秒)', FieldKind.decimal),
      FieldDef('clip.shuffle_segments', '乱序重组段数', FieldKind.range,
          sliderMin: 2, sliderMax: 20, hardMax: 100,
          hint: '仅 shuffle 模式生效;段数与总长在截取区间内随机'),
    ]),
  ]),
  ConfigPage('dedup', '去重', '多维深度去重(本机可调,随任务快照固化)', [
    FieldGroup('几何变换', '像素 / 缩放 / 旋转 / 帧率', [
      FieldDef('params.pixel_shift', '像素偏移', FieldKind.range,
          sliderMin: 0, sliderMax: 18, unit: 'px', hardMax: 64),
      FieldDef('params.scale_jitter', '缩放抖动 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.05, hardMax: 0.5),
      FieldDef('params.rotate_max', '旋转幅度 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 2, unit: '°', hardMax: 180),
      FieldDef('params.rotate_prob', '旋转启用概率', FieldKind.slider),
      FieldDef('params.fps_choices', '帧率选项', FieldKind.chips,
          options: ['23.8', '24.5', '25.5', '26.3', '27.5', '28.7', '29.2', '29.8'],
          hint: '每个版本随机抽选(非标准帧率)'),
    ]),
    FieldGroup('色彩微调', '色彩抖动 / 色调 / 色温', [
      FieldDef('params.eq_jitter', '色彩抖动 ±(饱和/对比/亮度/伽马)', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.1, hardMax: 1),
      FieldDef('params.hue_max', '色调幅度 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 5, hardMax: 180),
      FieldDef('params.hue_prob', '色调启用概率', FieldKind.slider),
      FieldDef('params.color_temp_prob', '色温启用概率', FieldKind.slider),
      FieldDef('params.ct_temperature', '色温温度', FieldKind.range,
          sliderMin: 1000, sliderMax: 10000, unit: 'K', hardMax: 40000),
      FieldDef('params.ct_mix', '色温混合', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
    ]),
    FieldGroup('噪点扰动', '三成分时域相关模型(细噪+低频场+热像素)', [
      FieldDef('params.noise_prob', '噪点启用概率', FieldKind.slider),
      FieldDef('params.noise_strength', '噪点强度', FieldKind.range,
          sliderMin: 0, sliderMax: 6, rangeInteger: true, hardMax: 8,
          hint: '掷中启用概率后在区间内取整;上限 0 等价全局关闭噪点'),
      FieldDef('params.noise_temporal_bucket', '细噪时间桶', FieldKind.range,
          sliderMin: 1, sliderMax: 4, rangeInteger: true, hardMax: 8, unit: '帧',
          hint: 'K 帧一桶交叉淡化,K=1=帧间独立;上下限均 0=内置默认 2 帧'),
      FieldDef('params.noise_lowfreq_share', '低频场占比', FieldKind.range,
          sliderMin: 0, sliderMax: 0.3, hardMax: 0.5,
          hint: '大尺度低频噪点在总噪点中的占比;上下限均 0=内置默认 0.13'),
      FieldDef('params.noise_hot_density', '热像素密度', FieldKind.range,
          sliderMin: 0, sliderMax: 0.0005, hardMax: 0.001,
          hint: '每像素每帧出现热像素的概率;上下限均 0=内置默认 2e-4'),
    ]),
    FieldGroup('音频微调', '微变速 · 增益 · CRF', [
      FieldDef('params.atempo_jitter', '音画同步微变速 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.01, hardMax: 0.1,
          hint: '音频变速时画面时间轴同系数缩放,音画保持同步'),
      FieldDef('params.audio_gain', '低/高音增益', FieldKind.range,
          sliderMin: -6, sliderMax: 6, unit: 'dB', hardMin: -30, hardMax: 30),
      FieldDef('params.crf_choices', 'CRF 选项', FieldKind.chips,
          options: ['26', '27', '28', '29', '30'], hint: '数值越小画质越高'),
    ]),
    FieldGroup('曲线与自然饱和度', '三点曲线调色 + 自然饱和度(与色彩抖动叠加)', [
      FieldDef('params.curves_y0', '暗部控制点 y', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('params.curves_mid', '中间调控制点 y', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('params.curves_y1', '亮部控制点 y', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('params.vibrance', '自然饱和度', FieldKind.range,
          sliderMin: -1, sliderMax: 1, hint: '保护肤色的饱和度调整'),
    ]),
    FieldGroup('色彩平衡', '按源色偏自动补偿(抽帧分析平均色)', [
      FieldDef('params.colorbalance_strength', '补偿强度', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
    ]),
    FieldGroup('容器时长改写', '只改声明时长(mvhd/tkhd/mdhd),不动画面与文件内容', [
      FieldDef('params.declared_duration', '随机声明时长', FieldKind.range,
          sliderMin: 0, sliderMax: 25200, unit: '秒', hardMax: 86400,
          hint: '下限拖到 0 = 关闭;开启后每个版本在 [下限,上限] 内独立随机'),
    ]),
  ]),
  ConfigPage('texts', '色带', '色带与文字层独立开关;厚度/透明度/字号按区间每版本随机', [
    FieldGroup('上色带', '顶部色带;与文字层独立,关闭只不绘色带', [
      FieldDef('params.band_top_enable', '启用上色带', FieldKind.bool),
      FieldDef('params.bar_top_height_auto', '自动厚度', FieldKind.bool,
          hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效'),
      FieldDef('params.bar_top_height', '色带厚度', FieldKind.range,
          sliderMin: 8, sliderMax: 60, unit: 'px', hardMin: 8, hardMax: 200,
          rangeInteger: true),
      FieldDef('params.bar_top_alpha', '色带透明度', FieldKind.range,
          sliderMin: 0, sliderMax: 1, hint: '0=不绘色带'),
      FieldDef('colors.bar_top', '色带颜色库', FieldKind.colorlist,
          hint: '点色块编辑,悬停 × 删除'),
    ]),
    FieldGroup('下色带', '底部色带;与文字层独立,关闭只不绘色带', [
      FieldDef('params.band_bottom_enable', '启用下色带', FieldKind.bool),
      FieldDef('params.bar_bottom_height_auto', '自动厚度', FieldKind.bool,
          hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效'),
      FieldDef('params.bar_bottom_height', '色带厚度', FieldKind.range,
          sliderMin: 8, sliderMax: 60, unit: 'px', hardMin: 8, hardMax: 200,
          rangeInteger: true),
      FieldDef('params.bar_bottom_alpha', '色带透明度', FieldKind.range,
          sliderMin: 0, sliderMax: 1, hint: '0=不绘色带'),
      FieldDef('colors.bar_bottom', '色带颜色库', FieldKind.colorlist,
          hint: '点色块编辑,悬停 × 删除'),
    ]),
    FieldGroup('标题', '上/下标题独立开关;样式与文案库两类共享(此组为标题类)', [
      FieldDef('params.top_title_enable', '启用上标题', FieldKind.bool,
          hint: '顶部区域标题在上、滚动在下'),
      FieldDef('params.bottom_title_enable', '启用下标题', FieldKind.bool,
          hint: '底部区域滚动在上、标题在下'),
      FieldDef('params.top_font_size', '标题字号', FieldKind.range,
          sliderMin: 12, sliderMax: 36, hardMin: 1, hardMax: 200,
          rangeInteger: true),
      FieldDef('params.top_font_file', '标题字体', FieldKind.fontfile,
          hint: '引擎 fonts/ 目录下的字体文件;默认跟随全局字体'),
      FieldDef('params.top_font_bold', '标题加粗', FieldKind.bool),
      FieldDef('params.top_font_stroke', '标题描边', FieldKind.range,
          sliderMin: 0, sliderMax: 6, unit: 'px', hardMin: 0, hardMax: 6,
          hint: '按文字亮度自动选黑/白对比色;下限 0=关闭'),
      FieldDef('colors.top_font', '标题颜色库', FieldKind.colorlist,
          hint: '标题文字颜色=本库+当次本侧色带颜色 共 N+1 选 1'),
      FieldDef('params.top_scroll_speed', '标题滚动速度', FieldKind.range,
          sliderMin: 0, sliderMax: 300, unit: 'px/s', hardMin: 0, hardMax: 5000,
          hint: '上限 0=静止(标题固定于左上角)'),
      FieldDef('texts.top', '标题文案库(每行一条)', FieldKind.multiline),
    ]),
    FieldGroup('滚动字幕', '上/下滚动独立开关;样式与文案库两类共享(此组为滚动类)', [
      FieldDef('params.top_scroll_enable', '启用上滚动', FieldKind.bool,
          hint: '顶部区域标题在上、滚动在下'),
      FieldDef('params.bottom_scroll_enable', '启用下滚动', FieldKind.bool,
          hint: '底部区域滚动在上、标题在下'),
      FieldDef('params.scroll_font_size', '滚动字幕字号', FieldKind.range,
          sliderMin: 12, sliderMax: 40, hardMin: 1, hardMax: 200,
          rangeInteger: true),
      FieldDef('params.scroll_font_file', '滚动字幕字体', FieldKind.fontfile,
          hint: '引擎 fonts/ 目录下的字体文件;默认跟随全局字体'),
      FieldDef('params.scroll_font_bold', '滚动字幕加粗', FieldKind.bool),
      FieldDef('params.scroll_font_stroke', '滚动字幕描边', FieldKind.range,
          sliderMin: 0, sliderMax: 6, unit: 'px', hardMin: 0, hardMax: 6,
          hint: '按文字亮度自动选黑/白对比色;下限 0=关闭'),
      FieldDef('colors.scroll_font', '滚动字幕颜色库', FieldKind.colorlist,
          hint: '滚动文字颜色=本库+当次本侧色带颜色 共 N+1 选 1'),
      FieldDef('params.scroll_speed', '滚动速度', FieldKind.range,
          sliderMin: 20, sliderMax: 300, unit: 'px/s', hardMin: 0, hardMax: 5000),
      FieldDef('texts.scroll', '滚动文案库(每行一条)', FieldKind.multiline),
    ]),
  ]),
  ConfigPage('encode', '编码', '编码器与 GPU 色彩流水线(ffmpeg 已内置)', [
    FieldGroup('自动编码', '开启后按本机硬件实时指派编码器/档位/GPU 色彩流水线与超时,编码器组参数只读', [
      FieldDef('encode.auto_encode', '自动编码', FieldKind.bool,
          hint: '开启后按本机实测编码器与 OpenCL 可用性指派;关闭则使用本页固化值'),
    ]),
    FieldGroup('编码器', 'NVIDIA 硬编或 x264 软编;硬编不可用或失败时自动回退 x264', [
      FieldDef('encode.codec', '视频编码器', FieldKind.dropdown,
          options: ['h264_nvenc', 'h264_mf', 'libx264']),
      FieldDef('encode.preset', '编码档位', FieldKind.text, hint: '如 p6 / slow'),
      FieldDef('encode.timeout', '单条超时(秒)', FieldKind.integer,
          hint: '自动并发/自动编码开启时按版本并发数自动放大'),
    ]),
    FieldGroup('GPU 色彩流水线', '把去重的逐像素色彩变换合成单个 OpenCL kernel 在 GPU 上一次算完', [
      FieldDef('encode.gpu_chain', '启用 GPU 色彩流水线', FieldKind.bool,
          hint: '前提:本机探测到可用 OpenCL;探测失败自动回退 CPU 滤镜链'),
    ]),
  ]),
  ConfigPage('spec', '规格', '产出码率与体积要求', [
    FieldGroup('产出规格', '码率与体积要求', [
      FieldDef('spec.bitrate', '码率', FieldKind.text, hint: '如 4000k'),
      FieldDef('spec.maxrate', '峰值码率', FieldKind.text),
      FieldDef('spec.bufsize', '缓冲', FieldKind.text),
      FieldDef('spec.audio_bitrate', '音频码率', FieldKind.text),
      FieldDef('spec.audio_sample_rate', '音频采样率', FieldKind.integer),
      FieldDef('spec.min_size_mb', '最小产物(MB)', FieldKind.integer),
    ]),
  ]),
  ConfigPage('concurrency', '并发', '任务调度与 FFmpeg 线程参数(范围 1–64,随任务快照固化)', [
    FieldGroup('自动并发', '开启后按本机硬件实时指派并发,本页其余参数只读', [
      FieldDef('concurrency.auto_concurrency', '自动并发', FieldKind.bool,
          hint: '开启后按本机 CPU/GPU/内存实时指派并发;关闭则使用本页固化值'),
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
      FieldDef('concurrency.ffmpeg_filter_complex_threads', '复杂滤镜线程数', FieldKind.integer,
          hint: '1–64;对应 -filter_complex_threads'),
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

/// 版本管理页只展示配置参数的白名单:配置页字段顶层键 + 运行页全局字段。
final Set<String> configTopKeys = {
  for (final p in configPages)
    for (final g in p.groups)
      for (final f in g.fields) f.key.split('.').first,
  for (final f in runFields) f.key,
};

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

/// 配置历史索引条目(引擎 sqlite config_history;侧边栏「版本管理」列表用)。
class ConfigHistEntry {
  final int version;
  final int savedAt;
  ConfigHistEntry({required this.version, required this.savedAt});

  factory ConfigHistEntry.fromJson(Map<String, dynamic> j) => ConfigHistEntry(
        version: (j['version'] as num).toInt(),
        savedAt: (j['saved_at'] as num).toInt(),
      );
}
