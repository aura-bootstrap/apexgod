import 'dart:convert';

import 'highlight_models.dart';

export 'highlight_models.dart';
export 'highlight_export_models.dart';

/// 与 assets/fonts/manifest.json 的 file 列表逐字一致。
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
  final String? caption; // 标题行旁灰字简释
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
      this.caption,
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
/// 自动适配字号有效值:显式 auto_fit_font_size 优先;旧配置缺省时按 font_size<=0 推导,
/// 与引擎 font_size=0 即自动适配的历史语义保持一致。
bool subtitleAutoFitEffective(Map<String, dynamic> cfg) {
  final explicit = getPath(cfg, 'subtitle.style.auto_fit_font_size');
  if (explicit != null) return explicit == true;
  final size = getPath(cfg, 'subtitle.style.font_size');
  return size is! num || size <= 0;
}

bool fieldDisabled(Map<String, dynamic> cfg, String key) {
  if (key.startsWith('subtitle.')) {
    if (key == 'subtitle.processing.mode') return false;
    final mode = getPath(cfg, 'subtitle.processing.mode');
    if (key.startsWith('subtitle.detection.')) return mode == 'off';
    if (mode != 'remaster') return true;
    if (key == 'subtitle.style.font_file') {
      return getPath(cfg, 'subtitle.style.override_font') != true;
    }
    if (key == 'subtitle.style.font_size') {
      return subtitleAutoFitEffective(cfg);
    }
  }
  if (key == 'master.cropping.window_duration_sec') {
    return getPath(cfg, 'master.cropping.mode') == 'full';
  }
  if (key == 'master.bookends.intro_path') {
    return getPath(cfg, 'master.bookends.intro_enabled') != true;
  }
  if (key == 'master.bookends.outro_path') {
    return getPath(cfg, 'master.bookends.outro_enabled') != true;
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
/// 界面开启(UI 左侧栏可见)的配置页集合。
/// 语义:开启的页 = 本地管理该节配置,执行批次任务时本地值覆盖服务端下发的同名字段
/// (合并见后端 config.MergeCore / LocalOverrideSections,两边须保持一致);
/// 关闭的页 = 服务端托管,本地不存不编,侧栏不可见。远端服务器始终保留全配置。
/// 当前开放裁剪模式、截取区间、首尾拼接、「蒙版」与「高光」配置;
/// 前段仅这六叶本地优先,assembly/overlap_detection 及其余 master 字段仍由服务器托管。
/// 高光页(highlight)是管理版高光配置 UI 的可编辑子集:分区标题/字段控件与管理版
/// 同构,仅暴露可本地覆盖项(质量门槛/候选窗口/成片时长/评分开关),落 config.json
/// 本地投影(highlight.quality/export),执行时本地值恒胜服务器下发(见后端
/// config.MergeCore / ApplyHighlightLocalOverride)。本机 Whisper 路径与模型中心
/// 不属管理版配置 UI,不在本页呈现。
const kEnabledConfigNavIds = <String>{'master', 'overlay', 'highlight', 'subtitle'};

final configPages = <ConfigPage>[
  ConfigPage('master', '前段', '裁剪与片头片尾本地可编辑', [
    FieldGroup('裁剪', '完整视频 / 连续窗口 / 随机分段', [
      FieldDef('master.cropping.mode', '裁剪模式', FieldKind.dropdown,
          options: ['full', 'window', 'shuffle'],
          optionLabels: {
            'full': '完整视频（不裁剪）',
            'window': '连续窗口',
            'shuffle': '随机分段',
          },
          hint: '完整视频保留全部时间轴；连续窗口截取一段；随机分段选取多段后拼接'),
      FieldDef('master.cropping.window_duration_sec', '截取时长区间', FieldKind.range,
          hint: '连续窗口和随机分段使用此区间；完整视频不受此项限制',
          sliderMin: 0, sliderMax: 900, unit: '秒', rangeInteger: true,
          expandableRange: true, hardMax: 86400),
    ], section: '取段'),
    FieldGroup('片头片尾拼接', '片头、片尾可独立启用或同时启用，保留所选视频的音频', [
      FieldDef('master.bookends.intro_enabled', '拼接片头', FieldKind.bool),
      FieldDef('master.bookends.intro_path', '片头视频', FieldKind.path,
          hint: '本地视频路径，拼接到正文之前'),
      FieldDef('master.bookends.outro_enabled', '拼接片尾', FieldKind.bool),
      FieldDef('master.bookends.outro_path', '片尾视频', FieldKind.path,
          hint: '本地视频路径，拼接到正文之后'),
    ], section: '拼接'),
  ]),
  ConfigPage('highlight', '高光', '高光任务参数,仅对新建高光任务生效', [
    // 分区标题/字段控件与管理版高光配置页同构(用户版仅暴露可本地覆盖子集);
    // 分组字段留空,实际控件由配置页注入管理版同款分区组件(见 config_page)。
    // 本机 Whisper 路径/模型中心不属管理版配置 UI,不在本页呈现。
    FieldGroup('导出时长策略', '成片时长区间同时决定候选窗口上下限', []),
    FieldGroup('质量与选取', '评分门槛与每集选取数量', []),
  ]),
  ConfigPage('subtitle', '字幕', '新建任务默认使用的字幕处理、台词文本与预植字体', [
    FieldGroup('处理模式', '默认保留原字幕；仅去字幕不生成新台词，重做字幕生成并烧录新字幕', [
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
    FieldGroup('检测与修复', '本地模型中心提供字幕检测模型与修复引擎', [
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
      FieldDef('subtitle.style.auto_fit_font_size', '自动适配字幕大小', FieldKind.bool,
          hint: '开启后按画面尺寸自动适配字号（宽高分别钳制），无需拖动选择'),
      FieldDef('subtitle.style.font_size', '字幕字号', FieldKind.slider,
          sliderMin: 12, sliderMax: 96, unit: 'px', rangeInteger: true,
          hint: '仅在关闭自动适配字幕大小时生效'),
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
      FieldDef('overlay.title.font_file', '标题字体', FieldKind.dropdown,
          options: ['', ...bundledFontFiles], optionLabels: bundledFontLabels,
          hint: '预植字体随安装包进引擎 fonts/ 目录;留空用内置默认字体'),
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
      FieldDef('overlay.scrolling_text.font_file', '滚动字幕字体', FieldKind.dropdown,
          options: ['', ...bundledFontFiles], optionLabels: bundledFontLabels,
          hint: '预植字体随安装包进引擎 fonts/ 目录;留空用内置默认字体'),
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

/// 历史任务的字幕五叶只读快照，不包含 detection/output 或高级样式；
/// 显式 false/none 在快照读取往返中保留，新建任务不再发送此对象。
class SubtitleTaskOptions {
  static const defaultFontFile = 'SourceHanSansCN-Regular.otf';
  static const off = SubtitleTaskOptions();

  final String mode; // off | remove | remaster
  final String inpaintMode;
  final String ocrModel;
  final String conversion; // none | s2t | t2s
  final bool rewrite;
  final bool overrideFont;
  final String fontFile;

  const SubtitleTaskOptions({
    this.mode = 'off',
    this.inpaintMode = 'sttn-auto',
    this.ocrModel = 'PP_OCRv5_SERVER',
    this.conversion = 'none',
    this.rewrite = false,
    this.overrideFont = false,
    this.fontFile = defaultFontFile,
  });

  static bool validFontID(String value) =>
      value.isNotEmpty &&
      value.trim() == value &&
      value != '.' &&
      value != '..' &&
      !value.contains('..') &&
      !value.contains('/') &&
      !value.contains('\\');

  factory SubtitleTaskOptions.fromJson(Map<String, dynamic>? json) {
    if (json == null) return off;
    final text = json['text'];
    final style = json['style'];
    final detection = json['detection'];
    final textMap = text is Map ? text.cast<String, dynamic>() : const <String, dynamic>{};
    final styleMap = style is Map ? style.cast<String, dynamic>() : const <String, dynamic>{};
    final detectionMap = detection is Map ? detection.cast<String, dynamic>() : const <String, dynamic>{};
    final processing = json['processing'];
    final rawMode = processing is Map ? processing['mode'] : null;
    final rawInpaintMode = detectionMap['inpaint_mode'];
    final rawOCRModel = detectionMap['ocr_model'];
    final rawConversion = textMap['conversion'];
    final rawFont = styleMap['font_file'];
    return SubtitleTaskOptions(
      mode: const {'off', 'remove', 'remaster'}.contains(rawMode) ? rawMode as String : 'off',
      inpaintMode: const {'sttn-auto', 'sttn-det', 'lama', 'propainter', 'opencv'}.contains(rawInpaintMode)
          ? rawInpaintMode as String
          : 'sttn-auto',
      ocrModel: const {'PP_OCRv5_MOBILE', 'PP_OCRv5_SERVER'}.contains(rawOCRModel)
          ? rawOCRModel as String
          : 'PP_OCRv5_SERVER',
      conversion: const {'none', 's2t', 't2s'}.contains(rawConversion)
          ? rawConversion as String
          : 'none',
      rewrite: textMap['rewrite'] == true,
      overrideFont: styleMap['override_font'] == true,
      fontFile: rawFont is String && validFontID(rawFont) ? rawFont : defaultFontFile,
    );
  }

  /// params_json 是引擎保存的原始快照字符串；旧任务、空值和坏 JSON 均只读
  /// 解释为 off，绝不回写或重组原快照。
  factory SubtitleTaskOptions.fromParams(Object? params) {
    Map<String, dynamic>? root;
    if (params is Map) {
      root = params.cast<String, dynamic>();
    } else if (params is String && params.isNotEmpty) {
      try {
        final decoded = jsonDecode(params);
        if (decoded is Map) root = decoded.cast<String, dynamic>();
      } catch (_) {}
    }
    final subtitle = root?['subtitle'];
    return subtitle is Map
        ? SubtitleTaskOptions.fromJson(subtitle.cast<String, dynamic>())
        : off;
  }

  Map<String, dynamic> toJson() => {
        'processing': {'mode': mode},
        'detection': {'inpaint_mode': inpaintMode, 'ocr_model': ocrModel},
        'text': {'conversion': conversion, 'rewrite': rewrite},
        'style': {'override_font': overrideFont, 'font_file': fontFile},
      };

  bool get enabled => mode != 'off';
  bool get remaster => mode == 'remaster';
  String get modeLabel => switch (mode) {
        'remove' => '仅去字幕',
        'remaster' => '去字幕后重做',
        _ => '关闭',
      };
  String get conversionLabel => switch (conversion) {
        's2t' => '简体转繁体',
        't2s' => '繁体转简体',
        _ => '不转换',
      };
  String get fontLabel => overrideFont ? fontFile : '默认字体（不覆盖）';
}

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
  final String taskMode; // standard|highlight;旧记录缺省 standard
  final int? plannedTotal; // 高光目录实际计划数;null=沿用 target,0=合法零产出
  final HighlightTaskSnapshot? highlightExecution; // null=普通任务
  final SubtitleTaskOptions subtitle; // 旧快照缺字段时只读解释为 off
  const TaskInfo(this.id, this.name, this.srcDir, this.episodeRegex,
      this.episodeFiles, this.outDir, this.outName, this.status,
      this.target, this.done, this.failed,
      this.createdAt, this.startedAt, this.finishedAt, this.workdir,
      [this.workers = 0, this.masterFile = '',
      this.taskMode = 'standard', this.plannedTotal, this.highlightExecution,
      this.subtitle = SubtitleTaskOptions.off]);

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
        (j['task_mode'] as String?) == 'highlight' ? 'highlight' : 'standard',
        (j['planned_total'] as num?)?.toInt(),
        (j['task_mode'] as String?) == 'highlight'
            ? HighlightTaskSnapshot.fromParams(j['params_json'])
            : null,
        SubtitleTaskOptions.fromParams(j['params_json']),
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
  String get taskModeLabel => highlight ? '高光切片' : '前段切片';
  int get displayTotal => plannedTotal ?? target;

  double get progress => displayTotal > 0
      ? (done / displayTotal).clamp(0.0, 1.0)
      : 0;

  bool get partialWithOutput => status == 'partial' && done > 0;
  bool get zeroOutputPartial => status == 'partial' && done == 0;

  String get statusLabel => switch (status) {
        'queued' => '排队中',
        'running' => '运行中',
        'done' => '已完成',
        'partial' => done > 0 ? '部分完成' : '失败',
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
  final double? stagePct;
  final int? framesDone, framesTotal;
  final int? eventsDone, eventsTotal;
  final int? cuesDone, cuesTotal;
  final int? segmentIndex, segmentCount;
  final bool? cacheHit;
  EngineEvent(this.type, this.level, this.taskId, this.pct, this.msg, this.ts,
      {this.stageId = '',
      this.overallPct,
      this.stagePct,
      this.framesDone,
      this.framesTotal,
      this.eventsDone,
      this.eventsTotal,
      this.cuesDone,
      this.cuesTotal,
      this.segmentIndex,
      this.segmentCount,
      this.cacheHit});

  factory EngineEvent.fromJson(Map<String, dynamic> j) => EngineEvent(
        j['type'] as String? ?? 'log',
        j['level'] as String? ?? '',
        (j['taskId'] as num?)?.toInt() ?? 0,
        (j['pct'] as num?)?.toDouble() ?? 0,
        j['msg'] as String? ?? '',
        j['ts'] as String? ?? '',
        stageId: j['stageId'] as String? ?? '',
        overallPct: (j['overallPct'] as num?)?.toDouble(),
        stagePct: (j['stagePct'] as num?)?.toDouble(),
        framesDone: (j['framesDone'] as num?)?.toInt(),
        framesTotal: (j['framesTotal'] as num?)?.toInt(),
        eventsDone: (j['eventsDone'] as num?)?.toInt(),
        eventsTotal: (j['eventsTotal'] as num?)?.toInt(),
        cuesDone: (j['cuesDone'] as num?)?.toInt(),
        cuesTotal: (j['cuesTotal'] as num?)?.toInt(),
        segmentIndex: (j['segmentIndex'] as num?)?.toInt(),
        segmentCount: (j['segmentCount'] as num?)?.toInt(),
        cacheHit: j['cacheHit'] as bool?,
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
/// master/subtitle 分别只允许 [localMasterFieldPaths]/[localSubtitleFieldPaths]
/// 进入本地配置;其余 master、字幕高级项与服务器托管域不进入本地覆盖。
const visibleConfigTopKeys = <String>{'master', 'overlay', 'highlight', 'subtitle'};

const localMasterFieldPaths = <String>[
  'master.cropping.mode',
  'master.cropping.window_duration_sec',
  'master.bookends.intro_enabled',
  'master.bookends.intro_path',
  'master.bookends.outro_enabled',
  'master.bookends.outro_path',
];

const localSubtitleFieldPaths = <String>[
  'subtitle.processing.mode',
  'subtitle.detection.inpaint_mode',
  'subtitle.detection.ocr_model',
  'subtitle.text.conversion',
  'subtitle.text.rewrite',
  'subtitle.style.override_font',
  'subtitle.style.font_file',
  'subtitle.style.auto_fit_font_size',
  'subtitle.style.font_size',
];

class VisibleConfigException implements Exception {
  final String message;
  const VisibleConfigException(this.message);
  @override
  String toString() => message;
}

Object? _jsonCopy(Object? value) => jsonDecode(jsonEncode(value));

/// 只投影 master 六叶与 subtitle 五叶;其它配置按原始 JSON 深拷贝保留。
Map<String, dynamic> normalizeVisibleConfig(Map<String, dynamic> source) {
  if (source.containsKey('master') && source['master'] is! Map) {
    throw const VisibleConfigException('master 必须是 object');
  }
  if (source.containsKey('subtitle') && source['subtitle'] is! Map) {
    throw const VisibleConfigException('subtitle 必须是 object');
  }
  final currentMaster = source['master'] is Map
      ? (source['master'] as Map).cast<String, dynamic>()
      : <String, dynamic>{};
  final master = <String, dynamic>{};
  for (final path in localMasterFieldPaths) {
    final relativePath = path.substring('master.'.length);
    final value = getPath(currentMaster, relativePath);
    if (value != null) setPath(master, relativePath, _jsonCopy(value));
  }
  final currentSubtitle = source['subtitle'] is Map
      ? (source['subtitle'] as Map).cast<String, dynamic>()
      : <String, dynamic>{};
  if (currentSubtitle.containsKey('mode')) {
    throw const VisibleConfigException('subtitle 域含未知字段: mode');
  }
  final processing = currentSubtitle['processing'];
  if (processing != null && processing is! Map) {
    throw const VisibleConfigException('配置域必须是 object:subtitle.processing');
  }
  final subtitle = <String, dynamic>{};
  for (final path in localSubtitleFieldPaths) {
    final relativePath = path.substring('subtitle.'.length);
    final value = getPath(currentSubtitle, relativePath);
    if (value != null) setPath(subtitle, relativePath, _jsonCopy(value));
  }
  return <String, dynamic>{
    if (master.isNotEmpty) 'master': master,
    if (subtitle.isNotEmpty) 'subtitle': subtitle,
    for (final entry in source.entries)
      if (entry.key != 'master' && entry.key != 'subtitle')
        entry.key: _jsonCopy(entry.value),
  };
}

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
