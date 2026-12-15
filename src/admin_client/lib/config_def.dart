// 与 Go 侧 config.json 完全一致的字典模型 + 声明式字段定义。
// 不做强类型镜像,保证与 internal/config 格式零偏差(round-trip 无损)。
// 本文件为 dev_client/lib/models.dart 配置定义段的独立副本
// (config-zone-dual-view T1):管理端配置区表单页与内部版共用同一字段表语义。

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
  final key = parts.last;
  final current = node[key];
  if (current is Map && value is Map) {
    for (final entry in value.entries) {
      current[entry.key] = entry.value;
    }
  } else {
    node[key] = value;
  }
}

/// 数值解析容错:int/double/string 互通。
double? asDouble(Object? v) {
  if (v is num) return v.toDouble();
  if (v is String) return double.tryParse(v);
  return null;
}

enum FieldKind {
  text,
  integer,
  decimal,
  slider,
  range,
  chips,
  dropdown,
  multiline,
  colorlist,
  path,
  bool,
}

class FieldDef {
  final String key; // json 路径
  final String label;
  final FieldKind kind;
  final String? hint;
  final List<String> options; // chips / dropdown
  final Map<String, String> optionLabels; // dropdown 选项显示名(空=显示原值)
  final double sliderMin, sliderMax; // slider 用
  final String? unit;
  final String? caption; // 标题行旁灰字简释
  final bool rangeInteger;
  final bool expandableRange;
  final double? hardMin, hardMax; // 编辑框极限保护(空=用滑杆行程)
  const FieldDef(
    this.key,
    this.label,
    this.kind, {
    this.hint,
    this.options = const [],
    this.optionLabels = const {},
    this.sliderMin = 0,
    this.sliderMax = 1,
    this.unit,
    this.caption,
    this.rangeInteger = false,
    this.expandableRange = false,
    this.hardMin,
    this.hardMax,
  });
}

class FieldGroup {
  final String title;
  final String caption;
  final List<FieldDef> fields;

  /// 导航簇名:相邻同簇分组共用一个簇头,留空则不归簇。
  final String section;
  const FieldGroup(this.title, this.caption, this.fields, {this.section = ''});
}

/// 预植字体(随安装包进引擎 fonts/ 目录)。与 assets/fonts/manifest.json 的 file
/// 列表逐字一致;增删字体须两侧同步,并重跑 installer/fetch_fonts.ps1 与发版。
const bundledFontFiles = <String>[
  'SourceHanSansCN-Regular.otf',
  'SourceHanSansCN-Bold.otf',
  'SourceHanSerifCN-Regular.ttf',
  '站酷高端黑.ttf',
  '站酷酷黑体.ttf',
  '站酷快乐体.ttf',
  '站酷文艺体.ttf',
  '庞门正道标题体.ttf',
  '庞门正道粗书体.ttf',
  '优设标题黑.ttf',
  '演示悠然小楷.ttf',
  '钟齐志莽行书.ttf',
  'Alibaba-PuHuiTi-Regular.ttf',
  'Alibaba-PuHuiTi-Bold.ttf',
  'OPPOSans-R.ttf',
  'OPPOSans-B.ttf',
  '杨任东竹石体-Regular.ttf',
  '江西拙楷.ttf',
  '演示春风楷.ttf',
  '手书体.ttf',
];

/// 字体下拉选项值 → 显示名;'' 是「留空用内置默认字体」。
const bundledFontLabels = {
  '': '默认(内置字体)',
  'SourceHanSansCN-Regular.otf': '思源黑体 Regular',
  'SourceHanSansCN-Bold.otf': '思源黑体 Bold',
  'SourceHanSerifCN-Regular.ttf': '思源宋体 Regular',
  '站酷高端黑.ttf': '站酷高端黑',
  '站酷酷黑体.ttf': '站酷酷黑体',
  '站酷快乐体.ttf': '站酷快乐体',
  '站酷文艺体.ttf': '站酷文艺体',
  '庞门正道标题体.ttf': '庞门正道标题体',
  '庞门正道粗书体.ttf': '庞门正道粗书体',
  '优设标题黑.ttf': '优设标题黑',
  '演示悠然小楷.ttf': '演示悠然小楷',
  '钟齐志莽行书.ttf': '钟齐志莽行书',
  'Alibaba-PuHuiTi-Regular.ttf': '阿里巴巴普惠体 Regular',
  'Alibaba-PuHuiTi-Bold.ttf': '阿里巴巴普惠体 Bold',
  'OPPOSans-R.ttf': 'OPPO Sans Regular',
  'OPPOSans-B.ttf': 'OPPO Sans Bold',
  '杨任东竹石体-Regular.ttf': '杨任东竹石体',
  '江西拙楷.ttf': '江西拙楷',
  '演示春风楷.ttf': '演示春风楷',
  '手书体.ttf': '手书体',
};

class ConfigPage {
  final String navId;
  final String title;
  final String subtitle;
  final List<FieldGroup> groups;
  const ConfigPage(this.navId, this.title, this.subtitle, this.groups);
}

/// 规范 subtitle 默认域。路径和值必须与 billing params_defaults.json 及
/// user/dev Go DefaultSubtitle 完全一致；静态契约测试负责阻止三端漂移。
const subtitleDefaults = <String, dynamic>{
  'processing': <String, dynamic>{'mode': 'off'},
  'detection': <String, dynamic>{
    'inpaint_mode': 'sttn-auto',
    'ocr_model': 'PP_OCRv5_SERVER',
    'band_start': 0.58,
    'scene_threshold': 0.35,
    'close_gap': 24,
    'edge_pad': 2,
    'motion': true,
    'alpha': true,
    'grain': true,
  },
  'text': <String, dynamic>{
    'conversion': 'none',
    'rewrite': false,
  },
  'style': <String, dynamic>{
    'override_font': false,
    'font_file': 'SourceHanSansCN-Regular.otf',
    'auto_fit_font_size': true,
    'font_size': 0,
    'max_lines': 2,
    'bottom_margin': 48,
    'outline': 2,
    'shadow': 1,
  },
  'output': <String, dynamic>{
    'write_srt': true,
    'write_ass': true,
    'burn_in': true,
    'verify': true,
    'crf': 17,
  },
};

/// 首版 remaster 必须同时交付 SRT、ASS 和烧录成片。
String? validateSubtitleOutputCombination(Map<String, dynamic> cfg) {
  final subtitle = cfg['subtitle'];
  if (subtitle is! Map) return null;
  final processing = subtitle['processing'];
  if (processing != null && processing is! Map) {
    return '配置域必须是 object:subtitle.processing';
  }
  if (processing is! Map || processing['mode'] != 'remaster') return null;
  final output = subtitle['output'];
  if (output is! Map) return null;
  const requiredOutputs = ['write_srt', 'write_ass', 'burn_in'];
  for (final key in requiredOutputs) {
    if (output[key] == false) {
      return 'subtitle.processing.mode=remaster 时 subtitle.output.$key 必须开启';
    }
  }
  return null;
}

