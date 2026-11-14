import 'dart:convert';

import 'highlight_models.dart';

export 'highlight_models.dart';
export 'highlight_export_models.dart';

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

enum FieldKind { text, integer, decimal, slider, range, chips, dropdown, multiline, colorlist, fontfile, path, videofile, bool }

class FieldDef {
  final String key; // json 路径
  final String label;
  final FieldKind kind;
  final String? hint;
  final List<String> options; // chips / dropdown
  final Map<String, String> optionLabels; // dropdown 选项显示名(空=显示原值)
  final double sliderMin, sliderMax; // slider 用
  final String? unit;
  final bool rangeInteger; // 双向滑条取整回写
  final bool expandableRange; // 上限可随输入扩展超出 sliderMax
  final double? hardMin, hardMax; // 编辑框极限保护(空=用滑杆行程)
  const FieldDef(this.key, this.label, this.kind,
      {this.hint,
      this.options = const [],
      this.optionLabels = const {},
      this.sliderMin = 0,
      this.sliderMax = 1,
      this.unit,
      this.rangeInteger = false,
      this.expandableRange = false,
      this.hardMin,
      this.hardMax});
}

class FieldGroup {
  final String title;
  final String caption;
  final List<FieldDef> fields;
  // serverManaged=true:该组字段由服务器按任务下发,页内以只读徽章展示,不渲染编辑控件
  final bool serverManaged;
  /// 导航簇名:相邻同簇分组共用一个簇头,留空则不归簇。
  final String section;
  const FieldGroup(this.title, this.caption, this.fields,
      {this.serverManaged = false, this.section = ''});
}

class ConfigPage {
  final String navId;
  final String title;
  final String subtitle;
  final List<FieldGroup> groups;
  // serverManaged=true:该最终 Schema 配置页由授权码服务端按任务下发,
  // 用户版展示只读说明(不落盘、不可编辑)。
  final bool serverManaged;
  const ConfigPage(this.navId, this.title, this.subtitle, this.groups,
      {this.serverManaged = false});
}

/// 字段联动置灰规则(配置页逐字段求值):
/// 色带关→该侧色带控件置灰;标题两开关全关→标题组样式/文案库置灰;滚动两开关全关→
/// 滚动组样式/文案库置灰;自动厚度开→厚度滑杆置灰;
/// 自动并发开→并发固化值置灰;自动编码开→编码器组置灰(后两条用户版无对应页,保留同构)。
bool fieldDisabled(Map<String, dynamic> cfg, String key) {
  if (key == 'clip.cropping.window_duration_sec') {
    return getPath(cfg, 'clip.cropping.mode') == 'full';
  }
  if (key == 'clip.bookends.intro_path') {
    return getPath(cfg, 'clip.bookends.intro_enabled') != true;
  }
  if (key == 'clip.bookends.outro_path') {
    return getPath(cfg, 'clip.bookends.outro_enabled') != true;
  }
  if (key.startsWith('overlay.template_fusion.') &&
      key != 'overlay.template_fusion.enabled') {
    return getPath(cfg, 'overlay.template_fusion.enabled') != true;
  }

  final topOn = getPath(cfg, 'overlay.top_band.enabled') != false;
  final bottomOn = getPath(cfg, 'overlay.bottom_band.enabled') != false;
  final titleOn = getPath(cfg, 'overlay.title.top_enabled') != false ||
      getPath(cfg, 'overlay.title.bottom_enabled') != false;
  final scrollOn = getPath(cfg, 'overlay.scrolling_text.top_enabled') != false ||
      getPath(cfg, 'overlay.scrolling_text.bottom_enabled') != false;
  const topKeys = {
    'overlay.top_band.automatic_height', 'overlay.top_band.height_px',
    'overlay.top_band.opacity', 'overlay.top_band.colors',
  };
  const bottomKeys = {
    'overlay.bottom_band.automatic_height', 'overlay.bottom_band.height_px',
    'overlay.bottom_band.opacity', 'overlay.bottom_band.colors',
  };
  const titleKeys = {
    'overlay.title.font_size_px', 'overlay.title.font_file',
    'overlay.title.font_bold', 'overlay.title.font_stroke_px', 'overlay.title.font_colors',
    'overlay.title.scroll_speed_px_per_sec', 'overlay.title.texts',
  };
  const scrollKeys = {
    'overlay.scrolling_text.font_size_px', 'overlay.scrolling_text.font_file',
    'overlay.scrolling_text.font_bold', 'overlay.scrolling_text.font_stroke_px',
    'overlay.scrolling_text.font_colors', 'overlay.scrolling_text.speed_px_per_sec', 'overlay.scrolling_text.texts',
  };
  if (!topOn && topKeys.contains(key)) return true;
  if (!bottomOn && bottomKeys.contains(key)) return true;
  if (!titleOn && titleKeys.contains(key)) return true;
  if (!scrollOn && scrollKeys.contains(key)) return true;
  if (key == 'overlay.top_band.height_px' &&
      getPath(cfg, 'overlay.top_band.automatic_height') == true) {
    return true;
  }
  if (key == 'overlay.bottom_band.height_px' &&
      getPath(cfg, 'overlay.bottom_band.automatic_height') == true) {
    return true;
  }
  const badFrameKeys = {
    'clip.black_min_dur', 'clip.black_pix_th',
    'clip.freeze_min_dur', 'clip.seg_black_budget',
  };
  if (badFrameKeys.contains(key) && getPath(cfg, 'clip.avoid_bad_frames') != true) {
    return true;
  }
  if (key.startsWith('concurrency.') &&
      key != 'concurrency.automatic_concurrency.enabled' &&
      getPath(cfg, 'concurrency.automatic_concurrency.enabled') == true) {
    return true;
  }
  if (key.startsWith('encoding.') &&
      key != 'encoding.automatic_encoding.enabled' &&
      getPath(cfg, 'encoding.automatic_encoding.enabled') == true) {
    return true;
  }
  return false;
}

