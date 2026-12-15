import 'dart:convert';

const defaultSubtitleFontFile = 'SourceHanSansCN-Regular.otf';

const subtitleModeLabels = <String, String>{
  'off': '关闭字幕处理',
  'remove': '仅去除硬字幕',
  'remaster': '去除并重做字幕',
};

const subtitleConversionLabels = <String, String>{
  'none': '不转换',
  's2t': '简体转繁体',
  't2s': '繁体转简体',
};

const subtitleInpaintModes = <String>{
  'sttn-auto', 'sttn-det', 'lama', 'propainter', 'opencv',
};
const subtitleOCRModels = <String>{'PP_OCRv5_MOBILE', 'PP_OCRv5_SERVER'};

/// 完整本地参数库默认值。任务创建不得把这棵树整体冻结进任务快照。
const subtitleDefaults = <String, Object>{
  'processing': <String, Object>{'mode': 'off'},
  'detection': <String, Object>{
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
  'text': <String, Object>{'conversion': 'none', 'rewrite': false},
  'style': <String, Object>{
    'override_font': false,
    'font_file': defaultSubtitleFontFile,
    'auto_fit_font_size': true,
    'font_size': 0,
    'max_lines': 2,
    'bottom_margin': 48,
    'outline': 2,
    'shadow': 1,
  },
  'output': <String, Object>{
    'write_srt': true,
    'write_ass': true,
    'burn_in': true,
    'verify': true,
    'crf': 17,
  },
};

/// 用户创建任务时显式冻结的七叶。高级参数始终来自当次本地参数库。
Map<String, dynamic> subtitleCreateOverlay({
  required String mode,
  required String inpaintMode,
  required String ocrModel,
  required String conversion,
  required bool rewrite,
  required bool overrideFont,
  required String fontFile,
}) =>
    <String, dynamic>{
      'processing': <String, dynamic>{'mode': mode},
      'detection': <String, dynamic>{
        'inpaint_mode': inpaintMode,
        'ocr_model': ocrModel,
      },
      'text': <String, dynamic>{
        'conversion': conversion,
        'rewrite': rewrite,
      },
      'style': <String, dynamic>{
        'override_font': overrideFont,
        'font_file': fontFile,
      },
    };

class SubtitleTaskSnapshot {
  final String mode;
  final String inpaintMode;
  final String ocrModel;
  final String conversion;
  final bool rewrite;
  final bool overrideFont;
  final String fontFile;

  const SubtitleTaskSnapshot({
    this.mode = 'off',
    this.inpaintMode = 'sttn-auto',
    this.ocrModel = 'PP_OCRv5_SERVER',
    this.conversion = 'none',
    this.rewrite = false,
    this.overrideFont = false,
    this.fontFile = defaultSubtitleFontFile,
  });

  bool get enabled => mode != 'off';
  bool get remaster => mode == 'remaster';
  String get modeLabel => subtitleModeLabels[mode] ?? '关闭字幕处理';
  String get conversionLabel =>
      subtitleConversionLabels[conversion] ?? subtitleConversionLabels['none']!;

  Map<String, dynamic> toCreateOverlay() => subtitleCreateOverlay(
        mode: mode,
        inpaintMode: inpaintMode,
        ocrModel: ocrModel,
        conversion: conversion,
        rewrite: rewrite,
        overrideFont: overrideFont,
        fontFile: fontFile,
      );

  /// 旧任务没有 subtitle 时只在内存中投影为 off，不回写 params_json。
  factory SubtitleTaskSnapshot.fromParams(Object? source) {
    try {
      final decoded = source is String ? jsonDecode(source) : source;
      if (decoded is! Map) return const SubtitleTaskSnapshot();
      final subtitle = decoded['subtitle'];
      if (subtitle is! Map) return const SubtitleTaskSnapshot();
      final text = subtitle['text'];
      final style = subtitle['style'];
      final detection = subtitle['detection'];
      final processing = subtitle['processing'];
      final mode = processing is Map ? processing['mode'] : null;
      final inpaintMode = detection is Map ? detection['inpaint_mode'] : null;
      final ocrModel = detection is Map ? detection['ocr_model'] : null;
      final conversion = text is Map ? text['conversion'] : null;
      final rewrite = text is Map ? text['rewrite'] : null;
      final overrideFont = style is Map ? style['override_font'] : null;
      final fontFile = style is Map ? style['font_file'] : null;
      return SubtitleTaskSnapshot(
        mode: subtitleModeLabels.containsKey(mode) ? mode as String : 'off',
        inpaintMode: subtitleInpaintModes.contains(inpaintMode)
            ? inpaintMode as String
            : 'sttn-auto',
        ocrModel: subtitleOCRModels.contains(ocrModel)
            ? ocrModel as String
            : 'PP_OCRv5_SERVER',
        conversion: subtitleConversionLabels.containsKey(conversion)
            ? conversion as String
            : 'none',
        rewrite: rewrite == true,
        overrideFont: overrideFont == true,
        fontFile: fontFile is String && fontFile.isNotEmpty
            ? fontFile
            : defaultSubtitleFontFile,
      );
    } catch (_) {
      return const SubtitleTaskSnapshot();
    }
  }
}

Object? _subtitlePath(Map value, String path) {
  Object? node = value;
  for (final part in path.split('.')) {
    if (node is! Map) return null;
    node = node[part];
  }
  return node;
}

/// 对出现的字幕叶做本地值域校验；未出现的叶由引擎按当前值/默认值补全。
String? validateSubtitleTree(Map<String, dynamic> root) {
  final value = root['subtitle'];
  if (value == null) return null; // 六域旧历史/旧锁定 payload 保持只读兼容。
  if (value is! Map) return '配置域必须是 object:subtitle';
  if (value.containsKey('mode')) return 'subtitle 域含未知字段: mode';
  final processing = value['processing'];
  if (processing != null && processing is! Map) {
    return '配置域必须是 object:subtitle.processing';
  }
  final mode = processing is Map ? processing['mode'] : null;
  if (mode != null && !subtitleModeLabels.containsKey(mode)) {
    return 'subtitle.processing.mode 只能是 off、remove 或 remaster';
  }
  final conversion = _subtitlePath(value, 'text.conversion');
  if (conversion != null && !subtitleConversionLabels.containsKey(conversion)) {
    return 'subtitle.text.conversion 只能是 none、s2t 或 t2s';
  }
  final inpaintMode = _subtitlePath(value, 'detection.inpaint_mode');
  if (inpaintMode != null && !subtitleInpaintModes.contains(inpaintMode)) {
    return 'subtitle.detection.inpaint_mode 只能是 sttn-auto、sttn-det、lama、propainter 或 opencv';
  }
  final ocrModel = _subtitlePath(value, 'detection.ocr_model');
  if (ocrModel != null && !subtitleOCRModels.contains(ocrModel)) {
    return 'subtitle.detection.ocr_model 只能是 PP_OCRv5_MOBILE 或 PP_OCRv5_SERVER';
  }
  final band = _subtitlePath(value, 'detection.band_start');
  if (band != null && (band is! num || band < 0.50 || band >= 1)) {
    return 'subtitle.detection.band_start 须为 0.50（含）到 1（不含）';
  }
  final scene = _subtitlePath(value, 'detection.scene_threshold');
  if (scene != null && (scene is! num || scene < 0 || scene > 1)) {
    return 'subtitle.detection.scene_threshold 须为 0..1';
  }
  for (final key in const [
    'detection.close_gap',
    'detection.edge_pad',
    'style.font_size',
    'style.bottom_margin',
    'style.outline',
    'style.shadow',
  ]) {
    final number = _subtitlePath(value, key);
    if (number != null && (number is! int || number < 0)) {
      return 'subtitle.$key 须为非负整数';
    }
  }
  final maxLines = _subtitlePath(value, 'style.max_lines');
  if (maxLines != null && maxLines != 1 && maxLines != 2) {
    return 'subtitle.style.max_lines 只能是 1 或 2';
  }
  final crf = _subtitlePath(value, 'output.crf');
  if (crf != null && (crf is! int || crf < 0 || crf > 51)) {
    return 'subtitle.output.crf 须为 0..51 的整数';
  }
  for (final key in const [
    'detection.motion',
    'detection.alpha',
    'detection.grain',
    'text.rewrite',
    'style.override_font',
    'output.write_srt',
    'output.write_ass',
    'output.burn_in',
    'output.verify',
  ]) {
    final flag = _subtitlePath(value, key);
    if (flag != null && flag is! bool) return 'subtitle.$key 必须是布尔值';
  }
  final fontFile = _subtitlePath(value, 'style.font_file');
  if (fontFile != null &&
      (fontFile is! String ||
          fontFile.isEmpty ||
          fontFile.trim() != fontFile ||
          fontFile.contains('/') ||
          fontFile.contains('\\') ||
          fontFile.contains('..'))) {
    return 'subtitle.style.font_file 须为字体清单文件 ID，不能是路径';
  }
  if (mode == 'remaster') {
    for (final key in const ['write_srt', 'write_ass', 'burn_in']) {
      if (_subtitlePath(value, 'output.$key') == false) {
        return 'subtitle.output remaster 要求 write_srt、write_ass、burn_in 全部开启';
      }
    }
  }
  return null;
}

/// 已识别字幕/中心错误才接管；返回 null 时沿用原任务的错误展示路径。
String? subtitleDiagnostic(
  Object? error, {
  bool subtitleTask = false,
  String stageId = '',
}) {
  final raw = error?.toString().toLowerCase() ?? '';
  final code = RegExp(r'(?:subtitle|center)_[a-z0-9_]+')
      .firstMatch(raw)
      ?.group(0);
  final relevant = stageId.startsWith('subtitle_') ||
      code?.startsWith('subtitle_') == true ||
      (subtitleTask && code?.startsWith('center_') == true);
  if (!relevant) return null;
  final message = switch (code) {
    'subtitle_no_speech' => '字幕重做失败：未识别到有效台词，未发布空字幕。',
    'subtitle_source_invalid' => '字幕来源无效：请检查同名 SRT/VTT 的文件与 cue 序号。',
    'subtitle_source_not_found' => '字幕来源缺失：请检查输入视频与同名 SRT/VTT 文件。',
    'subtitle_rewrite_invalid' => '字幕微改结果未通过完整性校验，已拒绝整批文本。',
    'subtitle_rewrite_failed' => '字幕微改失败：请检查模型中心改写绑定与运行状态。',
    'subtitle_font_unavailable' => '字幕字体不可用：请检查预植字体、摘要与字符覆盖。',
    'subtitle_dependency_missing' => '字幕依赖缺失：请检查 FFmpeg libass 与字幕资源。',
    'center_missing' => '模型中心二进制未交付，请检查本机模型中心安装后重试',
    'center_binding_missing' || 'center_binding_stale' =>
      '中心模型绑定缺失或已变化，请检查本机模型中心绑定',
    'center_component_missing' || 'center_protocol_unsupported' =>
      '中心运行组件缺失或协议不支持，请检查组件交付',
    'center_model_incompatible' => '中心模型与组件不兼容，请检查本机绑定',
    'center_identity_unconfirmed' => '模型中心身份尚未确认，请检查中心后重试',
    'center_identity_mismatch' => '模型中心身份不匹配或版本不兼容，请检查本机中心',
    'center_unavailable' => '模型中心未运行或无法确认，请检查中心后重试',
    'center_binding_store_unavailable' => '模型中心绑定存储不可用，请打开中心确认',
    'center_runtime_unavailable' => '中心运行能力暂不可用，请检查中心后重试',
    _ => '字幕处理失败：请检查模型中心、字体与字幕配置；敏感详情已隐藏。',
  };
  return message;
}
