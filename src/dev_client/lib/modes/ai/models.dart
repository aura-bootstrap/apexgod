import 'dart:convert';

class TemplatePage {
  final List<TemplateSummary> templates;
  final int total;
  final int page;
  final int pageSize;

  const TemplatePage({this.templates = const [], this.total = 0, this.page = 1, this.pageSize = 20});

  factory TemplatePage.fromJson(Map<String, dynamic> j) => TemplatePage(
        templates: (j['templates'] as List? ?? const [])
            .whereType<Map>()
            .map((item) => TemplateSummary.fromJson(item.cast<String, dynamic>()))
            .toList(),
        total: (j['total'] as num?)?.toInt() ?? 0,
        page: (j['page'] as num?)?.toInt() ?? 1,
        pageSize: (j['page_size'] as num?)?.toInt() ?? 20,
      );
}

class TemplateSummary {
  final String id;
  final int version;
  final String name;
  final DateTime? savedAt;

  const TemplateSummary({required this.id, required this.version, required this.name, this.savedAt});

  factory TemplateSummary.fromJson(Map<String, dynamic> j) => TemplateSummary(
        id: j['id'] as String? ?? '',
        version: (j['version'] as num?)?.toInt() ?? 0,
        name: j['name'] as String? ?? '',
        savedAt: DateTime.tryParse(j['saved_at'] as String? ?? ''),
      );

  String get selectionKey => '$id@$version';
}

class TextTemplateInfo extends TemplateSummary {
  const TextTemplateInfo({required super.id, required super.version, required super.name, super.savedAt});
}

class TextTemplateDetailInfo extends TextTemplateInfo {
  final String visualRequirement;
  final String cameraRequirement;
  final String dialogueText;

  const TextTemplateDetailInfo({
    required super.id,
    required super.version,
    required super.name,
    super.savedAt,
    this.visualRequirement = '',
    this.cameraRequirement = '',
    this.dialogueText = '',
  });

  factory TextTemplateDetailInfo.fromJson(Map<String, dynamic> j) => TextTemplateDetailInfo(
        id: j['id'] as String? ?? '',
        version: (j['version'] as num?)?.toInt() ?? 0,
        name: j['name'] as String? ?? '',
        savedAt: DateTime.tryParse(j['saved_at'] as String? ?? ''),
        visualRequirement: j['visual_requirement'] as String? ?? '',
        cameraRequirement: j['camera_requirement'] as String? ?? '',
        dialogueText: j['dialogue_text'] as String? ?? '',
      );
}

class GenerationConfig {
  final String resolution;
  final int credits;
  final int durationSeconds;
  final String ratio;
  final String outputResolution;
  final bool autoDownload;

  const GenerationConfig({
    this.resolution = '768P',
    this.credits = 1,
    this.durationSeconds = 8,
    this.ratio = '9:16',
    this.outputResolution = 'original',
    this.autoDownload = true,
  });

  factory GenerationConfig.fromJson(Map<String, dynamic> j) => GenerationConfig(
        resolution: j['resolution'] as String? ?? '768P',
        credits: (j['credits'] as num?)?.toInt() ?? 1,
        durationSeconds: (j['duration_seconds'] as num?)?.toInt() ?? 8,
        ratio: j['ratio'] as String? ?? '9:16',
        outputResolution: j['output_resolution'] as String? ?? 'original',
        autoDownload: j['auto_download'] as bool? ?? true,
      );

  Map<String, dynamic> toJson() => {
        'resolution': resolution,
        'credits': credits,
        'duration_seconds': durationSeconds,
        'ratio': ratio,
        'output_resolution': outputResolution,
        'auto_download': autoDownload,
      };

  GenerationConfig copyWith({
    String? resolution,
    int? credits,
    int? durationSeconds,
    String? ratio,
    String? outputResolution,
    bool? autoDownload,
  }) =>
      GenerationConfig(
        resolution: resolution ?? this.resolution,
        credits: credits ?? this.credits,
        durationSeconds: durationSeconds ?? this.durationSeconds,
        ratio: ratio ?? this.ratio,
        outputResolution: outputResolution ?? this.outputResolution,
        autoDownload: autoDownload ?? this.autoDownload,
      );
}