/// 与 Go Config 叶字段一一对应(环境项 env.* 为引擎内置默认,不进界面)。
/// 「项目」五字段(project/src_dir/episode_regex/out_dir/out_name)不由配置页编辑:
/// 前四个由任务向导按任务录入;out_name 由引擎按项目名派生(项目名-{task}-{seq:03d}.mp4,{task}=批次号=任务 ID)。
/// 界面开启(UI 左侧栏可见)的配置页集合。
/// 语义:开启的页 = 本地管理该节配置,执行批次任务时本地值覆盖服务端下发的同名字段
/// (合并见后端 config.MergeCore / LocalOverrideSections,两边须保持一致);
/// 关闭的页 = 服务端托管,本地不存不编,侧栏不可见。远端服务器始终保留全配置。
/// 当前开放裁剪模式、截取区间、首尾拼接、「蒙版」与「高光」配置;
/// 均本地配置优先于服务器下发,其余 params/clip 字段仍由服务器托管。
/// 高光页(highlight)走剪辑页同款本地覆盖机制:可编辑子集(质量门槛/候选窗口/
/// 成片时长/评分开关)落 config.json 本地投影(highlight.analysis/export),
/// 执行时本地值恒胜服务器下发(见后端 config.MergeCore / ApplyHighlightLocalOverride);
/// 本机 Whisper 路径同属 config.json(highlight.local),与调参项共用同一覆盖层,
/// 不再经独立 highlight-config API 写入(该档案只保留凭据指针与历史身份)。
const kEnabledConfigNavIds = <String>{'clip', 'overlay', 'highlight'};

