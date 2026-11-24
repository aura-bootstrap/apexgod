import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';

import 'highlight_center_snapshot_test.dart' show centerSnapshot;

http.Response _json(Object body, [int status = 200]) => http.Response(
    jsonEncode(body), status,
    headers: {'content-type': 'application/json; charset=utf-8'});

class _Fixture {
  final requests = <String>[];
  final runStateMarks = <int>[];
  final clock = Stopwatch();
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
          runStateMarks.add(clock.elapsedMilliseconds);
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

  test('all_done 后再对账两次:300ms 与 1500ms(空闲时并发数归位)', () async {
    final f = _Fixture();
    f.runState = {'running': false, 'queued': 0, 'active_task_ids': <int>[]};
    f.clock.start();
    f.state.handleEvent(EngineEvent('all_done', '', 0, 0, '全部完成', '12:00:00'));
    await Future<void>.delayed(const Duration(milliseconds: 1800));
    expect(f.state.running, isFalse);
    expect(f.runStateMarks.any((m) => m >= 250 && m < 1200), isTrue,
        reason: '缺 300ms 首次再对账: ${f.runStateMarks}');
    expect(f.runStateMarks.any((m) => m >= 1400), isTrue,
        reason: '缺 1500ms 二次再对账: ${f.runStateMarks}');
  });

  test('1500ms 再对账在队列已自动开跑时跳过,不打断新运行态', () async {
    final f = _Fixture(); // runState.running=true:首次再对账即恢复运行
    f.clock.start();
    f.state.handleEvent(EngineEvent('all_done', '', 0, 0, '全部完成', '12:00:00'));
    await Future<void>.delayed(const Duration(milliseconds: 1800));
    expect(f.state.running, isTrue);
    expect(f.runStateMarks.any((m) => m >= 250 && m < 1200), isTrue,
        reason: '缺 300ms 首次再对账: ${f.runStateMarks}');
    expect(f.runStateMarks.any((m) => m >= 1400), isFalse,
        reason: 'running 已恢复仍二次对账: ${f.runStateMarks}');
  });

  test('error 结束同样走 300ms+1500ms 再对账', () async {
    final f = _Fixture();
    f.runState = {'running': false, 'queued': 0, 'active_task_ids': <int>[]};
    f.clock.start();
    f.state.handleEvent(EngineEvent('error', 'error', 0, 0, '生成凭据缺失', '12:00:00'));
    await Future<void>.delayed(const Duration(milliseconds: 1800));
    expect(f.runStateMarks.any((m) => m >= 250 && m < 1200), isTrue,
        reason: '${f.runStateMarks}');
    expect(f.runStateMarks.any((m) => m >= 1400), isTrue,
        reason: '${f.runStateMarks}');
  });

  test('task_done 三态映射:成功计 done、中断保留断点、失败计 fail', () async {
    final f = _Fixture();
    for (final id in [1, 2, 3]) {
      f.state.tasks[id] = TaskState(id);
    }
    f.state.handleEvent(EngineEvent('task_done', '', 1, 0, '成功', '12:00:01'));
    f.state.handleEvent(EngineEvent('task_done', '', 2, 0, '中断', '12:00:02'));
    f.state.handleEvent(EngineEvent('task_done', '', 3, 0, '失败详情', '12:00:03'));
    await Future<void>.delayed(const Duration(milliseconds: 200));
    expect(f.state.tasks[1]!.status, 'done');
    expect(f.state.tasks[1]!.pct, 1);
    expect(f.state.tasks[1]!.msg, '成功');
    expect(f.state.tasks[2]!.status, 'stopped');
    expect(f.state.tasks[2]!.pct, 0, reason: '中断保留断点进度');
    expect(f.state.tasks[2]!.msg, '中断');
    expect(f.state.tasks[3]!.status, 'failed');
    expect(f.state.tasks[3]!.pct, 1);
    expect(f.state.tasks[3]!.msg, '失败详情', reason: '普通任务保留原文');
    expect(f.state.doneCount, 1);
    expect(f.state.failCount, 1);
    expect(f.state.logs.last.text, '版本 3: 失败详情');
    expect(f.state.logs.last.kind, LogKind.err);
  });

  test('task_done 失败走高光诊断脱敏,成功与中断仍保留原文', () async {
    final f = _Fixture();
    f.state.taskList = [_highlightTask(_localSnapshotJson)];
    f.state.selectedTaskId = 42;
    f.state.runningTaskId = 42;
    f.state.tasks[7] = TaskState(7);
    f.state.handleEvent(EngineEvent(
        'task_done', '', 7, 0, 'highlight_transcript_failed api_key=done-secret',
        '12:00:03'));
    await Future<void>.delayed(const Duration(milliseconds: 200));
    expect(f.state.tasks[7]!.status, 'failed');
    expect(f.state.tasks[7]!.msg, '转写失败：请检查中心转写绑定、音频输入与模型状态。');
    expect(f.state.logs.last.text, isNot(contains('done-secret')));
    expect(f.state.failCount, 1);

    f.state.tasks[8] = TaskState(8);
    f.state.handleEvent(EngineEvent('task_done', '', 8, 0, '成功', '12:00:04'));
    f.state.handleEvent(EngineEvent('task_done', '', 9, 0, '中断', '12:00:05'));
    await Future<void>.delayed(const Duration(milliseconds: 200));
    expect(f.state.tasks[8]!.msg, '成功');
    expect(f.state.logs.last.text, '版本 9: 中断');
    expect(f.state.logs.last.kind, LogKind.plain);
    expect(f.state.doneCount, 1);
  });

