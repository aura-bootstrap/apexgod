import 'dart:convert';

import 'highlight_export_models.dart';

const highlightAudioTextChain = 'audio_text_v1';
const highlightAudioTextStreamChain = 'audio_text_stream_v1';
const highlightLegacyChain = 'legacy_contact_sheet_v1';
const highlightAudioFeatureSchema = 'audio_features_v1';
const highlightAudioTextPrompt = 'audio_text_prompt_v1';

/// 独立高光配置的公开视图,与服务端 wire 同构:quality/window/stream/local_audio
/// 顶级嵌套分组直读,无扁平 analysis 中间视图。用户版界面只消费 quality 组。
/// 模型推理一律经客户端模型中心:执行位置与路由是代码常量,不再是可配置字段。
class HighlightConfig {
  final int version;
  final Map<String, dynamic> local;
  final Map<String, dynamic> quality;
  final Map<String, dynamic> export;
  final String secretRevision;
  final String analysisChain;
  final String audioFeatureSchema;
  final String promptVersion;

  const HighlightConfig({
    this.version = 0,
    this.local = const {},
    this.quality = const {},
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
      local: _stringMap(j['local']),
      quality: _stringMap(j['quality']),
      export: _stringMap(j['export']),
      secretRevision: j['secret_revision'] as String? ?? '',
      analysisChain: j['analysis_chain'] as String? ??
          (fresh ? highlightAudioTextStreamChain : ''),
      audioFeatureSchema: j['audio_feature_schema'] as String? ??
          (fresh ? highlightAudioFeatureSchema : ''),
      promptVersion: j['prompt_version'] as String? ??
          (fresh ? highlightAudioTextPrompt : ''),
    );
  }

  static Map<String, dynamic> _stringMap(Object? value) => value is Map
      ? value.map((key, value) => MapEntry(key.toString(), value))
      : <String, dynamic>{};

  Map<String, dynamic> toJson() => {
        'version': version,
        'local': local,
        'quality': quality,
        if (export.isNotEmpty) 'export': export,
        if (secretRevision.isNotEmpty) 'secret_revision': secretRevision,
        if (analysisChain.isNotEmpty) 'analysis_chain': analysisChain,
        if (audioFeatureSchema.isNotEmpty)
          'audio_feature_schema': audioFeatureSchema,
        if (promptVersion.isNotEmpty) 'prompt_version': promptVersion,
      };

  bool get isLegacy =>
      analysisChain.isEmpty || analysisChain == highlightLegacyChain;

  HighlightConfig copyWith({
    int? version,
    Map<String, dynamic>? local,
    Map<String, dynamic>? quality,
    Map<String, dynamic>? export,
    String? secretRevision,
    String? analysisChain,
    String? audioFeatureSchema,
    String? promptVersion,
  }) =>
      HighlightConfig(
        version: version ?? this.version,
        local: local ?? this.local,
        quality: quality ?? this.quality,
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
    // 只读取秘密状态；响应中的任何 api_key 字段都不得进入模型或界面。
    return HighlightConfigResponse(
      HighlightConfig.fromJson(HighlightConfig._stringMap(config)),
      j['api_key_set'] as bool? ?? false,
    );
  }
}

enum HighlightSnapshotKind { pending, legacy, ambiguous, center }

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

/// 只从任务 params_json 的执行键解析，绝不读取当前全局配置。
class HighlightTaskSnapshot {
  final HighlightSnapshotKind kind;
  final String analysisChain;
  final HighlightConfigRef configRef;
  final HighlightFrozenExport? frozenExport;

  const HighlightTaskSnapshot({
    required this.kind,
    this.analysisChain = '',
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
          frozenExport: HighlightFrozenExport.fromJson(center['export']),
        );
      } on FormatException {
        return ambiguous;
      }
    }
    final raw = root['highlight_execution'];
    if (raw == null) return pending;
    if (raw is! Map) return ambiguous;
    // 历史执行档一律不可续跑:直连/云端身份矩阵已随传输层删除,这里只保留
    // 只读配置引用供证据展示,不再判定可运行性。
    return HighlightTaskSnapshot(
      kind: HighlightSnapshotKind.legacy,
      configRef: HighlightConfigRef.fromJson(
          HighlightConfig._stringMap(raw)['config_ref']),
    );
  }

  bool get isAmbiguous => kind == HighlightSnapshotKind.ambiguous;
  bool get isLegacy => kind == HighlightSnapshotKind.legacy;
}