final configPages = <ConfigPage>[
  ConfigPage('master', '前段', '核心参数由服务器按任务下发(只读)', [
    FieldGroup('拼接', '按序拼接为目标长度的母带', [
      FieldDef('master.assembly.target_duration_sec', '拼接目标长度(秒)', FieldKind.decimal,
          hint: '≤0 拼全剧'),
      FieldDef('master.assembly.minimum_overlap_sec', '最小重叠(秒)', FieldKind.decimal),
    ]),
    FieldGroup('重叠检测', '抽帧 aHash + 后缀=前缀对齐', [
      FieldDef('master.overlap_detection.window_sec', '检测窗口(秒)', FieldKind.integer),
      FieldDef('master.overlap_detection.sample_fps', '采样帧率', FieldKind.integer),
      FieldDef('master.overlap_detection.hash_size', '哈希图尺寸', FieldKind.integer),
      FieldDef('master.overlap_detection.max_hamming_distance', '汉明距离阈值', FieldKind.integer),
    ]),
  ], serverManaged: true),
  ConfigPage('clip', '剪辑', '取段(裁剪模式/截取时长)与拼接(片头片尾),保存后新建任务生效', [
    FieldGroup('裁剪', '完整视频 / 连续窗口 / 随机分段', [
      FieldDef('clip.cropping.mode', '裁剪模式', FieldKind.dropdown,
          options: ['full', 'window', 'shuffle'],
          optionLabels: {
            'full': '完整视频（不裁剪）',
            'window': '连续窗口',
            'shuffle': '随机分段',
          },
          hint: '完整视频保留全部时间轴；连续窗口截取一段；随机分段选取多段后拼接'),
      FieldDef('clip.cropping.window_duration_sec', '截取时长区间', FieldKind.range,
          hint: '连续窗口和随机分段使用此区间；完整视频不受此项限制',
          sliderMin: 0, sliderMax: 900, unit: '秒', rangeInteger: true,
          expandableRange: true, hardMax: 86400),
    ], section: '取段'),
    FieldGroup('片头片尾拼接', '片头、片尾可独立启用或同时启用，保留所选视频的音频', [
      FieldDef('clip.bookends.intro_enabled', '拼接片头', FieldKind.bool),
      FieldDef('clip.bookends.intro_path', '片头视频', FieldKind.videofile,
          hint: '选择本地视频，拼接到正文之前'),
      FieldDef('clip.bookends.outro_enabled', '拼接片尾', FieldKind.bool),
      FieldDef('clip.bookends.outro_path', '片尾视频', FieldKind.videofile,
          hint: '选择本地视频，拼接到正文之后'),
    ], section: '拼接'),
  ]),
  ConfigPage('highlight', '高光', '管理版高光配置的可编辑子集,本地覆盖服务器下发(仅对新建高光任务生效)', [
    FieldGroup('本地 Whisper 转写', '转写在本机执行;CLI 与模型同时填写或同时留空,路径不进入云端请求', [
      FieldDef('highlight.local.whisper_cli_path', 'Whisper CLI 路径', FieldKind.text,
          hint: '批处理转写后端;与模型路径同时填写或同时留空'),
      FieldDef('highlight.local.whisper_stream_cli_path', '流式 Whisper CLI 路径', FieldKind.text,
          hint: '流式转写后端;填写后须同时给出模型路径'),
      FieldDef('highlight.local.whisper_model_path', 'Whisper 模型路径', FieldKind.text,
          hint: '须搭配批处理或流式 Whisper CLI'),
      FieldDef('highlight.local.vad_model_path', 'VAD 模型路径（可选）', FieldKind.text,
          hint: '配置 VAD 前须同时填写 Whisper CLI 与模型路径'),
    ]),
    FieldGroup('高光质量门槛', '评分门槛与每集选取数量;本地非空值恒胜服务器下发', [
      FieldDef('highlight.analysis.min_highlight_score', '高光质量门槛', FieldKind.decimal,
          hint: '0～1,越高越严格;留空沿用服务器'),
      FieldDef('highlight.analysis.min_completeness_score', '完整度门槛', FieldKind.decimal,
          hint: '0～1;留空沿用服务器'),
      FieldDef('highlight.analysis.min_highlights_per_episode', '每集最少高光数', FieldKind.integer,
          hint: '每集保底产出数;留空沿用服务器'),
      FieldDef('highlight.analysis.max_highlights_per_episode', '每集最多高光数', FieldKind.integer,
          hint: '每集上限;留空沿用服务器'),
    ]),
    FieldGroup('候选窗口', '候选片段时长 sizing;本地非空值恒胜服务器下发', [
      FieldDef('highlight.analysis.candidate_min_sec', '候选最短秒数', FieldKind.decimal,
          hint: '留空沿用服务器'),
      FieldDef('highlight.analysis.candidate_target_sec', '候选目标秒数', FieldKind.decimal,
          hint: '留空沿用服务器'),
      FieldDef('highlight.analysis.candidate_max_sec', '候选最长秒数', FieldKind.decimal,
          hint: '留空沿用服务器'),
    ]),
    FieldGroup('成片时长', '最终高光成片时长上下限(整数秒),本地覆盖服务器下发策略', [
      FieldDef('highlight.export.export_duration_seconds', '成片时长区间', FieldKind.range,
          sliderMin: 3, sliderMax: 60, unit: '秒', rangeInteger: true,
          hardMin: 3, hardMax: 60,
          hint: '3 ≤ 下限 ≤ 上限 ≤ 60;按内容自动选长,每条仅取单集连续区间'),
    ]),
    FieldGroup('评分选择', '管理版可下发;本地开启恒胜,本地关闭不撤销管理版已开启', [
      FieldDef('highlight.analysis.scoring_selection_disabled', '跳过评分(全部候选出片)', FieldKind.bool,
          hint: '开启后跳过评分,所有候选窗口直接直裁出片,忽略目标数与每集上限;管理版已开启时本地关闭不生效'),
    ]),
  ]),
  ConfigPage('overlay', '蒙版', '本地配置优先;色带与文字层独立开关,厚度/透明度/字号按区间每版本随机', [
    FieldGroup('模板融合', '仅处理正文；每版随机选一个模板，轮换一遍后重新洗牌，多模板时避免相邻重复', [
      FieldDef('overlay.template_fusion.enabled', '启用模板融合', FieldKind.bool),
      FieldDef('overlay.template_fusion.mode', '模式选择', FieldKind.dropdown,
          options: ['mode1', 'mode2'],
          optionLabels: {'mode1': '模式一', 'mode2': '模式二'},
          hint: '模式一：纯净无噪点；模式二：带中间噪点。模板已内置'),
      FieldDef('overlay.template_fusion.skip_seconds', '前 N 秒不处理', FieldKind.decimal,
          hint: '从正文第 N 秒开始播放模板，播放完毕后循环至正文结束；0=立即开始'),
      FieldDef('overlay.template_fusion.opacity', '模板透明度', FieldKind.slider,
          sliderMin: 0.01, sliderMax: 1, hardMin: 0.01, hardMax: 1,
          hint: '0.5=50%；1=100%，保持模板原有透明效果'),
    ]),
    FieldGroup('上色带', '顶部色带;与文字层独立,关闭只不绘色带', [
      FieldDef('overlay.top_band.enabled', '启用上色带', FieldKind.bool),
      FieldDef('overlay.top_band.automatic_height', '自动厚度', FieldKind.bool,
          hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效'),
      FieldDef('overlay.top_band.height_px', '色带厚度', FieldKind.range,
          sliderMin: 8, sliderMax: 60, unit: 'px', hardMin: 8, hardMax: 200,
          rangeInteger: true),
      FieldDef('overlay.top_band.opacity', '色带透明度', FieldKind.range,
          sliderMin: 0, sliderMax: 1, hint: '0=不绘色带'),
      FieldDef('overlay.top_band.colors', '色带颜色库', FieldKind.colorlist,
          hint: '点色块编辑,悬停 × 删除'),
    ]),
    FieldGroup('下色带', '底部色带;与文字层独立,关闭只不绘色带', [
      FieldDef('overlay.bottom_band.enabled', '启用下色带', FieldKind.bool),
      FieldDef('overlay.bottom_band.automatic_height', '自动厚度', FieldKind.bool,
          hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效'),
      FieldDef('overlay.bottom_band.height_px', '色带厚度', FieldKind.range,
          sliderMin: 8, sliderMax: 60, unit: 'px', hardMin: 8, hardMax: 200,
          rangeInteger: true),
      FieldDef('overlay.bottom_band.opacity', '色带透明度', FieldKind.range,
          sliderMin: 0, sliderMax: 1, hint: '0=不绘色带'),
      FieldDef('overlay.bottom_band.colors', '色带颜色库', FieldKind.colorlist,
          hint: '点色块编辑,悬停 × 删除'),
    ]),
    FieldGroup('标题', '上/下标题独立开关;样式与文案库两类共享(此组为标题类)', [
      FieldDef('overlay.title.top_enabled', '启用上标题', FieldKind.bool,
          hint: '顶部区域标题在上、滚动在下'),
      FieldDef('overlay.title.bottom_enabled', '启用下标题', FieldKind.bool,
          hint: '底部区域滚动在上、标题在下'),
      FieldDef('overlay.title.font_size_px', '标题字号', FieldKind.range,
          sliderMin: 12, sliderMax: 36, hardMin: 1, hardMax: 200,
          rangeInteger: true),
      FieldDef('overlay.title.font_file', '标题字体', FieldKind.fontfile,
          hint: '引擎 fonts/ 目录下的字体文件;默认跟随全局字体'),
      FieldDef('overlay.title.font_bold', '标题加粗', FieldKind.bool),
      FieldDef('overlay.title.font_stroke_px', '标题描边', FieldKind.range,
          sliderMin: 0, sliderMax: 6, unit: 'px', hardMin: 0, hardMax: 6,
          hint: '按文字亮度自动选黑/白对比色;下限 0=关闭'),
      FieldDef('overlay.title.font_colors', '标题颜色库', FieldKind.colorlist,
          hint: '标题文字颜色=本库+当次本侧色带颜色 共 N+1 选 1'),
      FieldDef('overlay.title.scroll_speed_px_per_sec', '标题滚动速度', FieldKind.range,
          sliderMin: 0, sliderMax: 300, unit: 'px/s', hardMin: 0, hardMax: 5000,
          hint: '上限 0=静止(标题固定于左上角)'),
      FieldDef('overlay.title.texts', '标题文案库(每行一条)', FieldKind.multiline),
    ]),
    FieldGroup('滚动字幕', '上/下滚动独立开关;样式与文案库两类共享(此组为滚动类)', [
      FieldDef('overlay.scrolling_text.top_enabled', '启用上滚动', FieldKind.bool,
          hint: '顶部区域标题在上、滚动在下'),
      FieldDef('overlay.scrolling_text.bottom_enabled', '启用下滚动', FieldKind.bool,
          hint: '底部区域滚动在上、标题在下'),
      FieldDef('overlay.scrolling_text.font_size_px', '滚动字幕字号', FieldKind.range,
          sliderMin: 12, sliderMax: 40, hardMin: 1, hardMax: 200,
          rangeInteger: true),
      FieldDef('overlay.scrolling_text.font_file', '滚动字幕字体', FieldKind.fontfile,
          hint: '引擎 fonts/ 目录下的字体文件;默认跟随全局字体'),
      FieldDef('overlay.scrolling_text.font_bold', '滚动字幕加粗', FieldKind.bool),
      FieldDef('overlay.scrolling_text.font_stroke_px', '滚动字幕描边', FieldKind.range,
          sliderMin: 0, sliderMax: 6, unit: 'px', hardMin: 0, hardMax: 6,
          hint: '按文字亮度自动选黑/白对比色;下限 0=关闭'),
      FieldDef('overlay.scrolling_text.font_colors', '滚动字幕颜色库', FieldKind.colorlist,
          hint: '滚动文字颜色=本库+当次本侧色带颜色 共 N+1 选 1'),
      FieldDef('overlay.scrolling_text.speed_px_per_sec', '滚动速度', FieldKind.range,
          sliderMin: 20, sliderMax: 300, unit: 'px/s', hardMin: 0, hardMax: 5000),
      FieldDef('overlay.scrolling_text.texts', '滚动文案库(每行一条)', FieldKind.multiline),
    ]),
  ]),
  ConfigPage('encoding', '编码', '编码器参数(ffmpeg 已内置)', [
    FieldGroup('编码', 'NVIDIA 硬编或 x264 软编;硬编不可用或失败时自动回退 x264', [
      FieldDef('encoding.encoder.codec', '视频编码器', FieldKind.dropdown,
          options: ['h264_nvenc', 'h264_mf', 'libx264']),
      FieldDef('encoding.encoder.preset', '编码档位', FieldKind.text, hint: '如 p6 / slow'),
      FieldDef('encoding.encoder.timeout_sec', '单条超时(秒)', FieldKind.integer,
          hint: '自动并发/自动编码开启时按版本并发数自动放大'),
    ]),
  ]),
  ConfigPage('spec', '规格', '产出码率与体积要求', [
    FieldGroup('产出规格', '码率与体积要求', [
      FieldDef('spec.output_spec.video_target_bitrate', '码率', FieldKind.text, hint: '如 4000k'),
      FieldDef('spec.output_spec.video_max_bitrate', '峰值码率', FieldKind.text),
      FieldDef('spec.output_spec.video_buffer_size', '缓冲', FieldKind.text),
      FieldDef('spec.output_spec.audio_bitrate', '音频码率', FieldKind.text),
      FieldDef('spec.output_spec.audio_sample_rate_hz', '音频采样率', FieldKind.integer),
      FieldDef('spec.output_spec.minimum_file_size_mb', '最小产物(MB)', FieldKind.integer),
    ]),
  ]),
];

/// 任务全局字段(归任务页顶部,不在配置页里)。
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
  final int paramVersion; // 创建时最新配置历史版本(0=无历史;小于当前版本=快照已旧)
  final String taskMode; // standard|highlight;旧记录缺省 standard
  final int? plannedTotal; // 高光目录实际计划数;null=沿用 target,0=合法零产出
  final HighlightTaskSnapshot? highlightExecution; // null=普通任务
  const TaskInfo(this.id, this.name, this.srcDir, this.episodeRegex,
      this.episodeFiles, this.outDir, this.outName, this.status,
      this.target, this.done, this.failed,
      this.createdAt, this.startedAt, this.finishedAt, this.workdir,
      [this.workers = 0, this.masterFile = '', this.paramVersion = 0,
      this.taskMode = 'standard', this.plannedTotal, this.highlightExecution]);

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
        (j['param_version'] as num?)?.toInt() ?? 0,
        (j['task_mode'] as String?) == 'highlight' ? 'highlight' : 'standard',
        (j['planned_total'] as num?)?.toInt(),
        (j['task_mode'] as String?) == 'highlight'
            ? HighlightTaskSnapshot.fromParams(j['params_json'])
            : null,
      );

  /// 并行任务数在 params_json(JSON 字符串)快照里,容错解析。
  static int _parseWorkers(Object? v) {
    if (v is String && v.isNotEmpty) {
      try {
        final d = jsonDecode(v);
        if (d is Map) {
          final cfg = d.cast<String, dynamic>();
          return (getPath(cfg, 'concurrency.task_scheduling.worker_count') as num?)
                  ?.toInt() ??
              0;
        }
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

  bool get highlight => taskMode == 'highlight';
  String get taskModeLabel => highlight ? '高光切片' : '普通切片';
  int get displayTotal => plannedTotal ?? target;

  double get progress => displayTotal > 0
      ? (done / displayTotal).clamp(0.0, 1.0)
      : 0;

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
  final String stageId;
  final double? overallPct;
  EngineEvent(this.type, this.level, this.taskId, this.pct, this.msg, this.ts,
      {this.stageId = '', this.overallPct});

  factory EngineEvent.fromJson(Map<String, dynamic> j) => EngineEvent(
        j['type'] as String? ?? 'log',
        j['level'] as String? ?? '',
        (j['taskId'] as num?)?.toInt() ?? 0,
        (j['pct'] as num?)?.toDouble() ?? 0,
        j['msg'] as String? ?? '',
        j['ts'] as String? ?? '',
        stageId: j['stageId'] as String? ?? '',
        overallPct: (j['overallPct'] as num?)?.toDouble(),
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

/// 用户版「本地版本管理」只覆盖界面上可见(本地管理)的配置域。
/// 与 [kEnabledConfigNavIds] 保持一致:秘方域(master/dedup/encoding/spec/concurrency)
/// 由服务器按任务下发到内存、绝不落盘,不进本地版本;legacy 顶层键一律拒绝。
const visibleConfigTopKeys = <String>{'clip', 'overlay', 'highlight'};

/// 校验一份「本地版本」JSON(拷贝配置 / 粘贴新建 / 回滚投影)是否只含可见配置域。
/// 返回 null=合法;否则返回中文错误串。规则:
///   - 顶层键必须全部落在 [visibleConfigTopKeys] 内(拒绝秘方域与 legacy 键);
///   - 至少含一个可见域;
///   - 每个可见域必须是 object。
String? validateVisibleConfig(Map<String, dynamic> value) {
  final unknown =
      value.keys.where((k) => !visibleConfigTopKeys.contains(k)).toList();
  if (unknown.isNotEmpty) {
    return '本地版本只管理界面配置项(${visibleConfigTopKeys.join('/')}),'
        '含非可见键:${unknown.join(', ')}';
  }
  if (value.isEmpty) return '配置为空,至少需含一个界面配置项';
  final invalid = value.keys.where((k) => value[k] is! Map).toList();
  if (invalid.isNotEmpty) return '配置域必须是 object:${invalid.join(', ')}';
  return null;
}
