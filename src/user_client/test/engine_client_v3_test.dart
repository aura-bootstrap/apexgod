import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';

Map<String, dynamic> jobJson({
  String id = 'job-local_A',
  String status = 'queued',
  String remoteStatus = '',
  String artifactState = 'pending',
}) =>
    {
      'sequence': 42,
      'id': id,
      'job_id': 'remote-job_B',
      'name': 'V3 合同',
      'status': status,
      'remote_status': remoteStatus,
      'run_requested': true,
      'input': const {
        'image': {'image_id': 'image-A', 'sha256': 'abc123'},
        'template_id': 'portrait-ocean',
        'template_version': 3,
        'resolution': '768P',
        'duration_seconds': 8,
        'ratio': '16:9',
      },
      'image_state': 'validated',
      'output_dir': r'W:\output',
      'output_resolution': '1080P',
      'artifacts': [
        {
          'id': 'artifact-video',
          'kind': 'video',
          'schema_version': 1,
          'size': 100,
          'expires_at': '2026-10-02T00:00:00Z',
          'state': artifactState,
          if (artifactState == 'delivered') ...{
            'delivery_path': r'W:\output\video.mp4',
            'delivery_size': 100,
          },
        },
      ],
      'created_at': '2026-10-01T00:00:00.123456789Z',
      'updated_at': '2026-10-01T00:00:01Z',
    };

void writeJson(HttpRequest request, Object value, {int status = 200}) {
  request.response.statusCode = status;
  request.response.headers.contentType = ContentType.json;
  request.response.write(jsonEncode(value));
}

