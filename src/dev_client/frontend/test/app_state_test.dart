import 'dart:convert';

import 'package:fengshen_dev_client/modes/ai/app_state.dart';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'v3_fixtures.dart';

http.Response json(Object value, [int status = 200]) => http.Response.bytes(
      utf8.encode(jsonEncode(value)),
      status,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

void main() {
  test('AppState init uses current APIs without activation, config or reconcile', () async {
    final requests = <String>[];
    final mock = MockClient((request) async {
      final route = '${request.method} ${request.url.path}';
      requests.add(route);
      switch (route) {
        case 'GET /api/templates':
          expect(request.url.queryParameters, {'page': '1', 'page_size': '20'});
          return json({
            'templates': [v3TemplateSummaryJson()],
            'total': 1,
            'page': 1,
            'page_size': 20,
          });
        case 'GET /api/tasks':
          expect(request.url.queryParameters, {'limit': '100'});
          return json({
            'tasks': [v3TaskJson()],
            'total': 1,
            'has_newer': false,
            'has_older': false,
          });
        case 'GET /api/run/state':
          return json({
            'running': false,
            'active_task_ids': <String>[],
            'queued': 0,
            'stage': 'generation',
            'task_id': '',
          });
        case 'GET /api/generation/status':
          return json({'connected': true, 'face_detection_available': true});
        case 'GET /api/tools':
          return json({
            'ready': true,
            'checking': false,
            'opencl': true,
            'opencl_checked': true,
          });
        default:
          return json({'error': 'unexpected $route'}, 404);
      }
    });
    final events = MockClient((request) async {
      expect(request.url.path, '/events');
      return http.Response('', 200, headers: {'content-type': 'text/event-stream'});
    });
    final client = EngineClient(
      httpClient: mock,
      eventsHttpClient: events,
      baseUrl: 'http://localhost:43210',
      token: 'local',
    );
    final state = AppState(client, enablePolling: false);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });

    await state.init();

    expect(state.engineConnected, isTrue);
    expect(state.templates.single.id, 'portrait-template');
    expect(state.selectedTemplateId, 'portrait-template');
    expect(state.taskList.single.id, 'task-1');
    expect(state.running, isFalse);
    expect(state.generationConnected, isTrue);
    expect(state.faceDetectionAvailable, isTrue);
    expect(state.faceDetectionStatusLabel, 'OpenCV 已连接');
    expect(state.ffmpegStatusLabel, 'FFmpeg 已连接');
    expect(state.openCLStatusLabel, 'OpenCL 可用');
    expect(requests.where((route) => route.contains('/api/cardkey/')), isEmpty);
    expect(requests.where((route) => route.endsWith('/api/config')), isEmpty);
    expect(requests, containsAll([
      'GET /api/templates',
      'GET /api/tasks',
      'GET /api/run/state',
      'GET /api/generation/status',
      'GET /api/tools',
    ]));
  });

  test('startup reconciles FFmpeg and OpenCL until checks finish', () async {
    var toolCalls = 0;
    final mock = MockClient((request) async {
      switch (request.url.path) {
        case '/api/tools':
          toolCalls++;
          if (toolCalls < 4) {
            return json({'ready': false, 'checking': true, 'opencl': false, 'opencl_checked': false});
          }
          return json({'ready': true, 'checking': false, 'opencl': true, 'opencl_checked': true});
        case '/api/generation/status':
          return json({'connected': true, 'face_detection_available': true});
        case '/api/templates':
          return json({'templates': <Map<String, dynamic>>[], 'total': 0, 'page': 1, 'page_size': 20});
        case '/api/tasks':
          return json({'tasks': <Map<String, dynamic>>[], 'total': 0, 'has_newer': false, 'has_older': false});
        case '/api/run/state':
          return json({'running': false, 'active_task_ids': <String>[], 'queued': 0, 'stage': '', 'task_id': ''});
        default:
          return json({'error': 'unexpected ${request.url.path}'}, 404);
      }
    });
    final client = EngineClient(
      httpClient: mock,
      eventsHttpClient: MockClient((_) async => http.Response('', 200)),
      baseUrl: 'http://127.0.0.1:43210',
      token: 'local',
    );
    final state = AppState(client, enablePolling: false);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });

    await state.init();
    expect(toolCalls, 1);
    expect(state.ffmpegStatusLabel, 'FFmpeg 检查中…');
    expect(state.openCLStatusLabel, 'OpenCL 检查中…');

    await Future<void>.delayed(const Duration(milliseconds: 1700));
    expect(toolCalls, greaterThanOrEqualTo(4));
    expect(state.ffmpegStatusLabel, 'FFmpeg 已连接');
    expect(state.openCLStatusLabel, 'OpenCL 可用');

    await Future<void>.delayed(const Duration(milliseconds: 600));
    expect(toolCalls, greaterThanOrEqualTo(4));
  });

  test('resource usage keeps polling at idle while engine ready', () async {
    var active = true;
    var toolCalls = 0;
    final mock = MockClient((request) async {
      switch (request.url.path) {
        case '/api/tools':
          toolCalls++;
          return json({
            'ready': true,
            'checking': false,
            'opencl': true,
            'opencl_checked': true,
            'cpu_usage': 12.5,
            'gpu_usage': 34.5,
            'mem_usage': 56.5,
            'process_count': 2,
          });
        case '/api/generation/status':
          return json({'connected': true, 'face_detection_available': true});
        case '/api/templates':
          return json({'templates': <Map<String, dynamic>>[], 'total': 0, 'page': 1, 'page_size': 20});
        case '/api/tasks':
          return json({'tasks': <Map<String, dynamic>>[], 'total': 0, 'has_newer': false, 'has_older': false});
        case '/api/run/state':
          return json({
            'running': active,
            'active_task_ids': active ? ['task-1'] : <String>[],
            'queued': 0,
            'stage': 'generation',
            'task_id': active ? 'task-1' : '',
          });
        default:
          return json({'error': 'unexpected ${request.url.path}'}, 404);
      }
    });
    final client = EngineClient(
      httpClient: mock,
      eventsHttpClient: MockClient((_) async => http.Response('', 200)),
      baseUrl: 'http://127.0.0.1:43210',
      token: 'local',
    );
    final state = AppState(client, enablePolling: false);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });

    await state.init();
    await Future<void>.delayed(const Duration(milliseconds: 30));
    expect(state.ffmpegCpuUsage, 12.5);
    expect(state.ffmpegGpuUsage, 34.5);
    expect(state.ffmpegMemUsage, 56.5);
    expect(state.ffmpegProcessCount, 2);
    await Future<void>.delayed(const Duration(milliseconds: 1050));
    expect(toolCalls, greaterThanOrEqualTo(3));

    active = false;
    await state.refreshRunState();
    expect(state.ffmpegCpuUsage, 12.5);
    expect(state.ffmpegGpuUsage, 34.5);
    expect(state.ffmpegMemUsage, 56.5);
    expect(state.ffmpegProcessCount, 2);
    final idleCalls = toolCalls;
    await Future<void>.delayed(const Duration(milliseconds: 1050));
    expect(toolCalls, greaterThan(idleCalls));
  });

  test('job SSE event merges its job snapshot into task state', () {
    final client = EngineClient(
      httpClient: MockClient((_) async => json({'error': 'unused'}, 500)),
    );
    final state = AppState(client, enablePolling: false);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });
    state.taskList = [v3Task()];
    state.selectedTaskId = 'task-1';

    final event = EngineEvent.fromJson({
      'type': 'job',
      'job_id': 'task-1',
      'job': v3TaskJson(
        remoteId: 'remote-job-1',
        status: 'running',
        remoteStatus: 'refining',
        runRequested: true,
        updatedAt: '2026-01-02T03:05:05Z',
      ),
    });
    state.handleEvent(event);

    expect(state.taskList, hasLength(1));
    expect(state.selectedTask!.id, 'task-1');
    expect(state.selectedTask!.remoteId, 'remote-job-1');
    expect(state.selectedTask!.status, 'running');
    expect(state.selectedTask!.remoteStatus, 'refining');
    expect(state.selectedTask!.input.image.sha256, v3ImageSHA256);
    expect(state.selectedTask!.updatedAt, DateTime.utc(2026, 1, 2, 3, 5, 5));
    expect(state.activeTaskIds, ['task-1']);
    expect(state.running, isTrue);
    expect(
      state.logs.map((line) => line.text).join('\n'),
      allOf(contains('任务 task-1'), contains('远端状态')),
    );
  });

  test('AppState runs, cancels, downloads and deletes real task DTOs', () async {
    Map<String, dynamic>? current = v3TaskJson();
    final requests = <String>[];
    final mock = MockClient((request) async {
      final route = '${request.method} ${request.url.path}';
      requests.add(route);
      switch (route) {
        case 'POST /api/tasks/task-1/run':
          current = v3TaskJson(
            remoteId: 'remote-job-1',
            status: 'running',
            remoteStatus: 'queued',
            runRequested: true,
          );
          return json({'task': current}, 202);
        case 'POST /api/tasks/task-1/cancel':
          current = v3TaskJson(
            remoteId: 'remote-job-1',
            status: 'cancel_requested',
            remoteStatus: 'running',
            runRequested: true,
          );
          return json({'task': current}, 202);
        case 'POST /api/tasks/task-1/download':
          current = v3TaskJson(
            remoteId: 'remote-job-1',
            status: 'succeeded',
            remoteStatus: 'succeeded',
            downloadRequested: true,
            artifacts: [v3ArtifactJson(state: 'ready', deliveryPath: '')],
          );
          return json({'task': current}, 202);
        case 'DELETE /api/tasks/task-1':
          current = null;
          return json({'status': 'deleted'});
        case 'GET /api/tasks':
          return json({
            'tasks': current == null ? <Map<String, dynamic>>[] : [current],
            'total': current == null ? 0 : 1,
            'has_newer': false,
            'has_older': false,
          });
        case 'GET /api/run/state':
          final active = current != null &&
              current!['run_requested'] == true &&
              const {'queued', 'refining', 'submitting', 'running', 'cancel_requested'}
                  .contains(current!['status']);
          return json({
            'running': active,
            'active_task_ids': active ? ['task-1'] : <String>[],
            'queued': 0,
            'stage': 'generation',
            'task_id': active ? 'task-1' : '',
          });
        default:
          return json({'error': 'unexpected $route'}, 404);
      }
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:43210',
      token: 'local',
    );
    final state = AppState(client, enablePolling: false);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });
    state.taskList = [v3Task()];

    final running = await state.runTask('task-1');
    expect(running.status, 'running');
    expect(state.selectedTaskId, 'task-1');
    expect(state.selectedTask!.remoteId, 'remote-job-1');
    expect(state.running, isTrue);

    await state.stopTask('task-1');
    expect(state.selectedTask!.status, 'cancel_requested');
    expect(state.selectedTask!.remoteStatus, 'running');

    await state.downloadTask('task-1');
    expect(state.selectedTask!.status, 'succeeded');
    expect(state.selectedTask!.downloadRequested, isTrue);
    expect(state.selectedTask!.artifacts.single.state, 'ready');
    expect(state.running, isFalse);

    await state.deleteTask('task-1');
    expect(state.selectedTaskId, isEmpty);
    expect(state.selectedTask, isNull);
    expect(state.taskList, isEmpty);
    expect(
      requests.where((route) => route == 'POST /api/tasks/task-1/run'),
      hasLength(1),
    );
    expect(
      requests.where((route) => route == 'POST /api/tasks/task-1/cancel'),
      hasLength(1),
    );
    expect(
      requests.where((route) => route == 'POST /api/tasks/task-1/download'),
      hasLength(1),
    );
    expect(
      requests.where((route) => route == 'DELETE /api/tasks/task-1'),
      hasLength(1),
    );
  });
}
