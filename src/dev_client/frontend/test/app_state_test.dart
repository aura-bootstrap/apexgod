import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:fengshen_dev_client/app_state.dart';
import 'package:fengshen_dev_client/engine_client.dart';
import 'package:fengshen_dev_client/models.dart';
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
  test('AppState initializes, saves config, creates, runs and cancels a V3 job', () async {
    var currentJob = v3Job();
    var savedConfig = V3Config.initial();
    final requests = <String>[];
    final mock = MockClient((request) async {
      requests.add('${request.method} ${request.url.path}');
      switch ('${request.method} ${request.url.path}') {
        case 'GET /api/config':
          return json(savedConfig.toJson());
        case 'PUT /api/config':
          savedConfig = V3Config.fromJson(jsonDecode(request.body) as Map<String, dynamic>);
          return json({'config': savedConfig.toJson()});
        case 'GET /api/tools':
          return json({'ready': false, 'message': 'only local tool inspection'});
        case 'GET /api/tasks':
          return json({'tasks': [currentJob.toJson()]});
        case 'POST /api/tasks':
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          currentJob = v3Job(
            name: body['name'] as String,
            imagePath: body['image_path'] as String,
            status: body['run_now'] == true ? 'running' : 'queued',
            config: savedConfig,
          );
          return json({'task': currentJob.toJson()}, 201);
        case 'POST /api/tasks/job-1/run':
          currentJob = currentJob.copyWith(status: 'running', stage: 'fake Status 有界轮询');
          return json({'task': currentJob.toJson()}, 202);
        case 'POST /api/tasks/job-1/cancel':
          currentJob = currentJob.copyWith(
            status: 'running',
            stage: '取消失败；任务继续',
            cancelRequested: true,
            cancelOutcome: 'error',
            cancelError: const V3Error('provider_failure', 'injected cancel failure'),
          );
          return json({'task': currentJob.toJson()}, 202);
        case 'GET /events':
          return http.Response('', 200);
        default:
          return json({'error': 'unexpected ${request.method} ${request.url.path}'}, 404);
      }
    });
    final client = EngineClient(httpClient: mock, baseUrl: 'http://localhost:43210', token: 'local');
    final state = AppState(client, enablePolling: false);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });

    await state.init();
    expect(state.config.fake.submitMode, 'immediate');
    expect(state.jobs.single.status, 'queued');
    expect(state.tools.message, contains('local'));
    expect(state.selectedJobId, 'job-1');

    final pending = savedConfig.copyWith(
      fake: savedConfig.fake.copyWith(submitMode: 'pending', refineError: 'failure'),
    );
    await state.saveConfig(pending);
    expect(state.config.fake.refineError, 'failure');
    expect(state.busy, isFalse);

    final created = await state.createJob(
      name: 'V3 widget-state integration',
      imagePath: r'C:\v3-input\portrait.png',
      templateId: savedConfig.templates.single.id,
      templateVersion: savedConfig.templates.single.version,
      resolution: savedConfig.generation.resolution,
      durationSeconds: savedConfig.generation.durationSeconds,
      ratio: savedConfig.generation.ratio,
      runNow: false,
    );
    expect(created.status, 'queued');
    expect(created.config.fake.submitMode, 'pending');
    expect(state.selectedJobId, created.id);

    final running = await state.runJob(created.id);
    expect(running.status, 'running');
    final cancelResult = await state.cancelJob(created.id);
    expect(cancelResult.status, 'running');
    expect(cancelResult.cancelOutcome, 'error');
    expect(cancelResult.cancelError!.code, 'provider_failure');
    expect(state.selectedJob!.isActive, isTrue);
    expect(requests.where((call) => call == 'POST /api/tasks/job-1/cancel').length, 1);
  });

  test('window close does not leave an unhandled SSE error', () async {
    final eventConnected = Completer<void>();
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    server.listen((request) async {
      if (request.uri.path == '/events') {
        request.response.headers.contentType = ContentType('text', 'event-stream');
        request.response.write(': connected\n\n');
        await request.response.flush();
        if (!eventConnected.isCompleted) eventConnected.complete();
        return;
      }
      request.response.headers.contentType = ContentType.json;
      final body = switch (request.uri.path) {
        '/api/config' => V3Config.initial().toJson(),
        '/api/tools' => {'ready': false, 'message': 'local'},
        '/api/tasks' => {'tasks': <Object>[]},
        _ => {'error': 'unexpected route'},
      };
      request.response.write(jsonEncode(body));
      await request.response.close();
    });
    final client = EngineClient(
      baseUrl: 'http://127.0.0.1:${server.port}',
      token: 'local',
    );
    final state = AppState(client, enablePolling: false);
    var disposed = false;
    addTearDown(() async {
      if (!disposed) {
        state.dispose();
        await client.dispose();
      }
      await server.close(force: true);
    });

    await state.init();
    await eventConnected.future.timeout(const Duration(seconds: 2));
    await state.close();
    state.dispose();
    await client.dispose();
    disposed = true;
  });
}
