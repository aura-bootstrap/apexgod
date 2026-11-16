import 'package:fengshen_admin_client/highlight_params.dart';

/// 与服务端 params_defaults.json 的 highlight 域等价的测试夹具：
/// 分析指标取投影默认表，成片时长取线上默认档。模型推理一律经客户端模型中心，
/// 下发面不再有任何模型字段。
Map<String, dynamic> highlightDomainFixture({
  String chain = highlightAnalysisChainAudioTextStreamV1,
  String schema = highlightAudioFeatureSchemaV1,
  Map<String, Object?> analysis = const {},
  Map<String, Object?> export = const {},
}) => {
      'analysis_chain': chain,
      'audio_feature_schema': schema,
      'analysis': {...highlightAnalysisDefaults, ...analysis},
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
}) {
  final domain = highlightDomainFixture(
    chain: highlightAnalysisChainLegacyContactSheetV1,
    schema: '',
    analysis: analysis,
  );
  final fields = domain['analysis'] as Map<String, dynamic>;
  for (final key in [...highlightExtendedConfigKeys, 'min_highlights_per_episode']) {
    fields.remove(key);
  }
  return domain;
}

/// 断代删除前的历史当前线整包：仍带 highlight.scoring 与分离设备。
/// 服务端只摘已存侧、显式提交一律拒，管理版整包回传前须自行摘掉。
Map<String, dynamic> retiredModelFieldsPayload(Map<String, dynamic> domain) => {
      'highlight': {
        ...domain,
        'scoring': {
          'provider': 'volcano',
          'base_url': 'https://ark.cn-beijing.volces.com/api/v3',
          'model': 'doubao-vision-pro-32k',
          'timeout_sec': 120,
          'vision_enabled': true,
        },
      },
      'dedup': {
        'audio_timbre': {
          'stem_separation': {'enabled': true, 'device': 'cuda'},
        },
      },
    };