List<String> resolutionsFromConfig(Map<String, dynamic> config) {
  const fallback = <String>['480p', '768P', '1080p', '2K'];
  final resolutions = (config['resolutions'] as List? ?? const [])
      .whereType<String>()
      .where((resolution) => fallback.contains(resolution))
      .toSet()
      .toList();
  return resolutions.isEmpty ? fallback : resolutions;
}

Map<String, int> resolutionCreditsFromConfig(Map<String, dynamic> config) {
  const fallback = <String, int>{'480p': 1, '768P': 1, '1080p': 2, '2K': 2};
  final raw = config['resolution_credits'];
  if (raw is! Map) return fallback;
  final credits = <String, int>{};
  for (final resolution in const ['480p', '768P', '1080p', '2K']) {
    final value = (raw[resolution] as num?)?.toInt();
    if (value != null && value > 0) credits[resolution] = value;
  }
  return credits.isEmpty ? fallback : credits;
}

class GenerationDurationConfig {
  final int min, max, defaultSeconds;
  const GenerationDurationConfig(this.min, this.max, this.defaultSeconds);
}

GenerationDurationConfig durationFromConfig(Map<String, dynamic> config) {
  const fallback = GenerationDurationConfig(4, 30, 8);
  final raw = config['duration_seconds'];
  if (raw is! Map) return fallback;
  final min = (raw['min'] as num?)?.toInt();
  final max = (raw['max'] as num?)?.toInt();
  final defaultSeconds = (raw['default'] as num?)?.toInt();
  if (min == null || max == null || defaultSeconds == null ||
      min < 4 || min > defaultSeconds || defaultSeconds > max || max > 30) {
    return fallback;
  }
  return GenerationDurationConfig(min, max, defaultSeconds);
}

List<String> ratiosFromConfig(Map<String, dynamic> config) {
  const fallback = <String>['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'];
  final ratios = (config['allowed_ratios'] as List? ?? const [])
      .whereType<String>()
      .where((ratio) => fallback.contains(ratio))
      .toSet()
      .toList();
  return ratios.isEmpty ? fallback : ratios;
}

List<String> outputResolutionsFromConfig(Map<String, dynamic> config) {
  const fallback = <String>['original', '720P', '1080P', '2K', '4K'];
  final outputs = (config['allowed_output_resolutions'] as List? ?? const [])
      .whereType<String>()
      .where((output) => fallback.contains(output))
      .toSet()
      .toList();
  return outputs.isEmpty ? fallback : outputs;
}

String defaultOutputResolutionFromConfig(Map<String, dynamic> config) {
  final outputs = outputResolutionsFromConfig(config);
  final configured = config['default_output_resolution'];
  return configured is String && outputs.contains(configured)
      ? configured
      : outputs.first;
}

const highlightAudioTextChain = 'audio_text_v1';
const highlightAudioTextStreamChain = 'audio_text_stream_v1';
const highlightLegacyChain = 'legacy_contact_sheet_v1';
const highlightAudioFeatureSchema = 'audio_features_v1';
const highlightAudioTextPrompt = 'audio_text_prompt_v1';

/// 模型推理一律经客户端模型中心:执行位置与路由是代码常量,与服务端
/// domain.ModelExecutionCenter / ScoreRouteCenter 逐字一致。
const highlightCenterExecution = 'center';
const highlightCenterRoute = 'center';

/// 与管理版 highlight_params.dart / 服务端 params_defaults.json 的
/// highlight 分组默认表逐项一致，仅用于缺项回显。
const highlightQualityDefaults = <String, Object>{
  'min_highlight_score': 0.60,
  'min_completeness_score': 0.70,
  'min_highlights_per_episode': 1,
  'max_highlights_per_episode': 5,
  'max_candidates_per_episode': 0,
  'candidate_workers': 2,
};

const highlightWindowDefaults = <String, Object>{
  'candidate_min_sec': 20,
  'candidate_target_sec': 60,
  'candidate_max_sec': 120,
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
};

const highlightStreamDefaults = <String, Object>{
  'stream_window_sec': 30,
  'stream_step_sec': 2,
  'stream_stable_rounds': 2,
  'stream_timestamp_tolerance_sec': 0.20,
  'stream_finalize_delay_sec': 2,
};

