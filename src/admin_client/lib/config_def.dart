// 与 Go 侧 config.json 完全一致的字典模型 + 声明式字段定义。
// 不做强类型镜像,保证与 internal/config 格式零偏差(round-trip 无损)。
// 本文件为 dev_client/frontend/lib/models.dart 配置定义段的独立副本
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
  node[parts.last] = value;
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
  final String? rangeMaxKey;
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
    this.rangeMaxKey,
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
  const FieldGroup(this.title, this.caption, this.fields);
}

/// 预植字体(随安装包进引擎 fonts/ 目录)。与仓根 fonts/manifest.json 的 file
/// 列表逐字一致;增删字体须两侧同步,并重跑 installer/fetch_fonts.ps1 与发版。
const bundledFontFiles = [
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
];

/// 字体下拉选项值 → 显示名;'' 是「留空跟随全局字体」。
const bundledFontLabels = {
  '': '默认(全局字体)',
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
};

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

/// 配置页可编辑的顶层键集合(payload 其余顶层键为任务/引擎字段,非配置参数)。
final Set<String> configTopKeys = {
  for (final p in configPages)
    for (final g in p.groups)
      for (final f in g.fields) f.key.split('.').first,
};

/// 与 Go Config 叶字段一一对应(环境项 env.* 为引擎内置默认,不进界面)。
/// 「项目」五字段(project/src_dir/episode_regex/out_dir/out_name)不由配置页编辑:
/// 前四个由任务向导按任务录入;out_name 由引擎按项目名派生(项目名-{task}-{seq:03d}.mp4,{task}=批次号=任务 ID)。
/// 管理端编辑的是服务端 params payload(与 dev config.json 同构),顶层任务字段/env 由 JSON 页管理。
final configPages = <ConfigPage>[
  ConfigPage('concat', '母版', '拼接母带与重叠检测参数(本机可调,随任务快照固化)', [
    FieldGroup('拼接', '按序拼接为目标长度的母带', [
      FieldDef(
        'concat.target_length',
        '拼接目标长度(秒)',
        FieldKind.decimal,
        hint: '≤0 拼全剧',
      ),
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
      FieldDef(
        'clip.mode',
        '裁剪模式',
        FieldKind.dropdown,
        options: ['full', 'window', 'shuffle'],
        hint: 'full=全长 / window=窗口 / shuffle=乱序重组',
      ),
      FieldDef(
        'clip.target_min',
        '窗口模式截取区间',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 900,
        unit: '秒',
        rangeMaxKey: 'clip.target_max',
        rangeInteger: true,
        expandableRange: true,
        hardMax: 86400,
      ),
      FieldDef('clip.head_trim_max', '全长模式片头最大裁剪(秒)', FieldKind.decimal),
      FieldDef(
        'clip.shuffle_segments',
        '乱序重组段数',
        FieldKind.range,
        sliderMin: 2,
        sliderMax: 20,
        hardMax: 100,
        hint: '仅 shuffle 模式生效;段数与总长在截取区间内随机',
      ),
    ]),
  ]),
  ConfigPage('dedup', '去重', '多维深度去重(本机可调,随任务快照固化)', [
    FieldGroup('几何变换', '像素 / 缩放 / 旋转 / 帧率', [
      FieldDef(
        'params.pixel_shift',
        '像素偏移',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 18,
        unit: 'px',
        hardMax: 64,
      ),
      FieldDef(
        'params.scale_jitter',
        '缩放抖动 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 0.05,
        hardMax: 0.5,
      ),
      FieldDef(
        'params.rotate_max',
        '旋转幅度 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 2,
        unit: '°',
        hardMax: 180,
      ),
      FieldDef('params.rotate_prob', '旋转启用概率', FieldKind.slider),
      FieldDef(
        'params.fps_choices',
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
    ]),
    FieldGroup('色彩微调', '色彩抖动 / 色调 / 色温', [
      FieldDef(
        'params.eq_jitter',
        '色彩抖动 ±(饱和/对比/亮度/伽马)',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 0.1,
        hardMax: 1,
      ),
      FieldDef(
        'params.hue_max',
        '色调幅度 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 5,
        hardMax: 180,
      ),
      FieldDef('params.hue_prob', '色调启用概率', FieldKind.slider),
      FieldDef('params.color_temp_prob', '色温启用概率', FieldKind.slider),
      FieldDef(
        'params.ct_temperature',
        '色温温度',
        FieldKind.range,
        sliderMin: 1000,
        sliderMax: 10000,
        unit: 'K',
        hardMax: 40000,
      ),
      FieldDef(
        'params.ct_mix',
        '色温混合',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
    ]),
    FieldGroup('噪点扰动', '三成分时域相关模型(细噪+低频场+热像素)', [
      FieldDef('params.noise_prob', '噪点启用概率', FieldKind.slider),
      FieldDef(
        'params.noise_strength',
        '噪点强度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 6,
        rangeInteger: true,
        hardMax: 8,
        hint: '掷中启用概率后在区间内取整;上限 0 等价全局关闭噪点',
      ),
      FieldDef(
        'params.noise_temporal_bucket',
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
        'params.noise_lowfreq_share',
        '低频场占比',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 0.3,
        hardMax: 0.5,
        hint: '大尺度低频噪点在总噪点中的占比;上下限均 0=内置默认 0.13',
      ),
      FieldDef(
        'params.noise_hot_density',
        '热像素密度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 0.0005,
        hardMax: 0.001,
        hint: '每像素每帧出现热像素的概率;上下限均 0=内置默认 2e-4',
      ),
    ]),
    FieldGroup('音频微调', '微变速 · 增益 · CRF', [
      FieldDef(
        'params.atempo_jitter',
        '音画同步微变速 ±',
        FieldKind.slider,
        sliderMin: 0,
        sliderMax: 0.01,
        hardMax: 0.1,
        hint: '音频变速时画面时间轴同系数缩放,音画保持同步',
      ),
      FieldDef(
        'params.audio_gain',
        '低/高音增益',
        FieldKind.range,
        sliderMin: -6,
        sliderMax: 6,
        unit: 'dB',
        hardMin: -30,
        hardMax: 30,
      ),
      FieldDef(
        'params.crf_choices',
        'CRF 选项',
        FieldKind.chips,
        options: ['26', '27', '28', '29', '30'],
        hint: '数值越小画质越高',
      ),
    ]),
    FieldGroup('曲线与自然饱和度', '三点曲线调色 + 自然饱和度(与色彩抖动叠加)', [
      FieldDef(
        'params.curves_y0',
        '暗部控制点 y',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
      FieldDef(
        'params.curves_mid',
        '中间调控制点 y',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
      FieldDef(
        'params.curves_y1',
        '亮部控制点 y',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
      FieldDef(
        'params.vibrance',
        '自然饱和度',
        FieldKind.range,
        sliderMin: -1,
        sliderMax: 1,
        hint: '保护肤色的饱和度调整',
      ),
    ]),
    FieldGroup('色彩平衡', '按源色偏自动补偿(抽帧分析平均色)', [
      FieldDef(
        'params.colorbalance_strength',
        '补偿强度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
      ),
    ]),
    FieldGroup('容器时长改写', '只改声明时长(mvhd/tkhd/mdhd),不动画面与文件内容', [
      FieldDef(
        'params.declared_duration',
        '随机声明时长',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 25200,
        unit: '秒',
        hardMax: 86400,
        hint: '下限拖到 0 = 关闭;开启后每个版本在 [下限,上限] 内独立随机',
      ),
    ]),
  ]),
  ConfigPage('texts', '色带', '色带与文字层独立开关;厚度/透明度/字号按区间每版本随机', [
    FieldGroup('上色带', '顶部色带;与文字层独立,关闭只不绘色带', [
      FieldDef('params.band_top_enable', '启用上色带', FieldKind.bool),
      FieldDef(
        'params.bar_top_height_auto',
        '自动厚度',
        FieldKind.bool,
        hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效',
      ),
      FieldDef(
        'params.bar_top_height',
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
        'params.bar_top_alpha',
        '色带透明度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
        hint: '0=不绘色带',
      ),
      FieldDef(
        'colors.bar_top',
        '色带颜色库',
        FieldKind.colorlist,
        hint: '点色块编辑,悬停 × 删除',
      ),
    ]),
    FieldGroup('下色带', '底部色带;与文字层独立,关闭只不绘色带', [
      FieldDef('params.band_bottom_enable', '启用下色带', FieldKind.bool),
      FieldDef(
        'params.bar_bottom_height_auto',
        '自动厚度',
        FieldKind.bool,
        hint: '厚度=当版本启用文字层字号之和×随机系数(1.3~1.8);开启后厚度滑杆不生效',
      ),
      FieldDef(
        'params.bar_bottom_height',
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
        'params.bar_bottom_alpha',
        '色带透明度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 1,
        hint: '0=不绘色带',
      ),
      FieldDef(
        'colors.bar_bottom',
        '色带颜色库',
        FieldKind.colorlist,
        hint: '点色块编辑,悬停 × 删除',
      ),
    ]),
    FieldGroup('标题', '上/下标题独立开关;样式与文案库两类共享(此组为标题类)', [
      FieldDef(
        'params.top_title_enable',
        '启用上标题',
        FieldKind.bool,
        hint: '顶部区域标题在上、滚动在下',
      ),
      FieldDef(
        'params.bottom_title_enable',
        '启用下标题',
        FieldKind.bool,
        hint: '底部区域滚动在上、标题在下',
      ),
      FieldDef(
        'params.top_font_size',
        '标题字号',
        FieldKind.range,
        sliderMin: 12,
        sliderMax: 36,
        hardMin: 1,
        hardMax: 200,
        rangeInteger: true,
      ),
      FieldDef(
        'params.top_font_file',
        '标题字体',
        FieldKind.dropdown,
        options: ['', ...bundledFontFiles],
        optionLabels: bundledFontLabels,
        hint: '预植字体随安装包进引擎 fonts/ 目录;留空跟随全局字体',
      ),
      FieldDef('params.top_font_bold', '标题加粗', FieldKind.bool),
      FieldDef(
        'params.top_font_stroke',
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
        'colors.top_font',
        '标题颜色库',
        FieldKind.colorlist,
        hint: '标题文字颜色=本库+当次本侧色带颜色 共 N+1 选 1',
      ),
      FieldDef(
        'params.top_scroll_speed',
        '标题滚动速度',
        FieldKind.range,
        sliderMin: 0,
        sliderMax: 300,
        unit: 'px/s',
        hardMin: 0,
        hardMax: 5000,
        hint: '上限 0=静止(标题固定于左上角)',
      ),
      FieldDef('texts.top', '标题文案库(每行一条)', FieldKind.multiline),
    ]),
    FieldGroup('滚动字幕', '上/下滚动独立开关;样式与文案库两类共享(此组为滚动类)', [
      FieldDef(
        'params.top_scroll_enable',
        '启用上滚动',
        FieldKind.bool,
        hint: '顶部区域标题在上、滚动在下',
      ),
      FieldDef(
        'params.bottom_scroll_enable',
        '启用下滚动',
        FieldKind.bool,
        hint: '底部区域滚动在上、标题在下',
      ),
      FieldDef(
        'params.scroll_font_size',
        '滚动字幕字号',
        FieldKind.range,
        sliderMin: 12,
        sliderMax: 40,
        hardMin: 1,
        hardMax: 200,
        rangeInteger: true,
      ),
      FieldDef(
        'params.scroll_font_file',
        '滚动字幕字体',
        FieldKind.dropdown,
        options: ['', ...bundledFontFiles],
        optionLabels: bundledFontLabels,
        hint: '预植字体随安装包进引擎 fonts/ 目录;留空跟随全局字体',
      ),
      FieldDef('params.scroll_font_bold', '滚动字幕加粗', FieldKind.bool),
      FieldDef(
        'params.scroll_font_stroke',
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
        'colors.scroll_font',
        '滚动字幕颜色库',
        FieldKind.colorlist,
        hint: '滚动文字颜色=本库+当次本侧色带颜色 共 N+1 选 1',
      ),
      FieldDef(
        'params.scroll_speed',
        '滚动速度',
        FieldKind.range,
        sliderMin: 20,
        sliderMax: 300,
        unit: 'px/s',
        hardMin: 0,
        hardMax: 5000,
      ),
      FieldDef('texts.scroll', '滚动文案库(每行一条)', FieldKind.multiline),
    ]),
  ]),
  ConfigPage('encode', '编码', '编码器与 GPU 色彩流水线(ffmpeg 已内置)', [
    FieldGroup('自动编码', '开启后服务器按各机上报硬件指派编码器/档位/GPU 色彩流水线,编码器组参数只读', [
      FieldDef(
        'encode.auto_encode',
        '自动编码',
        FieldKind.bool,
        hint: '开启后按各机实测编码器与 OpenCL 可用性动态指派;关闭则所有客户端共用下方固化值',
      ),
    ]),
    FieldGroup('编码器', 'NVIDIA 硬编或 x264 软编;硬编不可用或失败时自动回退 x264', [
      FieldDef(
        'encode.codec',
        '视频编码器',
        FieldKind.dropdown,
        options: ['h264_nvenc', 'h264_mf', 'libx264'],
      ),
      FieldDef('encode.preset', '编码档位', FieldKind.text, hint: '如 p6 / slow'),
      FieldDef(
        'encode.gpu_chain',
        'GPU 色彩流水线',
        FieldKind.bool,
        hint: '开启后色彩/色带/噪点在 GPU 单 kernel 一次算完;客户端 OpenCL 不可用时自动回退 CPU 滤镜链',
      ),
      FieldDef('encode.timeout', '单条超时(秒)', FieldKind.integer,
          hint: '自动并发/自动编码开启时按版本并发数自动放大'),
    ]),
  ]),
  ConfigPage('spec', '规格', '产出码率与体积要求(全网统一)', [
    FieldGroup('产出规格', '码率与体积要求,全网统一', [
      FieldDef('spec.bitrate', '码率', FieldKind.text, hint: '如 4000k'),
      FieldDef('spec.maxrate', '峰值码率', FieldKind.text),
      FieldDef('spec.bufsize', '缓冲', FieldKind.text),
      FieldDef('spec.audio_bitrate', '音频码率', FieldKind.text),
      FieldDef('spec.audio_sample_rate', '音频采样率', FieldKind.integer),
      FieldDef('spec.min_size_mb', '最小产物(MB)', FieldKind.integer),
    ]),
  ]),
  ConfigPage('concurrency', '并发', '任务调度与 FFmpeg 线程参数(范围 1–64,由用户版请求服务器下发)', [
    FieldGroup('自动并发', '开启后服务器按各机上报硬件指派并发,本页其余参数只读', [
      FieldDef(
        'concurrency.auto_concurrency',
        '自动并发',
        FieldKind.bool,
        hint: '开启后服务器按各机上报的 CPU/GPU/内存指派并发;关闭则所有客户端共用本页固化值',
      ),
    ]),
    FieldGroup('任务调度', '同时运行的任务数与单任务同时生成的版本数', [
      FieldDef(
        'concurrency.task_workers',
        '任务并发数',
        FieldKind.integer,
        hint: '1–64;同时运行的任务上限',
      ),
      FieldDef(
        'concurrency.version_workers',
        '版本并发数',
        FieldKind.integer,
        hint: '1–64;单个任务同时生成的版本上限',
      ),
    ]),
    FieldGroup('FFmpeg 线程', '每个 FFmpeg 进程的解码、滤镜与编码线程上限', [
      FieldDef(
        'concurrency.ffmpeg_decoder_threads',
        '解码线程数',
        FieldKind.integer,
        hint: '1–64;应用于每个输入',
      ),
      FieldDef(
        'concurrency.ffmpeg_filter_threads',
        '普通滤镜线程数',
        FieldKind.integer,
        hint: '1–64;对应 -filter_threads',
      ),
      FieldDef(
        'concurrency.ffmpeg_filter_complex_threads',
        '复杂滤镜线程数',
        FieldKind.integer,
        hint: '1–64;对应 -filter_complex_threads',
      ),
      FieldDef(
        'concurrency.ffmpeg_encoder_threads',
        '编码线程数',
        FieldKind.integer,
        hint: '1–64;应用于输出编码器',
      ),
    ]),
  ]),
];
