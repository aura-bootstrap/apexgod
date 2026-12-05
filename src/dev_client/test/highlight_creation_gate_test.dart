import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/highlight_diagnostics.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';

import 'highlight_center_snapshot_test.dart' show policyJson;

/// 模型推理一律经客户端模型中心:创建面只剩导出策略门禁,
/// 公开高光配置与能力面都不再参与创建判定。
class _Fixture {
  final requests = <http.Request>[];
  int? policyFailure;
  Map<String, dynamic> policy = policyJson();
  bool rejectCreate = false;
  bool rejectRun = false;
  late final EngineClient client;
  late final AppState state;

  _Fixture() {
    client = EngineClient(httpClient: MockClient((request) async {
      requests.add(request);
      expect(request.headers['X-Fengshen-Token'], 'local-test-token');
      final path = request.url.path;
      if (request.method == 'GET' && path == '/api/highlight-export-policy') {
        return _json(policy, policyFailure ?? 200);
      }
      if (request.method == 'POST' && path == '/api/tasks') {
        if (rejectCreate) {
          return _json({
            'code': 'highlight_analysis_chain_invalid',
            'error': {
              'code': 'highlight_analysis_chain_invalid',
              'message': 'highlight_analysis_chain_invalid api_key=secret 台词原文',
            },
          }, 422);
        }
        return _json({'task': {'id': 42, 'status': 'created'}});
      }
      if (request.method == 'POST' && path == '/api/tasks/17/run') {
        expect(jsonDecode(request.body), isEmpty);
        if (rejectRun) {
          return _json({
            'code': 'highlight_legacy_snapshot_unsupported',
            'error': {
              'code': 'highlight_legacy_snapshot_unsupported',
              'message':
                  'highlight_legacy_snapshot_unsupported api_key=secret 台词原文 provider=volcano',
            },
          }, 422);
        }
        return _json({'status': 'queued'});
      }
      if (request.method == 'GET' && path == '/api/tasks') {
        return _json({'tasks': [], 'total': 0});
      }
      if (request.method == 'GET' && path == '/api/config/history') {
        return _json([]);
      }
      if (request.method == 'GET' && path == '/api/run/state') {
        return _json({'running': false, 'queued': 1});
      }
      fail('Unexpected request: ${request.method} $path');
    }))..attach('http://127.0.0.1:18100', 'local-test-token');
    state = AppState(client);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });
  }

  List<http.Request> get creates => requests.where((r) =>
      r.method == 'POST' && r.url.path == '/api/tasks').toList();

  Future<TaskInfo> createCenter({
    int? seconds = 37,
    HighlightExportPolicyRef? ref,
    String name = '',
    bool runNow = false,
  }) =>
      state.createTask(
          taskMode: 'highlight',
          modelExecution: 'center',
          srcDir: r'W:\fixture',
          name: name,
          runNow: runNow,
          exportDurationSec: seconds,
          exportPolicyRef: ref ?? HighlightExportPolicyResponse.fromJson(policy).policyRef);
}

http.Response _json(Object body, [int status = 200]) => http.Response(
    jsonEncode(body), status, headers: {'content-type': 'application/json; charset=utf-8'});

