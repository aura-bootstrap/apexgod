import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/models.dart';

Map<String, dynamic> policyJson(
    {int min = 3, int max = 60, int def = 60, int version = 1}) {
  final policy = <String, dynamic>{
    'schema': 1,
    'export_duration_seconds': <String, dynamic>{
      'min': min,
      'max': max,
      'default': def,
    },
  };
  return {
    'policy': policy,
    'policy_ref': <String, dynamic>{
      'kind': 'highlight_export',
      'version': version,
      'sha256': sha256.convert(utf8.encode(jsonEncode(policy))).toString(),
    },
  };
}

Map<String, dynamic> centerSnapshot({
  String chain = 'audio_text_stream_v1',
  bool vision = false,
  int duration = 37,
  Map<String, dynamic>? policy,
}) =>
    {
      'schema': 2,
      'model_execution': 'center',
      'score_route': 'center',
      'analysis_chain': chain,
      'audio_feature_schema': 'audio_features_v1',
      'prompt_version': 'audio_text_prompt_v1',
      'vision_enabled': vision,
      'export': {'duration_sec': duration, ...(policy ?? policyJson())},
    };

TaskInfo centerTask(Map<String, dynamic> params, {int? planTotal, int done = 0}) =>
    TaskInfo.fromJson({
      'id': 1,
      'task_mode': 'highlight',
      'target': 4,
      'done': done,
      if (planTotal != null) 'planned_total': planTotal,
      'params_json': jsonEncode(params),
    });

