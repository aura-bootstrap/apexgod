import 'dart:convert';

import 'package:http/http.dart' as http;

import 'util.dart';
import 'model_center_bindings.dart';

/// 管理 API 异常:status=HTTP 状态码,code=服务端错误码(如 UNAUTHORIZED)。
class ApiException implements Exception {
  final int status;
  final String code;
  final String message;
  final ParamsSnapshot? conflictSnapshot;
  const ApiException(
    this.status,
    this.code,
    this.message, {
    this.conflictSnapshot,
  });

  bool get unauthorized => status == 401 || code == 'UNAUTHORIZED';
  bool get forbidden => status == 403 || code == 'FORBIDDEN';
  bool get conflict => status == 409 || code == 'CONFLICT';

  @override
  String toString() => '$code: $message';
}

/// 登录会话:引擎签发的本地不透明句柄 + 用户名 + 角色(root|admin)。
/// 远端会话与记住令牌仅存在 Go 引擎；第四个兼容字段不再承载真实记住令牌。
class Session {
  final String token;
  final String username;
  final String role;
  final String rememberToken;
  const Session(
    this.token,
    this.username,
    this.role, [
    this.rememberToken = '',
  ]);
}

/// 管理员账号(root 的账号管理页列出;pass_hash 服务端不下发)。
class AdminUser {
  final String username;
  final String role;
  final String status; // active | disabled
  final int version;
  final int createdAt;
  final String createdBy;
  const AdminUser({
    required this.username,
    required this.role,
    required this.status,
    this.version = 0,
    this.createdAt = 0,
    this.createdBy = '',
  });

  bool get disabled => status == 'disabled';
  bool get isRoot => role == 'root';

  factory AdminUser.fromJson(Map<String, dynamic> j) => AdminUser(
    username: j['username'] as String? ?? '',
    role: j['role'] as String? ?? '',
    status: j['status'] as String? ?? '',
    version: (j['version'] as num?)?.toInt() ?? 0,
    createdAt: (j['created_at'] as num?)?.toInt() ?? 0,
    createdBy: j['created_by'] as String? ?? '',
  );
}

/// 授权码(与 billingserver Card json 同构;param_key_enc/GSI 服务端不下发)。
class AdminCard {
  final String pk; // 授权码原文(去 project 迁移后扁平 pk,无项目前缀)
  final String status; // new | bound | banned(惰性过期仍 bound)
  final String machineHash;
  final String deviceId;
  final int gen;
  final int validDays;
  final int activatedAt;
  final int expiresAt;
  final String batch;
  final String note;
  final int createdAt;
  final int verifyCount;
  final int firstVerifyAt;
  final int lastVerifyAt;
  final int unbindCount;
  final bool degraded; // 激活时磁盘序列号缺失,机器码为降级采集
  final bool vmHint; // 激活时检测到虚拟机迹象(仅提示,不作裁决)

  const AdminCard({
    required this.pk,
    required this.status,
    this.machineHash = '',
    this.deviceId = '',
    this.gen = 0,
    this.validDays = 0,
    this.activatedAt = 0,
    this.expiresAt = 0,
    this.batch = '',
    this.note = '',
    this.createdAt = 0,
    this.verifyCount = 0,
    this.firstVerifyAt = 0,
    this.lastVerifyAt = 0,
    this.unbindCount = 0,
    this.degraded = false,
    this.vmHint = false,
  });

  bool get expired =>
      status == 'bound' &&
      expiresAt > 0 &&
      expiresAt <= DateTime.now().millisecondsSinceEpoch ~/ 1000;

  /// 机器码展示值:优先稳定 device_id、回退 machine_hash(与用户版同则),
  /// 取前 16 位分组明文 XXXX-XXXX-XXXX-XXXX;未绑定返回空串。
  /// 全长 64 位值仅用于审计历史行改写与筛选上行,不外显。
  String get machineLabel =>
      groupMachine16(deviceId.isNotEmpty ? deviceId : machineHash);

  factory AdminCard.fromJson(Map<String, dynamic> j) => AdminCard(
    pk: j['pk'] as String? ?? '',
    status: j['status'] as String? ?? '',
    machineHash: j['machine_hash'] as String? ?? '',
    deviceId: j['device_id'] as String? ?? '',
    gen: (j['gen'] as num?)?.toInt() ?? 0,
    validDays: (j['valid_days'] as num?)?.toInt() ?? 0,
    activatedAt: (j['activated_at'] as num?)?.toInt() ?? 0,
    expiresAt: (j['expires_at'] as num?)?.toInt() ?? 0,
    batch: j['batch'] as String? ?? '',
    note: j['note'] as String? ?? '',
    createdAt: (j['created_at'] as num?)?.toInt() ?? 0,
    verifyCount: (j['verify_count'] as num?)?.toInt() ?? 0,
    firstVerifyAt: (j['first_verify_at'] as num?)?.toInt() ?? 0,
    lastVerifyAt: (j['last_verify_at'] as num?)?.toInt() ?? 0,
    unbindCount: (j['unbind_count'] as num?)?.toInt() ?? 0,
    degraded: j['degraded'] as bool? ?? false,
    vmHint: j['vm_hint'] as bool? ?? false,
  );
}

/// 一页授权码列表。
class CardPage {
  final List<AdminCard> cards;
  final String nextCursor;
  const CardPage(this.cards, this.nextCursor);
}

/// 审计行(sk=ts#seq#rand,ts 从 sk 拆)。
class AuditRow {
  final String actor;
  final String action;
  final String reason;
  final String detail;
  final int ts;
  const AuditRow(this.actor, this.action, this.reason, this.detail, this.ts);

  factory AuditRow.fromJson(Map<String, dynamic> j) {
    final sk = j['sk'] as String? ?? '';
    return AuditRow(
      j['actor'] as String? ?? '',
      j['action'] as String? ?? '',
      j['reason'] as String? ?? '',
      j['detail'] as String? ?? '',
      int.tryParse(sk.split('#').first) ?? 0,
    );
  }
}

enum ConfigTrack { v2, v3 }

enum Provider { deepseek, minimax }

class ProviderSecretStatus {
  final bool isSet;
  final String maskedKey;
  final int updatedAt;
  const ProviderSecretStatus({
    this.isSet = false,
    this.maskedKey = '',
    this.updatedAt = 0,
  });

  factory ProviderSecretStatus.fromJson(Map<String, dynamic>? json) =>
      ProviderSecretStatus(
        isSet: json?['is_set'] as bool? ?? false,
        maskedKey: json?['masked_key'] as String? ?? '',
        updatedAt: (json?['updated_at'] as num?)?.toInt() ?? 0,
      );
}

class ProviderSecretStatuses {
  final ProviderSecretStatus deepseek;
  final ProviderSecretStatus minimax;
  const ProviderSecretStatuses({
    this.deepseek = const ProviderSecretStatus(),
    this.minimax = const ProviderSecretStatus(),
  });

  factory ProviderSecretStatuses.fromJson(Map<String, dynamic>? json) =>
      ProviderSecretStatuses(
        deepseek: ProviderSecretStatus.fromJson(
          (json?['deepseek'] as Map?)?.cast<String, dynamic>(),
        ),
        minimax: ProviderSecretStatus.fromJson(
          (json?['minimax'] as Map?)?.cast<String, dynamic>(),
        ),
      );
}

class ParamsSnapshot {
  final int version;
  final String payload;
  final ProviderSecretStatuses providerSecrets;
  const ParamsSnapshot(
    this.version,
    this.payload, [
    this.providerSecrets = const ProviderSecretStatuses(),
  ]);
}

