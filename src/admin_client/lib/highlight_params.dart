import 'config_def.dart';

/// 高光配置已并入传统轨道 params 的 highlight 域：链标识挂域根，公开指标在 analysis，
/// 模型服务在 scoring（外置模型中心管理，界面不编辑），成片时长在 export。
/// 版本、乐观锁与历史全部由 ConfigStore 统一承担，这里只放投影落点与显示默认值。
const highlightAnalysisChainAudioTextV1 = 'audio_text_v1';
const highlightAnalysisChainAudioTextStreamV1 = 'audio_text_stream_v1';
const highlightAnalysisChainLegacyContactSheetV1 = 'legacy_contact_sheet_v1';
const highlightAudioFeatureSchemaV1 = 'audio_features_v1';

const highlightChainPath = 'highlight.analysis_chain';
const highlightSchemaPath = 'highlight.audio_feature_schema';
const highlightExportDurationPath = 'highlight.export.export_duration_seconds';

String highlightAnalysisPath(String key) => 'highlight.analysis.$key';
String highlightScoringPath(String key) => 'highlight.scoring.$key';
String highlightExportPath(String field) => '$highlightExportDurationPath.$field';

/// 仅属于完整音频文本配置的公开指标；legacy 与旧批处理线协议不补写这些字段。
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

/// 与服务端 params_defaults.json 的 highlight.analysis 默认表一致，仅用于缺项回显。
const highlightAnalysisDefaults = <String, Object>{
  'min_highlight_score': 0.60,
  'min_completeness_score': 0.70,
  'candidate_min_sec': 10,
  'candidate_target_sec': 12,
  'candidate_max_sec': 15,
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
  'min_highlights_per_episode': 1,
  'max_highlights_per_episode': 5,
  'max_candidates_per_episode': 0,
  'candidate_workers': 2,
  'stream_window_sec': 30,
  'stream_step_sec': 2,
  'stream_stable_rounds': 2,
  'stream_timestamp_tolerance_sec': 0.20,
  'stream_finalize_delay_sec': 2,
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

const highlightExportDefaults = <String, Object>{'min': 3, 'max': 60};

Object? highlightAnalysisValue(Map<String, dynamic> data, String key) =>
    getPath(data, highlightAnalysisPath(key)) ?? highlightAnalysisDefaults[key];

String highlightChainOf(Map<String, dynamic> data) {
  final value = getPath(data, highlightChainPath);
  return value is String && value.isNotEmpty
      ? value
      : highlightAnalysisChainAudioTextStreamV1;
}

String highlightSchemaOf(Map<String, dynamic> data) {
  final value = getPath(data, highlightSchemaPath);
  return value is String ? value : highlightAudioFeatureSchemaV1;
}

bool highlightIsLegacy(Map<String, dynamic> data) =>
    highlightChainOf(data) == highlightAnalysisChainLegacyContactSheetV1;

bool highlightIsStreaming(Map<String, dynamic> data) =>
    highlightChainOf(data) == highlightAnalysisChainAudioTextStreamV1;