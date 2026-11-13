import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';

http.Response _json(Object body, [int status = 200]) => http.Response(
    jsonEncode(body), status,
    headers: {'content-type': 'application/json; charset=utf-8'});

class _Fixture {
  final requests = <String>[];
  Map<String, dynamic> runState = {
    'running': true,
    'task_id': 42,
    'total': 30,
    'done': 3,
    'queued': 0,
    'stage': 'generation',
    'active_task_ids': [42],
  };
  late final EngineClient client;
  late final AppState state;

  _Fixture() {
    client = EngineClient(httpClient: MockClient((request) async {
      final route = '${request.method} ${request.url.path}';
      requests.add(route);
      switch (route) {
        case 'POST /api/tasks':
          return _json({
            'task': {'id': 42, 'status': 'running', 'target': 30},
          });
        case 'POST /api/tasks/42/run':
          return _json({'status': 'started'});
        case 'GET /api/run/state':
          return _json(runState);
        case 'GET /api/tasks':
          return _json({'tasks': [], 'total': 0});
        case 'GET /api/tasks/42':
          return _json({'id': 42, 'status': 'running', 'target': 30});
        case 'GET /api/ffmpeg/status':
          return _json({'phase': 'ready', 'ready': true});
        default:
          return _json({'error': 'unexpected $route'}, 404);
      }
    }))
      ..attach('http://127.0.0.1:18100', 'local-test-token');
    state = AppState(client);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });
  }
}

void main() {
  test('createTask(runNow) 返回前已 await 运行态对账', () async {
    final f = _Fixture();
    final tk = await f.state.createTask(srcDir: r'W:\素材', runNow: true);
    expect(tk.id, 42);
    // 无需额外刷新:返回时运行态已对账(证明 refreshRunState 被 await)
    expect(f.state.running, isTrue);
    expect(f.state.runningTaskId, 42);
    expect(f.state.doneCount, 3);
    expect(f.state.targetTotal, 30);
    expect(
        f.requests,
        containsAllInOrder(
            ['POST /api/tasks', 'GET /api/run/state', 'GET /api/tasks']));
  });

  test('runTask started 返回前已 await 运行态对账', () async {
    final f = _Fixture();
    f.state.taskList = [
      TaskInfo.fromJson({'id': 42, 'status': 'stopped', 'target': 30}),
    ];
    expect(await f.state.runTask(42), 'started');
    expect(f.state.running, isTrue);
    expect(f.state.runningTaskId, 42);
    expect(
        f.requests,
        containsAllInOrder([
          'POST /api/tasks/42/run',
          'GET /api/run/state',
          'GET /api/tasks',
        ]));
  });

  test('refreshRunState 末尾 notifyListeners(空闲无任务也通知)', () async {
    final f = _Fixture();
    f.runState = {'running': false, 'queued': 0};
    var notifications = 0;
    f.state.addListener(() => notifications++);
    await f.state.refreshRunState();
    expect(notifications, greaterThan(0));
    expect(f.state.running, isFalse);
  });
}