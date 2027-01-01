enum HighlightDiagnosticCategory {
  audio,
  transcription,
  cloudAuthorization,
  ambiguousSnapshot,
  legacySnapshot,
  configuration,
}

class HighlightDiagnostic {
  final HighlightDiagnosticCategory category;
  final String message;
  const HighlightDiagnostic(this.category, this.message);
}

const highlightLegacySnapshotMessage =
    '该任务冻结的是已下线的直连或云端模型执行档，无法继续运行；请用当前版本重新创建高光任务';

/// 字幕链的稳定错误码优先于高光兜底分类。原始错误只参与匹配，不回显，
/// 避免把文本模型响应、台词或本地路径带到日志和通知里。
String? subtitleDiagnostic(Object? error) {
  final raw = error?.toString().toLowerCase() ?? '';
  if (raw.contains('center_unavailable')) {
    return '字幕文本模型暂不可用：请检查模型中心服务与网络后重试。';
  }
  if (raw.contains('center_binding_missing')) {
    return '字幕文本模型尚未绑定：请先在模型中心完成绑定，再重试任务。';
  }
  if (raw.contains('subtitle_rewrite_invalid')) {
    return '字幕微改结果未通过校验：请重试或关闭台词微改。';
  }
  if (raw.contains('subtitle_rewrite_failed')) {
    return '字幕微改失败：请检查文本模型配置与网络；敏感内容已隐藏。';
  }
  if (raw.contains('subtitle_no_speech')) {
    return '未检测到可重做的语音字幕：请确认源片含清晰对白，或改用仅去字幕。';
  }
  if (raw.contains('subtitle_source_invalid')) {
    return '字幕源内容无效：请检查源片与字幕识别结果后重试。';
  }
  if (raw.contains('subtitle_source_not_found')) {
    return '找不到字幕源文件：请确认源片仍存在且未被移动，再重试任务。';
  }
  if (raw.contains('subtitle') || raw.contains('字幕')) {
    return '字幕处理失败：请查看运行日志并重试；敏感内容已隐藏。';
  }
  return null;
}

/// 原始错误只参与分类，绝不拼进返回值，避免泄漏 Key、台词、媒体或模型原文。
HighlightDiagnostic diagnoseHighlightError(
  Object? error, {
  bool ambiguousSnapshot = false,
}) {
  final raw = error?.toString().toLowerCase() ?? '';
  bool hasAny(Iterable<String> values) => values.any(raw.contains);

  // 稳定码与引擎下发的可读文案都要认:ApiException.toString() 只带 message,
  // 续跑拒绝走 SSE 时更是只剩文案,不能落进 ambiguous 兜底。
  if (raw.contains('highlight_legacy_snapshot_unsupported') ||
      raw.contains('已下线的直连或云端模型执行档')) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.legacySnapshot,
      highlightLegacySnapshotMessage,
    );
  }

  if (raw.contains('highlight_input_changed')) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.configuration,
      '部分保留的源剧集已被修改、替换或移动，与已保存的高光进度不一致，无法安全续跑；请恢复原文件或新建任务（已删除的剧集不影响续跑）。',
    );
  }
  if (raw.contains('stream resume identity mismatch') ||
      raw.contains('resume identity mismatch')) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.configuration,
      '高光续跑与已保存断点不匹配（任务标识或执行配置不一致），无法继续；请恢复原任务配置后重试，或新建任务。',
    );
  }
  if (raw.contains('highlight_catalog_invalid')) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.configuration,
      '高光断点目录校验失败或已损坏，无法安全续跑；请新建任务或联系支持排查。',
    );
  }
  if (raw.contains('highlight_output_shortfall')) {
    if (RegExp(r'完成\s*0\s*/').hasMatch(raw)) {
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.configuration,
        '素材已分析完，没有可导出的不重复高光；请查看任务总结中的处理成功、失败与成片数量。',
      );
    }
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.configuration,
      '高光任务未全部完成：请查看版本失败与分析汇总；已成功生成的成片会保留。',
    );
  }

  if (raw.contains('center_whisper_window_unstable') ||
      raw.contains('流式转写窗口无法稳定') ||
      raw.contains('整段转写回退失败')) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.transcription,
      '语音转写窗口无法稳定：本集整段回退也未成功；请缩短单集时长、启用 VAD 或更换 Whisper 模型。',
    );
  }

  switch (RegExp(r'highlight_[a-z0-9_]+').firstMatch(raw)?.group(0)) {
    case 'highlight_audio_analysis_failed':
    case 'highlight_preparation_failed':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.audio,
        '音频处理失败：请检查源片音轨、音频解码与本机音频工具。',
      );
    case 'highlight_transcript_failed':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.transcription,
        '语音转写失败：请检查 Whisper 模型、音频输入与本机转写工具。',
      );
    case 'highlight_audio_features_invalid':
    case 'highlight_analysis_chain_invalid':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.configuration,
        '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。',
      );
    case 'highlight_ambiguous_execution':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.ambiguousSnapshot,
        '高光任务配置快照无法判定，请重新读取任务详情；不会改用当前全局配置。',
      );
  }

  if (ambiguousSnapshot ||
      hasAny(const [
        'highlight_ambiguous',
        'ambiguous',
        'snapshot',
        'config_ref',
        'config ref',
        '快照',
        '执行引用无效',
      ])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.ambiguousSnapshot,
      '高光任务配置快照无法判定，请重新读取任务详情；不会改用当前全局配置。',
    );
  }
  if (hasAny(const ['无匹配', '没找到匹配', '未找到匹配'])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.configuration,
      '素材目录里没有符合剧集命名规则的文件：建任务时可能选中了切片输出目录里的历史成片；请重新创建任务，扫描后选择源素材所在的候选剧。',
    );
  }
  if (hasAny(const [
    'whisper',
    'transcrib',
    'speech recognition',
    '语音识别',
    '转写',
  ])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.transcription,
      '语音转写失败：请检查 Whisper 模型、音频输入与本机转写工具。',
    );
  }
  if (hasAny(const [
    'audio',
    'ffmpeg',
    'ffprobe',
    'decode',
    '音轨',
    '音频',
    '解码',
  ])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.audio,
      '音频处理失败：请检查源片音轨、音频解码与本机音频工具。',
    );
  }
  if (hasAny(const [
    'http 401',
    'http 403',
    'unauthorized',
    'forbidden',
    'api key',
    'api_key',
    'apikey',
    '鉴权',
    '授权',
  ])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.cloudAuthorization,
      '云端授权失败：请检查设备授权、服务器授权状态与配额；秘密内容已隐藏。',
    );
  }
  return const HighlightDiagnostic(
    HighlightDiagnosticCategory.configuration,
    '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。',
  );
}

String highlightDiagnostic(
  Object? error, {
  bool ambiguousSnapshot = false,
}) =>
    diagnoseHighlightError(
      error,
      ambiguousSnapshot: ambiguousSnapshot,
    ).message;