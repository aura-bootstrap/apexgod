import 'models.dart';

/// 高光配置投影落点(与管理版 highlight_params 同构)。用户版是管理版的可编辑
/// 子集:本地覆盖稀疏落 config.json highlight.analysis/export,缺项即沿用服务器
/// 下发;界面回显与管理版同形态(滑杆+数值框),缺项以服务端最新下发回显,
/// 本地不存初始值、不写盘。
const highlightAnalysisChainAudioTextStreamV1 = 'audio_text_stream_v1';
const highlightAnalysisChainLegacyContactSheetV1 = 'legacy_contact_sheet_v1';

const highlightChainPath = 'highlight.analysis_chain';
const highlightExportDurationPath = 'highlight.export.export_duration_seconds';

String highlightAnalysisPath(String key) => 'highlight.analysis.$key';
String highlightExportPath(String field) => '$highlightExportDurationPath.$field';

/// 稀疏覆盖:仅本地已写入值,缺项返回 null(=沿用服务器)。
Object? highlightAnalysisOverride(Map<String, dynamic> data, String key) =>
    getPath(data, highlightAnalysisPath(key));

String highlightChainOf(Map<String, dynamic> data) {
  final value = getPath(data, highlightChainPath);
  return value is String && value.isNotEmpty
      ? value
      : highlightAnalysisChainAudioTextStreamV1;
}

bool highlightIsLegacy(Map<String, dynamic> data) =>
    highlightChainOf(data) == highlightAnalysisChainLegacyContactSheetV1;