  test('高光 SSE error/log 按版本 ID 解析任务并脱敏,普通任务原文通路不变', () async {
    final f = _Fixture();
    f.state.taskList = [_highlightTask(_localSnapshotJson)];
    f.state.selectedTaskId = 42;
    f.state.runningTaskId = 42;
    String? toast;
    f.state.onErrorToast = (m) => toast = m;
    f.state.handleEvent(EngineEvent(
        'error', 'error', 42, 0,
        'highlight_audio_analysis_failed api_key=never-show 台词=不能出现', '12:00:00'));
    expect(toast, '音频分析失败：请检查源片音轨、音频解码与本机音频工具。');
    expect(f.state.logs.last.text, isNot(contains('never-show')));
    expect(f.state.logs.last.text, isNot(contains('不能出现')));
    // taskId 是版本 ID(不在任务窗口):仍按当前高光任务脱敏。
    f.state.handleEvent(EngineEvent(
        'log', 'error', 999, 0, 'highlight_audio_analysis_failed api_key=version-id-secret',
        '12:00:02'));
    expect(f.state.logs.last.text, isNot(contains('version-id-secret')));
    expect(f.state.logs.last.text, contains('音频分析失败'));

    f.state.taskList = [TaskInfo.fromJson({'id': 2, 'status': 'running'})];
    f.state.selectedTaskId = 2;
    f.state.runningTaskId = 2;
    f.state.handleEvent(EngineEvent('error', 'error', 2, 0, 'ordinary-detail', '12:00:01'));
    expect(toast, 'ordinary-detail');
    expect(f.state.logs.last.text, contains('ordinary-detail'));
    await Future<void>.delayed(const Duration(milliseconds: 1800));
  });

  test('中心/转写/音频失败分类各自命中且不泄露原文', () async {
    final f = _Fixture();
    String? toast;
    f.state.onErrorToast = (m) => toast = m;
    const secret = 'sk-live-do-not-show 绝密台词';

    // 中心快照:执行位置 center,未知中心码回落配置类诊断(与用户版同口径)。
    f.state.taskList = [
      _highlightTask(jsonEncode({
        'highlight_center_execution': centerSnapshot(),
      })),
    ];
    f.state.selectedTaskId = 42;
    f.state.runningTaskId = 42;
    f.state.handleEvent(EngineEvent(
        'error', 'error', 42, 0, 'center_binding_missing $secret', '12:00:00'));
    expect(toast, '高光操作失败：请检查配置与本机引擎状态；敏感详情已隐藏。');
    expect(toast, isNot(contains('sk-live-do-not-show')));

    f.state.handleEvent(EngineEvent('error', 'error', 42, 0,
        'highlight_output_shortfall 完成 0/4 $secret', '12:00:00'));
    expect(toast, contains('没有可导出的不重复高光'));
    expect(toast, isNot(contains('sk-live-do-not-show')));
    f.state.handleEvent(EngineEvent('error', 'error', 42, 0,
        'highlight_output_shortfall 完成 1/2 $secret', '12:00:00'));
    expect(toast, contains('已成功生成的成片会保留'));
    expect(toast, isNot(contains('sk-live-do-not-show')));

    // 转写窗口不稳定:优先于音频/本地关键词。
    f.state.handleEvent(EngineEvent('error', 'error', 42, 0,
        'center_whisper_window_unstable ffmpeg audio $secret', '12:00:01'));
    expect(toast, contains('转写窗口无法稳定'));
    expect(toast, isNot(contains('绝密台词')));

    // 视觉不再是独立执行位置:快照带视觉旗标也按音频关键词分类。
    f.state.taskList = [
      _highlightTask(jsonEncode({
        'highlight_center_execution': centerSnapshot(vision: true),
      })),
    ];
    f.state.handleEvent(EngineEvent(
        'error', 'error', 42, 0, 'ffmpeg audio decode failed $secret', '12:00:02'));
    expect(toast, '音频分析失败：请检查源片音轨、音频解码与本机音频工具。');
    expect(toast, isNot(contains('绝密台词')));

    // 快照身份不明:固定 ambiguous 诊断,不回落全局配置。
    f.state.taskList = [_highlightTask('')];
    f.state.handleEvent(EngineEvent(
        'error', 'error', 42, 0, 'ollama api_key=$secret', '12:00:03'));
    expect(toast, '高光任务配置快照无法判定，请重新读取任务详情；不会改用当前全局配置。');
    await Future<void>.delayed(const Duration(milliseconds: 1800));
  });

  test('高光部分完成只记录警告并结束运行，不弹错误', () async {
    final f = _Fixture();
    f.state.taskList = [_highlightTask(_localSnapshotJson)];
    f.state.selectedTaskId = 42;
    f.state.runningTaskId = 42;
    f.state.running = true;
    String? toast;
    f.state.onErrorToast = (message) => toast = message;

    f.state.handleEvent(EngineEvent('partial_done', 'warn', 42, 0,
        '高光任务总结：处理成功 20 集，集级失败 2 集，成片 220/1000 条', '12:00:00'));

    expect(f.state.running, isFalse);
    expect(toast, isNull);
    expect(f.state.logs.last.text,
        '==== 高光任务总结：处理成功 20 集，集级失败 2 集，成片 220/1000 条 ====');
    expect(f.state.logs.last.kind, LogKind.warn);
    await Future<void>.delayed(const Duration(milliseconds: 1800));
  });
}

const _localSnapshotJson = '{"highlight":{"version":3,'
    '"analysis_chain":"audio_text_v1","model_execution":"local",'
    '"score_route":"loopback","scoring":{"provider":"local"},'
    '"local_vision":{"enabled":false}}}';

TaskInfo _highlightTask(String paramsJson) => TaskInfo.fromJson({
      'id': 42,
      'task_mode': 'highlight',
      'status': 'running',
      'target': 3,
      if (paramsJson.isNotEmpty) 'params_json': paramsJson,
    });