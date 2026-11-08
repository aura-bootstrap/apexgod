import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/highlight_diagnostics.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';

const _reason = '当前版本暂停自定义 URL 模型接入，中心本期仅提供盘点，尚未接通模型推理；不会自动切换到云端。';

class _Fixture {
  final requests = <http.Request>[];
  Map<String, dynamic> publicConfig = {
    'version': 3,
    'scoring': {'provider': 'volcano'},
    'model_execution': 'cloud',
    'score_route': 'highlight_api',
    'local_vision': {'enabled': false},
  };
  Map<String, dynamic> capabilities = {
    'custom_url_model_configurable': false,
    'center_inference_available': false,
    'reason': _reason,
  };
  int? readFailure;
  bool rejectCreate = false;
  late final EngineClient client;
  late final AppState state;

  _Fixture() {
    client = EngineClient(httpClient: MockClient((request) async {
      requests.add(request);
      expect(request.headers['X-Fengshen-Token'], 'local-test-token');
      final path = request.url.path;
      if (request.method == 'GET' && path == '/api/highlight-config') {
        return _json({'config': publicConfig}, readFailure ?? 200);
      }
      if (request.method == 'GET' && path == '/api/model-center/capabilities') {
        return _json(capabilities, readFailure ?? 200);
      }
      if (request.method == 'POST' && path == '/api/tasks') {
        if (rejectCreate) {
          return _json({
            'code': 'center_inference_unavailable',
            'error': {'code': 'center_inference_unavailable', 'message': _reason},
          }, 422);
        }
        return _json({'task': {'id': 42, 'status': 'created'}});
      }
      if (request.method == 'POST' && path == '/api/tasks/17/run') {
        expect(jsonDecode(request.body), isEmpty);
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

  Future<TaskInfo> createHighlight({bool runNow = false, String name = ''}) =>
      state.createTask(taskMode: 'highlight', srcDir: r'W:\fixture',
          name: name, runNow: runNow);
}

http.Response _json(Object body, [int status = 200]) => http.Response(
    jsonEncode(body), status, headers: {'content-type': 'application/json; charset=utf-8'});

void main() {
  for (final provider in ['volcano', 'deepseek']) {
    test('$provider cloud creates despite both center capabilities being false', () async {
      final f = _Fixture();
      f.publicConfig['scoring'] = {'provider': provider};
      await f.createHighlight();
      expect(f.creates, hasLength(1));
      expect(f.requests.take(2).map((r) => r.url.path), [
        '/api/highlight-config', '/api/model-center/capabilities',
      ]);
      expect(jsonDecode(f.creates.single.body)['task_mode'], 'highlight');
      expect(jsonDecode(f.creates.single.body), isNot(contains('highlight_execution')));
      expect(f.requests.every((r) => !r.url.path.endsWith('/cloud')), isTrue);
    });
  }

  final localRoutes = <String, Map<String, dynamic>>{
    'provider': {'scoring': {'provider': ' LOCAL '}},
    'execution': {'model_execution': 'local'},
    'score route': {'score_route': 'loopback'},
    'vision on cloud': {'local_vision': {'enabled': true}},
  };
  for (final route in localRoutes.entries) {
    for (final capability in ['custom_url_model_configurable', 'center_inference_available']) {
      test('${route.key} refuses before POST when $capability is false', () async {
        final f = _Fixture();
        f.publicConfig.addAll(route.value);
        f.capabilities.addAll({
          'custom_url_model_configurable': true,
          'center_inference_available': true,
          capability: false,
        });
        final before = jsonEncode(f.publicConfig);
        await expectLater(f.createHighlight(runNow: true, name: '复制新建'),
            throwsA(isA<ApiException>().having((e) => e.status, 'status', 422)
                .having((e) => highlightDiagnostic(e), 'reason', _reason)));
        expect(f.creates, isEmpty);
        expect(f.requests.any((r) => r.method == 'POST'), isFalse);
        expect(f.state.selectedTaskId, 0);
        expect(f.state.taskList, isEmpty);
        expect(jsonEncode(f.publicConfig), before);
      });
    }
  }

  test('only false capabilities block local, not an unconditional local prohibition', () async {
    final f = _Fixture();
    f.publicConfig['model_execution'] = 'local';
    f.capabilities.addAll({
      'custom_url_model_configurable': true,
      'center_inference_available': true,
    });
    await f.createHighlight();
    expect(f.creates, hasLength(1));
  });

  test('ordinary creation reads neither public highlight config nor capabilities', () async {
    final f = _Fixture()..readFailure = 503;
    await f.state.createTask(srcDir: r'W:\ordinary');
    expect(f.creates, hasLength(1));
    expect(jsonDecode(f.creates.single.body), isNot(contains('task_mode')));
    expect(f.requests.any((r) => r.url.path.contains('highlight-config') ||
        r.url.path.contains('capabilities')), isFalse);
  });

  for (final snapshot in [null, {'model_execution': 'local', 'local_vision': {'enabled': true}}]) {
    test('old resume bypasses creation gate with snapshot=$snapshot', () async {
      final f = _Fixture()..readFailure = 503;
      final task = TaskInfo.fromJson({
        'id': 17, 'task_mode': 'highlight', 'status': 'stopped',
        'params_json': jsonEncode({if (snapshot != null) 'highlight_execution': snapshot}),
      });
      f.state.taskList = [task];
      final before = task.highlightExecution;
      expect(await f.state.runTask(17), 'queued');
      expect(f.requests.any((r) => r.url.path.contains('highlight-config') ||
          r.url.path.contains('capabilities')), isFalse);
      expect(f.creates, isEmpty);
      expect(task.highlightExecution, before);
    });
  }

  test('failed preflight read never sends create', () async {
    final f = _Fixture()..readFailure = 503;
    await expectLater(f.createHighlight(), throwsA(isA<ApiException>()));
    expect(f.creates, isEmpty);
  });

  test('backend rejection after cloud preflight retains inventory-only diagnostic', () async {
    final f = _Fixture()..rejectCreate = true;
    await expectLater(f.createHighlight(), throwsA(isA<ApiException>()
        .having((e) => highlightDiagnostic(e), 'reason', _reason)));
    expect(f.creates, hasLength(1));
  });

  test('capability diagnostic wins over local/vision/snapshot classification and redacts', () {
    expect(highlightDiagnostic(
      'center_inference_unavailable local_vision snapshot api_key=secret',
      execution: 'local', localVision: true, ambiguousSnapshot: true,
    ), _reason);
  });
}