/// 参数历史索引条目(服务端 dynamo_fengshen_params_hist;版本管理列表用)。
class ParamHistEntry {
  final int version;
  final int savedAt;
  final String actor;
  const ParamHistEntry(this.version, this.savedAt, this.actor);

  factory ParamHistEntry.fromJson(Map<String, dynamic> j) => ParamHistEntry(
    (j['version'] as num?)?.toInt() ?? 0,
    (j['saved_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
  );
}

/// 独立最终导出策略，不参与 HighlightConfig 的 canonical JSON。
class HighlightExportPolicy {
  final int min;
  final int max;
  final int defaultSeconds;
  const HighlightExportPolicy({required this.min, required this.max, required this.defaultSeconds});

  String? validate() => min < 3 || min > defaultSeconds || defaultSeconds > max || max > 60
      ? '时长必须为整数秒，满足 3 ≤ 最小 ≤ 默认 ≤ 最大 ≤ 60'
      : null;

  Map<String, dynamic> toJson() => {
    'schema': 1,
    'export_duration_seconds': {'min': min, 'max': max, 'default': defaultSeconds},
  };

  factory HighlightExportPolicy.fromJson(Map<String, dynamic> json) {
    final duration = json['export_duration_seconds'];
    if (json['schema'] != 1 || json['schema'] is! int || duration is! Map ||
        duration['min'] is! int || duration['max'] is! int || duration['default'] is! int) {
      throw const FormatException('导出策略字段无效');
    }
    final policy = HighlightExportPolicy(min: duration['min'] as int,
        max: duration['max'] as int, defaultSeconds: duration['default'] as int);
    final validation = policy.validate();
    if (validation != null) throw FormatException(validation);
    return policy;
  }
}

class HighlightExportPolicySnapshot {
  final int version;
  final String sha256;
  final HighlightExportPolicy policy;
  final int savedAt;
  final String actor;
  const HighlightExportPolicySnapshot({required this.version, required this.sha256,
    required this.policy, required this.savedAt, required this.actor});

  factory HighlightExportPolicySnapshot.fromJson(Map<String, dynamic> json) {
    if (json['version'] is! int || (json['version'] as int) < 1 ||
        json['sha256'] is! String || !RegExp(r'^[a-f0-9]{64}$').hasMatch(json['sha256'] as String) ||
        json['policy'] is! Map<String, dynamic> || json['saved_at'] is! int ||
        (json['saved_at'] as int) <= 0 || json['actor'] is! String) {
      throw const FormatException('导出策略版本响应无效');
    }
    return HighlightExportPolicySnapshot(version: json['version'] as int,
      sha256: json['sha256'] as String,
      policy: HighlightExportPolicy.fromJson(json['policy'] as Map<String, dynamic>),
      savedAt: json['saved_at'] as int, actor: json['actor'] as String);
  }
}

/// 单个历史版本详情(含完整 payload;版本对比页用,只读)。
class ParamHistDetail {
  final int version;
  final int savedAt;
  final String actor;
  final Map<String, dynamic> payload;
  const ParamHistDetail(this.version, this.savedAt, this.actor, this.payload);

  factory ParamHistDetail.fromJson(Map<String, dynamic> j) => ParamHistDetail(
    (j['version'] as num?)?.toInt() ?? 0,
    (j['saved_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
    ((j['payload'] as Map?) ?? const {}).cast<String, dynamic>(),
  );
}

/// 配置版本锁定线索引条目(不含 payload)。锁定线 = 某次参数 payload 的只读快照,
/// 服务客户端版本 <= [maxClientVersion] 的请求;不上报版本的老客户端按 0.0.0 命中最早一条。
class ParamLockEntry {
  final int id;
  final String maxClientVersion;
  final int version; // 快照来源的参数版本号
  final int createdAt;
  final String actor;
  const ParamLockEntry(
    this.id,
    this.maxClientVersion,
    this.version,
    this.createdAt,
    this.actor,
  );

  factory ParamLockEntry.fromJson(Map<String, dynamic> j) => ParamLockEntry(
    (j['id'] as num?)?.toInt() ?? 0,
    j['max_client_version'] as String? ?? '',
    (j['version'] as num?)?.toInt() ?? 0,
    (j['created_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
  );
}

/// 单条锁定线详情(含完整 payload;只读查看与拷贝用,不可编辑、不可回滚)。
class ParamLockDetail {
  final int id;
  final String maxClientVersion;
  final int version;
  final int createdAt;
  final String actor;
  final Map<String, dynamic> payload;
  const ParamLockDetail(
    this.id,
    this.maxClientVersion,
    this.version,
    this.createdAt,
    this.actor,
    this.payload,
  );

  factory ParamLockDetail.fromJson(Map<String, dynamic> j) => ParamLockDetail(
    (j['id'] as num?)?.toInt() ?? 0,
    j['max_client_version'] as String? ?? '',
    (j['version'] as num?)?.toInt() ?? 0,
    (j['created_at'] as num?)?.toInt() ?? 0,
    j['actor'] as String? ?? '',
    ((j['payload'] as Map?) ?? const {}).cast<String, dynamic>(),
  );
}

/// 列表筛选(空=不限)。
class CardFilter {
  String status;
  String batch;
  String keyPrefix;
  String machine;
  int from; // created_at 下界(秒),0=不限
  int to;
  CardFilter({
    this.status = '',
    this.batch = '',
    this.keyPrefix = '',
    this.machine = '',
    this.from = 0,
    this.to = 0,
  });

  /// 拼 query 串(测试断言点:只带非空项)。
  Map<String, String> toQuery() => {
    if (status.isNotEmpty) 'status': status,
    if (batch.isNotEmpty) 'batch': batch,
    if (keyPrefix.isNotEmpty) 'key_prefix': keyPrefix,
    if (machine.isNotEmpty) 'machine': machine,
    if (from > 0) 'from': '$from',
    if (to > 0) 'to': '$to',
  };
}

class V3TemplateSummaryPage {
  final List<Map<String, dynamic>> templates;
  final int page;
  final int pageSize;
  final int total;
  final int totalPages;

  const V3TemplateSummaryPage({
    required this.templates,
    required this.page,
    required this.pageSize,
    required this.total,
    required this.totalPages,
  });
}

enum HighlightProvider { volcano, deepseek }

const highlightAnalysisChainAudioTextV1 = 'audio_text_v1';
const highlightAnalysisChainAudioTextStreamV1 = 'audio_text_stream_v1';
const highlightAnalysisChainLegacyContactSheetV1 = 'legacy_contact_sheet_v1';
const highlightAudioFeatureSchemaV1 = 'audio_features_v1';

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

class HighlightSecretStatus {
  final bool isSet;
  final String maskedKey;
  final int updatedAt;
  const HighlightSecretStatus({
    this.isSet = false,
    this.maskedKey = '',
    this.updatedAt = 0,
  });

  bool get apiKeySet => isSet;

  factory HighlightSecretStatus.fromJson(Map<String, dynamic>? json) {
    final isSet = (json?['api_key_set'] as bool?) ??
        (json?['is_set'] as bool?) ??
        false;
    return HighlightSecretStatus(
      isSet: isSet,
      // 即使服务端异常返回其他掩码，管理端状态投影也只保留纯星号。
      maskedKey: isSet ? '********' : '',
      updatedAt: (json?['updated_at'] as num?)?.toInt() ?? 0,
    );
  }
}

class HighlightSecretStatuses {
  final HighlightSecretStatus volcano;
  final HighlightSecretStatus deepseek;
  const HighlightSecretStatuses({
    this.volcano = const HighlightSecretStatus(),
    this.deepseek = const HighlightSecretStatus(),
  });

  HighlightSecretStatus operator [](HighlightProvider provider) =>
      provider == HighlightProvider.volcano ? volcano : deepseek;

  HighlightSecretStatuses withStatus(
    HighlightProvider provider,
    HighlightSecretStatus status,
  ) => provider == HighlightProvider.volcano
      ? HighlightSecretStatuses(volcano: status, deepseek: deepseek)
      : HighlightSecretStatuses(volcano: volcano, deepseek: status);

  factory HighlightSecretStatuses.fromJson(Map<String, dynamic>? json) =>
      HighlightSecretStatuses(
        volcano: HighlightSecretStatus.fromJson(
          (json?['volcano'] as Map?)?.cast<String, dynamic>(),
        ),
        deepseek: HighlightSecretStatus.fromJson(
          (json?['deepseek'] as Map?)?.cast<String, dynamic>(),
        ),
      );
}

class HighlightConfig {
  final String analysisChain;
  final String audioFeatureSchema;
  final bool isLegacy;
  final double minHighlightScore;
  final double minCompletenessScore;
  final double candidateMinSec;
  final double candidateTargetSec;
  final double candidateMaxSec;
  final double longShotStepSec;
  final double minCandidateStartGapSec;
  final double statementPauseSec;
  final double maxContextExpansionSec;
  final double maxEventDurationSec;
  final double maxLeadSec;
  final double maxTrailSec;
  final double minMeanWordProbability;
  final double minBoundaryWordProbability;
  final double duplicateOverlapRatio;
  final int minHighlightsPerEpisode;
  final int maxHighlightsPerEpisode;
  final int maxCandidatesPerEpisode;
  final int candidateWorkers;
  final double streamWindowSec;
  final double streamStepSec;
  final int streamStableRounds;
  final double streamTimestampToleranceSec;
  final double streamFinalizeDelaySec;
  final double vadNoiseFloorPercentile;
  final double vadEnterOffsetDb;
  final double vadExitOffsetDb;
  final double vadAbsoluteEnterDbfs;
  final double vadAbsoluteExitDbfs;
  final int vadEnterFrames;
  final int vadExitFrames;
  final double vadMinSpeechDurationSec;
  final double vadMergeSpeechGapSec;
  final double vadPauseThresholdSec;
  final double pitchMinHz;
  final double pitchMaxHz;
  final double pitchMinRms;
  final double pitchMinConfidence;
  final double pitchMaxZeroCrossingRate;
  final int overlapMinConsecutiveFrames;
  final double overlapMinConfidence;
  final HighlightProvider provider;
  final String baseUrl;
  final String model;
  final int timeoutSec;
  final bool visionEnabled;

  const HighlightConfig({
    this.analysisChain = highlightAnalysisChainAudioTextStreamV1,
    this.audioFeatureSchema = highlightAudioFeatureSchemaV1,
    this.isLegacy = false,
    this.minHighlightScore = 0.60,
    this.minCompletenessScore = 0.70,
    this.candidateMinSec = 10,
    this.candidateTargetSec = 12,
    this.candidateMaxSec = 15,
    this.longShotStepSec = 10,
    this.minCandidateStartGapSec = 5,
    this.statementPauseSec = 0.6,
    this.maxContextExpansionSec = 8,
    this.maxEventDurationSec = 136,
    this.maxLeadSec = 0.12,
    this.maxTrailSec = 0.20,
    this.minMeanWordProbability = 0.5,
    this.minBoundaryWordProbability = 0.35,
    this.duplicateOverlapRatio = 0.5,
    this.minHighlightsPerEpisode = 1,
    this.maxHighlightsPerEpisode = 5,
    this.maxCandidatesPerEpisode = 0,
    this.candidateWorkers = 2,
    this.streamWindowSec = 30,
    this.streamStepSec = 2,
    this.streamStableRounds = 2,
    this.streamTimestampToleranceSec = 0.20,
    this.streamFinalizeDelaySec = 2,
    this.vadNoiseFloorPercentile = 20,
    this.vadEnterOffsetDb = 10,
    this.vadExitOffsetDb = 6,
    this.vadAbsoluteEnterDbfs = -50,
    this.vadAbsoluteExitDbfs = -55,
    this.vadEnterFrames = 2,
    this.vadExitFrames = 3,
    this.vadMinSpeechDurationSec = 0.06,
    this.vadMergeSpeechGapSec = 0.20,
    this.vadPauseThresholdSec = 0.35,
    this.pitchMinHz = 70,
    this.pitchMaxHz = 350,
    this.pitchMinRms = 0.003,
    this.pitchMinConfidence = 0.55,
    this.pitchMaxZeroCrossingRate = 0.30,
    this.overlapMinConsecutiveFrames = 3,
    this.overlapMinConfidence = 0.60,
    this.provider = HighlightProvider.deepseek,
    this.baseUrl = 'https://api.deepseek.com/v1',
    this.model = 'deepseek-chat',
    this.timeoutSec = 120,
    this.visionEnabled = false,
  });

  bool get isStreaming => analysisChain == highlightAnalysisChainAudioTextStreamV1;

  factory HighlightConfig.fromJson(
    Map<String, dynamic> json, {
    bool legacy = false,
    bool requireAnalysisFields = false,
  }) {
    final defaults = const HighlightConfig();
    double number(String key, double fallback) {
      if (!json.containsKey(key)) return fallback;
      final value = json[key];
      return value is num ? value.toDouble() : double.nan;
    }

    int integer(String key, int fallback) {
      if (!json.containsKey(key)) return fallback;
      final value = json[key];
      if (value is int) return value;
      if (value is double && value.isFinite && value == value.truncate()) {
        return value.toInt();
      }
      return -1;
    }

    String analysisField(String key, String fallback) {
      if (json.containsKey(key)) {
        return json[key] is String ? json[key] as String : '';
      }
      return requireAnalysisFields ? '' : fallback;
    }

    return HighlightConfig(
      analysisChain: legacy
          ? highlightAnalysisChainLegacyContactSheetV1
          : analysisField('analysis_chain', defaults.analysisChain),
      audioFeatureSchema: legacy
          ? ''
          : analysisField('audio_feature_schema', defaults.audioFeatureSchema),
      isLegacy: legacy,
      minHighlightScore: number('min_highlight_score', defaults.minHighlightScore),
      minCompletenessScore: number('min_completeness_score', defaults.minCompletenessScore),
      candidateMinSec: number('candidate_min_sec', defaults.candidateMinSec),
      candidateTargetSec: number('candidate_target_sec', defaults.candidateTargetSec),
      candidateMaxSec: number('candidate_max_sec', defaults.candidateMaxSec),
      longShotStepSec: number('long_shot_step_sec', defaults.longShotStepSec),
      minCandidateStartGapSec: number('min_candidate_start_gap_sec', defaults.minCandidateStartGapSec),
      statementPauseSec: number('statement_pause_sec', defaults.statementPauseSec),
      maxContextExpansionSec: number('max_context_expansion_sec', defaults.maxContextExpansionSec),
      maxEventDurationSec: number('max_event_duration_sec', defaults.maxEventDurationSec),
      maxLeadSec: number('max_lead_sec', defaults.maxLeadSec),
      maxTrailSec: number('max_trail_sec', defaults.maxTrailSec),
      minMeanWordProbability: number('min_mean_word_probability', defaults.minMeanWordProbability),
      minBoundaryWordProbability: number('min_boundary_word_probability', defaults.minBoundaryWordProbability),
      duplicateOverlapRatio: number('duplicate_overlap_ratio', defaults.duplicateOverlapRatio),
      minHighlightsPerEpisode: integer('min_highlights_per_episode', defaults.minHighlightsPerEpisode),
      maxHighlightsPerEpisode: integer('max_highlights_per_episode', defaults.maxHighlightsPerEpisode),
      maxCandidatesPerEpisode: integer('max_candidates_per_episode', defaults.maxCandidatesPerEpisode),
      candidateWorkers: integer('candidate_workers', defaults.candidateWorkers),
      streamWindowSec: number('stream_window_sec', defaults.streamWindowSec),
      streamStepSec: number('stream_step_sec', defaults.streamStepSec),
      streamStableRounds: integer('stream_stable_rounds', defaults.streamStableRounds),
      streamTimestampToleranceSec: number('stream_timestamp_tolerance_sec', defaults.streamTimestampToleranceSec),
      streamFinalizeDelaySec: number('stream_finalize_delay_sec', defaults.streamFinalizeDelaySec),
      vadNoiseFloorPercentile: number('vad_noise_floor_percentile', defaults.vadNoiseFloorPercentile),
      vadEnterOffsetDb: number('vad_enter_offset_db', defaults.vadEnterOffsetDb),
      vadExitOffsetDb: number('vad_exit_offset_db', defaults.vadExitOffsetDb),
      vadAbsoluteEnterDbfs: number('vad_absolute_enter_dbfs', defaults.vadAbsoluteEnterDbfs),
      vadAbsoluteExitDbfs: number('vad_absolute_exit_dbfs', defaults.vadAbsoluteExitDbfs),
      vadEnterFrames: integer('vad_enter_frames', defaults.vadEnterFrames),
      vadExitFrames: integer('vad_exit_frames', defaults.vadExitFrames),
      vadMinSpeechDurationSec: number('vad_min_speech_duration_sec', defaults.vadMinSpeechDurationSec),
      vadMergeSpeechGapSec: number('vad_merge_speech_gap_sec', defaults.vadMergeSpeechGapSec),
      vadPauseThresholdSec: number('vad_pause_threshold_sec', defaults.vadPauseThresholdSec),
      pitchMinHz: number('pitch_min_hz', defaults.pitchMinHz),
      pitchMaxHz: number('pitch_max_hz', defaults.pitchMaxHz),
      pitchMinRms: number('pitch_min_rms', defaults.pitchMinRms),
      pitchMinConfidence: number('pitch_min_confidence', defaults.pitchMinConfidence),
      pitchMaxZeroCrossingRate: number('pitch_max_zero_crossing_rate', defaults.pitchMaxZeroCrossingRate),
      overlapMinConsecutiveFrames: integer('overlap_min_consecutive_frames', defaults.overlapMinConsecutiveFrames),
      overlapMinConfidence: number('overlap_min_confidence', defaults.overlapMinConfidence),
      provider: HighlightProvider.values.firstWhere(
        (value) => value.name == json['provider'],
        orElse: () => defaults.provider,
      ),
      baseUrl: json['base_url'] as String? ?? defaults.baseUrl,
      model: json['model'] as String? ?? defaults.model,
      timeoutSec: integer('timeout_sec', defaults.timeoutSec),
      visionEnabled: json['vision_enabled'] as bool? ?? defaults.visionEnabled,
    );
  }

  Map<String, dynamic> toJson() => {
    if (!isLegacy) ...{
      'analysis_chain': analysisChain,
      'audio_feature_schema': audioFeatureSchema,
    },
    'min_highlight_score': minHighlightScore,
    'min_completeness_score': minCompletenessScore,
    'candidate_min_sec': candidateMinSec,
    'candidate_target_sec': candidateTargetSec,
    'candidate_max_sec': candidateMaxSec,
    'long_shot_step_sec': longShotStepSec,
    'min_candidate_start_gap_sec': minCandidateStartGapSec,
    'statement_pause_sec': statementPauseSec,
    'max_context_expansion_sec': maxContextExpansionSec,
    'max_event_duration_sec': maxEventDurationSec,
    'max_lead_sec': maxLeadSec,
    'max_trail_sec': maxTrailSec,
    'min_mean_word_probability': minMeanWordProbability,
    'min_boundary_word_probability': minBoundaryWordProbability,
    'duplicate_overlap_ratio': duplicateOverlapRatio,
    if (!isLegacy) 'min_highlights_per_episode': minHighlightsPerEpisode,
    'max_highlights_per_episode': maxHighlightsPerEpisode,
    if (isStreaming) ...{
      'max_candidates_per_episode': maxCandidatesPerEpisode,
      'stream_window_sec': streamWindowSec,
      'stream_step_sec': streamStepSec,
      'stream_stable_rounds': streamStableRounds,
      'stream_timestamp_tolerance_sec': streamTimestampToleranceSec,
      'stream_finalize_delay_sec': streamFinalizeDelaySec,
      'vad_noise_floor_percentile': vadNoiseFloorPercentile,
      'vad_enter_offset_db': vadEnterOffsetDb,
      'vad_exit_offset_db': vadExitOffsetDb,
      'vad_absolute_enter_dbfs': vadAbsoluteEnterDbfs,
      'vad_absolute_exit_dbfs': vadAbsoluteExitDbfs,
      'vad_enter_frames': vadEnterFrames,
      'vad_exit_frames': vadExitFrames,
      'vad_min_speech_duration_sec': vadMinSpeechDurationSec,
      'vad_merge_speech_gap_sec': vadMergeSpeechGapSec,
      'vad_pause_threshold_sec': vadPauseThresholdSec,
      'pitch_min_hz': pitchMinHz,
      'pitch_max_hz': pitchMaxHz,
      'pitch_min_rms': pitchMinRms,
      'pitch_min_confidence': pitchMinConfidence,
      'pitch_max_zero_crossing_rate': pitchMaxZeroCrossingRate,
      'overlap_min_consecutive_frames': overlapMinConsecutiveFrames,
      'overlap_min_confidence': overlapMinConfidence,
    },
    'candidate_workers': candidateWorkers,
    'provider': provider.name,
    'base_url': baseUrl,
    'model': model,
    'timeout_sec': timeoutSec,
    'vision_enabled': isLegacy ? visionEnabled : false,
  };

  HighlightConfig withField(String key, Object value) {
    if (isLegacy) return this;
    return HighlightConfig.fromJson(
      {...toJson(), key: value},
      requireAnalysisFields: true,
    );
  }

  String? validate() {
    if (!isLegacy &&
        analysisChain != highlightAnalysisChainAudioTextV1 &&
        analysisChain != highlightAnalysisChainAudioTextStreamV1) {
      return 'analysis_chain 仅支持 $highlightAnalysisChainAudioTextStreamV1 或 $highlightAnalysisChainAudioTextV1';
    }
    if (!isLegacy && audioFeatureSchema != highlightAudioFeatureSchemaV1) {
      return 'audio_feature_schema 仅支持 $highlightAudioFeatureSchemaV1';
    }
    String? range(String key, double value, double min, double max) {
      if (!value.isFinite || value < min || value > max) {
        return '$key 须在 $min..$max 之间';
      }
      return null;
    }

    for (final entry in <String, double>{
      'min_highlight_score': minHighlightScore,
      'min_completeness_score': minCompletenessScore,
      'min_mean_word_probability': minMeanWordProbability,
      'min_boundary_word_probability': minBoundaryWordProbability,
      'duplicate_overlap_ratio': duplicateOverlapRatio,
    }.entries) {
      final error = range(entry.key, entry.value, 0, 1);
      if (error != null) return error;
    }
    for (final entry in <String, double>{
      'candidate_min_sec': candidateMinSec,
      'candidate_target_sec': candidateTargetSec,
      'candidate_max_sec': candidateMaxSec,
      'long_shot_step_sec': longShotStepSec,
      'min_candidate_start_gap_sec': minCandidateStartGapSec,
      'statement_pause_sec': statementPauseSec,
      'max_context_expansion_sec': maxContextExpansionSec,
      'max_event_duration_sec': maxEventDurationSec,
      'max_lead_sec': maxLeadSec,
      'max_trail_sec': maxTrailSec,
    }.entries) {
      if (!entry.value.isFinite) return '${entry.key} 须为有限数字';
    }
    if (candidateMinSec <= 0 ||
        candidateMinSec > candidateTargetSec ||
        candidateTargetSec > candidateMaxSec ||
        candidateMaxSec > 600) {
      return 'candidate_min_sec/candidate_target_sec/candidate_max_sec 须满足 0 < min <= target <= max <= 600';
    }
    final longShotError = range('long_shot_step_sec', longShotStepSec, 1, candidateMaxSec);
    if (longShotError != null) return longShotError;
    if (isStreaming && longShotStepSec > candidateTargetSec) {
      return 'long_shot_step_sec 不得大于 candidate_target_sec，长语音窗口必须连续或有重叠';
    }
    final startGapError = range('min_candidate_start_gap_sec', minCandidateStartGapSec, 0, candidateMaxSec);
    if (startGapError != null) return startGapError;
    final pauseError = range('statement_pause_sec', statementPauseSec, 0, 10);
    if (pauseError != null) return pauseError;
    final contextError = range('max_context_expansion_sec', maxContextExpansionSec, 0, 60);
    if (contextError != null) return contextError;
    if (maxEventDurationSec < candidateMaxSec || maxEventDurationSec > 600) {
      return 'max_event_duration_sec 须在 candidate_max_sec..600 之间';
    }
    final leadError = range('max_lead_sec', maxLeadSec, 0, 5);
    if (leadError != null) return leadError;
    final trailError = range('max_trail_sec', maxTrailSec, 0, 5);
    if (trailError != null) return trailError;
    if (maxHighlightsPerEpisode < 1 || maxHighlightsPerEpisode > 9999) {
      return 'max_highlights_per_episode 须为 1..9999 的整数';
    }
    if (!isLegacy && (minHighlightsPerEpisode < 1 || minHighlightsPerEpisode > 9999)) {
      return 'min_highlights_per_episode 须为 1..9999 的整数';
    }
    if (!isLegacy && minHighlightsPerEpisode > maxHighlightsPerEpisode) {
      return 'min_highlights_per_episode 不得大于 max_highlights_per_episode';
    }
    if (candidateWorkers < 1 || candidateWorkers > 4) {
      return 'candidate_workers 须为 1..4 的整数';
    }
    if (isStreaming) {
      final extendedError = _validateExtendedFields();
      if (extendedError != null) return extendedError;
    }
    if (timeoutSec < 1 || timeoutSec > 600) {
      return 'timeout_sec 须为 1..600 的整数';
    }
    if (!RegExp(r'^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$').hasMatch(model)) {
      return 'model 须为 1..256 位合法模型标识';
    }
    final urlError = _validateHighlightBaseUrl(baseUrl);
    if (urlError != null) return urlError;
    if (!isLegacy && visionEnabled) {
      return provider == HighlightProvider.deepseek
          ? 'DeepSeek 纯文本模型不得开启云端视觉 vision_enabled'
          : '新 $analysisChain 配置不得开启云端视觉 vision_enabled';
    }
    return null;
  }

  String? _validateExtendedFields() {
    String? range(String key, double value, double min, double max) {
      if (!value.isFinite || value < min || value > max) {
        return '$key 须在 $min..$max 之间';
      }
      return null;
    }

    if (maxCandidatesPerEpisode < 0 || maxCandidatesPerEpisode > 9999) {
      return 'max_candidates_per_episode 须为 0..9999 的整数，0 表示不限';
    }
    final windowError = range('stream_window_sec', streamWindowSec, 5, 120);
    if (windowError != null) return windowError;
    final stepError = range('stream_step_sec', streamStepSec, 0.5, 10);
    if (stepError != null) return stepError;
    if (streamStepSec > streamWindowSec) {
      return 'stream_step_sec 不得大于 stream_window_sec';
    }
    if (streamStableRounds < 1 || streamStableRounds > 5) {
      return 'stream_stable_rounds 须为 1..5 的整数';
    }
    final toleranceError = range('stream_timestamp_tolerance_sec', streamTimestampToleranceSec, 0, 2);
    if (toleranceError != null) return toleranceError;
    final finalizeError = range('stream_finalize_delay_sec', streamFinalizeDelaySec, 0, 10);
    if (finalizeError != null) return finalizeError;
    if (!vadNoiseFloorPercentile.isFinite ||
        vadNoiseFloorPercentile <= 0 ||
        vadNoiseFloorPercentile >= 100) {
      return 'vad_noise_floor_percentile 须在 (0,100) 之间';
    }
    final enterOffsetError = range('vad_enter_offset_db', vadEnterOffsetDb, 0, 120);
    if (enterOffsetError != null) return enterOffsetError;
    final exitOffsetError = range('vad_exit_offset_db', vadExitOffsetDb, 0, 120);
    if (exitOffsetError != null) return exitOffsetError;
    if (vadExitOffsetDb > vadEnterOffsetDb) {
      return 'vad_exit_offset_db 不得大于 vad_enter_offset_db';
    }
    final absoluteEnterError = range('vad_absolute_enter_dbfs', vadAbsoluteEnterDbfs, -120, 0);
    if (absoluteEnterError != null) return absoluteEnterError;
    final absoluteExitError = range('vad_absolute_exit_dbfs', vadAbsoluteExitDbfs, -120, 0);
    if (absoluteExitError != null) return absoluteExitError;
    if (vadAbsoluteExitDbfs > vadAbsoluteEnterDbfs) {
      return 'vad_absolute_exit_dbfs 不得大于 vad_absolute_enter_dbfs';
    }
    if (vadEnterFrames < 1 || vadEnterFrames > 1000) {
      return 'vad_enter_frames 须为 1..1000 的整数';
    }
    if (vadExitFrames < 1 || vadExitFrames > 1000) {
      return 'vad_exit_frames 须为 1..1000 的整数';
    }
    for (final entry in <String, double>{
      'vad_min_speech_duration_sec': vadMinSpeechDurationSec,
      'vad_merge_speech_gap_sec': vadMergeSpeechGapSec,
      'vad_pause_threshold_sec': vadPauseThresholdSec,
    }.entries) {
      final error = range(entry.key, entry.value, 0, 86400);
      if (error != null) return error;
    }
    final pitchMinError = range('pitch_min_hz', pitchMinHz, 50, 500);
    if (pitchMinError != null) return pitchMinError;
    final pitchMaxError = range('pitch_max_hz', pitchMaxHz, 50, 500);
    if (pitchMaxError != null) return pitchMaxError;
    if (pitchMinHz >= pitchMaxHz) {
      return 'pitch_min_hz 必须小于 pitch_max_hz';
    }
    for (final entry in <String, double>{
      'pitch_min_rms': pitchMinRms,
      'pitch_min_confidence': pitchMinConfidence,
      'pitch_max_zero_crossing_rate': pitchMaxZeroCrossingRate,
      'overlap_min_confidence': overlapMinConfidence,
    }.entries) {
      if (!entry.value.isFinite || entry.value <= 0 || entry.value > 1) {
        return '${entry.key} 须在 (0,1] 之间';
      }
    }
    if (overlapMinConsecutiveFrames < 1 || overlapMinConsecutiveFrames > 100) {
      return 'overlap_min_consecutive_frames 须为 1..100 的整数';
    }
    return null;
  }
}

String? _validateHighlightBaseUrl(String raw) {
  if (raw.isEmpty || raw.length > 2048 || raw.trim() != raw) {
    return 'base_url 须为合法 HTTPS 地址';
  }
  final uri = Uri.tryParse(raw);
  if (uri == null ||
      uri.host.isEmpty ||
      uri.userInfo.isNotEmpty ||
      uri.query.isNotEmpty ||
      uri.fragment.isNotEmpty) {
    return 'base_url 须为合法 HTTPS 地址';
  }
  if (uri.scheme == 'https') return null;
  if (uri.scheme == 'http' && _isHighlightLoopbackHost(uri.host)) return null;
  return 'base_url 须为合法 HTTPS 地址';
}

bool _isHighlightLoopbackHost(String host) {
  if (host == '::1') return true;
  final ipv4 = host.startsWith('::ffff:') ? host.substring(7) : host;
  final match = RegExp(r'^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$').firstMatch(ipv4);
  if (match == null) return false;
  final octets = [for (var i = 1; i <= 4; i++) int.parse(match.group(i)!)];
  return octets.first == 127 && octets.every((octet) => octet <= 255);
}

class HighlightConfigSnapshot {
  final int version;
  final String sha256;
  final HighlightConfig config;
  final int savedAt;
  final String actor;
  final HighlightSecretStatuses secrets;
  const HighlightConfigSnapshot({
    this.version = 0,
    this.sha256 = '',
    this.config = const HighlightConfig(),
    this.savedAt = 0,
    this.actor = '',
    this.secrets = const HighlightSecretStatuses(),
  });

  factory HighlightConfigSnapshot.fromJson(Map<String, dynamic> json) {
    final version = (json['version'] as num?)?.toInt() ?? 0;
    final configJson =
        (json['config'] as Map? ?? const {}).cast<String, dynamic>();
    final hasChain = configJson.containsKey('analysis_chain');
    final hasSchema = configJson.containsKey('audio_feature_schema');
    final legacy = version > 0 && !hasChain && !hasSchema;
    return HighlightConfigSnapshot(
      version: version,
      sha256: json['sha256'] as String? ?? '',
      config: HighlightConfig.fromJson(
        configJson,
        legacy: legacy,
        requireAnalysisFields: version > 0,
      ),
      savedAt: (json['saved_at'] as num?)?.toInt() ?? 0,
      actor: json['actor'] as String? ?? '',
      secrets: HighlightSecretStatuses.fromJson(
        (json['secrets'] as Map?)?.cast<String, dynamic>(),
      ),
    );
  }
}

/// 本地管理引擎 /admin/* 客户端。远端连接与续期由 Go 引擎承载。
class AdminApi {
  final String
  baseUrl; // 本地引擎回环地址(无阶段前缀;与 /admin/... 拼接)
  final String session; // 登录换来的会话令牌;登录前为空
  final http.Client Function()? clientFactory; // 测试注入
  final String localToken;

  const AdminApi(
    this.baseUrl,
    this.session, {
    this.clientFactory,
    this.localToken = '',
  });

  Uri _u(String path, [Map<String, String>? q]) =>
      Uri.parse('$baseUrl$path').replace(queryParameters: q);

  Future<Map<String, dynamic>> modelCenterStatus() =>
      _modelCenterRequest('GET', 'status');

  Future<Map<String, dynamic>> modelCenterCapabilities() =>
      _modelCenterRequest('GET', 'capabilities');

  Future<Map<String, dynamic>> openModelCenter() =>
      _modelCenterRequest('POST', 'open');

  Future<Map<String, dynamic>> modelCenterDashboard() =>
      _modelCenterRequest('GET', 'dashboard');

  Future<Map<String, dynamic>> modelCenterReport() =>
      _modelCenterRequest('GET', 'report');

  Future<Map<String, dynamic>> modelCenterFiles(String inventoryId, String modelId, {String cursor = ''}) =>
      _modelCenterRequest('GET', 'model-files', query: {
        'inventory_id': inventoryId,
        'model_id': modelId,
        if (cursor.isNotEmpty) 'cursor': cursor,
      });

  Future<Map<String, dynamic>> modelCenterScan() =>
      _modelCenterRequest('POST', 'scan');

  Future<Map<String, dynamic>> modelCenterOperation(String id) =>
      _modelCenterRequest('GET', 'operation', query: {'id': id});

  Future<BindingSnapshot> modelCenterBindings() async => BindingSnapshot.fromJson(
      await _modelCenterRequest('GET', 'bindings', bindingWire: true));

  Future<BindingSnapshot> putModelCenterBinding(String scene, BindingSelection selection,
      {required BigInt expectedRevision}) async {
    validateBindingScene(scene);
    validateBindingRevision(expectedRevision);
    if (!selection.validFor(scene)) throw ArgumentError('绑定组成无效');
    final fields = jsonEncode(selection.toJson());
    return BindingSnapshot.fromJson(await _modelCenterRequest('PUT', 'bindings/$scene',
      bindingWire: true, rawBody: '{"expected_revision":$expectedRevision,${fields.substring(1)}'));
  }

  Future<BindingSnapshot> deleteModelCenterBinding(String scene,
      {required BigInt expectedRevision}) async {
    validateBindingScene(scene);
    validateBindingRevision(expectedRevision);
    return BindingSnapshot.fromJson(await _modelCenterRequest('DELETE', 'bindings/$scene',
      bindingWire: true, rawBody: '{"expected_revision":$expectedRevision}'));
  }

  // Local integration returns raw JSON, not the admin envelope.
  Future<Map<String, dynamic>> _modelCenterRequest(String method, String action,
      {Map<String, String>? query, String? rawBody, bool bindingWire = false}) async {
    final client = (clientFactory ?? http.Client.new)();
    try {
      final request = http.Request(method, _u('/api/model-center/$action', query));
      request.followRedirects = false;
      request.headers['X-Fengshen-Token'] = localToken;
      if (rawBody != null || method == 'POST') {
        request.headers['Content-Type'] = 'application/json';
        request.body = rawBody ?? '{}';
      }
      final response = await http.Response.fromStream(await client.send(request))
          .timeout(const Duration(seconds: 25));
      Object? decoded;
      try {
        final raw = utf8.decode(response.bodyBytes);
        decoded = bindingWire && response.statusCode == 200
            ? decodeBindingSnapshot(raw) : jsonDecode(raw);
      } on FormatException {
        if (bindingWire && response.statusCode == 200) rethrow;
        if (response.statusCode >= 200 && response.statusCode < 300) {
          throw ApiException(502, 'center_invalid_response', '模型中心响应格式无效，请检查本地引擎版本');
        }
      }
      final json = decoded is Map<String, dynamic> ? decoded : null;
      if (response.statusCode < 200 || response.statusCode >= 300) {
        final error = json?['error'];
        final detail = error is Map<String, dynamic> ? error : json;
        final code = detail?['code'];
        final message = detail?['message'];
        throw ApiException(response.statusCode,
            code is String && code.isNotEmpty ? code : 'center_request_failed',
            message is String && message.isNotEmpty ? message :
                error is String && error.isNotEmpty ? error :
                '模型中心请求失败（HTTP ${response.statusCode}），请检查本地引擎版本');
      }
      if (json == null) {
        throw ApiException(502, 'center_invalid_response', '模型中心响应格式无效，请检查本地引擎版本');
      }
      return json;
    } finally {
      client.close();
    }
  }

  Future<HighlightExportPolicySnapshot> highlightExportPolicy() async {
    final json = await _req('GET', '/admin/params/highlight-export');
    return HighlightExportPolicySnapshot.fromJson(
        jsonDecode(json['message'] as String) as Map<String, dynamic>);
  }

  Future<HighlightExportPolicySnapshot> putHighlightExportPolicy(
    HighlightExportPolicy policy, {required int baseVersion}
  ) async {
    final validation = policy.validate();
    if (validation != null) throw ArgumentError(validation);
    final json = await _req('PUT', '/admin/params/highlight-export',
        body: {'payload': policy.toJson(), 'base_version': baseVersion});
    return HighlightExportPolicySnapshot.fromJson(
        jsonDecode(json['message'] as String) as Map<String, dynamic>);
  }

  Future<List<ParamHistEntry>> highlightExportPolicyHistory() async {
    final json = await _req('GET', '/admin/params/highlight-export/history');
    return (jsonDecode(json['message'] as String) as List)
        .map((entry) => ParamHistEntry.fromJson((entry as Map).cast<String, dynamic>()))
        .toList();
  }

  Future<HighlightExportPolicySnapshot> highlightExportPolicyHistoryDetail(int version) async {
    if (version < 1) throw ArgumentError.value(version, 'version');
    final json = await _req('GET', '/admin/params/highlight-export/history/$version');
    final snapshot = HighlightExportPolicySnapshot.fromJson(
        jsonDecode(json['message'] as String) as Map<String, dynamic>);
    if (snapshot.version != version) throw const FormatException('导出策略历史版本不一致');
    return snapshot;
  }

  Future<HighlightConfigSnapshot> highlightConfig() async {
    final j = await _req('GET', '/admin/params/highlight');
    return HighlightConfigSnapshot.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  Future<HighlightConfigSnapshot> putHighlightConfig(
    HighlightConfig config, {
    required int baseVersion,
  }) async {
    final j = await _req(
      'PUT',
      '/admin/params/highlight',
      body: {'payload': config.toJson(), 'base_version': baseVersion},
    );
    return HighlightConfigSnapshot.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  Future<List<ParamHistEntry>> highlightConfigHistory() async {
    final j = await _req('GET', '/admin/params/highlight/history');
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => ParamHistEntry.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  Future<HighlightConfigSnapshot> highlightConfigHistoryDetail(
    int version,
  ) async {
    final j = await _req(
      'GET',
      '/admin/params/highlight/history/$version',
    );
    return HighlightConfigSnapshot.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  Future<HighlightSecretStatus> putHighlightSecret(
    HighlightProvider provider,
    String key,
  ) async {
    final j = await _req(
      'PUT',
      '/admin/params/highlight-secret',
      body: {'highlight_provider': provider.name, 'key': key},
    );
    return HighlightSecretStatus.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  Future<HighlightSecretStatus> clearHighlightSecret(
    HighlightProvider provider,
  ) async {
    final j = await _req(
      'POST',
      '/admin/params/highlight-secret/clear',
      body: {'highlight_provider': provider.name},
    );
    return HighlightSecretStatus.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  Future<Map<String, dynamic>> _req(
    String method,
    String path, {
    Map<String, String>? query,
    Object? body,
  }) async {
    final c = (clientFactory ?? http.Client.new)();
    try {
      final req = http.Request(method, _u(path, query));
      if (session.isNotEmpty) {
        req.headers['Authorization'] = 'Bearer $session';
      }
      if (localToken.isNotEmpty) {
        req.headers['X-Fengshen-Token'] = localToken;
      }
      if (body != null) {
        req.headers['Content-Type'] = 'application/json';
        req.body = jsonEncode(body);
      }
      final res = await http.Response.fromStream(await c.send(req));
      Map<String, dynamic> j;
      try {
        j = jsonDecode(utf8.decode(res.bodyBytes)) as Map<String, dynamic>;
      } catch (_) {
        throw ApiException(res.statusCode, '', '服务返回非 JSON(${res.statusCode})');
      }
      if (j['ok'] != true) {
        final latestPayload = j['latest_payload'] as String?;
        throw ApiException(
          res.statusCode,
          j['code'] as String? ?? '',
          j['message'] as String? ?? '操作失败(${res.statusCode})',
          conflictSnapshot: latestPayload == null
              ? null
              : ParamsSnapshot(
                  (j['param_version'] as num?)?.toInt() ?? 0,
                  latestPayload,
                  ProviderSecretStatuses.fromJson(
                    (j['provider_secret_status'] as Map?)
                        ?.cast<String, dynamic>(),
                  ),
                ),
        );
      }
      return j;
    } on ApiException {
      rethrow;
    } catch (e) {
      throw ApiException(0, 'NETWORK', '网络请求失败: $e');
    } finally {
      c.close();
    }
  }

  /// 授权码列表(筛选+游标分页)。
  Future<CardPage> cards(
    CardFilter f, {
    String cursor = '',
    int limit = 50,
  }) async {
    final j = await _req(
      'GET',
      '/admin/cards',
      query: {
        ...f.toQuery(),
        'limit': '$limit',
        if (cursor.isNotEmpty) 'cursor': cursor,
      },
    );
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    final list = ((m['cards'] as List?) ?? [])
        .map((e) => AdminCard.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
    return CardPage(list, m['next_cursor'] as String? ?? '');
  }

  Future<AdminCard> card(String key) async {
    final j = await _req('GET', '/admin/cards/$key');
    return AdminCard.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 生成授权码:返回明文清单(仅此一次可见)。
  Future<List<String>> generate({
    required int count,
    required String batch,
    required int validDays,
    String note = '',
  }) async {
    final j = await _req(
      'POST',
      '/admin/cards/generate',
      body: {
        'count': count,
        'batch': batch,
        'valid_days': validDays,
        'note': note,
      },
    );
    return (j['message'] as String? ?? '')
        .split('\n')
        .where((s) => s.isNotEmpty)
        .toList();
  }

  /// 封禁/解封/解绑(reason 必填,写审计)。
  Future<void> cardOp(String key, String op, String reason) =>
      _req('POST', '/admin/cards/$key/$op', body: {'reason': reason});

  /// 当前参数与独立 Provider 秘密状态；秘密状态不属于 payload。
  Future<ParamsSnapshot> params({required ConfigTrack track}) async {
    final j = await _req(
      'GET',
      '/admin/params',
      query: {'track': track.name},
    );
    return ParamsSnapshot(
      (j['param_version'] as num?)?.toInt() ?? 0,
      j['message'] as String? ?? '{}',
      ProviderSecretStatuses.fromJson(
        (j['provider_secret_status'] as Map?)?.cast<String, dynamic>(),
      ),
    );
  }

  Future<ParamsSnapshot> systemParams() async {
    final j = await _req(
      'GET',
      '/admin/params/system',
      query: {'track': ConfigTrack.v3.name},
    );
    return ParamsSnapshot(
      0,
      j['message'] as String? ?? '{}',
      ProviderSecretStatuses.fromJson(
        (j['provider_secret_status'] as Map?)?.cast<String, dynamic>(),
      ),
    );
  }

  Future<void> putSystemParams(Map<String, dynamic> payload) => _req(
    'PUT',
    '/admin/params/system',
    query: {'track': ConfigTrack.v3.name},
    body: {'payload': payload},
  );

  Future<ProviderSecretStatus> putProviderKey(
    Provider provider,
    String key,
  ) async {
    final j = await _req(
      'PUT',
      '/admin/params/provider-key',
      query: {'track': ConfigTrack.v3.name},
      body: {'provider': provider.name, 'key': key},
    );
    return ProviderSecretStatus.fromJson(j);
  }

  /// 更新参数(payload 必须是 JSON object),返回新版本号。
  /// baseVersion=加载时的版本;服务端校验不一致 → 抛 CONFLICT(409),不写。
  Future<int> putParams(
    Map<String, dynamic> payload, {
    required ConfigTrack track,
    required int baseVersion,
  }) async {
    final j = await _req(
      'PUT',
      '/admin/params',
      query: {'track': track.name},
      body: {'payload': payload, 'base_version': baseVersion},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  Future<V3TemplateSummaryPage> v3TemplateSummaries({
    int version = 0,
    int page = 1,
    int pageSize = 50,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/templates',
      query: {
        'track': ConfigTrack.v3.name,
        if (version > 0) 'version': '$version',
        'page': '$page',
        'page_size': '$pageSize',
      },
    );
    final message =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    final templates = [
      for (final item in message['templates'] as List? ?? const [])
        if (item is Map) Map<String, dynamic>.from(item),
    ];
    return V3TemplateSummaryPage(
      templates: templates,
      page: (message['page'] as num?)?.toInt() ?? 1,
      pageSize: (message['page_size'] as num?)?.toInt() ?? (templates.isEmpty ? pageSize : templates.length),
      total: (message['total'] as num?)?.toInt() ?? templates.length,
      totalPages: (message['total_pages'] as num?)?.toInt() ?? 1,
    );
  }

  Future<Map<String, dynamic>> v3TemplateDetail(
    String id, {
    int version = 0,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/templates/$id',
      query: {
        'track': ConfigTrack.v3.name,
        if (version > 0) 'version': '$version',
      },
    );
    final message =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return Map<String, dynamic>.from(message['template'] as Map);
  }

  Future<int> putV3Template(
    Map<String, dynamic> template, {
    required int baseVersion,
  }) async {
    final id = template['id'] as String;
    final j = await _req(
      'PUT',
      '/admin/params/templates/$id',
      query: {'track': ConfigTrack.v3.name},
      body: {'payload': template, 'base_version': baseVersion},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  Future<int> deleteV3Template(
    String id, {
    required int baseVersion,
  }) async {
    final j = await _req(
      'POST',
      '/admin/params/templates/$id/delete',
      query: {'track': ConfigTrack.v3.name},
      body: {'base_version': baseVersion},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  /// 参数历史索引(新→旧;版本管理列表用)。
  Future<List<ParamHistEntry>> paramsHistory({
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/history',
      query: {'track': track.name},
    );
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => ParamHistEntry.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  /// 单个历史版本详情(含完整 payload;只读,版本对比用)。
  Future<ParamHistDetail> paramsHistoryDetail(
    int version, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/history/$version',
      query: {'track': track.name},
    );
    return ParamHistDetail.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 回滚到历史版本:服务端取历史 payload 走乐观锁写新版本,返回新版本号。
  Future<int> rollbackParams(
    int version, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'POST',
      '/admin/params/rollback',
      query: {'track': track.name},
      body: {'version': version},
    );
    return (j['param_version'] as num?)?.toInt() ?? 0;
  }

  /// 配置版本锁定线列表(阈值升序;不含 payload)。
  Future<List<ParamLockEntry>> paramLocks({
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/locks',
      query: {'track': track.name},
    );
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => ParamLockEntry.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  /// 锁定指定参数历史版本:把该版本 payload 快照成锁定线,服务客户端版本
  /// <= [maxClientVersion] 的请求。服务端规则:被锁版本须大于已锁定版本、阈值不得重复。
  Future<ParamLockEntry> createParamLock(
    int version,
    String maxClientVersion, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'POST',
      '/admin/params/locks',
      query: {'track': track.name},
      body: {'version': version, 'max_client_version': maxClientVersion},
    );
    return ParamLockEntry.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 单条锁定线详情(含完整 payload;只读)。
  Future<ParamLockDetail> paramLockDetail(
    int id, {
    required ConfigTrack track,
  }) async {
    final j = await _req(
      'GET',
      '/admin/params/locks/$id',
      query: {'track': track.name},
    );
    return ParamLockDetail.fromJson(
      (jsonDecode(j['message'] as String? ?? '{}') as Map)
          .cast<String, dynamic>(),
    );
  }

  /// 删除锁定线:该阈值区间的客户端回落到最新配置,故须确认已无存量客户端依赖。
  Future<void> deleteParamLock(int id, {required ConfigTrack track}) => _req(
    'POST',
    '/admin/params/locks/$id/delete',
    query: {'track': track.name},
  );

  /// 审计链(时间序):业务行按授权码 cardKey;账号行按 account(用户名)。
  /// 服务端要求二者且仅其一(都缺 → BAD_REQUEST),故 account 非空时只发 account。
  Future<List<AuditRow>> audit(String cardKey, {String account = ''}) async {
    final j = await _req(
      'GET',
      '/admin/audit',
      query: {
        if (account.isNotEmpty) 'account': account else 'card_key': cardKey,
      },
    );
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => AuditRow.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  // ---- 会话 / 账号(两级管理员:root 管账号,admin 管业务)----

  /// 登录:用户名+密码换会话令牌(免认证端点)。
  Future<Session> login(String username, String password) async {
    final j = await _req(
      'POST',
      '/admin/login',
      body: {'username': username, 'password': password},
    );
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return Session(
      m['token'] as String? ?? '',
      m['username'] as String? ?? '',
      m['role'] as String? ?? '',
      m['remember_token'] as String? ?? '',
    );
  }

  /// 启动恢复:引擎读取并旋转持久化的记住令牌，返回新的本地会话句柄。
  Future<Session> renew() async {
    final j = await _req('POST', '/admin/renew');
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return Session(
      m['token'] as String? ?? '',
      m['username'] as String? ?? '',
      m['role'] as String? ?? '',
      m['remember_token'] as String? ?? '',
    );
  }

  /// 当前会话身份(验证令牌有效性 + 刷新角色)。
  Future<({String username, String role})> me() async {
    final j = await _req('GET', '/admin/me');
    final m =
        jsonDecode(j['message'] as String? ?? '{}') as Map<String, dynamic>;
    return (
      username: m['username'] as String? ?? '',
      role: m['role'] as String? ?? '',
    );
  }

  /// 登出由引擎清会话与记住令牌；revoke=false 只清本地，不再请求已失效的上游会话。
  Future<void> logout({bool revoke = true}) => _req(
    'POST',
    '/admin/logout',
    query: {if (!revoke) 'revoke': 'false'},
  );

  /// 改自己密码(当前+新);成功后旧会话立即失效,须重新登录。
  Future<void> changePassword(String current, String next) => _req(
    'POST',
    '/admin/password',
    body: {'current_password': current, 'new_password': next},
  );

  /// 账号清单(仅 root)。
  Future<List<AdminUser>> listUsers() async {
    final j = await _req('GET', '/admin/users');
    return ((jsonDecode(j['message'] as String? ?? '[]') as List?) ?? [])
        .map((e) => AdminUser.fromJson((e as Map).cast<String, dynamic>()))
        .toList();
  }

  /// 建 admin 账号(仅 root;服务端建新密码字段为 new_password)。
  Future<void> createUser(String username, String password) => _req(
    'POST',
    '/admin/users',
    body: {'username': username, 'new_password': password},
  );

  /// 禁用/启用账号(仅 root;乐观锁 version,冲突 → CONFLICT)。
  Future<void> setUserStatus(String username, String status, int version) =>
      _req(
        'POST',
        '/admin/users/$username/status',
        body: {'status': status, 'version': version},
      );

  /// 重置他人密码(仅 root;bump pass_epoch → 其旧会话失效;乐观锁 version)。
  Future<void> resetUserPassword(
    String username,
    String newPassword,
    int version,
  ) => _req(
    'POST',
    '/admin/users/$username/password',
    body: {'new_password': newPassword, 'version': version},
  );

  /// 删除账号(仅 root;硬删,其会话即刻失效,不可恢复,写审计;乐观锁 version)。
  Future<void> deleteUser(String username, int version) =>
      _req('POST', '/admin/users/$username/delete', body: {'version': version});
}