const highlightLocalAudioDefaults = <String, Object>{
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

const highlightMediaDefaults = <String, Object>{
  'subtitle_enabled': true,
  'scene_threshold': 0.3,
};

/// 缺项回显:分组默认表按键名直查(与 highlightGroupOf 同覆盖集)。
Object? highlightAnalysisDefault(String key) => switch (highlightGroupOf[key]) {
      'quality' => highlightQualityDefaults[key],
      'window' => highlightWindowDefaults[key],
      'stream' => highlightStreamDefaults[key],
      'local_audio' => highlightLocalAudioDefaults[key],
      'media' => highlightMediaDefaults[key],
      _ => null,
    };

/// 仅属于完整音频文本配置的扩展键；后端 AnalysisConfig 对这些键使用 omitempty，
/// 零值不进入公开投影。每集保底例外：音频文本链的 0 是合法值（不保底），恒进投影，
/// 只有旧视觉链省略零值。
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

/// 公开指标 → 存储分组(UI 卡片),与管理版 highlightGroupOf 逐字一致。
const highlightGroupOf = <String, String>{
  'min_highlight_score': 'quality',
  'min_completeness_score': 'quality',
  'min_highlights_per_episode': 'quality',
  'max_highlights_per_episode': 'quality',
  'max_candidates_per_episode': 'quality',
  'candidate_workers': 'quality',
  'scoring_selection_disabled': 'quality',
  'long_shot_step_sec': 'window',
  'min_candidate_start_gap_sec': 'window',
  'statement_pause_sec': 'window',
  'max_context_expansion_sec': 'window',
  'max_event_duration_sec': 'window',
  'max_lead_sec': 'window',
  'max_trail_sec': 'window',
  'min_mean_word_probability': 'window',
  'min_boundary_word_probability': 'window',
  'duplicate_overlap_ratio': 'window',
  'stream_window_sec': 'stream',
  'stream_step_sec': 'stream',
  'stream_stable_rounds': 'stream',
  'stream_timestamp_tolerance_sec': 'stream',
  'stream_finalize_delay_sec': 'stream',
  'vad_noise_floor_percentile': 'local_audio',
  'vad_enter_offset_db': 'local_audio',
  'vad_exit_offset_db': 'local_audio',
  'vad_absolute_enter_dbfs': 'local_audio',
  'vad_absolute_exit_dbfs': 'local_audio',
  'vad_enter_frames': 'local_audio',
  'vad_exit_frames': 'local_audio',
  'vad_min_speech_duration_sec': 'local_audio',
  'vad_merge_speech_gap_sec': 'local_audio',
  'vad_pause_threshold_sec': 'local_audio',
  'pitch_min_hz': 'local_audio',
  'pitch_max_hz': 'local_audio',
  'pitch_min_rms': 'local_audio',
  'pitch_min_confidence': 'local_audio',
  'pitch_max_zero_crossing_rate': 'local_audio',
  'overlap_min_consecutive_frames': 'local_audio',
  'overlap_min_confidence': 'local_audio',
  'subtitle_enabled': 'media',
  'scene_threshold': 'media',
};

/// 分组 wire 键 → Dart 字段名。
const highlightGroupFields = <String, String>{
  'quality': 'quality',
  'window': 'window',
  'stream': 'stream',
  'local_audio': 'localAudio',
  'media': 'media',
};

/// 版本化高光公开配置,与服务端/引擎 wire 同构:quality/window/stream/local_audio/media
/// 顶级嵌套分组直读,无扁平 analysis 中间视图。密钥只通过独立请求字段提交。
class HighlightConfig {
  final int version;
  final Map<String, dynamic> local;
  final Map<String, dynamic> quality;
  final Map<String, dynamic> window;
  final Map<String, dynamic> stream;
  final Map<String, dynamic> localAudio;
  final Map<String, dynamic> media;
  final Map<String, dynamic> export;
  final String secretRevision;
  final String analysisChain;
  final String audioFeatureSchema;
  final String promptVersion;

  const HighlightConfig({
    this.version = 0,
    this.local = const {},
    this.quality = const {},
    this.window = const {},
    this.stream = const {},
    this.localAudio = const {},
    this.media = const {},
    this.export = const {},
    this.secretRevision = '',
    this.analysisChain = highlightAudioTextStreamChain,
    this.audioFeatureSchema = highlightAudioFeatureSchema,
    this.promptVersion = highlightAudioTextPrompt,
  });

  factory HighlightConfig.fromJson(Map<String, dynamic> j) {
    final version = (j['version'] as num?)?.toInt() ?? 0;
    final fresh = version == 0;
    return HighlightConfig(
      version: version,
      local: (j['local'] as Map? ?? const {}).cast<String, dynamic>(),
      quality: (j['quality'] as Map? ?? const {}).cast<String, dynamic>(),
      window: (j['window'] as Map? ?? const {}).cast<String, dynamic>(),
      stream: (j['stream'] as Map? ?? const {}).cast<String, dynamic>(),
      localAudio: (j['local_audio'] as Map? ?? const {}).cast<String, dynamic>(),
      media: (j['media'] as Map? ?? const {}).cast<String, dynamic>(),
      export: (j['export'] as Map? ?? const {}).cast<String, dynamic>(),
      secretRevision: j['secret_revision'] as String? ?? '',
      analysisChain: j['analysis_chain'] as String? ??
          (fresh ? highlightAudioTextStreamChain : ''),
      audioFeatureSchema: j['audio_feature_schema'] as String? ??
          (fresh ? highlightAudioFeatureSchema : ''),
      promptVersion:
          j['prompt_version'] as String? ?? (fresh ? highlightAudioTextPrompt : ''),
    );
  }

  /// 按分组名取嵌套组,与 highlightGroupOf 配合直读原始 JSON 路径。
  Map<String, dynamic> group(String name) => switch (name) {
        'quality' => quality,
        'window' => window,
        'stream' => stream,
        'local_audio' => localAudio,
        'media' => media,
        _ => const {},
      };

  Map<String, dynamic> toJson() => {
        'version': version,
        'local': local,
        'quality': quality,
        'window': window,
        'stream': stream,
        'local_audio': localAudio,
        'media': media,
        if (export.isNotEmpty) 'export': export,
        'secret_revision': secretRevision,
        if (analysisChain.isNotEmpty) 'analysis_chain': analysisChain,
        if (audioFeatureSchema.isNotEmpty)
          'audio_feature_schema': audioFeatureSchema,
        if (promptVersion.isNotEmpty) 'prompt_version': promptVersion,
        'model_execution': highlightCenterExecution,
        'score_route': highlightCenterRoute,
      };

  bool get isLegacy =>
      analysisChain.isEmpty || analysisChain == highlightLegacyChain;
  bool get isStreaming => analysisChain == highlightAudioTextStreamChain;

  /// 旧视觉链与整集批处理链必须经用户显式修订：界面已不提供换链入口，
  /// 而引擎不静默迁移已存链，修订按钮是唯一出路。
  bool get needsRevision => isLegacy || analysisChain == highlightAudioTextChain;

  HighlightConfig copyWith({
    Map<String, dynamic>? local,
    Map<String, dynamic>? quality,
    Map<String, dynamic>? window,
    Map<String, dynamic>? stream,
    Map<String, dynamic>? localAudio,
    Map<String, dynamic>? media,
    Map<String, dynamic>? export,
    String? analysisChain,
    String? audioFeatureSchema,
    String? promptVersion,
    String? secretRevision,
  }) =>
      HighlightConfig(
        version: version,
        local: local ?? this.local,
        quality: quality ?? this.quality,
        window: window ?? this.window,
        stream: stream ?? this.stream,
        localAudio: localAudio ?? this.localAudio,
        media: media ?? this.media,
        export: export ?? this.export,
        secretRevision: secretRevision ?? this.secretRevision,
        analysisChain: analysisChain ?? this.analysisChain,
        audioFeatureSchema: audioFeatureSchema ?? this.audioFeatureSchema,
        promptVersion: promptVersion ?? this.promptVersion,
      );

}

class HighlightConfigResponse {
  final HighlightConfig config;
  final bool apiKeySet;

  const HighlightConfigResponse(this.config, this.apiKeySet);

  factory HighlightConfigResponse.fromJson(Map<String, dynamic> j) {
    final config = j['config'];
    if (config is! Map) {
      throw const FormatException('高光配置响应缺少 config');
    }
    return HighlightConfigResponse(
      HighlightConfig.fromJson(config.cast<String, dynamic>()),
      j['api_key_set'] as bool? ?? false,
    );
  }
}

class TemplateDetail {
  final TextTemplateDetailInfo template;
  final GenerationConfig generation;
  final DateTime? savedAt;

  const TemplateDetail({required this.template, this.generation = const GenerationConfig(), this.savedAt});

  factory TemplateDetail.fromJson(Map<String, dynamic> j) {
    final template = j['template'];
    final generation = j['generation'];
    if (template is! Map || generation is! Map) {
      throw const FormatException('本地模板详情缺少 template 或 generation');
    }
    return TemplateDetail(
      template: TextTemplateDetailInfo.fromJson(template.cast<String, dynamic>()),
      generation: GenerationConfig.fromJson(generation.cast<String, dynamic>()),
      savedAt: DateTime.tryParse(j['saved_at'] as String? ?? ''),
    );
  }

  Map<String, dynamic> toInputJson() => {
        'id': template.id,
        'name': template.name,
        'visual_requirement': template.visualRequirement,
        'camera_requirement': template.cameraRequirement,
        'dialogue_text': template.dialogueText,
        'generation': generation.toJson(),
      };
}

class TemplateDiff {
  final TemplateDetail from;
  final TemplateDetail to;

  const TemplateDiff(this.from, this.to);

  factory TemplateDiff.fromJson(Map<String, dynamic> j) {
    final from = j['from'];
    final to = j['to'];
    if (from is! Map || to is! Map) throw const FormatException('版本对比响应缺少 from/to');
    return TemplateDiff(
      TemplateDetail.fromJson(from.cast<String, dynamic>()),
      TemplateDetail.fromJson(to.cast<String, dynamic>()),
    );
  }
}

class TaskWindow {
  final List<TaskInfo> tasks;
  final int total;
  final bool hasNewer;
  final bool hasOlder;

  const TaskWindow(this.tasks, this.total, this.hasNewer, this.hasOlder);
}

const v3JobStatuses = <String>{
  'queued',
  'refining',
  'submitting',
  'running',
  'cancel_requested',
  'needs_review',
  'succeeded',
  'failed',
  'cancelled',
};

const v3ActiveJobStatuses = <String>{'queued', 'refining', 'submitting', 'running', 'cancel_requested'};

DateTime _requiredTime(Object? value, String field) {
  if (value is! String) throw FormatException('V3 $field 必须是 RFC3339 字符串');
  final parsed = DateTime.tryParse(value);
  if (parsed == null) throw FormatException('V3 $field 不是有效时间');
  return parsed;
}

DateTime? _optionalTime(Object? value, String field) {
  if (value == null || value == '') return null;
  return _requiredTime(value, field);
}

String _requiredId(Object? value) {
  if (value is! String || value.isEmpty) throw const FormatException('V3 job ID 必须是非空字符串');
  return value;
}

String _jobStatus(Object? value, {bool allowEmpty = false}) {
  if (allowEmpty && (value == null || value == '')) return '';
  if (value is! String || !v3JobStatuses.contains(value)) throw FormatException('未知 V3 任务状态: $value');
  return value;
}

class ImageRefInfo {
  final String imageId;
  final String sha256;

  const ImageRefInfo({this.imageId = '', this.sha256 = ''});

  factory ImageRefInfo.fromJson(Object? value) {
    if (value is! Map) return const ImageRefInfo();
    return ImageRefInfo(imageId: value['image_id'] as String? ?? '', sha256: value['sha256'] as String? ?? '');
  }
}

class PortraitVideoInput {
  final ImageRefInfo image;
  final String templateId;
  final int templateVersion;
  final String resolution;
  final int durationSeconds;
  final String ratio;

  const PortraitVideoInput({
    this.image = const ImageRefInfo(),
    this.templateId = '',
    this.templateVersion = 0,
    this.resolution = '',
    this.durationSeconds = 0,
    this.ratio = '',
  });

  factory PortraitVideoInput.fromJson(Object? value) {
    if (value is! Map) return const PortraitVideoInput();
    return PortraitVideoInput(
      image: ImageRefInfo.fromJson(value['image']),
      templateId: value['template_id'] as String? ?? '',
      templateVersion: (value['template_version'] as num?)?.toInt() ?? 0,
      resolution: value['resolution'] as String? ?? '',
      durationSeconds: (value['duration_seconds'] as num?)?.toInt() ?? 0,
      ratio: value['ratio'] as String? ?? '',
    );
  }
}

class PortraitVideoDraft {
  final String name;
  final String localImagePath;
  final String imageSHA256;
  final String templateId;
  final int templateVersion;
  final String resolution;
  final int durationSeconds;
  final String ratio;
  final String outputDir;
  final String outputResolution;
  final bool runNow;

  const PortraitVideoDraft({
    this.name = '',
    required this.localImagePath,
    required this.imageSHA256,
    required this.templateId,
    required this.templateVersion,
    required this.resolution,
    required this.durationSeconds,
    required this.ratio,
    required this.outputDir,
    this.outputResolution = 'original',
    this.runNow = true,
  });

  Map<String, dynamic> toJson() => {
        'name': name,
        'local_image_path': localImagePath,
        'image_sha256': imageSHA256,
        'template_id': templateId,
        'template_version': templateVersion,
        'resolution': resolution,
        'duration_seconds': durationSeconds,
        'ratio': ratio,
        'output_dir': outputDir,
        'output_resolution': outputResolution,
        'run_now': runNow,
      };
}

class TaskErrorInfo {
  final String code;
  final String message;

  const TaskErrorInfo({this.code = '', this.message = ''});

  factory TaskErrorInfo.fromJson(Object? value) {
    if (value is! Map) return const TaskErrorInfo();
    return TaskErrorInfo(code: value['code'] as String? ?? '', message: value['message'] as String? ?? '');
  }

  String get label => message.trim().isNotEmpty ? message.trim() : code.trim();
}

class ArtifactInfo {
  final String id;
  final String kind;
  final int schemaVersion;
  final int size;
  final String sha256;
  final DateTime? expiresAt;
  final String state;
  final String deliveryPath;
  final int deliverySize;
  final String deliverySha256;
  final String error;

  const ArtifactInfo({
    required this.id,
    this.kind = '',
    this.schemaVersion = 0,
    this.size = 0,
    this.sha256 = '',
    this.expiresAt,
    this.state = 'pending',
    this.deliveryPath = '',
    this.deliverySize = 0,
    this.deliverySha256 = '',
    this.error = '',
  });

  factory ArtifactInfo.fromJson(Map<String, dynamic> j) => ArtifactInfo(
        id: _requiredId(j['id']),
        kind: j['kind'] as String? ?? '',
        schemaVersion: (j['schema_version'] as num?)?.toInt() ?? 0,
        size: (j['size'] as num?)?.toInt() ?? 0,
        sha256: j['sha256'] as String? ?? '',
        expiresAt: _optionalTime(j['expires_at'], 'artifact.expires_at'),
        state: j['state'] as String? ?? 'pending',
        deliveryPath: j['delivery_path'] as String? ?? '',
        deliverySize: (j['delivery_size'] as num?)?.toInt() ?? 0,
        deliverySha256: j['delivery_sha256'] as String? ?? '',
        error: j['error'] as String? ?? '',
      );

  bool get delivered => state == 'delivered';
  bool get canOpen => delivered && deliveryPath.isNotEmpty;
  String get kindLabel => kind == 'video' ? '视频' : '产物';
  String get stateLabel => switch (state) {
        'pending' => '等待远端产物',
        'ready' => '待下载',
        'delivering' => '下载交付中',
        'delivered' => '已交付',
        'failed' => '交付失败',
        _ => '状态未知',
      };
}

class TaskInfo {
  final int sequence;
  final String id;
  final String remoteId;
  final String name;
  final String status;
  final String remoteStatus;
  final PortraitVideoInput input;
  final String localImagePath;
  final int imageSize;
  final String imageState;
  final String templateHash;
  final String outputDir;
  final String outputResolution;
  final List<ArtifactInfo> artifacts;
  final bool runRequested;
  final bool autoDownload;
  final bool downloadRequested;
  final bool createUnknown;
  final TaskErrorInfo? lastError;
  final DateTime createdAt;
  final DateTime updatedAt;
  final DateTime? remoteCreatedAt;

  const TaskInfo({
    required this.id,
    required this.name,
    required this.status,
    required this.createdAt,
    required this.updatedAt,
    this.sequence = 0,
    this.remoteId = '',
    this.remoteStatus = '',
    this.input = const PortraitVideoInput(),
    this.localImagePath = '',
    this.imageSize = 0,
    this.imageState = '',
    this.templateHash = '',
    this.outputDir = '',
    this.outputResolution = 'original',
    this.artifacts = const [],
    this.runRequested = false,
    this.autoDownload = true,
    this.downloadRequested = false,
    this.createUnknown = false,
    this.lastError,
    this.remoteCreatedAt,
  });

  factory TaskInfo.fromJson(Map<String, dynamic> j) => TaskInfo(
        sequence: (j['sequence'] as num?)?.toInt() ?? 0,
        id: _requiredId(j['id']),
        remoteId: j['job_id'] as String? ?? '',
        name: j['name'] as String? ?? '',
        status: _jobStatus(j['status']),
        remoteStatus: _jobStatus(j['remote_status'], allowEmpty: true),
        input: PortraitVideoInput.fromJson(j['input']),
        localImagePath: j['local_image_path'] as String? ?? '',
        imageSize: (j['image_size'] as num?)?.toInt() ?? 0,
        imageState: j['image_state'] as String? ?? '',
        templateHash: j['template_hash'] as String? ?? '',
        outputDir: j['output_dir'] as String? ?? '',
        outputResolution: j['output_resolution'] as String? ?? 'original',
        artifacts: (j['artifacts'] as List? ?? const [])
            .whereType<Map>()
            .map((item) => ArtifactInfo.fromJson(item.cast<String, dynamic>()))
            .toList(),
        runRequested: j['run_requested'] as bool? ?? false,
        autoDownload: j['auto_download'] as bool? ?? true,
        downloadRequested: j['download_requested'] as bool? ?? false,
        createUnknown: j['create_unknown'] as bool? ?? false,
        lastError: j['last_error'] is Map ? TaskErrorInfo.fromJson(j['last_error']) : null,
        createdAt: _requiredTime(j['created_at'], 'created_at'),
        updatedAt: _requiredTime(j['updated_at'], 'updated_at'),
        remoteCreatedAt: _optionalTime(j['remote_created_at'], 'remote_created_at'),
      );

  bool get active => v3ActiveJobStatuses.contains(status);
  bool get terminal => status == 'succeeded' || status == 'failed' || status == 'cancelled';
  bool get needsReview => status == 'needs_review';
  bool get remoteActive => v3ActiveJobStatuses.contains(remoteStatus);
  bool get canRun => status == 'queued' && !runRequested;
  bool get canCancel => active && runRequested;
  bool get awaitingDownload =>
      status == 'running' && remoteStatus == 'succeeded' && !runRequested && artifacts.any((item) => !item.delivered);
  bool get canDownload =>
      (remoteStatus == 'succeeded' || status == 'succeeded') && artifacts.any((item) => !item.delivered);
  bool get canDelete {
    final draft = status == 'queued' && !runRequested && remoteId.isEmpty && !createUnknown;
    return draft || (!active && !createUnknown && !remoteActive && remoteStatus != 'needs_review');
  }

  int get deliveredCount => artifacts.where((item) => item.delivered).length;
  bool get allArtifactsDelivered => artifacts.isNotEmpty && deliveredCount == artifacts.length;
  double get deliveryProgress =>
      artifacts.isEmpty ? (status == 'succeeded' ? 1 : 0) : deliveredCount / artifacts.length;
  String get statusLabel => awaitingDownload ? '待下载' : jobStatusLabel(status);
  String get remoteStatusLabel => remoteStatus.isEmpty ? '尚未提交' : jobStatusLabel(remoteStatus);
  String get imageStateLabel => switch (imageState) {
        'uploading' => '图片上传中',
        'uploaded' => '正脸校验中',
        'validated' => '正脸校验通过',
        'legacy' when remoteId.isNotEmpty || createUnknown => '旧任务保留远端恢复',
        'legacy' => '旧任务不可恢复',
        _ => '待服务端正脸校验',
      };
  int get stageIndex {
    if (status == 'succeeded' || remoteStatus == 'succeeded' || artifacts.isNotEmpty) return 4;
    if (remoteStatus == 'submitting' || remoteStatus == 'running' || remoteStatus == 'cancel_requested') return 3;
    if (remoteStatus == 'refining' || (remoteId.isNotEmpty && remoteStatus == 'queued')) return 2;
    if (imageState == 'uploaded' || imageState == 'validated') return 1;
    return 0;
  }

  String get stageLabel {
    if (status == 'succeeded') return '已完成';
    if (awaitingDownload) return '等待本地下载';
    if (remoteStatus == 'succeeded' || artifacts.any((item) => item.state == 'delivering')) return '本地下载中';
    if (remoteStatus == 'refining' || (remoteId.isNotEmpty && remoteStatus == 'queued')) return '文本微调中';
    if (remoteStatus == 'submitting' || remoteStatus == 'running') return '视频生成中';
    if (imageState == 'uploaded') return '正脸校验中';
    if (imageState == 'validated') return '正脸校验通过';
    if (imageState == 'uploading' || (runRequested && remoteId.isEmpty)) return '图片上传中';
    return '待上传校验';
  }

  String get createdLabel => formatTaskTime(createdAt);
}

const taskStageLabels = <String>['图片上传', '正脸校验', '文本微调', '视频生成', '本地下载'];

String jobStatusLabel(String status) => switch (status) {
      'queued' => '排队等待',
      'refining' => '文本微调中',
      'submitting' => '提交中',
      'running' => '运行中',
      'cancel_requested' => '取消中',
      'needs_review' => '需要人工核查',
      'succeeded' => '已完成',
      'failed' => '失败',
      'cancelled' => '已取消',
      _ => '未知状态',
    };

String formatTaskTime(DateTime value, {bool seconds = false}) {
  final date = value.toLocal();
  String two(int part) => part.toString().padLeft(2, '0');
  final day = '${date.year}-${two(date.month)}-${two(date.day)}';
  final time = '${two(date.hour)}:${two(date.minute)}';
  return seconds ? '$day $time:${two(date.second)}' : '$day $time';
}

class RunStateInfo {
  final bool running;
  final List<String> activeTaskIds;
  final int queued;
  final String stage;
  final String taskId;

  const RunStateInfo({
    this.running = false,
    this.activeTaskIds = const [],
    this.queued = 0,
    this.stage = '',
    this.taskId = '',
  });

  factory RunStateInfo.fromJson(Map<String, dynamic> j) => RunStateInfo(
        running: j['running'] as bool? ?? false,
        activeTaskIds: (j['active_task_ids'] as List? ?? const [])
            .whereType<String>()
            .where((id) => id.isNotEmpty)
            .toList(),
        queued: (j['queued'] as num?)?.toInt() ?? 0,
        stage: j['stage'] as String? ?? '',
        taskId: j['task_id'] as String? ?? '',
      );

  String get primaryTaskId =>
      taskId.isNotEmpty ? taskId : (activeTaskIds.isEmpty ? '' : activeTaskIds.first);
}

class EngineEvent {
  final String type;
  final String level;
  final String jobId;
  final TaskInfo? task;
  final TaskErrorInfo? error;
  final String msg;
  final String ts;

  const EngineEvent({
    required this.type,
    this.level = '',
    this.jobId = '',
    this.task,
    this.error,
    this.msg = '',
    this.ts = '',
  });

  factory EngineEvent.fromJson(Map<String, dynamic> j) => EngineEvent(
        type: j['type'] as String? ?? 'job',
        level: j['level'] is String ? j['level'] as String : '',
        jobId: j['job_id'] as String? ?? '',
        task: j['job'] is Map ? TaskInfo.fromJson((j['job'] as Map).cast<String, dynamic>()) : null,
        error: j['error'] is Map ? TaskErrorInfo.fromJson(j['error']) : null,
        msg: j['msg'] is String ? j['msg'] as String : '',
        ts: j['ts'] is String ? j['ts'] as String : '',
      );
}

Map<String, dynamic> decodeJsonObject(String body) {
  final decoded = jsonDecode(body);
  if (decoded is! Map) throw const FormatException('响应必须是 JSON 对象');
  return decoded.cast<String, dynamic>();
}
