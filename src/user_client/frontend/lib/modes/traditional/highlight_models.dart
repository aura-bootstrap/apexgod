import 'dart:convert';

import 'highlight_export_models.dart';

const highlightAudioTextChain = 'audio_text_v1';
const highlightAudioTextStreamChain = 'audio_text_stream_v1';
const highlightLegacyChain = 'legacy_contact_sheet_v1';
const highlightAudioFeatureSchema = 'audio_features_v1';
const highlightAudioTextPrompt = 'audio_text_prompt_v1';
const highlightLocalBaseUrl = 'http://127.0.0.1:11434/v1';

/// 用户版公开评分投影。云端字段由服务器托管；本机秘密永远不属于此类型。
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

  HighlightScoringConfig copyWith({
    String? provider,
    String? baseUrl,
    String? model,
    int? timeoutSec,
    bool? visionEnabled,
  }) =>
      HighlightScoringConfig(
        provider: provider ?? this.provider,
        baseUrl: baseUrl ?? this.baseUrl,
        model: model ?? this.model,
        timeoutSec: timeoutSec ?? this.timeoutSec,
        visionEnabled: visionEnabled ?? this.visionEnabled,
      );
}

/// 可选的独立本机多模态投影。只有引擎返回 local_vision 时才会回传该域。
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

