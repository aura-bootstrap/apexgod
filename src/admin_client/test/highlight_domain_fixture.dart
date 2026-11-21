import 'package:fengshen_admin_client/highlight_params.dart';

/// 与服务端 params_defaults.json 的 highlight 域等价的测试夹具：
/// 分析指标取投影默认表并按 UI 卡片分组嵌套，成片时长取线上默认档。
/// 模型推理一律经客户端模型中心，下发面不再有任何模型字段。
Map<String, dynamic> highlightDomainFixture({
  String chain = highlightAnalysisChainAudioTextStreamV1,
  String schema = highlightAudioFeatureSchemaV1,
  Map<String, Object?> overrides = const {},
  Map<String, Object?> export = const {},
}) {
  final domain = <String, dynamic>{
    'analysis_chain': chain,
    'audio_feature_schema': schema,
  };
  for (final entry in {
    ...highlightAnalysisDefaults,
    ...highlightMediaDefaults,
    ...overrides,
  }.entries) {
    final group = highlightGroupOf[entry.key] ?? 'quality';
    final fields =
        domain.putIfAbsent(group, () => <String, dynamic>{}) as Map<String, dynamic>;
    fields[entry.key] = entry.value;
  }
  domain['export'] = _exportFixture(export);
  return domain;
}

Map<String, dynamic> _exportFixture(Map<String, Object?> export) => {
      'schema': 1,
      'export_duration_seconds': {
        'min': highlightExportDefaults['min'],
        'max': highlightExportDefaults['max'],
        'default': highlightExportDefaults['max'],
        ...export,
      },
    };

/// 旧独立键迁移前的等价域：Contact Sheet 链、无 schema、无流式指标与每集保底数。
/// 分组结构保持当前协议，仅链身份与字段集属于历史档。
Map<String, dynamic> legacyHighlightDomainFixture({
  Map<String, Object?> overrides = const {},
}) {
  final fields = <String, Object?>{...highlightAnalysisDefaults, ...overrides};
  for (final key in [...highlightExtendedConfigKeys, 'min_highlights_per_episode']) {
    fields.remove(key);
  }
  final domain = <String, dynamic>{
    'analysis_chain': highlightAnalysisChainLegacyContactSheetV1,
    'audio_feature_schema': '',
    'export': _exportFixture(const {}),
  };
  for (final entry in fields.entries) {
    final group = highlightGroupOf[entry.key]!;
    (domain.putIfAbsent(group, () => <String, dynamic>{})
        as Map<String, dynamic>)[entry.key] = entry.value;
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
        'stem_separation': {'enabled': true, 'device': 'cuda'},
      },
    };