bool subtitleAutoFitEffective(Map<String, dynamic> cfg) {
  final explicit = getPath(cfg, 'subtitle.style.auto_fit_font_size');
  if (explicit != null) return explicit == true;
  final size = getPath(cfg, 'subtitle.style.font_size');
  return size is! num || size <= 0;
}

/// 字段联动置灰规则(配置页逐字段求值):
/// 色带关→该侧色带控件置灰;标题两开关全关→标题组样式/文案库置灰;滚动两开关全关→
/// 滚动组样式/文案库置灰;自动厚度开→厚度滑杆置灰;
/// 自动并发开→并发固化值置灰;自动编码开→编码器组置灰。
bool fieldDisabled(Map<String, dynamic> cfg, String key) {
  if (key.startsWith('subtitle.')) {
    if (key == 'subtitle.processing.mode') return false;
    final mode = getPath(cfg, 'subtitle.processing.mode') ?? 'off';
    if (key.startsWith('subtitle.detection.')) return mode == 'off';
    if (key.startsWith('subtitle.text.') ||
        key.startsWith('subtitle.style.')) {
      if (mode != 'remaster') return true;
      if (key == 'subtitle.style.font_file') {
        return getPath(cfg, 'subtitle.style.override_font') != true;
      }
      if (key == 'subtitle.style.font_size') {
        return subtitleAutoFitEffective(cfg);
      }
      return false;
    }
    if (key == 'subtitle.output.verify' || key == 'subtitle.output.crf') {
      return mode == 'off';
    }
    if (key.startsWith('subtitle.output.')) return mode != 'remaster';
  }
  if (key.startsWith('overlay.template_fusion.') &&
      key != 'overlay.template_fusion.enabled') {
    return getPath(cfg, 'overlay.template_fusion.enabled') != true;
  }
  if (key == 'master.bookends.intro_path') {
    return getPath(cfg, 'master.bookends.intro_enabled') != true;
  }
  if (key == 'master.bookends.outro_path') {
    return getPath(cfg, 'master.bookends.outro_enabled') != true;
  }
  if (key == 'master.cropping.micro_segment_count') {
    return getPath(cfg, 'master.cropping.mode') != 'window';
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
  if (key == 'dedup.soft_glow.sigma' &&
      getPath(cfg, 'dedup.soft_glow.implementation') != 'gblur') {
    return true;
  }
  const badFrameKeys = {
    'master.bad_frame_avoidance.black_min_dur',
    'master.bad_frame_avoidance.black_pix_th',
    'master.bad_frame_avoidance.freeze_min_dur',
    'master.bad_frame_avoidance.seg_black_budget',
  };
  if (badFrameKeys.contains(key) &&
      getPath(cfg, 'master.bad_frame_avoidance.avoid_bad_frames') != true) {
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
/// 管理端编辑的是服务端 params payload(与 dev config.json 同构),顶层任务字段/env 由 JSON 页管理。
final configPages = <ConfigPage>[
  ConfigPage('master', '前段', '前段处理参数(本机可调,按本地参数库版本执行)', [
    FieldGroup('拼接', '按序拼接为目标长度的母带', [
      FieldDef(
        'master.assembly.target_duration_sec',
        '拼接目标长度(秒)',
        FieldKind.decimal,
        hint: '≤0 拼全剧',
      ),
      FieldDef('master.assembly.minimum_overlap_sec', '最小重叠(秒)', FieldKind.decimal),
    ]),
    FieldGroup('重叠检测', '抽帧 aHash + 后缀=前缀对齐', [
      FieldDef('master.overlap_detection.window_sec', '检测窗口(秒)', FieldKind.integer),
      FieldDef('master.overlap_detection.sample_fps', '采样帧率', FieldKind.integer),
      FieldDef('master.overlap_detection.hash_size', '哈希图尺寸', FieldKind.integer),
      FieldDef('master.overlap_detection.max_hamming_distance', '汉明距离阈值', FieldKind.integer),
    ]),
    FieldGroup('裁剪', '全长 / 窗口 / 乱序重组', [
      FieldDef(
        'master.cropping.mode',
        '裁剪模式',
        FieldKind.dropdown,
        options: ['full', 'window', 'shuffle'],
        optionLabels: {'full': '不裁剪 (full)', 'window': '窗口 (window)', 'shuffle': '乱序重组 (shuffle)'},
        hint: 'full 完整保留母带时间轴，不剪头尾、不做时间轴微裁',
      ),
      FieldDef(
        'master.cropping.window_duration_sec',
        '窗口模式截取区间',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 900,
        unit: '秒',
        rangeInteger: true,
        expandableRange: true,
        hardMax: 86400,
      ),
      FieldDef('master.cropping.max_head_trim_sec', '短母带片头最大裁剪(秒)', FieldKind.decimal,
          hint: '仅 window 模式母带短于截取区间时生效:片头随机裁 0~N 秒制造版本差异'),
      FieldDef(
        'master.cropping.shuffle_segment_count',
        '乱序重组段数',
        FieldKind.range,
        sliderMin: 2,
        sliderMax: 20,
        hardMax: 100,
        hint: '仅 shuffle 模式生效;段数与总长在截取区间内随机',
      ),
      FieldDef(
        'master.cropping.micro_segment_count',
        '时间轴微裁段数',
        FieldKind.range,
        sliderMin: 1,
        sliderMax: 4,
        rangeInteger: true,
        hardMax: 4,
        hint: '{1,1}=关闭;仅 window 模式生效,交界处各删 1~5 帧,产物总时长不变',
      ),
    ], section: '取段'),
    FieldGroup('镜头吸附', 'shuffle 段边界吸附到镜头切换点(不切镜头,观感自然)', [
      FieldDef(
        'master.shot_alignment.shuffle_align_shot',
        '镜头边界吸附',
        FieldKind.bool,
        hint: '仅 shuffle 模式生效;吸附后时长越界的段自动回退段级乱序并记日志',
      ),
      FieldDef(
        'master.shot_alignment.scene_threshold',
        '镜头检测阈值',
        FieldKind.slider,
        sliderMin: 0.05,
        sliderMax: 0.95,
        hint: 'scene_score 阈值(0.05~0.95),越小检出边界越多;推荐 0.3',
      ),
    ], section: '取段'),
    FieldGroup('帧缺陷避开', 'shuffle 选段避开源片黑场/长静帧(不切割母带,只调整选取窗口)', [
      FieldDef(
        'master.bad_frame_avoidance.avoid_bad_frames',
        '避开帧缺陷区间',
        FieldKind.bool,
        hint: '仅 shuffle 模式生效;剩余区间不足时按降级梯子逐级放宽并记日志',
      ),
      FieldDef(
        'master.bad_frame_avoidance.black_min_dur',
        '黑帧最短时长(秒)',
        FieldKind.decimal,
        hint: 'blackdetect d= 判定门限(0.1~10);低于此时长的黑场不算缺陷',
      ),
      FieldDef(
        'master.bad_frame_avoidance.black_pix_th',
        '黑帧亮度阈值',
        FieldKind.slider,
        sliderMin: 0.01,
        sliderMax: 0.5,
        hint: 'blackdetect pix_th=(0.01~0.5),越大判黑越宽松;推荐 0.10',
      ),
      FieldDef(
        'master.bad_frame_avoidance.freeze_min_dur',
        '静帧最短时长(秒)',
        FieldKind.decimal,
        hint: 'freezedetect d= 判定门限(0.2~30);静帧只上报与反馈重叠检测,不参与避开',
      ),
      FieldDef(
        'master.bad_frame_avoidance.seg_black_budget',
        '单段黑帧预算(秒)',
        FieldKind.decimal,
        hint: '单段内容忍的黑帧累计时长(0~30);0=完全不容忍',
      ),
    ], section: '取段'),
    FieldGroup('片头片尾拼接', '片头、片尾可独立启用或同时启用，保留所选视频的音频', [
      FieldDef('master.bookends.intro_enabled', '拼接片头', FieldKind.bool),
      FieldDef('master.bookends.intro_path', '片头视频', FieldKind.path,
          hint: '本地视频路径，拼接到正文之前'),
      FieldDef('master.bookends.outro_enabled', '拼接片尾', FieldKind.bool),
      FieldDef('master.bookends.outro_path', '片尾视频', FieldKind.path,
          hint: '本地视频路径，拼接到正文之后'),
    ], section: '拼接'),
    FieldGroup('段间转场', 'shuffle 段间硬切改随机转场(xfade+acrossfade)', [
      FieldDef(
        'master.transition.probability',
        '转场启用概率',
        FieldKind.slider,
        hint: '0=关闭;仅 shuffle/微裁多段生效,每个段间交界独立抽选',
      ),
      FieldDef(
        'master.transition.kind',
        '转场手法',
        FieldKind.dropdown,
        options: ['fade', 'dissolve', 'slide', 'random'],
        optionLabels: {'fade': '淡入淡出', 'dissolve': '叠化', 'slide': '滑动(随机方向)', 'random': '随机'},
        hint: 'slide/random 在抽参时解析为具体手法,保证同版本产物稳定',
      ),
      FieldDef(
        'master.transition.frames',
        '转场时长(帧)',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 30,
        unit: '帧',
        rangeInteger: true,
        hardMax: 60,
        hint: '{0,0}=不启用;转场吃掉的时间由后段读取窗口前移补偿,产物总时长不变',
      ),
    ], section: '拼接'),
  ]),
  ConfigPage('subtitle', '字幕', '原字幕检测修复、台词处理、预植字体与输出默认值', [
    FieldGroup('处理模式', '默认保留原字幕；仅去字幕不生成新台词，重做字幕必须同时烧录并写出文件', [
      FieldDef(
        'subtitle.processing.mode',
        '字幕处理模式',
        FieldKind.dropdown,
        options: ['off', 'remove', 'remaster'],
        optionLabels: {
          'off': '保留原字幕 (off)',
          'remove': '仅去字幕 (remove)',
          'remaster': '去字幕后重做字幕 (remaster)',
        },
        hint: 'off 保留原字幕；remove 仅修复原字幕区域；remaster 在修复后转写、改写并渲染新字幕',
      ),
    ]),
    FieldGroup('检测与修复', '选择字幕检测模型与修复引擎，并调整传统检测修复参数', [
      FieldDef(
        'subtitle.detection.inpaint_mode',
        '字幕修复引擎',
        FieldKind.dropdown,
        options: ['sttn-auto', 'sttn-det', 'lama', 'propainter', 'opencv'],
        optionLabels: {
          'sttn-auto': 'STTN 智能擦除（自动检测）｜显存：高｜速度：慢',
          'sttn-det': 'STTN 字幕检测修复｜显存：高｜速度：慢',
          'lama': 'LaMa 图像修复｜显存：中｜速度：中',
          'propainter': 'ProPainter 时序传播修复｜显存：超高｜速度：很慢',
          'opencv': 'OpenCV 传统修复｜显存：低｜速度：快',
        },
        hint: '学习型引擎经本地模型中心执行；OpenCV 不需要修复模型权重',
      ),
      FieldDef(
        'subtitle.detection.ocr_model',
        '字幕检测模型',
        FieldKind.dropdown,
        options: ['PP_OCRv5_MOBILE', 'PP_OCRv5_SERVER'],
        optionLabels: {
          'PP_OCRv5_MOBILE': 'PP-OCRv5 移动端（轻量）',
          'PP_OCRv5_SERVER': 'PP-OCRv5 服务器端（高精度）',
        },
        hint: '用于 STTN 智能擦除、LaMa、ProPainter 与 OpenCV 的字幕区域检测',
      ),
      FieldDef(
        'subtitle.detection.band_start',
        '底部检测带起点',
        FieldKind.slider,
        sliderMin: 0.5,
        sliderMax: 0.95,
        hardMin: 0.5,
        hardMax: 0.999999,
        hint: '占帧高比例，0.50（含）到 1（不含）；默认 0.58',
      ),
      FieldDef(
        'subtitle.detection.scene_threshold',
        '镜头切分阈值',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 1,
        hardMin: 0,
        hardMax: 1,
        hint: '镜头切点强制拆分字幕事件，避免无条件跨镜头取样',
      ),
      FieldDef(
        'subtitle.detection.close_gap',
        '短漏检闭合间隔',
        FieldKind.integer,
        hardMin: 0,
        unit: '帧',
        hint: '连接同一字幕事件中的短漏检；0 表示不闭合',
      ),
      FieldDef(
        'subtitle.detection.edge_pad',
        'mask 边缘扩边',
        FieldKind.integer,
        hardMin: 0,
        unit: 'px',
        hint: '仅在检测与事件修正得到的字幕 mask 附近扩边',
      ),
      FieldDef('subtitle.detection.motion', '运动补偿修复', FieldKind.bool),
      FieldDef('subtitle.detection.alpha', '半透明底条修复', FieldKind.bool),
      FieldDef('subtitle.detection.grain', '颗粒匹配', FieldKind.bool),
    ]),
    FieldGroup('台词文本', '同名 SRT/VTT sidecar 优先；微改后执行最终简繁转换', [
      FieldDef(
        'subtitle.text.conversion',
        '简繁转换',
        FieldKind.dropdown,
        options: ['none', 's2t', 't2s'],
        optionLabels: {
          'none': '不转换 (none)',
          's2t': '简体转繁体 (s2t)',
          't2s': '繁体转简体 (t2s)',
        },
      ),
      FieldDef(
        'subtitle.text.rewrite',
        '保守台词微改',
        FieldKind.bool,
        hint: '经模型中心 subtitle.rewrite；保留原意、专名、数字、否定关系和 cue 时间轴',
      ),
    ]),
    FieldGroup('字幕样式', '使用安装包预植字体；字体 ID 由引擎经资源清单解析，不接受本机路径', [
      FieldDef('subtitle.style.override_font', '更换预植字体', FieldKind.bool),
      FieldDef(
        'subtitle.style.font_file',
        '字幕字体',
        FieldKind.dropdown,
        options: bundledFontFiles,
        optionLabels: bundledFontLabels,
        hint: '须先开启更换预植字体；缺字或摘要不符时明确失败，不静默替换',
      ),
      FieldDef(
        'subtitle.style.auto_fit_font_size',
        '自动适配字幕大小',
        FieldKind.bool,
        hint: '开启后按画面尺寸自动适配字号（宽高分别钳制），无需拖动选择',
      ),
      FieldDef(
        'subtitle.style.font_size',
        '字幕字号',
        FieldKind.slider,
        sliderMin: 12, sliderMax: 96, unit: 'px', rangeInteger: true,
        hint: '仅在关闭自动适配字幕大小时生效',
      ),
      FieldDef(
        'subtitle.style.max_lines',
        '最大字幕行数',
        FieldKind.integer,
        hardMin: 1,
        hardMax: 2,
        hint: '只能为 1 或 2',
      ),
      FieldDef(
        'subtitle.style.bottom_margin',
        '底部安全边距',
        FieldKind.integer,
        hardMin: 0,
        unit: 'px',
      ),
      FieldDef(
        'subtitle.style.outline',
        '字幕描边',
        FieldKind.integer,
        hardMin: 0,
        unit: 'px',
      ),
      FieldDef(
        'subtitle.style.shadow',
        '字幕阴影',
        FieldKind.integer,
        hardMin: 0,
        unit: 'px',
      ),
    ]),
    FieldGroup('字幕输出', 'SRT 与 ASS 共享最终 cue；remaster 不允许仅软字幕组合', [
      FieldDef('subtitle.output.write_srt', '写出 SRT', FieldKind.bool),
      FieldDef('subtitle.output.write_ass', '写出 ASS', FieldKind.bool),
      FieldDef('subtitle.output.burn_in', '烧录新字幕', FieldKind.bool),
      FieldDef(
        'subtitle.output.verify',
        '输出残留与媒体复检',
        FieldKind.bool,
        hint: 'remove/remaster 可用；校验失败沿用单版本失败与部分完成语义',
      ),
      FieldDef(
        'subtitle.output.crf',
        '字幕阶段 CRF',
        FieldKind.integer,
        hardMin: 0,
        hardMax: 51,
        hint: '0–51；数值越小画质越高',
      ),
    ]),
  ]),
  ConfigPage('dedup', '去重', '多维深度去重(本机可调,按本地参数库版本执行)', [
    FieldGroup('几何变换', '像素偏移 / 缩放 / 旋转 / 漂移', [
      FieldDef(
        'dedup.geometry_transform.pixel_shift_px',
        '像素偏移',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 18,
        unit: 'px',
        hardMax: 64,
      ),
      FieldDef(
        'dedup.geometry_transform.scale_jitter_ratio',
        '缩放抖动 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 0.05,
        hardMax: 0.5,
      ),
      FieldDef(
        'dedup.geometry_transform.rotation_max_degrees',
        '旋转幅度 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 2,
        unit: '°',
        hardMax: 180,
      ),
      FieldDef('dedup.geometry_transform.rotation_probability', '旋转启用概率', FieldKind.slider),
      FieldDef(
        'dedup.geometry_transform.drift_amplitude_px',
        '漂移幅度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 3,
        unit: 'px',
        hardMax: 10,
        hint: '0=关闭;亚像素时变漂移幅度(仅 GPU 色彩流水线生效,CPU 兜底链自动跳过)',
      ),
      FieldDef(
        'dedup.geometry_transform.drift_speed_px_per_sec',
        '漂移速度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 5,
        unit: 'px/s',
        hardMax: 20,
        hint: '漂移轨迹的峰值移动速度;幅度为 0 时无效',
      ),
      FieldDef(
        'dedup.geometry_transform.drift_path',
        '漂移轨迹',
        FieldKind.dropdown,
        options: ['lissajous', 'random_walk', 'linear'],
        optionLabels: {'lissajous': '利萨茹曲线', 'random_walk': '随机游走', 'linear': '直线往返'},
        hint: '每个版本独立随机初相,避免同批版本轨迹同相',
      ),
      FieldDef(
        'dedup.geometry_transform.zoom_keyframe_ratio',
        '缩放关键帧 ±',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 0.05,
        hardMax: 0.2,
        hint: '0=关闭;全片从 1-幅度 缓变到 1+幅度 的时变缩放(仅 GPU 链生效)',
      ),
      FieldDef(
        'dedup.geometry_transform.zoom_ease',
        '缩放缓动',
        FieldKind.dropdown,
        options: ['sine', 'linear', 'ease_in_out'],
        optionLabels: {'sine': '正弦缓动', 'linear': '线性', 'ease_in_out': '缓入缓出'},
        hint: '缩放关键帧在全片时长上的插值曲线',
      ),
      FieldDef('dedup.geometry_transform.mirror_probability', '水平镜像概率', FieldKind.slider,
          hint: '抽中后整版水平翻转(色带与文字层不镜像);前提:源片无烧录字幕/台标,否则反向可读'),
      FieldDef('dedup.geometry_transform.crop_offset_jitter_px', '四边裁切抖动 ±', FieldKind.range,
          sliderMin: 0, sliderMax: 16, unit: 'px', rangeInteger: true, hardMax: 32,
          hint: '{0,0}=四边固定(上N/右0/下0/左N);开启后四边裁切量在基线 ±d 内独立随机'),
      FieldDef('dedup.geometry_transform.rotation_overscan_ratio', '旋转过扫系数', FieldKind.slider,
          sliderMin: 1, sliderMax: 1.2, hardMin: 1, hardMax: 1.2,
          hint: '1.0=关闭;旋转前按系数过扫放大、旋转后居中裁回,四角不留黑三角'),
    ]),
    FieldGroup('时域处理', '帧率候选与视频查重插帧', [
      FieldDef(
        'dedup.temporal_processing.frame_rate_candidates_fps',
        '帧率选项',
        FieldKind.chips,
        options: [
          '23.8',
          '24.5',
          '25.5',
          '26.3',
          '27.5',
          '28.7',
          '29.2',
          '29.8',
        ],
        hint: '每个版本随机抽选(非标准帧率)',
      ),
      FieldDef(
        'dedup.temporal_processing.interpolation_probability',
        '帧率插值启用概率',
        FieldKind.slider,
        hint: '0=关闭;抽中后按插值模式生成目标帧率',
      ),
      FieldDef(
        'dedup.temporal_processing.interpolation_mode',
        '帧率插值模式',
        FieldKind.dropdown,
        options: ['linear', 'blend', 'duplicate', 'black'],
        optionLabels: {
          'linear': '线性插值',
          'blend': '帧混合插值',
          'duplicate': '重复帧插值',
          'black': '黑屏帧插值',
        },
        hint: '线性插值更快;重复帧复制前一帧;黑屏帧插入全黑帧(占比见下)',
      ),
      FieldDef(
        'dedup.temporal_processing.black_frame_ratio',
        '黑屏帧占比',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 0.02,
        hardMax: 0.02,
        hint: '仅黑屏帧插值模式生效;按占比随机抽帧整帧刷黑',
      ),
      FieldDef(
        'dedup.temporal_processing.drop_probability',
        '减帧启用概率',
        FieldKind.slider,
        hint: '0=关闭;抽中后从减帧帧率选项随机取目标帧率,与插值互斥',
      ),
      FieldDef(
        'dedup.temporal_processing.drop_candidates_fps',
        '减帧帧率选项',
        FieldKind.chips,
        options: ['16.8', '18.5', '19.8', '21.5'],
        hint: '减帧抽中后随机抽选(低于源片帧率)',
      ),
    ]),
    FieldGroup('色彩微调', '色彩抖动 / 色调 / 色温', [
      FieldDef(
        'dedup.color_adjustment.eq_jitter_ratio',
        '色彩抖动 ±(饱和/对比/亮度/伽马)',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 0.1,
        hardMax: 1,
      ),
      FieldDef(
        'dedup.color_adjustment.hue_max_degrees',
        '色调幅度 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 5,
        hardMax: 180,
      ),
      FieldDef('dedup.color_adjustment.hue_probability', '色调启用概率', FieldKind.slider),
      FieldDef('dedup.color_adjustment.temperature_probability', '色温启用概率', FieldKind.slider),
      FieldDef(
        'dedup.color_adjustment.temperature_kelvin',
        '色温温度',
        FieldKind.range,
        sliderMin: 1000,
        sliderMax: 10000,
        unit: 'K',
        hardMax: 40000,
      ),
      FieldDef(
        'dedup.color_adjustment.temperature_mix_ratio',
        '色温混合',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
      FieldDef(
        'dedup.color_adjustment.exposure_drift',
        '曝光漂移幅度 ±',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 0.05,
        hardMax: 0.1,
        hint: '{0,0}=关闭;亮度按正弦周期摆动,与色相漂移同相位',
      ),
      FieldDef(
        'dedup.color_adjustment.hue_drift_degrees',
        '色相漂移幅度 ±',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 2,
        hardMax: 5,
        unit: '°',
        hint: '{0,0}=关闭;色调按正弦周期摆动,与曝光漂移同相位',
      ),
      FieldDef(
        'dedup.color_adjustment.drift_period_sec',
        '漂移周期',
        FieldKind.range,
        sliderMin: 2,
        sliderMax: 20,
        hardMax: 120,
        unit: '秒',
        hint: '抽中 <1 秒强制关闭漂移;周期每版随机',
      ),
    ]),
    FieldGroup('噪点扰动', '三成分时域相关模型(细噪+低频场+热像素)', [
      FieldDef('dedup.noise_disturbance.probability', '噪点启用概率', FieldKind.slider),
      FieldDef(
        'dedup.noise_disturbance.strength',
        '噪点强度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 6,
        rangeInteger: true,
        hardMax: 8,
        hint: '掷中启用概率后在区间内取整;上限 0 等价全局关闭噪点',
      ),
      FieldDef(
        'dedup.noise_disturbance.temporal_bucket_frames',
        '细噪时间桶',
        FieldKind.range,
        sliderMin: 1,
        sliderMax: 4,
        rangeInteger: true,
        hardMax: 8,
        unit: '帧',
        hint: 'K 帧一桶交叉淡化,K=1=帧间独立;上下限均 0=内置默认 2 帧',
      ),
      FieldDef(
        'dedup.noise_disturbance.low_frequency_share',
        '低频场占比',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 0.3,
        hardMax: 0.5,
        hint: '大尺度低频噪点在总噪点中的占比;上下限均 0=内置默认 0.13',
      ),
      FieldDef(
        'dedup.noise_disturbance.hot_pixel_density',
        '热像素密度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 0.0005,
        hardMax: 0.001,
        hint: '每像素每帧出现热像素的概率;上下限均 0=内置默认 2e-4',
      ),
    ]),
    FieldGroup('分层柔光', '柔光漫射(主推 tblend 混相邻帧,单输入免改造)', [
      FieldDef('dedup.soft_glow.probability', '柔光启用概率', FieldKind.slider),
      FieldDef('dedup.soft_glow.blend_mode', '混合模式', FieldKind.dropdown,
          options: ['softlight', 'overlay', 'screen'],
          optionLabels: {'softlight': '柔光', 'overlay': '叠加', 'screen': '滤色'}),
      FieldDef('dedup.soft_glow.opacity', '不透明度', FieldKind.range,
          sliderMin: 0, sliderMax: 0.3, hardMax: 0.3,
          hint: '上限压到 0.30,防 tblend 混相邻帧出可见拖影'),
      FieldDef('dedup.soft_glow.implementation', '实现方式', FieldKind.dropdown,
          options: ['tblend', 'gblur'],
          optionLabels: {'tblend': '相邻帧混合(推荐)', 'gblur': '高斯模糊分层(备选)'},
          hint: 'tblend 1.42× 基线耗时;gblur 5.1× 仅备选'),
      FieldDef('dedup.soft_glow.sigma', '模糊半径', FieldKind.range,
          sliderMin: 0, sliderMax: 8, hardMax: 16, unit: 'px',
          hint: '仅 gblur 实现消费;tblend 实现时此项置灰'),
    ]),
    FieldGroup('音频微调', '微变速 · 增益 · CRF', [
      FieldDef(
        'dedup.audio_adjustment.tempo_jitter_ratio',
        '音画同步微变速 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 0.01,
        hardMax: 0.1,
        hint: '音频变速时画面时间轴同系数缩放,音画保持同步',
      ),
      FieldDef(
        'dedup.audio_adjustment.gain_db',
        '低/高音增益',
        FieldKind.range,
        sliderMin: -6,
        sliderMax: 6,
        unit: 'dB',
        hardMin: -30,
        hardMax: 30,
      ),
      FieldDef(
        'dedup.audio_adjustment.pitch_semitone',
        '变调半音数',
        FieldKind.range,
        sliderMin: -0.3,
        sliderMax: 0.3,
        unit: '半音',
        hardMin: -2,
        hardMax: 2,
        hint: '{0,0}=关闭;变调不变速,产物总时长不变,扰动音频指纹',
      ),
      FieldDef(
        'dedup.audio_adjustment.stereo_width',
        '立体声宽度',
        FieldKind.range,
        sliderMin: 0.9,
        sliderMax: 1.1,
        hardMin: 0.5,
        hardMax: 2,
        hint: '{0,0}=关闭;1.0=恒等不处理,偏离 1 拨宽或收窄声场',
      ),
      FieldDef(
        'dedup.audio_adjustment.eq_bands',
        '均衡频点',
        FieldKind.chips,
        options: ['60', '80', '120', '250', '500', '800', '1500', '2500', '5000', '8000', '12000'],
        hint: '多点均衡频点(Hz),每版随机抽 2~3 个注入增益',
      ),
      FieldDef(
        'dedup.audio_adjustment.eq_gain',
        '均衡增益',
        FieldKind.range,
        sliderMin: -3,
        sliderMax: 3,
        unit: 'dB',
        hardMin: -6,
        hardMax: 6,
        hint: '{0,0}=关闭;任一频点 |增益|≥0.5dB 即接管上方低/高音增益',
      ),
    ]),
    FieldGroup('音色处理', '音色处理总开关与失败回落(引擎母带阶段执行,时长守恒)', [
      FieldDef('dedup.audio_timbre.enabled', '启用音色处理', FieldKind.bool,
          hint: '总开关;关闭时以下全部不生效,出片零开销'),
      FieldDef('dedup.audio_timbre.fallback', '失败回落', FieldKind.dropdown,
          options: ['dsp', 'original'],
          optionLabels: {'dsp': '回落纯 DSP 着色(推荐)', 'original': '回落完全原声'},
          hint: '仅旧版(V2)客户端生效:dsp 保留 DSP 着色,original 连着色关闭;V3 中心链不可用即中止,不回落'),
    ]),
    FieldGroup('DSP 着色', '混响、合唱与整轨 EQ', [
      FieldDef('dedup.dsp_coloring.reverb_probability', '混响概率', FieldKind.slider,
          hint: '0=关闭;命中后按下方区间随机混响参数,扰动音频指纹'),
      FieldDef('dedup.dsp_coloring.reverb_delay_ms', '混响延迟', FieldKind.range,
          sliderMin: 40, sliderMax: 90, hardMin: 10, hardMax: 500, unit: 'ms'),
      FieldDef('dedup.dsp_coloring.reverb_decay', '混响衰减', FieldKind.range,
          sliderMin: 0.2, sliderMax: 0.5, hardMin: 0.05, hardMax: 0.9),
      FieldDef('dedup.dsp_coloring.chorus_probability', '合唱概率', FieldKind.slider,
          hint: '0=关闭;合唱效果改变人声质感'),
      FieldDef('dedup.dsp_coloring.eq_tilt_preset', '整轨 EQ 预设', FieldKind.dropdown,
          options: ['off', 'warm', 'bright', 'radio'],
          optionLabels: {'off': '关闭', 'warm': '温暖', 'bright': '明亮', 'radio': '电台'},
          hint: 'radio=电话音(高通+低通),改变频谱结构'),
    ]),
    FieldGroup('音源分离', 'Demucs 分离人声/伴奏,经本机模型中心执行', [
      FieldDef('dedup.stem_separation.enabled', '音源分离', FieldKind.bool,
          hint: 'Demucs 分离人声/伴奏,经本机模型中心执行;设备由中心绑定决定'),
      FieldDef('dedup.stem_separation.model', '分离模型', FieldKind.dropdown,
          options: ['htdemucs', 'htdemucs_ft'],
          optionLabels: {'htdemucs': 'htdemucs(快,推荐)', 'htdemucs_ft': 'htdemucs_ft(精,慢 4×)'}),
      FieldDef('dedup.stem_separation.vocal_gain', '人声增益', FieldKind.range,
          sliderMin: 0.9, sliderMax: 1.1, hardMin: 0.5, hardMax: 2,
          hint: '分离后混回的人声轨增益,每版随机'),
      FieldDef('dedup.stem_separation.bgm_gain', '伴奏增益', FieldKind.range,
          sliderMin: 0.85, sliderMax: 1.0, hardMin: 0.5, hardMax: 2,
          hint: '分离后混回的伴奏轨增益,每版随机'),
      FieldDef('dedup.stem_separation.bgm_eq_tilt', '伴奏 EQ 倾斜', FieldKind.dropdown,
          options: ['off', 'warm', 'bright'],
          optionLabels: {'off': '关闭', 'warm': '温暖(压高)', 'bright': '明亮(提高)'},
          hint: '只动伴奏,人声保持自然'),
      FieldDef('dedup.stem_separation.bgm_tempo_pct', '伴奏变速 %', FieldKind.slider,
          sliderMin: -10, sliderMax: 10,
          hint: '0=关闭;±10 内,伴奏变速后自动钉回原时长,音画不差'),
    ]),
    FieldGroup('AI 音色转换', 'Seed-VC 零样本转换人声音色', [
      FieldDef('dedup.voice_conversion.enabled', 'AI 音色转换', FieldKind.bool,
          hint: 'Seed-VC 零样本转换人声音色,经本机模型中心执行;需音色库,自动联动音源分离'),
      FieldDef('dedup.voice_conversion.engine', '转换引擎', FieldKind.dropdown,
          options: ['seed_vc'], optionLabels: {'seed_vc': 'Seed-VC(零样本)'}),
      FieldDef('dedup.voice_conversion.voice_library_dir', '音色库目录', FieldKind.text,
          hint: '相对引擎 exe 目录或绝对路径;库内 manifest.json 为唯一数据源'),
      FieldDef('dedup.voice_conversion.voice_pick', '音色选取', FieldKind.dropdown,
          options: ['random', 'round_robin', 'fixed'],
          optionLabels: {'random': '随机', 'round_robin': '轮播', 'fixed': '固定'},
          hint: '每版从音色库选参考音色;fixed 须在下方填音色 id'),
      FieldDef('dedup.voice_conversion.fixed_voice', '固定音色 id', FieldKind.text,
          hint: '仅选取=固定时生效;填 manifest.json 里的 id'),
      FieldDef('dedup.voice_conversion.pitch_shift_semitones', '转换变调半音', FieldKind.slider,
          sliderMin: -6, sliderMax: 6,
          hint: '0=不变;转换后整体升降调,进一步远离原声纹'),
    ]),
    FieldGroup('编码扰动', '编码参数随机扰动', [
      FieldDef(
        'dedup.encoding_variation.crf_candidates',
        'CRF 选项',
        FieldKind.chips,
        options: ['26', '27', '28', '29', '30'],
        hint: '数值越小画质越高',
      ),
      FieldDef(
        'dedup.encoding_variation.gop_jitter',
        'GOP 帧数随机',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 600,
        unit: '帧',
        rangeInteger: true,
        hardMax: 600,
        hint: '{0,0}=跟随编码器默认;开启后 I 帧间距在区间内随机,需保留最小文件体积门槛',
      ),
    ]),
    FieldGroup('曲线与自然饱和度', '三点曲线调色 + 自然饱和度(与色彩抖动叠加)', [
      FieldDef(
        'dedup.curves_and_vibrance.shadows_y',
        '暗部控制点 y',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
      FieldDef(
        'dedup.curves_and_vibrance.midtones_y',
        '中间调控制点 y',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
      FieldDef(
        'dedup.curves_and_vibrance.highlights_y',
        '亮部控制点 y',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
      FieldDef(
        'dedup.curves_and_vibrance.vibrance',
        '自然饱和度',
        FieldKind.range,
        sliderMin: -1,
        sliderMax: 1,
        hint: '保护肤色的饱和度调整',
      ),
    ]),
    FieldGroup('色彩平衡', '按源色偏自动补偿(抽帧分析平均色)', [
      FieldDef(
        'dedup.color_balance.strength',
        '补偿强度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
    ]),
    FieldGroup('容器时长改写', '只改声明时长(mvhd/tkhd/mdhd),不动画面与文件内容', [
      FieldDef(
        'dedup.container_duration.declared_duration_sec',
        '随机声明时长',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 25200,
        unit: '秒',
        hardMax: 86400,
        hint: '下限拖到 0 = 关闭;开启后每个版本在 [下限,上限] 内独立随机',
      ),
    ]),
    FieldGroup('容器元数据', '只改容器元数据字节(拍摄时间/编码器串),不动画面与文件内容', [
      FieldDef(
        'dedup.container_metadata.metadata_jitter',
        '随机化元数据',
        FieldKind.bool,
        hint: '伪装成常见相机/编码器串与随机拍摄时间,不含本工具特征',
      ),
    ]),
    FieldGroup('显示矩阵', '修改容器显示矩阵，不改变编码画面', [
      FieldDef('dedup.display_matrix.zero_key_values', '矩阵关键值设置为0', FieldKind.bool,
          hint: '默认关闭；开启后将电影及所有轨道显示矩阵的两个缩放值设为0，部分播放器可能出现画面倾斜'),
    ]),
    FieldGroup('局部扰动', '时变块级扰动:每次 ≤3 帧、块边长 ≤8% 画面,正常播放不可察觉', [
      FieldDef('dedup.block_glitch.probability', '扰动启用概率', FieldKind.slider),
      FieldDef(
        'dedup.block_glitch.count',
        '全片扰动次数',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 12,
        rangeInteger: true,
        hardMax: 16,
        hint: '{0,0}=不启用;每次扰动的落点/尺寸独立随机',
      ),
      FieldDef(
        'dedup.block_glitch.frames',
        '每次持续帧数',
        FieldKind.range,
        sliderMin: 1,
        sliderMax: 3,
        rangeInteger: true,
        hardMax: 3,
        hint: '抽参强制钳制 ≤3 帧(约0.1秒)',
      ),
      FieldDef(
        'dedup.block_glitch.size_ratio',
        '块边长占画面比例',
        FieldKind.range,
        sliderMin: 0.01,
        sliderMax: 0.08,
        hardMax: 0.08,
        hint: '抽参强制钳制 ≤0.08(不超过画面8%)',
      ),
      FieldDef(
        'dedup.block_glitch.mode',
        '扰动手法',
        FieldKind.dropdown,
        options: ['mosaic', 'black', 'bright', 'shift'],
        optionLabels: {'mosaic': '马赛克', 'black': '块刷黑', 'bright': '块增亮', 'shift': '水平错位'},
      ),
    ]),
    FieldGroup('画面结构', '暗角等恒定画面结构扰动(两链共用 CPU 前段)', [
      FieldDef('dedup.vignette.probability', '暗角启用概率', FieldKind.slider),
      FieldDef('dedup.vignette.strength', '暗角强度', FieldKind.range,
          sliderMin: 0, sliderMax: 0.3, hardMax: 0.5,
          hint: '{0,0}=关闭;四角压暗程度,0.15 内观感自然'),
    ]),
  ]),
  ConfigPage('overlay', '蒙版', '色带与文字层独立开关;厚度/透明度/字号按区间每版本随机', [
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
      FieldDef(
        'overlay.top_band.automatic_height',
        '自动厚度',
        FieldKind.bool,
        hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效',
      ),
      FieldDef(
        'overlay.top_band.height_px',
        '色带厚度',
        FieldKind.range,
        sliderMin: 8,
        sliderMax: 60,
        unit: 'px',
        hardMin: 8,
        hardMax: 200,
        rangeInteger: true,
      ),
      FieldDef(
        'overlay.top_band.opacity',
        '色带透明度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
        hint: '0=不绘色带',
      ),
      FieldDef(
        'overlay.top_band.colors',
        '色带颜色库',
        FieldKind.colorlist,
        hint: '点色块编辑,悬停 × 删除',
      ),
    ]),
    FieldGroup('下色带', '底部色带;与文字层独立,关闭只不绘色带', [
      FieldDef('overlay.bottom_band.enabled', '启用下色带', FieldKind.bool),
      FieldDef(
        'overlay.bottom_band.automatic_height',
        '自动厚度',
        FieldKind.bool,
        hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效',
      ),
      FieldDef(
        'overlay.bottom_band.height_px',
        '色带厚度',
        FieldKind.range,
        sliderMin: 8,
        sliderMax: 60,
        unit: 'px',
        hardMin: 8,
        hardMax: 200,
        rangeInteger: true,
      ),
      FieldDef(
        'overlay.bottom_band.opacity',
        '色带透明度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
        hint: '0=不绘色带',
      ),
      FieldDef(
        'overlay.bottom_band.colors',
        '色带颜色库',
        FieldKind.colorlist,
        hint: '点色块编辑,悬停 × 删除',
      ),
    ]),
    FieldGroup('标题', '上/下标题独立开关;样式与文案库两类共享(此组为标题类)', [
      FieldDef(
        'overlay.title.top_enabled',
        '启用上标题',
        FieldKind.bool,
        hint: '顶部区域标题在上、滚动在下',
      ),
      FieldDef(
        'overlay.title.bottom_enabled',
        '启用下标题',
        FieldKind.bool,
        hint: '底部区域滚动在上、标题在下',
      ),
      FieldDef(
        'overlay.title.font_size_px',
        '标题字号',
        FieldKind.range,
        sliderMin: 12,
        sliderMax: 36,
        hardMin: 1,
        hardMax: 200,
        rangeInteger: true,
      ),
      FieldDef(
        'overlay.title.font_file',
        '标题字体',
        FieldKind.dropdown,
        options: ['', ...bundledFontFiles],
        optionLabels: bundledFontLabels,
        hint: '预植字体随安装包进引擎 fonts/ 目录;留空用内置默认字体',
      ),
      FieldDef('overlay.title.font_bold', '标题加粗', FieldKind.bool),
      FieldDef(
        'overlay.title.font_stroke_px',
        '标题描边',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 6,
        unit: 'px',
        hardMin: 0,
        hardMax: 6,
        hint: '按文字亮度自动选黑/白对比色;下限 0=关闭',
      ),
      FieldDef(
        'overlay.title.font_colors',
        '标题颜色库',
        FieldKind.colorlist,
        hint: '标题文字颜色=本库+当次本侧色带颜色 共 N+1 选 1',
      ),
      FieldDef(
        'overlay.title.scroll_speed_px_per_sec',
        '标题滚动速度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 300,
        unit: 'px/s',
        hardMin: 0,
        hardMax: 5000,
        hint: '上限 0=静止(标题固定于左上角)',
      ),
      FieldDef('overlay.title.texts', '标题文案库(每行一条)', FieldKind.multiline),
    ]),
    FieldGroup('滚动字幕', '上/下滚动独立开关;样式与文案库两类共享(此组为滚动类)', [
      FieldDef(
        'overlay.scrolling_text.top_enabled',
        '启用上滚动',
        FieldKind.bool,
        hint: '顶部区域标题在上、滚动在下',
      ),
      FieldDef(
        'overlay.scrolling_text.bottom_enabled',
        '启用下滚动',
        FieldKind.bool,
        hint: '底部区域滚动在上、标题在下',
      ),
      FieldDef(
        'overlay.scrolling_text.font_size_px',
        '滚动字幕字号',
        FieldKind.range,
        sliderMin: 12,
        sliderMax: 40,
        hardMin: 1,
        hardMax: 200,
        rangeInteger: true,
      ),
      FieldDef(
        'overlay.scrolling_text.font_file',
        '滚动字幕字体',
        FieldKind.dropdown,
        options: ['', ...bundledFontFiles],
        optionLabels: bundledFontLabels,
        hint: '预植字体随安装包进引擎 fonts/ 目录;留空用内置默认字体',
      ),
      FieldDef('overlay.scrolling_text.font_bold', '滚动字幕加粗', FieldKind.bool),
      FieldDef(
        'overlay.scrolling_text.font_stroke_px',
        '滚动字幕描边',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 6,
        unit: 'px',
        hardMin: 0,
        hardMax: 6,
        hint: '按文字亮度自动选黑/白对比色;下限 0=关闭',
      ),
      FieldDef(
        'overlay.scrolling_text.font_colors',
        '滚动字幕颜色库',
        FieldKind.colorlist,
        hint: '滚动文字颜色=本库+当次本侧色带颜色 共 N+1 选 1',
      ),
      FieldDef(
        'overlay.scrolling_text.speed_px_per_sec',
        '滚动速度',
        FieldKind.range,
        sliderMin: 20,
        sliderMax: 300,
        unit: 'px/s',
        hardMin: 0,
        hardMax: 5000,
      ),
      FieldDef('overlay.scrolling_text.texts', '滚动文案库(每行一条)', FieldKind.multiline),
    ]),
  ]),
  ConfigPage('encoding', '编码', '编码器与 GPU 色彩流水线(ffmpeg 已内置)', [
    FieldGroup('自动编码', '开启后按本机硬件实时指派编码器/档位/GPU 色彩流水线与超时,编码器组参数只读', [
      FieldDef(
        'encoding.automatic_encoding.enabled',
        '自动编码',
        FieldKind.bool,
        hint: '开启后按本机实测编码器与 OpenCL 可用性指派;关闭则使用本页固化值',
      ),
    ]),
    FieldGroup('编码器', 'NVIDIA 硬编或 x264 软编;硬编不可用或失败时自动回退 x264', [
      FieldDef(
        'encoding.encoder.codec',
        '视频编码器',
        FieldKind.dropdown,
        options: ['h264_nvenc', 'h264_mf', 'libx264'],
      ),
      FieldDef('encoding.encoder.preset', '编码档位', FieldKind.text, hint: '如 p6 / slow'),
      FieldDef('encoding.encoder.timeout_sec', '单条超时(秒)', FieldKind.integer,
          hint: '自动并发/自动编码开启时按版本并发数自动放大'),
    ]),
    FieldGroup('GPU 色彩流水线', '色彩、色带与噪点在 GPU 单次计算', [
      FieldDef(
        'encoding.gpu_color_pipeline.enabled',
        'GPU 色彩流水线',
        FieldKind.bool,
        hint: '开启后色彩/色带/噪点在 GPU 单 kernel 一次算完;本机 OpenCL 不可用时自动回退 CPU 滤镜链',
      ),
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
  ConfigPage('concurrency', '并发', '任务调度与 FFmpeg 线程参数(范围 1–64)', [
    FieldGroup('自动并发', '开启后按本机硬件实时指派并发,本页其余参数只读', [
      FieldDef(
        'concurrency.automatic_concurrency.enabled',
        '自动并发',
        FieldKind.bool,
        hint: '开启后按本机 CPU/GPU/内存实时指派并发;关闭则使用本页固化值',
      ),
    ]),
    FieldGroup('任务调度', '同时运行的任务数与单任务同时生成的版本数', [
      FieldDef(
        'concurrency.task_scheduling.worker_count',
        '任务并发数',
        FieldKind.integer,
        hint: '1–64;同时运行的任务上限',
        hardMin: 1,
        hardMax: 64,
      ),
      FieldDef(
        'concurrency.task_scheduling.versions_per_task',
        '版本并发数',
        FieldKind.integer,
        hint: '1–64;单个任务同时生成的版本上限',
        hardMin: 1,
        hardMax: 64,
      ),
    ]),
    FieldGroup('FFmpeg 线程', '每个 FFmpeg 进程的解码、滤镜与编码线程上限', [
      FieldDef(
        'concurrency.ffmpeg_threads.decoder_threads',
        '解码线程数',
        FieldKind.integer,
        hint: '1–64;应用于每个输入',
        hardMin: 1,
        hardMax: 64,
      ),
      FieldDef(
        'concurrency.ffmpeg_threads.filter_threads',
        '普通滤镜线程数',
        FieldKind.integer,
        hint: '1–64;对应 -filter_threads',
        hardMin: 1,
        hardMax: 64,
      ),
      FieldDef(
        'concurrency.ffmpeg_threads.complex_filter_threads',
        '复杂滤镜线程数',
        FieldKind.integer,
        hint: '1–64;对应 -filter_complex_threads',
        hardMin: 1,
        hardMax: 64,
      ),
      FieldDef(
        'concurrency.ffmpeg_threads.encoder_threads',
        '编码线程数',
        FieldKind.integer,
        hint: '1–64;应用于输出编码器',
        hardMin: 1,
        hardMax: 64,
      ),
    ]),
  ]),
];