void main() {
  test('中心高光创建只读导出策略,不读公开高光配置也不读能力面', () async {
    final f = _Fixture();
    await f.createCenter();
    expect(f.creates, hasLength(1));
    expect(f.requests.any((r) => r.url.path == '/api/highlight-config'), isFalse);
    expect(f.requests.any((r) => r.url.path.contains('capabilities')), isFalse);
    expect(f.requests.take(2).map((r) => r.url.path),
        ['/api/highlight-export-policy', '/api/tasks']);
    final body = jsonDecode(f.creates.single.body) as Map<String, dynamic>;
    expect(body['task_mode'], 'highlight');
    expect(body['model_execution'], 'center');
    expect(body['export_duration_sec'], 37);
    expect(body['export_policy_ref'],
        HighlightExportPolicyResponse.fromJson(f.policy).policyRef.toJson());
    expect(body, isNot(contains('highlight_execution')));
    expect(body, isNot(contains('subtitle')));
    expect(f.state.selectedTaskId, 42);
  });

  test('普通任务创建不读任何高光面', () async {
    final f = _Fixture()..policyFailure = 503;
    await f.state.createTask(srcDir: r'W:\ordinary');
    expect(f.creates, hasLength(1));
    final body = jsonDecode(f.creates.single.body) as Map<String, dynamic>;
    expect(body, isNot(contains('task_mode')));
    expect(body, isNot(contains('subtitle')));
    expect(f.requests.any((r) => r.url.path.contains('highlight')), isFalse);
  });

  for (final snapshot in [
    null,
    {'version': 12, 'model_execution': 'local', 'score_route': 'loopback'},
    {'version': 12, 'model_execution': 'cloud', 'score_route': 'direct'},
  ]) {
    test('续跑不读创建闸也不改写冻结快照 snapshot=$snapshot', () async {
      final f = _Fixture()..policyFailure = 503;
      final task = TaskInfo.fromJson({
        'id': 17, 'task_mode': 'highlight', 'status': 'stopped',
        'params_json': jsonEncode({if (snapshot != null) 'highlight': snapshot}),
      });
      f.state.taskList = [task];
      final before = jsonEncode(task.highlightExecution?.version);
      expect(await f.state.runTask(17), 'queued');
      expect(f.requests.any((r) => r.url.path.contains('highlight')), isFalse);
      expect(f.creates, isEmpty);
      expect(jsonEncode(task.highlightExecution?.version), before);
    });
  }

  test('历史执行档续跑被拒:稳定码与可读文案都认,秘密与台词不外泄', () async {
    final f = _Fixture()..rejectRun = true;
    final task = TaskInfo.fromJson({
      'id': 17, 'task_mode': 'highlight', 'status': 'stopped',
      'params_json': jsonEncode({
        'highlight': {'version': 12, 'model_execution': 'cloud'},
      }),
    });
    f.state.taskList = [task];
    await expectLater(
      f.state.runTask(17),
      throwsA(isA<ApiException>()
          .having((e) => e.status, 'status', 422)
          .having((e) => highlightDiagnostic(e), 'reason',
              highlightLegacySnapshotMessage)),
    );
    final diagnostic = diagnoseHighlightError(
      ApiException(422, highlightLegacySnapshotMessage,
          'highlight_legacy_snapshot_unsupported'),
      ambiguousSnapshot: task.highlightExecution?.isAmbiguous ?? false,
    );
    expect(diagnostic.category, HighlightDiagnosticCategory.legacySnapshot);
    expect(diagnostic.message, contains('请用当前版本重新创建高光任务'));
    expect(diagnostic.message, isNot(contains('secret')));
    expect(diagnostic.message, isNot(contains('volcano')));
    expect(f.creates, isEmpty);
  });

  test('中心高光不传时长时省略 export_duration_sec,策略引用仍必带', () async {
    final f = _Fixture();
    await f.createCenter(seconds: null);
    final body = jsonDecode(f.creates.single.body) as Map<String, dynamic>;
    expect(body, isNot(contains('export_duration_sec')));
    expect(body['export_policy_ref'], isNotNull);
  });

  test('中心策略已更新:复制新建在 POST 前被拒并携带当前策略,不改选中任务', () async {
    final f = _Fixture();
    final stale = HighlightExportPolicyResponse.fromJson(f.policy).policyRef;
    await f.createCenter(ref: stale);
    f.policy = policyJson(min: 40, max: 60, def: 50, version: 2);
    await expectLater(f.createCenter(ref: stale, name: '复制新建'),
        throwsA(isA<HighlightExportPolicyChangedException>()
            .having((e) => e.currentPolicy!.policyRef.version, 'version', 2)
            .having((e) => e.currentPolicy!.policy.contains(37), 'contains', isFalse)));
    expect(f.creates, hasLength(1));
    expect(f.state.selectedTaskId, 42);
  });

  test('中心时长越界当前策略:POST 前拒为 highlight_export_duration_invalid', () async {
    final f = _Fixture();
    f.policy = policyJson(min: 40, max: 60, def: 50, version: 2);
    await expectLater(f.createCenter(), throwsA(isA<ApiException>()
        .having((e) => e.status, 'status', 422)
        .having((e) => e.code, 'code', 'highlight_export_duration_invalid')));
    expect(f.creates, isEmpty);
    expect(f.requests.any((r) => r.method == 'POST'), isFalse);
  });

  test('中心策略读取失败:不发创建', () async {
    final f = _Fixture()..policyFailure = 503;
    await expectLater(f.createCenter(), throwsA(isA<ApiException>()
        .having((e) => e.status, 'status', 503)));
    expect(f.creates, isEmpty);
    expect(f.requests.any((r) => r.url.path == '/api/highlight-config'), isFalse);
  });

  test('中心创建被引擎拒绝时保留原始错误码并脱敏', () async {
    final f = _Fixture()..rejectCreate = true;
    await expectLater(f.createCenter(), throwsA(isA<ApiException>()
        .having((e) => e.code, 'code', 'highlight_analysis_chain_invalid')
        .having((e) => highlightDiagnostic(e), 'reason',
            '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。')));
    expect(f.creates, hasLength(1));
  });
}