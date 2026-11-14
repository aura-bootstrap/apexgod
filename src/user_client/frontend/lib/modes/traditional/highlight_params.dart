import 'models.dart';

/// 高光配置投影落点(与管理版 highlight_params 同构)。用户版是管理版的可编辑
/// 子集:本地覆盖稀疏落 config.json highlight.analysis/export,缺项即沿用服务器
/// 下发;界面回显与管理版同形态(滑杆+数值框),缺项以默认表回显但不写盘。
const highlightAnalysisChainAudioTextStreamV1 = 'audio_text_stream_v1';
const highlightAnalysisChainLegacyContactSheetV1 = 'legacy_contact_sheet_v1';

const highlightChainPath = 'highlight.analysis_chain';
const highlightExportDomainPath = 'highlight.export';
const highlightExportDurationPath = 'highlight.export.export_duration_seconds';

String highlightAnalysisPath(String key) => 'highlight.analysis.$key';
String highlightExportPath(String field) => '$highlightExportDurationPath.$field';

/// 缺项回显默认表:管理版 highlight_params.highlightAnalysisDefaults 的用户版子集,
/// 条目逐字一致。仅用于界面回显(与管理版缺项回显同语义),不写入 config.json。
const highlightAnalysisDefaults = <String, Object>{
  'min_highlight_score': 0.60,
  'min_completeness_score': 0.70,
  'min_highlights_per_episode': 1,
  'max_highlights_per_episode': 5,
  'candidate_min_sec': 10,
  'candidate_target_sec': 12,
  'candidate_max_sec': 15,
};

const highlightExportDefaults = <String, Object>{'min': 3, 'max': 60};

/// 稀疏覆盖:仅本地已写入值,缺项返回 null(=沿用服务器)。
Object? highlightAnalysisOverride(Map<String, dynamic> data, String key) =>
    getPath(data, highlightAnalysisPath(key));

/// 回显值:本地覆盖优先,缺项回落默认表(与管理版 highlightAnalysisValue 同语义)。
Object? highlightAnalysisValue(Map<String, dynamic> data, String key) =>
    highlightAnalysisOverride(data, key) ?? highlightAnalysisDefaults[key];

String highlightChainOf(Map<String, dynamic> data) {
  final value = getPath(data, highlightChainPath);
  return value is String && value.isNotEmpty
      ? value
      : highlightAnalysisChainAudioTextStreamV1;
}

bool highlightIsLegacy(Map<String, dynamic> data) =>
    highlightChainOf(data) == highlightAnalysisChainLegacyContactSheetV1;