const highlightCenterInventoryOnlyMessage =
    '当前版本暂停自定义 URL 模型接入，中心本期仅提供盘点，尚未接通模型推理；不会自动切换到云端。';

enum HighlightDiagnosticCategory {
  audio,
  transcription,
  localModel,
  cloudAuthorization,
  cloudProvider,
  localVision,
  ambiguousSnapshot,
  configuration,
}

class HighlightDiagnostic {
  final HighlightDiagnosticCategory category;
  final String message;

  const HighlightDiagnostic(this.category, this.message);
}

/// 将引擎错误映射为固定中文诊断。原始错误只用于分类，绝不拼入返回值，
/// 因而不会把 Key、台词、提示词、模型原始响应或媒体内容带到界面和日志。
HighlightDiagnostic diagnoseHighlightError(
  Object? error, {
  String execution = '',
  bool localVision = false,
  bool ambiguousSnapshot = false,
}) {
  final raw = error?.toString().toLowerCase() ?? '';
  bool hasAny(Iterable<String> values) => values.any(raw.contains);

  if (raw.contains('center_inference_unavailable') ||
      raw.contains(highlightCenterInventoryOnlyMessage.toLowerCase())) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.configuration,
      highlightCenterInventoryOnlyMessage,
    );
  }

  if (raw.contains('center_whisper_window_unstable') ||
      raw.contains('流式转写窗口无法稳定') ||
      raw.contains('整段转写回退失败')) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.transcription,
      '转写窗口无法稳定：本集整段回退也未成功；请缩短单集时长、启用 VAD 或更换 Whisper 模型。',
    );
  }

  switch (RegExp(r'highlight_[a-z0-9_]+').firstMatch(raw)?.group(0)) {
    case 'highlight_audio_analysis_failed':
    case 'highlight_preparation_failed':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.audio,
        '音频分析失败：请检查源片音轨、音频解码与本机音频工具。',
      );
    case 'highlight_transcript_failed':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.transcription,
        '转写失败：请检查 Whisper 模型、音频输入与本机转写工具。',
      );
    case 'highlight_local_model_config_invalid':
    case 'highlight_local_endpoint_rejected':
    case 'highlight_local_secret_unavailable':
    case 'highlight_local_model_unavailable':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.localModel,
        '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。',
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
    case 'highlight_local_vision_failed':
      return const HighlightDiagnostic(
        HighlightDiagnosticCategory.localVision,
        '本地视觉补充失败：请检查独立回环多模态服务、Base URL、模型与超时。',
      );
  }

  if (ambiguousSnapshot ||
      hasAny(const [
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
  if (hasAny(const [
    'local_vision',
    'local vision',
    '本地视觉',
    'multimodal',
    '多模态',
  ])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.localVision,
      '本地视觉补充失败：请检查独立回环多模态服务、Base URL、模型与超时。',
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
      '转写失败：请检查 Whisper 模型、音频输入与本机转写工具。',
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
      '音频分析失败：请检查源片音轨、音频解码与本机音频工具。',
    );
  }
  if (execution == 'local' ||
      hasAny(const [
        'providerlocal',
        'provider=local',
        'provider local',
        'loopback',
        'ollama',
        '127.0.0.1',
        'localhost',
        '[::1]',
        '本地模型',
        '回环',
      ])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.localModel,
      '本地模型不可用：请检查回环服务、Base URL、模型与超时设置。',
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
      '云端授权失败：请检查 Provider 与 API Key；密钥内容已隐藏。',
    );
  }
  if (execution == 'cloud' ||
      hasAny(const [
        'volcano',
        'deepseek',
        'ark.cn',
        'provider',
        'cloud',
        '云端',
      ])) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.cloudProvider,
      '云端模型失败：请检查 Provider、Base URL、模型、超时与服务状态。',
    );
  }
  if (localVision) {
    return const HighlightDiagnostic(
      HighlightDiagnosticCategory.localVision,
      '本地视觉补充失败：请检查独立回环多模态服务、Base URL、模型与超时。',
    );
  }
  return const HighlightDiagnostic(
    HighlightDiagnosticCategory.configuration,
    '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。',
  );
}

String highlightDiagnostic(
  Object? error, {
  String execution = '',
  bool localVision = false,
  bool ambiguousSnapshot = false,
}) =>
    diagnoseHighlightError(
      error,
      execution: execution,
      localVision: localVision,
      ambiguousSnapshot: ambiguousSnapshot,
    ).message;
