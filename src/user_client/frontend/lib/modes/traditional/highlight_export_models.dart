import 'dart:convert';

import 'package:crypto/crypto.dart';

int _integer(Object? value, String field) {
  if (value is! int) throw FormatException('$field 须为整数');
  return value;
}

Map<String, dynamic> _object(Object? value, String field) {
  if (value is! Map<String, dynamic>) throw FormatException('$field 须为对象');
  return value;
}

class HighlightExportPolicy {
  final int minSeconds, maxSeconds, defaultSeconds;
  const HighlightExportPolicy._(this.minSeconds, this.maxSeconds, this.defaultSeconds);

  factory HighlightExportPolicy.fromJson(Object? value) {
    final j = _object(value, 'policy');
    if (_integer(j['schema'], 'schema') != 1) {
      throw const FormatException('不支持的导出策略 schema');
    }
    final d = _object(j['export_duration_seconds'], 'export_duration_seconds');
    final min = _integer(d['min'], 'min');
    final max = _integer(d['max'], 'max');
    final def = _integer(d['default'], 'default');
    if (min < 1 || min > def || def > max || max > 600) {
      throw const FormatException('导出策略范围无效');
    }
    return HighlightExportPolicy._(min, max, def);
  }

  bool contains(int seconds) => seconds >= minSeconds && seconds <= maxSeconds;

  Map<String, dynamic> toJson() => {
    'schema': 1,
    'export_duration_seconds': {'min': minSeconds, 'max': maxSeconds, 'default': defaultSeconds},
  };

  String get sha256Hex => sha256.convert(utf8.encode(jsonEncode(toJson()))).toString();
  String get rangeLabel => '最小 $minSeconds 秒 · 最大 $maxSeconds 秒 · 默认 $defaultSeconds 秒';
}

class HighlightExportPolicyRef {
  final String kind, sha256;
  final int version;
  const HighlightExportPolicyRef._(this.kind, this.version, this.sha256);

  factory HighlightExportPolicyRef.fromJson(Object? value) {
    final j = _object(value, 'policy_ref');
    final version = _integer(j['version'], 'version');
    final hash = j['sha256'];
    if (j['kind'] != 'highlight_export' || version < 1 ||
        hash is! String || !RegExp(r'^[0-9a-f]{64}$').hasMatch(hash)) {
      throw const FormatException('导出策略引用无效');
    }
    return HighlightExportPolicyRef._('highlight_export', version, hash);
  }

  bool matches(HighlightExportPolicyRef other) =>
      kind == other.kind && version == other.version && sha256 == other.sha256;

  Map<String, dynamic> toJson() => {'kind': kind, 'version': version, 'sha256': sha256};
}

class HighlightExportPolicyResponse {
  final HighlightExportPolicy policy;
  final HighlightExportPolicyRef policyRef;
  const HighlightExportPolicyResponse._(this.policy, this.policyRef);

  factory HighlightExportPolicyResponse.fromJson(Map<String, dynamic> j) {
    final policy = HighlightExportPolicy.fromJson(j['policy']);
    final ref = HighlightExportPolicyRef.fromJson(j['policy_ref']);
    if (ref.sha256 != policy.sha256Hex) {
      throw const FormatException('导出策略摘要不一致');
    }
    return HighlightExportPolicyResponse._(policy, ref);
  }
}

/// Only reads the schema2 export envelope; historical execution stays separate.
class HighlightFrozenExport {
  final int durationSec;
  final HighlightExportPolicyResponse policyResponse;
  const HighlightFrozenExport._(this.durationSec, this.policyResponse);

  factory HighlightFrozenExport.fromJson(Object? value) {
    final j = _object(value, 'export');
    final response = HighlightExportPolicyResponse.fromJson(j);
    final seconds = _integer(j['duration_sec'], 'duration_sec');
    if (!response.policy.contains(seconds)) {
      throw const FormatException('冻结导出时长越界');
    }
    return HighlightFrozenExport._(seconds, response);
  }

  String get summary => '$durationSec 秒/条 · 策略 v${policyResponse.policyRef.version}'
      ' · ${policyResponse.policy.rangeLabel}';
}

/// Shared by API and state so export fields cannot leak onto legacy routes.
void validateHighlightCreateRoute(String taskMode, String modelExecution,
    int? seconds, HighlightExportPolicyRef? ref) {
  if (taskMode != '' && taskMode != 'standard' && taskMode != 'highlight') {
    throw ArgumentError('不支持的任务模式');
  }
  if (modelExecution != '' && modelExecution != 'center') {
    throw ArgumentError('不支持的模型执行位置');
  }
  if (seconds == null && ref == null &&
      (modelExecution.isEmpty || taskMode != 'highlight')) {
    return;
  }
  if (taskMode != 'highlight' || modelExecution != 'center' || ref == null) {
    throw ArgumentError('导出策略仅适用于显式中心高光任务，且需要策略引用');
  }
  if (seconds != null && (seconds < 1 || seconds > 600)) {
    throw ArgumentError('导出时长须为 1..600 的整数秒');
  }
}
