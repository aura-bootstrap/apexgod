import 'dart:convert';
import 'dart:io';

import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'v3_fixtures.dart';

http.Response jsonResponse(Object value, [int status = 200]) =>
    http.Response.bytes(
      utf8.encode(jsonEncode(value)),
      status,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

void main() {
  test('task client uses the current draft and run/cancel/download/delete API', () async {
    final requests = <String>[];
    final mock = MockClient((request) async {
      expect(request.url.scheme, 'http');
      expect(request.url.host, '127.0.0.1');
      expect(request.headers['X-Fengshen-Token'], 'local-test-token');
      expect(request.followRedirects, isFalse);
      final route = '${request.method} ${request.url.path}';
      requests.add(route);
      switch (route) {
        case 'GET /api/tasks/next-name':
          return jsonResponse({'name': '任务3'});
        case 'GET /api/generation/status':
          return jsonResponse({'connected': true, 'face_detection_available': true});
        case 'POST /api/tasks':
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          expect(body, v3TaskDraft().toJson());
          expect(body['local_image_path'], r'W:\input\new-portrait.png');
          expect(body['image_sha256'], v3ImageSHA256);
          expect(body.containsKey('image_path'), isFalse);
          return jsonResponse({'task': v3TaskJson(id: 'task-1')}, 201);
        case 'POST /api/tasks/task-1/run':
          expect(jsonDecode(request.body), isEmpty);
          return jsonResponse({
            'task': v3TaskJson(
              remoteId: 'remote-job-1',
              status: 'running',
              remoteStatus: 'queued',
              runRequested: true,
            ),
          }, 202);
        case 'POST /api/tasks/task-1/cancel':
          expect(jsonDecode(request.body), isEmpty);
          return jsonResponse({
            'task': v3TaskJson(
              remoteId: 'remote-job-1',
              status: 'cancel_requested',
              remoteStatus: 'running',
              runRequested: true,
            ),
          }, 202);
        case 'POST /api/tasks/task-1/download':
          expect(jsonDecode(request.body), isEmpty);
          return jsonResponse({
            'task': v3TaskJson(
              remoteId: 'remote-job-1',
              status: 'succeeded',
              remoteStatus: 'succeeded',
              downloadRequested: true,
              artifacts: [v3ArtifactJson(state: 'ready', deliveryPath: '')],
            ),
          }, 202);
        case 'GET /api/tasks/task-1/artifacts':
          return jsonResponse({'artifacts': [v3ArtifactJson()]});
        case 'DELETE /api/tasks/task-1':
          return jsonResponse({'status': 'deleted'});
        default:
          return jsonResponse({'error': 'unexpected $route'}, 404);
      }
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'local-test-token',
    );
    addTearDown(client.dispose);

    expect(await client.nextTaskName(), '任务3');
    expect(await client.generationStatus(), {
      'connected': true,
      'face_detection_available': true,
    });
    final created = await client.createTask(v3TaskDraft());
    expect(created.status, 'queued');
    expect(created.canRun, isTrue);
    expect((await client.runTask(created.id)).status, 'running');
    expect((await client.stopTask(created.id)).status, 'cancel_requested');
    final downloading = await client.downloadTask(created.id);
    expect(downloading.downloadRequested, isTrue);
    expect(downloading.artifacts.single.state, 'ready');
    expect((await client.artifacts(created.id)).single.canOpen, isTrue);
    await client.deleteTask(created.id);
    expect(requests, [
      'GET /api/tasks/next-name',
      'GET /api/generation/status',
      'POST /api/tasks',
      'POST /api/tasks/task-1/run',
      'POST /api/tasks/task-1/cancel',
      'POST /api/tasks/task-1/download',
      'GET /api/tasks/task-1/artifacts',
      'DELETE /api/tasks/task-1',
    ]);
  });

  test('template client covers pagination, CRUD, versions and import/export paths', () async {
    final requests = <String>[];
    final detail = v3TemplateDetailJson();
    final input = {
      'id': 'portrait-template',
      'name': '正脸口播模板',
      'visual_requirement': '明亮室内，人物正脸看向镜头，表情自然。',
      'camera_requirement': '固定机位，中近景，镜头不移动。',
      'dialogue_text': '你好，这是一段真实开发版合同测试台词。',
      'generation': v3GenerationJson(),
    };
    final mock = MockClient((request) async {
      expect(request.headers['X-Fengshen-Token'], 'template-token');
      expect(request.followRedirects, isFalse);
      final route = '${request.method} ${request.url.path}';
      requests.add(route);
      switch (route) {
        case 'GET /api/templates':
          expect(request.url.queryParameters, {
            'query': 'portrait',
            'page': '2',
            'page_size': '1',
          });
          return jsonResponse({
            'templates': [v3TemplateSummaryJson()],
            'total': 3,
            'page': 2,
            'page_size': 1,
          });
        case 'GET /api/templates/portrait-template/2':
          return jsonResponse(detail);
        case 'POST /api/templates':
          expect(jsonDecode(request.body), input);
          return jsonResponse(detail, 201);
        case 'PUT /api/templates/portrait-template':
          expect(jsonDecode(request.body), input);
          return jsonResponse(v3TemplateDetailJson(version: 3));
        case 'DELETE /api/templates/portrait-template':
          return jsonResponse({'status': 'deleted'});
        case 'PUT /api/templates/portrait-template/generation':
          expect(jsonDecode(request.body), v3GenerationJson(durationSeconds: 8));
          return jsonResponse(detail);
        case 'GET /api/templates/portrait-template/history':
          return jsonResponse({
            'history': [
              v3TemplateSummaryJson(version: 2),
              v3TemplateSummaryJson(version: 1),
            ],
          });
        case 'GET /api/templates/portrait-template/diff':
          expect(request.url.queryParameters, {'from': '1', 'to': '2'});
          return jsonResponse({
            'from': v3TemplateDetailJson(version: 1),
            'to': detail,
          });
        case 'POST /api/templates/portrait-template/duplicate':
          expect(jsonDecode(request.body), {'new_id': 'copied-template'});
          return jsonResponse(v3TemplateDetailJson(id: 'copied-template'), 201);
        case 'POST /api/templates/portrait-template/versions/1/duplicate':
          expect(jsonDecode(request.body), {'new_id': 'copied-version'});
          return jsonResponse(v3TemplateDetailJson(id: 'copied-version'), 201);
        case 'POST /api/templates/portrait-template/versions/1/rollback':
          expect(jsonDecode(request.body), isEmpty);
          return jsonResponse(v3TemplateDetailJson(version: 3));
        case 'POST /api/templates/import':
          expect(jsonDecode(request.body), {'data': detail});
          return jsonResponse(detail, 201);
        case 'POST /api/templates/paste':
          expect(jsonDecode(request.body), {
            'data': detail,
            'new_id': 'pasted-template',
          });
          return jsonResponse(v3TemplateDetailJson(id: 'pasted-template'), 201);
        case 'GET /api/templates/portrait-template/versions/2/export':
          return jsonResponse({'schema_version': 1, 'detail': detail});
        default:
          return jsonResponse({'error': 'unexpected $route'}, 404);
      }
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://localhost:34567',
      token: 'template-token',
    );
    addTearDown(client.dispose);

    final page = await client.templates(query: '  portrait  ', page: 2, pageSize: 1);
    expect(page.total, 3);
    expect(page.templates.single.selectionKey, 'portrait-template@2');
    expect((await client.templateDetail('portrait-template', 2)).template.version, 2);
    await client.createTemplate(input);
    expect((await client.updateTemplate('portrait-template', input)).template.version, 3);
    await client.deleteTemplate('portrait-template');
    await client.saveGeneration(
      'portrait-template',
      const GenerationConfig(durationSeconds: 8),
    );
    expect((await client.templateHistory('portrait-template')).map((item) => item.version), [2, 1]);
    final diff = await client.templateDiff('portrait-template', 1, 2);
    expect(diff.from.template.version, 1);
    expect(diff.to.template.version, 2);
    expect((await client.duplicateTemplate('portrait-template', 'copied-template')).template.id,
        'copied-template');
    expect(
      (await client.duplicateTemplateVersion('portrait-template', 1, 'copied-version')).template.id,
      'copied-version',
    );
    expect((await client.rollbackTemplate('portrait-template', 1)).template.version, 3);
    await client.importTemplate(detail);
    expect((await client.pasteTemplate(detail, 'pasted-template')).template.id, 'pasted-template');
    expect((await client.exportTemplate('portrait-template', 2))['schema_version'], 1);
    expect(requests, [
      'GET /api/templates',
      'GET /api/templates/portrait-template/2',
      'POST /api/templates',
      'PUT /api/templates/portrait-template',
      'DELETE /api/templates/portrait-template',
      'PUT /api/templates/portrait-template/generation',
      'GET /api/templates/portrait-template/history',
      'GET /api/templates/portrait-template/diff',
      'POST /api/templates/portrait-template/duplicate',
      'POST /api/templates/portrait-template/versions/1/duplicate',
      'POST /api/templates/portrait-template/versions/1/rollback',
      'POST /api/templates/import',
      'POST /api/templates/paste',
      'GET /api/templates/portrait-template/versions/2/export',
    ]);
  });

  test('highlight config GET/PUT masks keys and preserves public versions', () async {
    final bodies = <Map<String, dynamic>>[];
    var revision = 'secret-v1';
    final mock = MockClient((request) async {
      final route = '${request.method} ${request.url.path}';
      expect(route, endsWith('/api/highlight-config'));
      if (request.method == 'PUT') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        bodies.add(body);
        if ((body['api_key'] as String).isNotEmpty) revision = 'secret-v2';
      }
      return jsonResponse({
        'config': {
          'version': bodies.length + 1,
          'local': {'subtitle_enabled': true},
          'analysis': {'candidate_workers': 2},
          'scoring': {
            'provider': 'volcano',
            'base_url': 'https://ark.cn-beijing.volces.com/api/v3',
            'model': 'endpoint-1',
            'timeout_sec': 120,
            'vision_enabled': true,
          },
          'secret_revision': revision,
        },
        'api_key': '',
        'api_key_set': true,
      });
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'highlight-token',
    );
    addTearDown(client.dispose);
    final loaded = await client.highlightConfig();
    expect(loaded.config.scoring.provider, 'volcano');
    expect(loaded.apiKeySet, isTrue);
    await client.putHighlightConfig(loaded.config, apiKey: '••••••••');
    expect(bodies.single['api_key'], '');
    expect(bodies.single['config'].toString(), isNot(contains('api_key')));
    await client.putHighlightConfig(loaded.config, apiKey: 'new-secret');
    expect(bodies[1]['api_key'], 'new-secret');
    expect(bodies[1]['config']['secret_revision'], 'secret-v1');
  });

  test('SSE job envelopes decode the job field as a TaskInfo', () async {
    final events = MockClient((request) async {
      expect(request.url.path, '/events');
      expect(request.headers['X-Fengshen-Token'], 'event-token');
      expect(request.followRedirects, isFalse);
      final event = {
        'type': 'job',
        'job_id': 'task-1',
        'job': v3TaskJson(
          remoteId: 'remote-job-1',
          status: 'running',
          remoteStatus: 'running',
          runRequested: true,
        ),
      };
      return http.Response.bytes(
        utf8.encode('data: ${jsonEncode(event)}\n\n'),
        200,
        headers: {'content-type': 'text/event-stream'},
      );
    });
    final client = EngineClient(
      eventsHttpClient: events,
      baseUrl: 'http://localhost:34567',
      token: 'event-token',
    );
    addTearDown(client.dispose);

    final event = await client.events().first;
    expect(event.type, 'job');
    expect(event.jobId, 'task-1');
    expect(event.task!.id, 'task-1');
    expect(event.task!.remoteId, 'remote-job-1');
    expect(event.task!.status, 'running');
  });

  test('EngineClient rejects non-loopback or non-HTTP sidecars before any request', () {
    final client = EngineClient(
      httpClient: MockClient((_) async => throw StateError('network must not be used')),
    );
    addTearDown(client.dispose);
    for (final url in [
      'https://127.0.0.1:1234',
      'http://example.com',
      'http://192.168.1.10:1234',
      'http://localhost:1234/?target=remote',
    ]) {
      expect(() => client.attach(url, 'token'), throwsArgumentError, reason: url);
    }
    client.attach('http://[::1]:1234', 'token');
    expect(client.baseUri!.host, '::1');
  });

  test('EngineClient surfaces local API errors', () async {
    final client = EngineClient(
      httpClient: MockClient(
        (_) async => jsonResponse({'error': 'task contract rejected', 'code': 'BAD_REQUEST'}, 422),
      ),
      baseUrl: 'http://localhost:1234',
      token: 'token',
    );
    addTearDown(client.dispose);
    await expectLater(
      client.runState(),
      throwsA(isA<ApiException>()
          .having((error) => error.status, 'status', 422)
          .having((error) => error.message, 'message', 'task contract rejected')
          .having((error) => error.code, 'code', 'BAD_REQUEST')),
    );
  });

  test('EngineClient rejects redirects before forwarding the local token', () async {
    var destinationHits = 0;
    final destination = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    destination.listen((request) async {
      destinationHits++;
      request.response.headers.contentType = ContentType.json;
      request.response.write(jsonEncode({
        'running': false,
        'active_task_ids': <String>[],
        'queued': 0,
        'stage': 'generation',
        'task_id': '',
      }));
      await request.response.close();
    });
    final source = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    source.listen((request) async {
      expect(request.headers.value('X-Fengshen-Token'), 'local-test-token');
      request.response.statusCode = HttpStatus.found;
      request.response.headers.add(
        HttpHeaders.locationHeader,
        'http://127.0.0.1:${destination.port}${request.uri.path}',
      );
      await request.response.close();
    });
    final client = EngineClient(
      baseUrl: 'http://127.0.0.1:${source.port}',
      token: 'local-test-token',
    );
    addTearDown(() async {
      await client.dispose();
      await source.close(force: true);
      await destination.close(force: true);
    });

    await expectLater(
      client.runState(),
      throwsA(isA<ApiException>().having(
        (error) => error.status,
        'status',
        HttpStatus.found,
      )),
    );
    await expectLater(
      client.events().first,
      throwsA(isA<ApiException>().having(
        (error) => error.status,
        'status',
        HttpStatus.found,
      )),
    );
    expect(destinationHits, 0);
  });
}
