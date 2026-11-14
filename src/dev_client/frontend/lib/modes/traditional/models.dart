import 'dart:convert';

import 'package:crypto/crypto.dart';

import 'highlight_export_models.dart';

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

enum FieldKind { text, integer, decimal, slider, range, chips, dropdown, multiline, path, bool, colorlist, fontfile, videofile }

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

  /// 导航簇名:相邻同簇分组共用一个簇头,留空则不归簇。
  final String section;
  const FieldGroup(this.title, this.caption, this.fields, {this.section = ''});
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
  if (key == 'clip.cropping.micro_segment_count') {
    return getPath(cfg, 'clip.cropping.mode') != 'window';
  }
  if (key == 'clip.cropping.window_duration_sec') {
    return getPath(cfg, 'clip.cropping.mode') == 'full';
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

const configSchemaDomains = <String>{
  'master', 'clip', 'dedup', 'overlay', 'encoding', 'spec', 'concurrency',
};
const legacyConfigTopKeys = <String>{
  'concat', 'params', 'colors', 'texts', 'encode', 'output',
};

String? validateSevenDomainConfig(Map<String, dynamic> value) {
  final legacy = value.keys.where(legacyConfigTopKeys.contains).toList();
  if (legacy.isNotEmpty) return '不支持旧配置顶层键:${legacy.join(', ')}';
  final missing = configSchemaDomains.where((key) => !value.containsKey(key)).toList();
  if (missing.isNotEmpty) return '配置缺少七域:${missing.join(', ')}';
  final invalid = configSchemaDomains.where((key) => value[key] is! Map).toList();
  if (invalid.isNotEmpty) return '配置域必须是 object:${invalid.join(', ')}';
  return null;
}

/// 与 Go Config 叶字段一一对应(环境项 env.* 为引擎内置默认,不进界面)。
/// 「项目」五字段(project/src_dir/episode_regex/out_dir/out_name)不由配置页编辑:
/// 前四个由任务向导按任务录入;out_name 由引擎按项目名派生(项目名-{task}-{seq:03d}.mp4,{task}=批次号=任务 ID)。
final configPages = <ConfigPage>[
  ConfigPage('master', '前段', '拼接母带与重叠检测参数(本机可调,随任务快照固化)', [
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
  ]),
  ConfigPage('clip', '剪辑', '取段(裁剪/镜头吸附/帧缺陷避开)与拼接(片头片尾/段间转场),本机可调,随任务快照固化', [
    FieldGroup('裁剪', '不裁剪 / 窗口 / 乱序重组', [
      FieldDef('clip.cropping.mode', '裁剪模式', FieldKind.dropdown,
          options: ['full', 'window', 'shuffle'],
          optionLabels: {'full': '不裁剪 (full)', 'window': '窗口 (window)', 'shuffle': '乱序重组 (shuffle)'},
          hint: 'full 完整保留母带时间轴，不剪头尾、不做时间轴微裁'),
      FieldDef('clip.cropping.window_duration_sec', '窗口模式截取区间', FieldKind.range,
          sliderMin: 0, sliderMax: 900, unit: '秒', rangeInteger: true,
          expandableRange: true, hardMax: 86400),
      FieldDef('clip.cropping.max_head_trim_sec', '短母带片头最大裁剪(秒)', FieldKind.decimal,
          hint: '仅 window 模式母带短于截取区间时生效:片头随机裁 0~N 秒制造版本差异'),
      FieldDef('clip.cropping.shuffle_segment_count', '乱序重组段数', FieldKind.range,
          sliderMin: 2, sliderMax: 20, hardMax: 100,
          hint: '仅 shuffle 模式生效;段数与总长在截取区间内随机'),
      FieldDef('clip.cropping.micro_segment_count', '时间轴微裁段数', FieldKind.range,
          sliderMin: 1, sliderMax: 4, rangeInteger: true, hardMax: 4,
          hint: '{1,1}=关闭;仅 window 模式生效,交界处各删 1~5 帧,产物总时长不变'),
    ], section: '取段'),
    FieldGroup('镜头吸附', 'shuffle 段边界吸附到镜头切换点(不切镜头,观感自然)', [
      FieldDef('clip.shuffle_align_shot', '镜头边界吸附', FieldKind.bool,
          hint: '仅 shuffle 模式生效;吸附后时长越界的段自动回退段级乱序并记日志'),
      FieldDef('clip.scene_threshold', '镜头检测阈值', FieldKind.slider,
          sliderMin: 0.05, sliderMax: 0.95,
          hint: 'scene_score 阈值(0.05~0.95),越小检出边界越多;推荐 0.3'),
    ], section: '取段'),
    FieldGroup('帧缺陷避开', 'shuffle 选段避开源片黑场/长静帧(不切割母带,只调整选取窗口)', [
      FieldDef('clip.avoid_bad_frames', '避开帧缺陷区间', FieldKind.bool,
          hint: '仅 shuffle 模式生效;剩余区间不足时按降级梯子逐级放宽并记日志'),
      FieldDef('clip.black_min_dur', '黑帧最短时长(秒)', FieldKind.decimal,
          hint: 'blackdetect d= 判定门限(0.1~10);低于此时长的黑场不算缺陷'),
      FieldDef('clip.black_pix_th', '黑帧亮度阈值', FieldKind.slider,
          sliderMin: 0.01, sliderMax: 0.5,
          hint: 'blackdetect pix_th=(0.01~0.5),越大判黑越宽松;推荐 0.10'),
      FieldDef('clip.freeze_min_dur', '静帧最短时长(秒)', FieldKind.decimal,
          hint: 'freezedetect d= 判定门限(0.2~30);静帧只上报与反馈重叠检测,不参与避开'),
      FieldDef('clip.seg_black_budget', '单段黑帧预算(秒)', FieldKind.decimal,
          hint: '单段内容忍的黑帧累计时长(0~30);0=完全不容忍'),
    ], section: '取段'),
    FieldGroup('片头片尾拼接', '片头、片尾可独立启用或同时启用，保留所选视频的音频', [
      FieldDef('clip.bookends.intro_enabled', '拼接片头', FieldKind.bool),
      FieldDef('clip.bookends.intro_path', '片头视频', FieldKind.videofile,
          hint: '选择本地视频，拼接到正文之前'),
      FieldDef('clip.bookends.outro_enabled', '拼接片尾', FieldKind.bool),
      FieldDef('clip.bookends.outro_path', '片尾视频', FieldKind.videofile,
          hint: '选择本地视频，拼接到正文之后'),
    ], section: '拼接'),
    FieldGroup('段间转场', 'shuffle 段间硬切改随机转场(xfade+acrossfade)', [
      FieldDef('clip.transition.probability', '转场启用概率', FieldKind.slider,
          hint: '0=关闭;仅 shuffle/微裁多段生效,每个段间交界独立抽选'),
      FieldDef('clip.transition.kind', '转场手法', FieldKind.dropdown,
          options: ['fade', 'dissolve', 'slide', 'random'],
          optionLabels: {'fade': '淡入淡出', 'dissolve': '叠化', 'slide': '滑动(随机方向)', 'random': '随机'},
          hint: 'slide/random 在抽参时解析为具体手法,保证同版本产物稳定'),
      FieldDef('clip.transition.frames', '转场时长(帧)', FieldKind.range,
          sliderMin: 0, sliderMax: 30, unit: '帧', rangeInteger: true, hardMax: 60,
          hint: '{0,0}=不启用;转场吃掉的时间由后段读取窗口前移补偿,产物总时长不变'),
    ], section: '拼接'),
  ]),
  ConfigPage('dedup', '去重', '多维深度去重(本机可调,随任务快照固化)', [
    FieldGroup('几何变换', '像素偏移 / 缩放 / 旋转 / 漂移', [
      FieldDef('dedup.geometry_transform.pixel_shift_px', '像素偏移', FieldKind.range,
          sliderMin: 0, sliderMax: 18, unit: 'px', hardMax: 64),
      FieldDef('dedup.geometry_transform.scale_jitter_ratio', '缩放抖动 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.05, hardMax: 0.5),
      FieldDef('dedup.geometry_transform.rotation_max_degrees', '旋转幅度 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 2, unit: '°', hardMax: 180),
      FieldDef('dedup.geometry_transform.rotation_probability', '旋转启用概率', FieldKind.slider),
      FieldDef('dedup.geometry_transform.drift_amplitude_px', '漂移幅度', FieldKind.range,
          sliderMin: 0, sliderMax: 3, unit: 'px', hardMax: 10,
          hint: '0=关闭;亚像素时变漂移幅度(仅 GPU 色彩流水线生效,CPU 兜底链自动跳过)'),
      FieldDef('dedup.geometry_transform.drift_speed_px_per_sec', '漂移速度', FieldKind.range,
          sliderMin: 0, sliderMax: 5, unit: 'px/s', hardMax: 20,
          hint: '漂移轨迹的峰值移动速度;幅度为 0 时无效'),
      FieldDef(
        'dedup.geometry_transform.drift_path',
        '漂移轨迹',
        FieldKind.dropdown,
        options: ['lissajous', 'random_walk', 'linear'],
        optionLabels: {'lissajous': '利萨茹曲线', 'random_walk': '随机游走', 'linear': '直线往返'},
        hint: '每个版本独立随机初相,避免同批版本轨迹同相',
      ),
      FieldDef('dedup.geometry_transform.zoom_keyframe_ratio', '缩放关键帧 ±', FieldKind.range,
          sliderMin: 0, sliderMax: 0.05, hardMax: 0.2,
          hint: '0=关闭;全片从 1-幅度 缓变到 1+幅度 的时变缩放(仅 GPU 链生效)'),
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
      FieldDef('dedup.temporal_processing.frame_rate_candidates_fps', '帧率选项', FieldKind.chips,
          options: ['23.8', '24.5', '25.5', '26.3', '27.5', '28.7', '29.2', '29.8'],
          hint: '每个版本随机抽选(非标准帧率)'),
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
        optionLabels: {'linear': '线性插值', 'blend': '帧混合插值', 'duplicate': '重复帧插值', 'black': '黑屏帧插值'},
        hint: '线性插值更快;重复帧复制前一帧;黑屏帧插入全黑帧(占比见下)',
      ),
      FieldDef('dedup.temporal_processing.black_frame_ratio', '黑屏帧占比', FieldKind.range,
          sliderMin: 0, sliderMax: 0.02, hardMax: 0.02,
          hint: '仅黑屏帧插值模式生效;按占比随机抽帧整帧刷黑'),
      FieldDef('dedup.temporal_processing.drop_probability', '减帧启用概率', FieldKind.slider,
          hint: '0=关闭;抽中后从减帧帧率选项随机取目标帧率,与插值互斥'),
      FieldDef('dedup.temporal_processing.drop_candidates_fps', '减帧帧率选项', FieldKind.chips,
          options: ['16.8', '18.5', '19.8', '21.5'], hint: '减帧抽中后随机抽选(低于源片帧率)'),
    ]),
    FieldGroup('色彩微调', '色彩抖动 / 色调 / 色温', [
      FieldDef('dedup.color_adjustment.eq_jitter_ratio', '色彩抖动 ±(饱和/对比/亮度/伽马)', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.1, hardMax: 1),
      FieldDef('dedup.color_adjustment.hue_max_degrees', '色调幅度 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 5, hardMax: 180),
      FieldDef('dedup.color_adjustment.hue_probability', '色调启用概率', FieldKind.slider),
      FieldDef('dedup.color_adjustment.temperature_probability', '色温启用概率', FieldKind.slider),
      FieldDef('dedup.color_adjustment.temperature_kelvin', '色温温度', FieldKind.range,
          sliderMin: 1000, sliderMax: 10000, unit: 'K', hardMax: 40000),
      FieldDef('dedup.color_adjustment.temperature_mix_ratio', '色温混合', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('dedup.color_adjustment.exposure_drift', '曝光漂移幅度 ±', FieldKind.range,
          sliderMin: 0, sliderMax: 0.05, hardMax: 0.1,
          hint: '{0,0}=关闭;亮度按正弦周期摆动,与色相漂移同相位'),
      FieldDef('dedup.color_adjustment.hue_drift_degrees', '色相漂移幅度 ±', FieldKind.range,
          sliderMin: 0, sliderMax: 2, hardMax: 5, unit: '°',
          hint: '{0,0}=关闭;色调按正弦周期摆动,与曝光漂移同相位'),
      FieldDef('dedup.color_adjustment.drift_period_sec', '漂移周期', FieldKind.range,
          sliderMin: 2, sliderMax: 20, hardMax: 120, unit: '秒',
          hint: '抽中 <1 秒强制关闭漂移;周期每版随机'),
    ]),
    FieldGroup('噪点扰动', '三成分时域相关模型(细噪+低频场+热像素)', [
      FieldDef('dedup.noise_disturbance.probability', '噪点启用概率', FieldKind.slider),
      FieldDef('dedup.noise_disturbance.strength', '噪点强度', FieldKind.range,
          sliderMin: 0, sliderMax: 6, rangeInteger: true, hardMax: 8,
          hint: '掷中启用概率后在区间内取整;上限 0 等价全局关闭噪点'),
      FieldDef('dedup.noise_disturbance.temporal_bucket_frames', '细噪时间桶', FieldKind.range,
          sliderMin: 1, sliderMax: 4, rangeInteger: true, hardMax: 8, unit: '帧',
          hint: 'K 帧一桶交叉淡化,K=1=帧间独立;上下限均 0=内置默认 2 帧'),
      FieldDef('dedup.noise_disturbance.low_frequency_share', '低频场占比', FieldKind.range,
          sliderMin: 0, sliderMax: 0.3, hardMax: 0.5,
          hint: '大尺度低频噪点在总噪点中的占比;上下限均 0=内置默认 0.13'),
      FieldDef('dedup.noise_disturbance.hot_pixel_density', '热像素密度', FieldKind.range,
          sliderMin: 0, sliderMax: 0.0005, hardMax: 0.001,
          hint: '每像素每帧出现热像素的概率;上下限均 0=内置默认 2e-4'),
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
      FieldDef('dedup.audio_adjustment.tempo_jitter_ratio', '音画同步微变速 ±', FieldKind.slider,
          sliderMin: 0, sliderMax: 0.01, hardMax: 0.1,
          hint: '音频变速时画面时间轴同系数缩放,音画保持同步'),
      FieldDef('dedup.audio_adjustment.gain_db', '低/高音增益', FieldKind.range,
          sliderMin: -6, sliderMax: 6, unit: 'dB', hardMin: -30, hardMax: 30),
      FieldDef('dedup.audio_adjustment.pitch_semitone', '变调半音数', FieldKind.range,
          sliderMin: -0.3, sliderMax: 0.3, unit: '半音', hardMin: -2, hardMax: 2,
          hint: '{0,0}=关闭;变调不变速,产物总时长不变,扰动音频指纹'),
      FieldDef('dedup.audio_adjustment.stereo_width', '立体声宽度', FieldKind.range,
          sliderMin: 0.9, sliderMax: 1.1, hardMin: 0.5, hardMax: 2,
          hint: '{0,0}=关闭;1.0=恒等不处理,偏离 1 拨宽或收窄声场'),
      FieldDef('dedup.audio_adjustment.eq_bands', '均衡频点', FieldKind.chips,
          options: ['60', '80', '120', '250', '500', '800', '1500', '2500', '5000', '8000', '12000'],
          hint: '多点均衡频点(Hz),每版随机抽 2~3 个注入增益'),
      FieldDef('dedup.audio_adjustment.eq_gain', '均衡增益', FieldKind.range,
          sliderMin: -3, sliderMax: 3, unit: 'dB', hardMin: -6, hardMax: 6,
          hint: '{0,0}=关闭;任一频点 |增益|≥0.5dB 即接管上方低/高音增益'),
    ]),
    FieldGroup('音色处理', 'DSP 着色 · 音源分离 · AI 音色转换(引擎母带阶段执行,时长守恒)', [
      FieldDef('dedup.audio_timbre.enabled', '启用音色处理', FieldKind.bool,
          hint: '总开关;关闭时以下全部不生效,出片零开销'),
      FieldDef('dedup.audio_timbre.fallback', '失败回落', FieldKind.dropdown,
          options: ['dsp', 'original'],
          optionLabels: {'dsp': '回落纯 DSP 着色(推荐)', 'original': '回落完全原声'},
          hint: '分离/转换环境不可用时:dsp 保留 DSP 着色,original 连着色一起关闭'),
      FieldDef('dedup.audio_timbre.dsp_coloring.reverb_probability', '混响概率', FieldKind.slider,
          hint: '0=关闭;命中后按下方区间随机混响参数,扰动音频指纹'),
      FieldDef('dedup.audio_timbre.dsp_coloring.reverb_delay_ms', '混响延迟', FieldKind.range,
          sliderMin: 40, sliderMax: 90, hardMin: 10, hardMax: 500, unit: 'ms'),
      FieldDef('dedup.audio_timbre.dsp_coloring.reverb_decay', '混响衰减', FieldKind.range,
          sliderMin: 0.2, sliderMax: 0.5, hardMin: 0.05, hardMax: 0.9),
      FieldDef('dedup.audio_timbre.dsp_coloring.chorus_probability', '合唱概率', FieldKind.slider,
          hint: '0=关闭;合唱效果改变人声质感'),
      FieldDef('dedup.audio_timbre.dsp_coloring.eq_tilt_preset', '整轨 EQ 预设', FieldKind.dropdown,
          options: ['off', 'warm', 'bright', 'radio'],
          optionLabels: {'off': '关闭', 'warm': '温暖', 'bright': '明亮', 'radio': '电台'},
          hint: 'radio=电话音(高通+低通),改变频谱结构'),
      FieldDef('dedup.audio_timbre.stem_separation.enabled', '音源分离', FieldKind.bool,
          hint: 'Demucs 分离人声/伴奏,需引擎侧 sidecar 环境;无 GPU 自动回落 CPU(慢)'),
      FieldDef('dedup.audio_timbre.stem_separation.model', '分离模型', FieldKind.dropdown,
          options: ['htdemucs', 'htdemucs_ft'],
          optionLabels: {'htdemucs': 'htdemucs(快,推荐)', 'htdemucs_ft': 'htdemucs_ft(精,慢 4×)'}),
      FieldDef('dedup.audio_timbre.stem_separation.device', '分离设备', FieldKind.dropdown,
          options: ['auto', 'cuda', 'cpu'],
          optionLabels: {'auto': '自动(有 N 卡用 GPU)', 'cuda': '强制 GPU', 'cpu': '强制 CPU'}),
      FieldDef('dedup.audio_timbre.stem_separation.vocal_gain', '人声增益', FieldKind.range,
          sliderMin: 0.9, sliderMax: 1.1, hardMin: 0.5, hardMax: 2,
          hint: '分离后混回的人声轨增益,每版随机'),
      FieldDef('dedup.audio_timbre.stem_separation.bgm_gain', '伴奏增益', FieldKind.range,
          sliderMin: 0.85, sliderMax: 1.0, hardMin: 0.5, hardMax: 2,
          hint: '分离后混回的伴奏轨增益,每版随机'),
      FieldDef('dedup.audio_timbre.stem_separation.bgm_eq_tilt', '伴奏 EQ 倾斜', FieldKind.dropdown,
          options: ['off', 'warm', 'bright'],
          optionLabels: {'off': '关闭', 'warm': '温暖(压高)', 'bright': '明亮(提高)'},
          hint: '只动伴奏,人声保持自然'),
      FieldDef('dedup.audio_timbre.stem_separation.bgm_tempo_pct', '伴奏变速 %', FieldKind.slider,
          sliderMin: -10, sliderMax: 10,
          hint: '0=关闭;±10 内,伴奏变速后自动钉回原时长,音画不差'),
      FieldDef('dedup.audio_timbre.voice_conversion.enabled', 'AI 音色转换', FieldKind.bool,
          hint: 'Seed-VC 零样本转换人声音色,需 sidecar 环境+音色库;自动联动音源分离'),
      FieldDef('dedup.audio_timbre.voice_conversion.engine', '转换引擎', FieldKind.dropdown,
          options: ['seed_vc'], optionLabels: {'seed_vc': 'Seed-VC(零样本)'}),
      FieldDef('dedup.audio_timbre.voice_conversion.voice_library_dir', '音色库目录', FieldKind.text,
          hint: '相对引擎 exe 目录或绝对路径;库内 manifest.json 为唯一数据源'),
      FieldDef('dedup.audio_timbre.voice_conversion.voice_pick', '音色选取', FieldKind.dropdown,
          options: ['random', 'round_robin', 'fixed'],
          optionLabels: {'random': '随机', 'round_robin': '轮播', 'fixed': '固定'},
          hint: '每版从音色库选参考音色;fixed 须在下方填音色 id'),
      FieldDef('dedup.audio_timbre.voice_conversion.fixed_voice', '固定音色 id', FieldKind.text,
          hint: '仅选取=固定时生效;填 manifest.json 里的 id'),
      FieldDef('dedup.audio_timbre.voice_conversion.pitch_shift_semitones', '转换变调半音', FieldKind.slider,
          sliderMin: -6, sliderMax: 6,
          hint: '0=不变;转换后整体升降调,进一步远离原声纹'),
    ]),
    FieldGroup('编码扰动', '编码参数随机扰动', [
      FieldDef('dedup.encoding_variation.crf_candidates', 'CRF 选项', FieldKind.chips,
          options: ['26', '27', '28', '29', '30'], hint: '数值越小画质越高'),
      FieldDef('dedup.encoding_variation.gop_jitter', 'GOP 帧数随机', FieldKind.range,
          sliderMin: 0, sliderMax: 600, unit: '帧', rangeInteger: true, hardMax: 600,
          hint: '{0,0}=跟随编码器默认;开启后 I 帧间距在区间内随机,需保留最小文件体积门槛'),
    ]),
    FieldGroup('曲线与自然饱和度', '三点曲线调色 + 自然饱和度(与色彩抖动叠加)', [
      FieldDef('dedup.curves_and_vibrance.shadows_y', '暗部控制点 y', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('dedup.curves_and_vibrance.midtones_y', '中间调控制点 y', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('dedup.curves_and_vibrance.highlights_y', '亮部控制点 y', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
      FieldDef('dedup.curves_and_vibrance.vibrance', '自然饱和度', FieldKind.range,
          sliderMin: -1, sliderMax: 1, hint: '保护肤色的饱和度调整'),
    ]),
    FieldGroup('色彩平衡', '按源色偏自动补偿(抽帧分析平均色)', [
      FieldDef('dedup.color_balance.strength', '补偿强度', FieldKind.range,
          sliderMin: 0, sliderMax: 1),
    ]),
    FieldGroup('容器时长改写', '只改声明时长(mvhd/tkhd/mdhd),不动画面与文件内容', [
      FieldDef('dedup.container_duration.declared_duration_sec', '随机声明时长', FieldKind.range,
          sliderMin: 0, sliderMax: 25200, unit: '秒', hardMax: 86400,
          hint: '下限拖到 0 = 关闭;开启后每个版本在 [下限,上限] 内独立随机'),
    ]),
    FieldGroup('容器元数据', '只改容器元数据字节(拍摄时间/编码器串),不动画面与文件内容', [
      FieldDef('dedup.container_metadata.metadata_jitter', '随机化元数据', FieldKind.bool,
          hint: '伪装成常见相机/编码器串与随机拍摄时间,不含本工具特征'),
    ]),
    FieldGroup('显示矩阵', '修改容器显示矩阵，不改变编码画面', [
      FieldDef('dedup.display_matrix.zero_key_values', '矩阵关键值设置为0', FieldKind.bool,
          hint: '默认关闭；开启后将电影及所有轨道显示矩阵的两个缩放值设为0，部分播放器可能出现画面倾斜'),
    ]),
    FieldGroup('局部扰动', '时变块级扰动:每次 ≤3 帧、块边长 ≤8% 画面,正常播放不可察觉', [
      FieldDef('dedup.block_glitch.probability', '扰动启用概率', FieldKind.slider),
      FieldDef('dedup.block_glitch.count', '全片扰动次数', FieldKind.range,
          sliderMin: 0, sliderMax: 12, rangeInteger: true, hardMax: 16,
          hint: '{0,0}=不启用;每次扰动的落点/尺寸独立随机'),
      FieldDef('dedup.block_glitch.frames', '每次持续帧数', FieldKind.range,
          sliderMin: 1, sliderMax: 3, rangeInteger: true, hardMax: 3,
          hint: '抽参强制钳制 ≤3 帧(约0.1秒)'),
      FieldDef('dedup.block_glitch.size_ratio', '块边长占画面比例', FieldKind.range,
          sliderMin: 0.01, sliderMax: 0.08, hardMax: 0.08,
          hint: '抽参强制钳制 ≤0.08(不超过画面8%)'),
      FieldDef('dedup.block_glitch.mode', '扰动手法', FieldKind.dropdown,
          options: ['mosaic', 'black', 'bright', 'shift'],
          optionLabels: {'mosaic': '马赛克', 'black': '块刷黑', 'bright': '块增亮', 'shift': '水平错位'}),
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
  ConfigPage('encoding', '编码', '编码器与 GPU 色彩流水线(ffmpeg 已内置)', [
    FieldGroup('自动编码', '开启后按本机硬件实时指派编码器/档位/GPU 色彩流水线与超时,编码器组参数只读', [
      FieldDef('encoding.automatic_encoding.enabled', '自动编码', FieldKind.bool,
          hint: '开启后按本机实测编码器与 OpenCL 可用性指派;关闭则使用本页固化值'),
    ]),
    FieldGroup('编码器', 'NVIDIA 硬编或 x264 软编;硬编不可用或失败时自动回退 x264', [
      FieldDef('encoding.encoder.codec', '视频编码器', FieldKind.dropdown,
          options: ['h264_nvenc', 'h264_mf', 'libx264']),
      FieldDef('encoding.encoder.preset', '编码档位', FieldKind.text, hint: '如 p6 / slow'),
      FieldDef('encoding.gpu_color_pipeline.enabled', 'GPU 色彩流水线', FieldKind.bool,
          hint: '前提:本机探测到可用 OpenCL;探测失败自动回退 CPU 滤镜链'),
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
  ConfigPage('concurrency', '并发', '任务调度与 FFmpeg 线程参数(范围 1–64,随任务快照固化)', [
    FieldGroup('自动并发', '开启后按本机硬件实时指派并发,本页其余参数只读', [
      FieldDef('concurrency.automatic_concurrency.enabled', '自动并发', FieldKind.bool,
          hint: '开启后按本机 CPU/GPU/内存实时指派并发;关闭则使用本页固化值'),
    ]),
    FieldGroup('任务调度', '同时运行的任务数与单任务同时生成的版本数', [
      FieldDef('concurrency.task_scheduling.worker_count', '任务并发数', FieldKind.integer,
          hint: '1–64;同时运行的任务上限'),
      FieldDef('concurrency.task_scheduling.versions_per_task', '版本并发数', FieldKind.integer,
          hint: '1–64;单个任务同时生成的版本上限'),
    ]),
    FieldGroup('FFmpeg 线程', '每个 FFmpeg 进程的解码、滤镜与编码线程上限', [
      FieldDef('concurrency.ffmpeg_threads.decoder_threads', '解码线程数', FieldKind.integer,
          hint: '1–64;应用于每个输入'),
      FieldDef('concurrency.ffmpeg_threads.filter_threads', '普通滤镜线程数', FieldKind.integer,
          hint: '1–64;对应 -filter_threads'),
      FieldDef('concurrency.ffmpeg_threads.complex_filter_threads', '复杂滤镜线程数', FieldKind.integer,
          hint: '1–64;对应 -filter_complex_threads'),
      FieldDef('concurrency.ffmpeg_threads.encoder_threads', '编码线程数', FieldKind.integer,
          hint: '1–64;应用于输出编码器'),
    ]),
  ]),
];

/// 任务全局字段(归任务页顶部,不在配置页里)。
/// 全局默认值:创建任务时快照进任务参数,改它只影响之后新建的任务。
const runFields = [
  FieldDef('versions_per_process', '生成目标数', FieldKind.integer),
];

/// 版本管理页只展示配置参数的白名单:配置页字段顶层键 + 任务全局字段。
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

/// 任务级切片模式，与输入方式（自动识别/手动指定/自定义母版）相互独立。
enum TaskMode {
  standard,
  highlight;

  static TaskMode parse(Object? value) => switch (value) {
        'highlight' => TaskMode.highlight,
        _ => TaskMode.standard,
      };
}

/// 高光任务创建时固化的公开执行快照；不读取或合并当前全局高光配置。
class HighlightTaskSnapshot {
  final int version;
  final String analysisChain;
  final String modelExecution;
  final String scoreRoute;
  final String provider;
  final bool localVisionEnabled;
  final bool ambiguous;
  final HighlightFrozenExport? frozenExport;

  const HighlightTaskSnapshot({
    this.version = 0,
    this.analysisChain = '',
    this.modelExecution = '',
    this.scoreRoute = '',
    this.provider = '',
    this.localVisionEnabled = false,
    this.ambiguous = true,
    this.frozenExport,
  });

  /// schema2 中心执行契约;与旧 highlight 全量快照互斥,不做隐式升级。
  static HighlightTaskSnapshot _center(Map<String, dynamic> root) {
    final center = root['highlight_center_execution'];
    if (center is! Map) return const HighlightTaskSnapshot();
    final j = center.cast<String, dynamic>();
    if (j['schema'] is! int ||
        j['schema'] != 2 ||
        j['model_execution'] != 'center' ||
        j['score_route'] != 'center' ||
        (j['analysis_chain'] != 'audio_text_v1' &&
            j['analysis_chain'] != 'audio_text_stream_v1') ||
        j['audio_feature_schema'] != 'audio_features_v1' ||
        j['prompt_version'] != 'audio_text_prompt_v1' ||
        j['vision_enabled'] is! bool) {
      return const HighlightTaskSnapshot();
    }
    try {
      return HighlightTaskSnapshot(
        analysisChain: j['analysis_chain'] as String,
        modelExecution: 'center',
        scoreRoute: 'center',
        localVisionEnabled: j['vision_enabled'] == true,
        ambiguous: false,
        frozenExport: HighlightFrozenExport.fromJson(j['export']),
      );
    } on FormatException {
      return const HighlightTaskSnapshot();
    }
  }

  factory HighlightTaskSnapshot.fromParams(Object? source) {
    try {
      final decoded = source is String ? jsonDecode(source) : source;
      if (decoded is! Map) return const HighlightTaskSnapshot();
      final root = decoded.cast<String, dynamic>();
      if (root.containsKey('highlight_center_execution')) {
        // 中心与旧全量快照同时存在=身份不明,与引擎 CenterHighlightExecutionFromTask 一致。
        if (root.containsKey('highlight')) return const HighlightTaskSnapshot();
        return _center(root);
      }
      final highlight = root['highlight'];
      if (highlight is! Map) return const HighlightTaskSnapshot();
      final config = highlight.cast<String, dynamic>();
      final scoring = config['scoring'];
      final scoringMap = scoring is Map
          ? scoring.cast<String, dynamic>()
          : const <String, dynamic>{};
      final localVision = config['local_vision'];
      final chain = config['analysis_chain'] as String? ?? '';
      final provider = scoringMap['provider'] as String? ?? '';
      var execution = config['model_execution'] as String? ?? '';
      var route = config['score_route'] as String? ?? '';
      // 旧 Contact Sheet 快照没有路由字段，但其公开 Provider 能明确证明云端直连。
      final legacy = chain.isEmpty || chain == 'legacy_contact_sheet_v1';
      if (legacy && execution.isEmpty &&
          (provider == 'volcano' || provider == 'deepseek')) {
        execution = 'cloud';
        route = 'direct';
      }
      final version = (config['version'] as num?)?.toInt() ?? 0;
      final localValid = execution == 'local' &&
          route == 'loopback' &&
          provider == 'local' &&
          (chain == 'audio_text_v1' || chain == 'audio_text_stream_v1');
      final localVisionEnabled =
          localVision is Map && localVision['enabled'] == true;
      final cloudValid = execution == 'cloud' &&
          route == 'direct' &&
          (provider == 'volcano' || provider == 'deepseek') &&
          (chain == 'audio_text_v1' || legacy) &&
          !localVisionEnabled;
      return HighlightTaskSnapshot(
        version: version,
        analysisChain: chain,
        modelExecution: execution,
        scoreRoute: route,
        provider: provider,
        localVisionEnabled: localVisionEnabled,
        ambiguous: version < 1 || (!localValid && !cloudValid),
      );
    } catch (_) {
      return const HighlightTaskSnapshot();
    }
  }

  bool get isCenter => !ambiguous && modelExecution == 'center';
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
  final TaskMode taskMode;
  final int? actualPlanTotal; // null=高光目录尚未形成；0 是有效的零产出计划
  final HighlightTaskSnapshot? highlightSnapshot;
  const TaskInfo(this.id, this.name, this.srcDir, this.episodeRegex,
      this.episodeFiles, this.outDir, this.outName, this.status,
      this.target, this.done, this.failed,
      this.createdAt, this.startedAt, this.finishedAt, this.workdir,
      [this.workers = 0, this.masterFile = '', this.paramVersion = 0,
      this.taskMode = TaskMode.standard, this.actualPlanTotal,
      this.highlightSnapshot]);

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
        TaskMode.parse(j['task_mode']),
        (j['actual_plan_total'] as num?)?.toInt(),
        TaskMode.parse(j['task_mode']) == TaskMode.highlight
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

  String get taskModeLabel =>
      taskMode == TaskMode.highlight ? '高光切片' : '普通切片';

  bool get isHighlight => taskMode == TaskMode.highlight;

  bool get hasAmbiguousHighlightSnapshot =>
      isHighlight && (highlightSnapshot?.ambiguous ?? true);

  int get displayPlanTotal => actualPlanTotal ?? target;

  double get progress =>
      displayPlanTotal > 0 ? (done / displayPlanTotal).clamp(0.0, 1.0) : 0;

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

/// 锁定线索引条目(本机 sqlite param_locks;形状与管理版 ParamLockEntry 一致)。
/// 语义:客户端版本不高于 maxClientVersion 的任务固定读 version 的只读快照。
class ParamLockEntry {
  final int id;
  final String maxClientVersion;
  final int version; // 快照来源的参数版本号
  final int createdAt;
  final String actor;
  const ParamLockEntry(
    this.id,
    this.maxClientVersion,
    this.version,
    this.createdAt,
    this.actor,
  );

  factory ParamLockEntry.fromJson(Map<String, dynamic> j) => ParamLockEntry(
        (j['id'] as num?)?.toInt() ?? 0,
        j['max_client_version'] as String? ?? '',
        (j['version'] as num?)?.toInt() ?? 0,
        (j['created_at'] as num?)?.toInt() ?? 0,
        j['actor'] as String? ?? '',
      );
}

/// 单条锁定线详情(含完整 payload;只读查看与拷贝用,不可编辑、不可回滚)。
class ParamLockDetail {
  final int id;
  final String maxClientVersion;
  final int version;
  final int createdAt;
  final String actor;
  final Map<String, dynamic> payload;
  const ParamLockDetail(
    this.id,
    this.maxClientVersion,
    this.version,
    this.createdAt,
    this.actor,
    this.payload,
  );

  factory ParamLockDetail.fromJson(Map<String, dynamic> j) => ParamLockDetail(
        (j['id'] as num?)?.toInt() ?? 0,
        j['max_client_version'] as String? ?? '',
        (j['version'] as num?)?.toInt() ?? 0,
        (j['created_at'] as num?)?.toInt() ?? 0,
        j['actor'] as String? ?? '',
        ((j['payload'] as Map?) ?? const {}).cast<String, dynamic>(),
      );
}

const highlightAudioTextChain = 'audio_text_v1';
const highlightAudioTextStreamChain = 'audio_text_stream_v1';
const highlightLegacyChain = 'legacy_contact_sheet_v1';
const highlightAudioFeatureSchema = 'audio_features_v1';
const highlightAudioTextPrompt = 'audio_text_prompt_v1';
const highlightLocalBaseUrl = 'http://127.0.0.1:11434/v1';
const highlightLocalExecution = 'local';
const highlightLoopbackRoute = 'loopback';

/// 与管理版 highlight_params.dart / 服务端 params_defaults.json 的
/// highlight.analysis 默认表逐项一致，仅用于缺项回显与公开投影回退。
const highlightAnalysisDefaults = <String, Object>{
  'min_highlight_score': 0.60,
  'min_completeness_score': 0.70,
  'long_shot_step_sec': 10,
  'min_candidate_start_gap_sec': 5,
  'statement_pause_sec': 0.6,
  'max_context_expansion_sec': 8,
  'max_event_duration_sec': 136,
  'max_lead_sec': 0.12,
  'max_trail_sec': 0.20,
  'min_mean_word_probability': 0.5,
  'min_boundary_word_probability': 0.35,
  'duplicate_overlap_ratio': 0.5,
  'min_highlights_per_episode': 1,
  'max_highlights_per_episode': 5,
  'max_candidates_per_episode': 0,
  'candidate_workers': 2,
  'stream_window_sec': 30,
  'stream_step_sec': 2,
  'stream_stable_rounds': 2,
  'stream_timestamp_tolerance_sec': 0.20,
  'stream_finalize_delay_sec': 2,
  'vad_noise_floor_percentile': 20,
  'vad_enter_offset_db': 10,
  'vad_exit_offset_db': 6,
  'vad_absolute_enter_dbfs': -50,
  'vad_absolute_exit_dbfs': -55,
  'vad_enter_frames': 2,
  'vad_exit_frames': 3,
  'vad_min_speech_duration_sec': 0.06,
  'vad_merge_speech_gap_sec': 0.20,
  'vad_pause_threshold_sec': 0.35,
  'pitch_min_hz': 70,
  'pitch_max_hz': 350,
  'pitch_min_rms': 0.003,
  'pitch_min_confidence': 0.55,
  'pitch_max_zero_crossing_rate': 0.30,
  'overlap_min_consecutive_frames': 3,
  'overlap_min_confidence': 0.60,
};

/// 仅属于完整音频文本配置的扩展键；后端 AnalysisConfig 对这些键与
/// min_highlights_per_episode 使用 omitempty，零值不进入公开投影。
const highlightExtendedConfigKeys = <String>[
  'max_candidates_per_episode',
  'stream_window_sec',
  'stream_step_sec',
  'stream_stable_rounds',
  'stream_timestamp_tolerance_sec',
  'stream_finalize_delay_sec',
  'vad_noise_floor_percentile',
  'vad_enter_offset_db',
  'vad_exit_offset_db',
  'vad_absolute_enter_dbfs',
  'vad_absolute_exit_dbfs',
  'vad_enter_frames',
  'vad_exit_frames',
  'vad_min_speech_duration_sec',
  'vad_merge_speech_gap_sec',
  'vad_pause_threshold_sec',
  'pitch_min_hz',
  'pitch_max_hz',
  'pitch_min_rms',
  'pitch_min_confidence',
  'pitch_max_zero_crossing_rate',
  'overlap_min_consecutive_frames',
  'overlap_min_confidence',
];

const highlightExportDefaults = <String, Object>{'min': 3, 'max': 60};

class HighlightScoringConfig {
  final String provider;
  final String baseUrl;
  final String model;
  final int timeoutSec;
  final bool visionEnabled;

  const HighlightScoringConfig({
    this.provider = 'local',
    this.baseUrl = highlightLocalBaseUrl,
    this.model = '',
    this.timeoutSec = 120,
    this.visionEnabled = false,
  });

  factory HighlightScoringConfig.fromJson(Map<String, dynamic> j) =>
      HighlightScoringConfig(
        provider: j['provider'] as String? ?? 'local',
        baseUrl: j['base_url'] as String? ?? highlightLocalBaseUrl,
        model: j['model'] as String? ?? '',
        timeoutSec: (j['timeout_sec'] as num?)?.toInt() ?? 120,
        visionEnabled: j['vision_enabled'] as bool? ?? false,
      );

  Map<String, dynamic> toJson() => {
        'provider': provider,
        'base_url': baseUrl,
        'model': model,
        'timeout_sec': timeoutSec,
        'vision_enabled': visionEnabled,
      };
}

/// 可选本地视觉的公开 UI 投影。当前引擎未返回此字段时只用于编辑与门禁，
/// 不会声称已经持久化；独立 Key 也只经显式请求字段提交。
class HighlightLocalVisionConfig {
  final bool enabled;
  final String baseUrl;
  final String model;
  final int timeoutSec;
  final String secretRevision;

  const HighlightLocalVisionConfig({
    this.enabled = false,
    this.baseUrl = highlightLocalBaseUrl,
    this.model = '',
    this.timeoutSec = 120,
    this.secretRevision = '',
  });

  factory HighlightLocalVisionConfig.fromJson(Map<String, dynamic> j) =>
      HighlightLocalVisionConfig(
        enabled: j['enabled'] as bool? ?? false,
        baseUrl: j['base_url'] as String? ?? highlightLocalBaseUrl,
        model: j['model'] as String? ?? '',
        timeoutSec: (j['timeout_sec'] as num?)?.toInt() ?? 120,
        secretRevision: j['secret_revision'] as String? ?? '',
      );

  Map<String, dynamic> toJson() => {
        'enabled': enabled,
        'base_url': baseUrl,
        'model': model,
        'timeout_sec': timeoutSec,
        'secret_revision': secretRevision,
      };

  HighlightLocalVisionConfig copyWith({
    bool? enabled,
    String? baseUrl,
    String? model,
    int? timeoutSec,
    String? secretRevision,
  }) =>
      HighlightLocalVisionConfig(
        enabled: enabled ?? this.enabled,
        baseUrl: baseUrl ?? this.baseUrl,
        model: model ?? this.model,
        timeoutSec: timeoutSec ?? this.timeoutSec,
        secretRevision: secretRevision ?? this.secretRevision,
      );
}

String? validateHighlightLoopbackUrl(String raw, {String label = 'Base URL'}) {
  final value = raw.trim();
  if (value.isEmpty) return '$label 不能为空';
  try {
    final uri = Uri.parse(value);
    final host = uri.host.toLowerCase();
    if ((uri.scheme != 'http' && uri.scheme != 'https') ||
        uri.host.isEmpty ||
        uri.userInfo.isNotEmpty ||
        uri.hasQuery ||
        uri.hasFragment) {
      return '$label 须为不含凭据、query 或 fragment 的绝对 HTTP(S) URL';
    }
    if (host != 'localhost' && host != '127.0.0.1' && host != '::1') {
      return '$label 仅允许 localhost、127.0.0.1 或 ::1 回环地址';
    }
    // 访问 port 以触发 Dart 对非法端口的延迟解析。
    uri.port;
  } catch (_) {
    return '$label 不是有效 URL';
  }
  return null;
}

String? validateHighlightModel(String raw, {String label = '模型'}) {
  final value = raw.trim();
  if (value.isEmpty) return '$label不能为空，需显式填写';
  if (!RegExp(r'^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$').hasMatch(value)) {
    return '$label须为 1..256 位字母、数字或 . _ : / - 标识';
  }
  return null;
}

/// 版本化高光公开配置。密钥只通过独立请求字段提交，永不进入此快照。
class HighlightConfig {
  final int version;
  final Map<String, dynamic> local;
  final Map<String, dynamic> analysis;
  final Map<String, dynamic> export;
  final HighlightScoringConfig scoring;
  final String secretRevision;
  final String analysisChain;
  final String audioFeatureSchema;
  final String promptVersion;
  final String modelExecution;
  final String scoreRoute;
  final HighlightLocalVisionConfig localVision;
  final bool localVisionSupported;

  const HighlightConfig({
    this.version = 0,
    this.local = const {},
    this.analysis = const {},
    this.export = const {},
    this.scoring = const HighlightScoringConfig(),
    this.secretRevision = '',
    this.analysisChain = highlightAudioTextStreamChain,
    this.audioFeatureSchema = highlightAudioFeatureSchema,
    this.promptVersion = highlightAudioTextPrompt,
    this.modelExecution = 'local',
    this.scoreRoute = 'loopback',
    this.localVision = const HighlightLocalVisionConfig(),
    this.localVisionSupported = false,
  });

  factory HighlightConfig.fromJson(Map<String, dynamic> j) {
    final version = (j['version'] as num?)?.toInt() ?? 0;
    final fresh = version == 0;
    final vision = j['local_vision'];
    return HighlightConfig(
      version: version,
      local: (j['local'] as Map? ?? const {}).cast<String, dynamic>(),
      analysis: (j['analysis'] as Map? ?? const {}).cast<String, dynamic>(),
      export: (j['export'] as Map? ?? const {}).cast<String, dynamic>(),
      scoring: HighlightScoringConfig.fromJson(
          (j['scoring'] as Map? ?? const {}).cast<String, dynamic>()),
      secretRevision: j['secret_revision'] as String? ?? '',
      analysisChain: j['analysis_chain'] as String? ??
          (fresh ? highlightAudioTextStreamChain : ''),
      audioFeatureSchema: j['audio_feature_schema'] as String? ??
          (fresh ? highlightAudioFeatureSchema : ''),
      promptVersion:
          j['prompt_version'] as String? ?? (fresh ? highlightAudioTextPrompt : ''),
      modelExecution:
          j['model_execution'] as String? ?? (fresh ? 'local' : 'cloud'),
      scoreRoute: j['score_route'] as String? ?? (fresh ? 'loopback' : 'direct'),
      localVision: vision is Map
          ? HighlightLocalVisionConfig.fromJson(vision.cast<String, dynamic>())
          : const HighlightLocalVisionConfig(),
      localVisionSupported: j.containsKey('local_vision'),
    );
  }

  Map<String, dynamic> toJson() => {
        'version': version,
        'local': local,
        'analysis': analysis,
        if (export.isNotEmpty) 'export': export,
        'scoring': scoring.toJson(),
        'secret_revision': secretRevision,
        if (analysisChain.isNotEmpty) 'analysis_chain': analysisChain,
        if (audioFeatureSchema.isNotEmpty)
          'audio_feature_schema': audioFeatureSchema,
        if (promptVersion.isNotEmpty) 'prompt_version': promptVersion,
        if (modelExecution.isNotEmpty) 'model_execution': modelExecution,
        if (scoreRoute.isNotEmpty) 'score_route': scoreRoute,
        if (localVisionSupported) 'local_vision': localVision.toJson(),
      };

  bool get isLocal => modelExecution == 'local';
  bool get isLegacy =>
      analysisChain.isEmpty || analysisChain == highlightLegacyChain;
  bool get isStreaming => analysisChain == highlightAudioTextStreamChain;

  /// 旧链、批处理链、非本地执行路由或携带视觉字段的配置都必须经用户显式修订：
  /// 界面已不提供换链/换路由入口，而引擎刻意不静默迁移已存链(保旧 Ref 哈希)，
  /// 修订按钮是唯一出路。
  bool get needsRevision =>
      isLegacy ||
      analysisChain == highlightAudioTextChain ||
      modelExecution != highlightLocalExecution ||
      scoreRoute != highlightLoopbackRoute ||
      scoring.visionEnabled;

  HighlightConfig copyWith({
    Map<String, dynamic>? local,
    Map<String, dynamic>? analysis,
    Map<String, dynamic>? export,
    HighlightScoringConfig? scoring,
    String? analysisChain,
    String? audioFeatureSchema,
    String? promptVersion,
    String? modelExecution,
    String? scoreRoute,
    String? secretRevision,
    HighlightLocalVisionConfig? localVision,
    bool? localVisionSupported,
  }) =>
      HighlightConfig(
        version: version,
        local: local ?? this.local,
        analysis: analysis ?? this.analysis,
        export: export ?? this.export,
        scoring: scoring ?? this.scoring,
        secretRevision: secretRevision ?? this.secretRevision,
        analysisChain: analysisChain ?? this.analysisChain,
        audioFeatureSchema: audioFeatureSchema ?? this.audioFeatureSchema,
        promptVersion: promptVersion ?? this.promptVersion,
        modelExecution: modelExecution ?? this.modelExecution,
        scoreRoute: scoreRoute ?? this.scoreRoute,
        localVision: localVision ?? this.localVision,
        localVisionSupported: localVisionSupported ?? this.localVisionSupported,
      );

  /// 与后端 Config.Ref() 相同的公开字段投影；秘密和本机路径不参与摘要。
  /// 后端若显式返回 config_sha256，配置响应会优先采用该权威值。
  Map<String, dynamic> publicReferenceJson() {
    Object? localValue(String key, Object? fallback) =>
        local.containsKey(key) ? local[key] : fallback;
    Object? analysisValue(String key, Object? fallback) =>
        analysis.containsKey(key) ? analysis[key] : fallback;
    final localRef = <String, dynamic>{
      'subtitle_enabled': localValue('subtitle_enabled', true),
      'transcript_cache_dir': '',
      'whisper_cli_path': '',
      'whisper_model_path': '',
      'vad_model_path': '',
      'whisper_threads': localValue('whisper_threads', 4),
      'scene_threshold': localValue('scene_threshold', 0.3),
    };
    final analysisRef = <String, dynamic>{};
    // 后端对 min_highlights_per_episode 与全部扩展键使用 omitempty：
    // 零值不进入 canonical 投影，旧配置（无流式字段）的哈希语义保持不变。
    final omitZeroKeys = <String>{
      'min_highlights_per_episode',
      ...highlightExtendedConfigKeys,
    };
    for (final entry in highlightAnalysisDefaults.entries) {
      final value = analysisValue(entry.key, entry.value);
      if (omitZeroKeys.contains(entry.key) && value is num && value == 0) {
        continue;
      }
      analysisRef[entry.key] = value;
    }
    // 评分选择开关同属 analysis 域：反向 bool + omitempty，关闭态不进 canonical 投影。
    if (analysis['scoring_selection_disabled'] == true) {
      analysisRef['scoring_selection_disabled'] = true;
    }
    final exportDuration = export['export_duration_seconds'] as Map? ?? const {};
    Object? exportValue(String key, Object fallback) =>
        exportDuration.containsKey(key) ? exportDuration[key] : fallback;
    return <String, dynamic>{
      'version': version,
      'local': localRef,
      'analysis': analysisRef,
      if (export.isNotEmpty)
        'export': {
          'export_duration_seconds': {
            'min': exportValue('min', 3),
            'max': exportValue('max', 60),
            'default': exportValue('default', 60),
          },
        },
      'scoring': scoring.toJson(),
      'secret_revision': '',
      if (analysisChain.isNotEmpty) 'analysis_chain': analysisChain,
      if (audioFeatureSchema.isNotEmpty)
        'audio_feature_schema': audioFeatureSchema,
      if (promptVersion.isNotEmpty) 'prompt_version': promptVersion,
      if (modelExecution.isNotEmpty) 'model_execution': modelExecution,
      if (scoreRoute.isNotEmpty) 'score_route': scoreRoute,
      if (localVisionSupported)
        'local_vision': localVision.copyWith(secretRevision: '').toJson(),
    };
  }

  String get publicSHA256 =>
      sha256.convert(utf8.encode(jsonEncode(publicReferenceJson()))).toString();
}

class HighlightConfigResponse {
  final HighlightConfig config;
  final bool apiKeySet;
  final bool localVisionApiKeySet;
  final String sha256;

  const HighlightConfigResponse(
    this.config,
    this.apiKeySet, {
    this.localVisionApiKeySet = false,
    this.sha256 = '',
  });

  String get publicSHA256 => sha256.isNotEmpty ? sha256 : config.publicSHA256;

  factory HighlightConfigResponse.fromJson(Map<String, dynamic> j) {
    final config = j['config'];
    if (config is! Map) {
      throw const FormatException('高光配置响应缺少 config');
    }
    final ref = j['config_ref'];
    final refHash = ref is Map ? ref['sha256'] as String? ?? '' : '';
    final directHash = j['config_sha256'] as String? ??
        j['sha256'] as String? ??
        '';
    return HighlightConfigResponse(
      HighlightConfig.fromJson(config.cast<String, dynamic>()),
      j['api_key_set'] as bool? ?? false,
      localVisionApiKeySet: j['local_vision_api_key_set'] as bool? ?? false,
      sha256: directHash.isNotEmpty ? directHash : refHash,
    );
  }
}