void main() {
  test('schema2 中心快照解析全字段,批处理与流式链均接受', () {
    for (final chain in ['audio_text_v1', 'audio_text_stream_v1']) {
      for (final vision in [false, true]) {
        final snapshot = centerSnapshot(chain: chain, vision: vision);
        final result =
            centerTask({'highlight_center_execution': snapshot}).highlightExecution!;
        expect(result.isAmbiguous, isFalse, reason: '$chain vision=$vision');
        expect(result.isCenter, isTrue);
        expect(result.kind, HighlightSnapshotKind.center);
        expect(result.analysisChain, chain);
        expect(result.frozenExport?.durationSec, 37);
        expect(result.frozenExport?.policyResponse.policy.defaultSeconds, 60);
        expect(result.frozenExport?.policyResponse.policyRef.version, 1);
      }
    }
  });

  test('中心快照缺键或坏值一律判 ambiguous,不回落旧解码器', () {
    final mutations = <String, void Function(Map<String, dynamic>)>{
      'schema 非 2': (j) => j['schema'] = 1,
      'schema 非整数': (j) => j['schema'] = 2.0,
      'schema 缺失': (j) => j.remove('schema'),
      'model_execution 非 center': (j) => j['model_execution'] = 'local',
      'score_route 非 center': (j) => j['score_route'] = 'loopback',
      '链名未知': (j) => j['analysis_chain'] = 'legacy_contact_sheet_v1',
      '音频特征 schema 漂移': (j) => j['audio_feature_schema'] = 'audio_features_v2',
      '提示词版本漂移': (j) => j['prompt_version'] = 'audio_text_prompt_v2',
      'vision_enabled 非布尔': (j) => j['vision_enabled'] = 'false',
      'vision_enabled 缺失': (j) => j.remove('vision_enabled'),
      'export 缺失': (j) => j.remove('export'),
      'export 非对象': (j) => j['export'] = 'x',
      '时长非整数': (j) => (j['export'] as Map)['duration_sec'] = 37.5,
      '时长越界': (j) => (j['export'] as Map)['duration_sec'] = 61,
      '策略摘要不一致': (j) =>
          (j['export'] as Map)['policy_ref']['sha256'] = 'a' * 64,
    };
    for (final entry in mutations.entries) {
      final snapshot = centerSnapshot();
      entry.value(snapshot);
      final task = centerTask({'highlight_center_execution': snapshot});
      expect(task.highlightExecution!.isAmbiguous, isTrue, reason: entry.key);
      expect(task.highlightExecution?.isAmbiguous ?? false, isTrue, reason: entry.key);
      expect(task.highlightExecution!.isCenter, isFalse, reason: entry.key);
      expect(task.highlightExecution!.frozenExport, isNull, reason: entry.key);
    }
    expect(
        centerTask({'highlight_center_execution': 'not-a-map'})
            .highlightExecution?.isAmbiguous ?? false,
        isTrue);
  });

  test('中心与旧 highlight 全量快照互斥,同时存在判 ambiguous', () {
    final mixed = centerTask({
      'highlight_center_execution': centerSnapshot(),
      'highlight': {'version': 12},
    });
    expect(mixed.highlightExecution?.isAmbiguous ?? false, isTrue);
    expect(mixed.highlightExecution!.frozenExport, isNull);
  });

  test('历史直连/云端执行档一律只读 legacy,不再判定身份矩阵', () {
    Map<String, dynamic> legacy(String execution, String route, String provider) =>
        {
          'version': 12,
          'analysis_chain': 'audio_text_v1',
          'audio_feature_schema': 'audio_features_v1',
          'prompt_version': 'audio_text_prompt_v1',
          'model_execution': execution,
          'score_route': route,
          'scoring': {'provider': provider, 'model': 'explicit-model'},
          'local_vision': {'enabled': true},
        };
    for (final identity in [
      ('local', 'loopback', 'local'),
      ('cloud', 'direct', 'volcano'),
      ('cloud', 'highlight_api', 'deepseek'),
    ]) {
      final task = centerTask({
        'highlight': legacy(identity.$1, identity.$2, identity.$3),
      });
      final snapshot = task.highlightExecution!;
      expect(snapshot.isAmbiguous, isFalse, reason: identity.$1);
      expect(snapshot.isLegacy, isTrue, reason: identity.$1);
      expect(snapshot.kind, HighlightSnapshotKind.legacy);
      expect(snapshot.version, 12);
      expect(snapshot.analysisChain, 'audio_text_v1');
      expect(snapshot.isCenter, isFalse);
      expect(snapshot.frozenExport, isNull);
      // 只读证据不等于身份不明:续跑拒绝由引擎稳定码承担,不靠 ambiguous 兜底。
      expect(task.highlightExecution?.isAmbiguous ?? false, isFalse, reason: identity.$1);
    }

    final contactSheet = centerTask({
      'highlight': {
        'version': 3,
        'scoring': {'provider': 'deepseek'},
      },
    });
    expect(contactSheet.highlightExecution!.isLegacy, isTrue);
    expect(contactSheet.highlightExecution!.version, 3);
    expect(contactSheet.highlightExecution!.analysisChain, isEmpty);
    expect(contactSheet.highlightExecution!.isAmbiguous, isFalse);
  });

  test('中心快照不误报 ambiguous,计划总数与进度沿用目录口径', () {
    final task = centerTask({'highlight_center_execution': centerSnapshot()},
        planTotal: 0, done: 0);
    expect(task.highlightExecution?.isAmbiguous ?? false, isFalse);
    expect(task.displayTotal, 0);
    expect(task.progress, 0);

    final running = centerTask({'highlight_center_execution': centerSnapshot()},
        planTotal: 8, done: 3);
    expect(running.displayTotal, 8);
    expect(running.progress, closeTo(3 / 8, 1e-9));

    final pending = centerTask({'highlight_center_execution': centerSnapshot()});
    expect(pending.displayTotal, 4);
    expect(pending.highlightExecution?.isAmbiguous ?? false, isFalse);

    final ordinary = TaskInfo.fromJson(const {'id': 2, 'task_mode': 'standard'});
    expect(ordinary.highlightExecution, isNull);
    expect(ordinary.highlightExecution?.isAmbiguous ?? false, isFalse);
  });

  test('导出策略 DTO 拒绝非整数、非法引用与摘要不一致', () {
    expect(HighlightExportPolicyResponse.fromJson(policyJson()).policy.defaultSeconds,
        60);
    expect(HighlightExportPolicyResponse.fromJson(policyJson(max: 900, def: 900))
        .policy.defaultSeconds, 900);
    for (final invalid in [
      policyJson(min: 2),
      policyJson(max: 901),
      policyJson(min: 61),
      policyJson(max: 59),
      policyJson(def: 61),
    ]) {
      expect(() => HighlightExportPolicyResponse.fromJson(invalid),
          throwsFormatException);
    }
    final schema = policyJson();
    schema['policy']['schema'] = 1.0;
    expect(() => HighlightExportPolicyResponse.fromJson(schema),
        throwsFormatException);
    for (final value in [20.0, '20', null, true]) {
      final j = policyJson();
      (j['policy']['export_duration_seconds'] as Map)['min'] = value;
      expect(() => HighlightExportPolicyResponse.fromJson(j), throwsFormatException);
    }
    for (final value in [0, 1.0, '1', null]) {
      final j = policyJson();
      j['policy_ref']['version'] = value;
      expect(() => HighlightExportPolicyResponse.fromJson(j), throwsFormatException);
    }
    for (final field in ['version', 'sha256', 'kind']) {
      final j = policyJson();
      j['policy_ref'][field] = field == 'version' ? 1.5 : 'invalid';
      expect(() => HighlightExportPolicyResponse.fromJson(j), throwsFormatException);
    }
    final mismatch = policyJson();
    mismatch['policy_ref']['sha256'] = 'a' * 64;
    expect(() => HighlightExportPolicyResponse.fromJson(mismatch),
        throwsFormatException);
    final ref = HighlightExportPolicyRef.fromJson(policyJson()['policy_ref']);
    expect(ref.matches(HighlightExportPolicyRef.fromJson(policyJson()['policy_ref'])),
        isTrue);
    expect(
        ref.matches(
            HighlightExportPolicyRef.fromJson(policyJson(version: 2)['policy_ref'])),
        isFalse);
    expect(HighlightExportPolicy.fromJson(policyJson()['policy']).contains(3), isTrue);
    expect(HighlightExportPolicy.fromJson(policyJson()['policy']).contains(60), isTrue);
    expect(HighlightExportPolicy.fromJson(policyJson()['policy']).contains(2), isFalse);
    expect(HighlightExportPolicy.fromJson(policyJson()['policy']).contains(61), isFalse);
  });

  test('创建路由校验:导出字段仅允许显式中心高光且带策略引用', () {
    final ref = HighlightExportPolicyRef.fromJson(policyJson()['policy_ref']);
    validateHighlightCreateRoute('', '', null, null);
    validateHighlightCreateRoute('standard', '', null, null);
    validateHighlightCreateRoute('standard', 'center', null, null);
    validateHighlightCreateRoute('highlight', '', null, null);
    validateHighlightCreateRoute('highlight', 'center', 37, ref);
    validateHighlightCreateRoute('highlight', 'center', null, ref);
    validateHighlightCreateRoute('highlight', 'center', 3, ref);
    validateHighlightCreateRoute('highlight', 'center', 60, ref);
    validateHighlightCreateRoute('highlight', 'center', 900, ref);

    expect(() => validateHighlightCreateRoute('other', '', null, null),
        throwsArgumentError);
    expect(() => validateHighlightCreateRoute('highlight', 'local', null, null),
        throwsArgumentError);
    expect(() => validateHighlightCreateRoute('highlight', 'cloud', null, null),
        throwsArgumentError);
    expect(() => validateHighlightCreateRoute('standard', 'center', 37, ref),
        throwsArgumentError);
    expect(() => validateHighlightCreateRoute('standard', '', 37, ref),
        throwsArgumentError);
    expect(() => validateHighlightCreateRoute('highlight', '', 37, ref),
        throwsArgumentError);
    expect(() => validateHighlightCreateRoute('highlight', 'center', 37, null),
        throwsArgumentError);
    expect(() => validateHighlightCreateRoute('', 'center', null, ref),
        throwsArgumentError);
    for (final seconds in [2, 901, 0, -1]) {
      expect(() => validateHighlightCreateRoute('highlight', 'center', seconds, ref),
          throwsArgumentError, reason: 'seconds=$seconds');
    }
  });
}