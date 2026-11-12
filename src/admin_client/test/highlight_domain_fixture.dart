import 'package:fengshen_admin_client/highlight_params.dart';

/// 与服务端 params_defaults.json 的 highlight 域等价的测试夹具：
/// 分析指标取投影默认表，模型服务与成片时长取线上默认档。
Map<String, dynamic> highlightDomainFixture({
  String chain = highlightAnalysisChainAudioTextStreamV1,
  String schema = highlightAudioFeatureSchemaV1,
  Map<String, Object?> analysis = const {},
  Map<String, Object?> scoring = const {},
  Map<String, Object?> export = const {},
}) => {
      'analysis_chain': chain,
      'audio_feature_schema': schema,
      'analysis': {...highlightAnalysisDefaults, ...analysis},
      'scoring': {
        'provider': 'deepseek',
        'base_url': 'https://api.deepseek.com/v1',
        'model': 'deepseek-chat',
        'timeout_sec': 120,
        'vision_enabled': false,
        ...scoring,
      },
      'export': {
        'schema': 1,
        'export_duration_seconds': {
          'min': highlightExportDefaults['min'],
          'max': highlightExportDefaults['max'],
          'default': highlightExportDefaults['max'],
          ...export,
        },
      },
    };

/// 旧独立键迁移前的等价域：Contact Sheet 链、无 schema、无流式指标与每集保底数。
Map<String, dynamic> legacyHighlightDomainFixture({
  Map<String, Object?> analysis = const {},
  Map<String, Object?> scoring = const {},
}) {
  final domain = highlightDomainFixture(
    chain: highlightAnalysisChainLegacyContactSheetV1,
    schema: '',
    scoring: {
      'provider': 'volcano',
      'base_url': 'https://ark.cn-beijing.volces.com/api/v3',
      'model': 'doubao-vision-pro-32k',
      'vision_enabled': true,
      ...scoring,
    },
    analysis: analysis,
  );
  final fields = domain['analysis'] as Map<String, dynamic>;
  for (final key in [...highlightExtendedConfigKeys, 'min_highlights_per_episode']) {
    fields.remove(key);
  }
  return domain;
}