/// 独立高光配置的完整公开持久化投影。普通配置版本管理不包含这些字段。
class HighlightConfig {
  final int version;
  final Map<String, dynamic> local;
  final Map<String, dynamic> analysis;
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
    this.scoring = const HighlightScoringConfig(),
    this.secretRevision = '',
    this.analysisChain = highlightAudioTextChain,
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
      local: _stringMap(j['local']),
      analysis: _stringMap(j['analysis']),
      scoring: HighlightScoringConfig.fromJson(_stringMap(j['scoring'])),
      secretRevision: j['secret_revision'] as String? ?? '',
      analysisChain:
          j['analysis_chain'] as String? ?? (fresh ? highlightAudioTextChain : ''),
      audioFeatureSchema: j['audio_feature_schema'] as String? ??
          (fresh ? highlightAudioFeatureSchema : ''),
      promptVersion: j['prompt_version'] as String? ??
          (fresh ? highlightAudioTextPrompt : ''),
      modelExecution:
          j['model_execution'] as String? ?? (fresh ? 'local' : 'cloud'),
      scoreRoute:
          j['score_route'] as String? ?? (fresh ? 'loopback' : 'highlight_api'),
      localVision: vision is Map
          ? HighlightLocalVisionConfig.fromJson(_stringMap(vision))
          : const HighlightLocalVisionConfig(),
      localVisionSupported: j.containsKey('local_vision'),
    );
  }

  static Map<String, dynamic> _stringMap(Object? value) => value is Map
      ? value.map((key, value) => MapEntry(key.toString(), value))
      : <String, dynamic>{};

  Map<String, dynamic> toJson() => {
        'version': version,
        'local': local,
        'analysis': analysis,
        'scoring': scoring.toJson(),
        if (secretRevision.isNotEmpty) 'secret_revision': secretRevision,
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

  HighlightConfig copyWith({
    int? version,
    Map<String, dynamic>? local,
    Map<String, dynamic>? analysis,
    HighlightScoringConfig? scoring,
    String? secretRevision,
    String? analysisChain,
    String? audioFeatureSchema,
    String? promptVersion,
    String? modelExecution,
    String? scoreRoute,
    HighlightLocalVisionConfig? localVision,
    bool? localVisionSupported,
  }) =>
      HighlightConfig(
        version: version ?? this.version,
        local: local ?? this.local,
        analysis: analysis ?? this.analysis,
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

  /// 从已有公开域派生本地草稿，不沿用云端 Provider、端点、模型或秘密修订。
  HighlightConfig asLocalDraft() => copyWith(
        scoring: const HighlightScoringConfig(),
        secretRevision: '',
        modelExecution: 'local',
        scoreRoute: 'loopback',
        localVision: const HighlightLocalVisionConfig(),
      );
}

class HighlightConfigResponse {
  final HighlightConfig config;
  final bool apiKeySet;
  final bool localVisionApiKeySet;

  const HighlightConfigResponse(
    this.config,
    this.apiKeySet, {
    this.localVisionApiKeySet = false,
  });

  factory HighlightConfigResponse.fromJson(Map<String, dynamic> j) {
    final config = j['config'];
    if (config is! Map) {
      throw const FormatException('高光配置响应缺少 config');
    }
    // 只读取秘密状态；响应中的任何 api_key 字段都不得进入模型或界面。
    return HighlightConfigResponse(
      HighlightConfig.fromJson(HighlightConfig._stringMap(config)),
      j['api_key_set'] as bool? ?? false,
      localVisionApiKeySet: j['local_vision_api_key_set'] as bool? ?? false,
    );
  }
}

enum HighlightSnapshotKind { pending, audioText, legacy, ambiguous, center }

class HighlightConfigRef {
  final String track;
  final int version;
  final String sha256;

  const HighlightConfigRef({
    this.track = '',
    this.version = 0,
    this.sha256 = '',
  });

  factory HighlightConfigRef.fromJson(Object? value) {
    if (value is! Map) return const HighlightConfigRef();
    return HighlightConfigRef(
      track: value['track'] as String? ?? '',
      version: (value['version'] as num?)?.toInt() ?? 0,
      sha256: value['sha256'] as String? ?? '',
    );
  }

  bool get complete =>
      track == 'traditional' &&
      version > 0 &&
      RegExp(r'^[0-9a-f]{64}$').hasMatch(sha256);
}

/// 只从任务 params_json.highlight_execution 解析，绝不读取当前全局配置。
class HighlightTaskSnapshot {
  final HighlightSnapshotKind kind;
  final String analysisChain;
  final String modelExecution;
  final String scoreRoute;
  final bool localVision;
  final HighlightConfigRef configRef;
  final HighlightFrozenExport? frozenExport;

  const HighlightTaskSnapshot({
    required this.kind,
    this.analysisChain = '',
    this.modelExecution = '',
    this.scoreRoute = '',
    this.localVision = false,
    this.configRef = const HighlightConfigRef(),
    this.frozenExport,
  });

  static const pending = HighlightTaskSnapshot(kind: HighlightSnapshotKind.pending);
  static const ambiguous =
      HighlightTaskSnapshot(kind: HighlightSnapshotKind.ambiguous);

  factory HighlightTaskSnapshot.fromParams(Object? params) {
    Map<String, dynamic>? root;
    if (params is Map) {
      root = HighlightConfig._stringMap(params);
    } else if (params is String && params.isNotEmpty) {
      try {
        final decoded = jsonDecode(params);
        if (decoded is Map) root = HighlightConfig._stringMap(decoded);
      } catch (_) {
        return ambiguous;
      }
    }
    if (root == null) return pending;
    if (root.containsKey('highlight_center_execution')) {
      if (root.containsKey('highlight_execution')) return ambiguous;
      final center = root['highlight_center_execution'];
      if (center is! Map<String, dynamic> || center['schema'] is! int ||
          center['schema'] != 2 || center['model_execution'] != 'center' ||
          center['score_route'] != 'center' ||
          (center['analysis_chain'] != highlightAudioTextChain &&
              center['analysis_chain'] != highlightAudioTextStreamChain) ||
          center['audio_feature_schema'] != highlightAudioFeatureSchema ||
          center['prompt_version'] != highlightAudioTextPrompt ||
          center['vision_enabled'] is! bool) {
        return ambiguous;
      }
      try {
        return HighlightTaskSnapshot(
          kind: HighlightSnapshotKind.center,
          analysisChain: center['analysis_chain'] as String,
          modelExecution: 'center',
          scoreRoute: 'center',
          localVision: center['vision_enabled'] == true,
          frozenExport: HighlightFrozenExport.fromJson(center['export']),
        );
      } on FormatException {
        return ambiguous;
      }
    }
    final raw = root['highlight_execution'];
    if (raw == null) return pending;
    if (raw is! Map) return ambiguous;
    final j = HighlightConfig._stringMap(raw);
    final chain = j['analysis_chain'] as String? ?? '';
    final schema = j['audio_feature_schema'] as String? ?? '';
    final prompt = j['prompt_version'] as String? ?? '';
    final execution = j['model_execution'] as String? ?? '';
    final route = j['score_route'] as String? ?? '';
    final localVersion = (j['local_config_version'] as num?)?.toInt() ?? 0;
    final localHash = j['local_config_sha256'] as String? ?? '';
    final hasNewIdentity = chain.isNotEmpty ||
        schema.isNotEmpty ||
        prompt.isNotEmpty ||
        execution.isNotEmpty ||
        route.isNotEmpty ||
        localVersion != 0 ||
        localHash.isNotEmpty;
    if (!hasNewIdentity) {
      final ref = HighlightConfigRef.fromJson(j['config_ref']);
      final rawRef = j['config_ref'];
      final legacySecret = rawRef is Map
          ? rawRef['secret_revision'] as String? ?? ''
          : '';
      // 只有完整的旧执行快照才是 legacy；残缺旧结构同样属于 ambiguous。
      if (!ref.complete ||
          legacySecret.isEmpty ||
          j['local'] is! Map ||
          j['analysis'] is! Map ||
          j['scoring'] is! Map) {
        return ambiguous;
      }
      return HighlightTaskSnapshot(
        kind: HighlightSnapshotKind.legacy,
        configRef: ref,
      );
    }
    final ref = HighlightConfigRef.fromJson(j['config_ref']);
    final scoring = j['scoring'];
    final provider = scoring is Map ? scoring['provider'] as String? ?? '' : '';
    final validVersions = (chain == highlightAudioTextChain || chain == highlightAudioTextStreamChain) &&
        schema == highlightAudioFeatureSchema &&
        prompt == highlightAudioTextPrompt;
    final validRoute = (execution == 'local' &&
            route == 'loopback' &&
            provider == 'local' &&
            localVersion > 0 &&
            localHash.isNotEmpty) ||
        (execution == 'cloud' &&
            route == 'highlight_api' &&
            provider != 'local' &&
            localVersion == 0 &&
            localHash.isEmpty);
    if (!validVersions || !validRoute || !ref.complete) return ambiguous;
    final vision = j['local_vision'];
    final localVision = vision is Map
        ? vision['enabled'] == true
        : j['local_vision_enabled'] == true;
    if (execution != 'local' && localVision) return ambiguous;
    return HighlightTaskSnapshot(
      kind: HighlightSnapshotKind.audioText,
      analysisChain: chain,
      modelExecution: execution,
      scoreRoute: route,
      localVision: localVision,
      configRef: ref,
    );
  }

  bool get isAmbiguous => kind == HighlightSnapshotKind.ambiguous;
  bool get isAudioText => kind == HighlightSnapshotKind.audioText;

  String get executionLabel {
    if (isAmbiguous) return '执行快照无法判定';
    switch (kind) {
      case HighlightSnapshotKind.center:
        return '本机模型中心 · $analysisChain · ${frozenExport!.summary}'
            '${localVision ? ' · 中心视觉补充' : ''}';
      case HighlightSnapshotKind.pending:
        return '执行位置将在首次运行前固化';
      case HighlightSnapshotKind.legacy:
        return '旧版高光执行快照';
      case HighlightSnapshotKind.audioText:
        final base = modelExecution == 'local' ? '本地文本模型' : '云端文本模型';
        final vision = localVision ? ' · 本地视觉补充' : '';
        final ref = modelExecution == 'cloud'
            ? ' · ConfigRef ${configRef.track}/v${configRef.version}'
            : ' · 配置 v${configRef.version}';
        return '$base · $analysisChain$ref$vision';
      case HighlightSnapshotKind.ambiguous:
        return '执行快照无法判定';
    }
  }
}