void main() {
  test('V3 HTTP:create 精确 payload、sequence 分页及全部任务路由', () async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    final client = EngineClient()
      ..baseUrl = 'http://127.0.0.1:${server.port}';
    addTearDown(() async {
      await client.dispose();
      await server.close(force: true);
    });
    Map<String, dynamic>? createBody;
    final listQueries = <Uri>[];
    final calls = <String>[];

    server.listen((request) async {
      final path = request.uri.path;
      calls.add('${request.method} $path');
      if (request.method == 'POST' && path == '/api/tasks') {
        createBody = jsonDecode(await utf8.decoder.bind(request).join())
            as Map<String, dynamic>;
        writeJson(request, {'task': jobJson()}, status: 202);
      } else if (request.method == 'GET' && path == '/api/generation/status') {
        writeJson(request, {'connected': true, 'face_detection_available': true});
      } else if (request.method == 'GET' && path == '/api/tasks') {
        listQueries.add(request.uri);
        writeJson(request, {
          'tasks': [jobJson()],
          'total': 1,
          'has_newer': true,
          'has_older': false,
        });
      } else if (request.method == 'GET' && path == '/api/tasks/job-local_A') {
        writeJson(request, jobJson());
      } else if (request.method == 'POST' && path == '/api/tasks/job-local_A/run') {
        writeJson(request, {'task_id': 'job-local_A', 'status': 'queued'}, status: 202);
      } else if (request.method == 'POST' && path == '/api/tasks/job-local_A/stop') {
        writeJson(request, {
          'task': jobJson(status: 'cancel_requested', remoteStatus: 'running'),
        });
      } else if (request.method == 'POST' && path == '/api/tasks/job-local_A/download') {
        writeJson(request, {
          'task': jobJson(
              status: 'running', remoteStatus: 'succeeded', artifactState: 'delivering'),
        }, status: 202);
      } else if (request.method == 'DELETE' && path == '/api/tasks/job-local_A') {
        writeJson(request, {'status': 'deleted'});
      } else if (request.method == 'GET' && path == '/api/config') {
        writeJson(request, {
          'config': {
            'contract_version': 2,
            'client': {
              'ui': {'auto_download': true},
            },
          },
          'config_ref': {'track': 'v3', 'param_version': 3, 'contract_version': 2},
        });
      } else {
        writeJson(request, {'error': 'unexpected ${request.method} $path'}, status: 404);
      }
      await request.response.close();
    });

    final created = await client.createTask(const PortraitVideoDraft(
      name: '新任务',
      localImagePath: r'W:\input\portrait.png',
      imageSHA256: 'abc123',
      templateId: 'portrait-ocean',
      templateVersion: 3,
      resolution: '2K',
      durationSeconds: 15,
      ratio: '9:16',
      outputResolution: '1080P',
      outputDir: r'W:\delivered',
      runNow: false,
    ));
    expect(created.id, 'job-local_A');
    expect(created.outputResolution, '1080P');
    expect(createBody, {
      'name': '新任务',
      'local_image_path': r'W:\input\portrait.png',
      'image_sha256': 'abc123',
      'template_id': 'portrait-ocean',
      'template_version': 3,
      'resolution': '2K',
      'duration_seconds': 15,
      'ratio': '9:16',
      'output_resolution': '1080P',
      'output_dir': r'W:\delivered',
      'run_now': false,
    });
    expect(createBody!.containsKey('src_dir'), isFalse);
    expect(createBody!.containsKey('master_file'), isFalse);
    expect(createBody!.containsKey('target'), isFalse);
    expect(createBody!.containsKey('input'), isFalse);
    expect(createBody!.containsKey('prompt'), isFalse);
    expect(await client.generationStatus(), {
      'connected': true,
      'face_detection_available': true,
    });

    await client.tasks(beforeSequence: 91, limit: 50);
    await client.tasks(afterSequence: 42, limit: 25);
    expect(listQueries[0].queryParameters,
        {'limit': '50', 'before_id': '91'});
    expect(listQueries[1].queryParameters,
        {'limit': '25', 'after_id': '42'});
    expect(listQueries[0].queryParameters.containsKey('job_id'), isFalse);

    expect((await client.taskDetail('job-local_A')).sequence, 42);
    expect(await client.runTask('job-local_A'), 'queued');
    expect((await client.stopTask('job-local_A')).status, 'cancel_requested');
    final download = await client.downloadTask('job-local_A');
    expect(download.remoteStatus, 'succeeded');
    expect(download.artifacts.single.state, 'delivering');
    await client.deleteTask('job-local_A');
    final config = await client.getConfig();
    expect(config['contract_version'], 2);
    expect(config.containsKey('config_ref'), isFalse);

    expect(calls, containsAll([
      'POST /api/tasks',
      'GET /api/generation/status',
      'GET /api/tasks',
      'GET /api/tasks/job-local_A',
      'POST /api/tasks/job-local_A/run',
      'POST /api/tasks/job-local_A/stop',
      'POST /api/tasks/job-local_A/download',
      'DELETE /api/tasks/job-local_A',
    ]));
    expect(calls.any((call) => call.endsWith('/cancel')), isFalse);
  });

  test('V3 SSE:跨 chunk 与 CRLF 的 v3_job 完整 Job 解析', () async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    final client = EngineClient()
      ..baseUrl = 'http://127.0.0.1:${server.port}';
    addTearDown(() async {
      await client.dispose();
      await server.close(force: true);
    });
    server.listen((request) async {
      expect(request.uri.path, '/events');
      request.response.headers.contentType =
          ContentType('text', 'event-stream', charset: 'utf-8');
      final first = jsonEncode({
        'type': 'v3_job',
        'job_id': 'job-local_A',
        'job': jobJson(status: 'running', remoteStatus: 'running'),
      });
      final second = jsonEncode({
        'type': 'v3_job',
        'job_id': 'job-local_A',
        'job': jobJson(
            status: 'succeeded',
            remoteStatus: 'succeeded',
            artifactState: 'delivered'),
      });
      request.response.write('data: ${first.substring(0, 37)}');
      await request.response.flush();
      request.response.write('${first.substring(37)}\r\n\r\n');
      await request.response.flush();
      request.response.write('data:$second\n\n');
      await request.response.close();
    });

    final events = await client.events().toList();
    expect(events, hasLength(2));
    expect(events[0].type, 'v3_job');
    expect(events[0].jobId, 'job-local_A');
    expect(events[0].task!.status, 'running');
    expect(events[0].task!.createdAt.toUtc().toIso8601String(),
        '2026-10-01T00:00:00.123456Z');
    expect(events[1].task!.status, 'succeeded');
    expect(events[1].task!.artifacts.single.deliveryPath,
        r'W:\output\video.mp4');
  });
}
