import 'dart:convert';
import 'dart:io';

import 'package:fengshen_dev_client/engine_client.dart';
import 'package:fengshen_dev_client/models.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'v3_fixtures.dart';

http.Response jsonResponse(Object value, [int status = 200]) => http.Response.bytes(
  utf8.encode(jsonEncode(value)),
  status,
  headers: {'content-type': 'application/json; charset=utf-8'},
);

class _ProxyOverrides extends HttpOverrides {
  final String proxy;
  _ProxyOverrides(this.proxy);

  @override
  HttpClient createHttpClient(SecurityContext? context) {
    final client = super.createHttpClient(context);
    client.findProxy = (_) => proxy;
    return client;
  }
}

void main() {
  test('EngineClient uses only loopback URLs and the local handshake token', () async {
    final calls = <String>[];
    final mock = MockClient((request) async {
      expect(request.url.host, anyOf('localhost', '127.0.0.1', '::1'));
      expect(request.url.scheme, 'http');
      expect(request.headers['X-Fengshen-Token'], 'local-test-token');
      calls.add('${request.method} ${request.url.path}');
      switch ('${request.method} ${request.url.path}') {
        case 'GET /api/config':
          return jsonResponse(V3Config.initial().toJson());
        case 'PUT /api/config':
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          expect(body.containsKey('endpoint'), isFalse);
          expect(body.containsKey('token'), isFalse);
          return jsonResponse({'config': body});
        case 'GET /api/tools':
          return jsonResponse({'ready': true, 'ffmpeg_path': 'ffmpeg', 'ffprobe_path': 'ffprobe', 'message': 'controlled local tools'});
        case 'GET /api/tasks':
          return jsonResponse({'tasks': [v3Job(status: 'running').toJson()]});
        case 'POST /api/tasks':
          final body = jsonDecode(request.body) as Map<String, dynamic>;
          expect(body['name'], 'created by test');
          expect(body['image_path'], r'C:\v3-input\portrait.png');
          expect(body['template_id'], 'portrait-default');
          expect(body['template_version'], 1);
          expect(body['resolution'], '768P');
          expect(body['duration_seconds'], 4);
          expect(body['ratio'], '9:16');
          expect(body['run_now'], isTrue);
          expect(body.containsKey('prompt'), isFalse);
          expect(body.containsKey('materials'), isFalse);
          expect(body.containsKey('execution_snapshot'), isFalse);
          return jsonResponse({'task': v3Job(name: 'created by test', status: 'running').toJson()}, 201);
        case 'GET /api/tasks/job-1':
          return jsonResponse(v3Job(status: 'running', pollAttempts: 2).toJson());
        case 'POST /api/tasks/job-1/run':
          return jsonResponse({'task': v3Job(status: 'running').toJson()}, 202);
        case 'POST /api/tasks/job-1/cancel':
          return jsonResponse({'task': v3Job(status: 'running', cancelRequested: true, cancelOutcome: 'unsupported').toJson()}, 202);
        case 'GET /api/tasks/job-1/artifacts':
          return jsonResponse({'artifacts': [v3Artifact.toJson()]});
        case 'DELETE /api/tasks/job-1':
          return jsonResponse({'status': 'deleted'});
        default:
          return jsonResponse({'error': 'unexpected route'}, 404);
      }
    });
    final client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:34567',
      token: 'local-test-token',
    );
    addTearDown(client.dispose);

    expect((await client.getConfig()).fake.submitMode, 'immediate');
    final changed = V3Config.initial().copyWith(
      fake: V3Config.initial().fake.copyWith(submitMode: 'pending'),
    );
    expect((await client.putConfig(changed)).fake.submitMode, 'pending');
    expect((await client.tools()).ready, isTrue);
    expect((await client.tasks()).single.status, 'running');
    final created = await client.createTask(
      name: 'created by test',
      imagePath: r'C:\v3-input\portrait.png',
      templateId: 'portrait-default',
      templateVersion: 1,
      resolution: '768P',
      durationSeconds: 4,
      ratio: '9:16',
    );
    expect(created.input.templateId, 'portrait-default');
    expect(created.offlineFake, isTrue);
    expect((await client.taskDetail('job-1')).pollAttempts, 2);
    expect((await client.runTask('job-1')).status, 'running');
    final cancelled = await client.cancelTask('job-1');
    expect(cancelled.cancelOutcome, 'unsupported');
    expect(cancelled.isActive, isTrue);
    expect((await client.artifacts('job-1')).single.deliveryPath, v3Artifact.deliveryPath);
    await client.deleteTask('job-1');
    expect(calls, contains('POST /api/tasks/job-1/cancel'));
    expect(calls, contains('GET /api/tasks/job-1/artifacts'));
  });

  test('EngineClient rejects non-loopback or non-HTTP sidecars before any request', () {
    final client = EngineClient(httpClient: MockClient((_) async => throw StateError('network must not be used')));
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
      httpClient: MockClient((_) async => jsonResponse({'error': 'strict config rejected'}, 422)),
      baseUrl: 'http://localhost:1234',
      token: 'token',
    );
    addTearDown(client.dispose);
    expect(
      () => client.getConfig(),
      throwsA(isA<ApiException>().having((error) => error.status, 'status', 422).having((error) => error.message, 'message', 'strict config rejected')),
    );
  });

  test('EngineClient bypasses the configured proxy for real loopback transport', () async {
    var proxyHits = 0;
    final proxy = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    proxy.listen((request) {
      proxyHits++;
      request.response.statusCode = HttpStatus.badGateway;
      request.response.close();
    });
    final target = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    target.listen((request) async {
      request.response.headers.contentType = ContentType.json;
      request.response.write(jsonEncode(V3Config.initial().toJson()));
      await request.response.close();
    });
    addTearDown(() async {
      await target.close(force: true);
      await proxy.close(force: true);
    });

    await HttpOverrides.runWithHttpOverrides(() async {
      final client = EngineClient(
        baseUrl: 'http://127.0.0.1:${target.port}',
        token: 'local-test-token',
      );
      try {
        expect((await client.getConfig()).fake.submitMode, 'immediate');
        expect(proxyHits, 0);
      } finally {
        await client.dispose();
      }
    }, _ProxyOverrides('PROXY 127.0.0.1:${proxy.port}'));
  });

  test('EngineClient rejects redirects before forwarding the local token', () async {
    var destinationHits = 0;
    final destination = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    destination.listen((request) async {
      destinationHits++;
      if (request.uri.path == '/events') {
        request.response.headers.contentType = ContentType('text', 'event-stream');
        request.response.write('data: {"type":"log","time":"2026-01-01T00:00:00Z"}\n\n');
      } else {
        request.response.headers.contentType = ContentType.json;
        request.response.write(jsonEncode(V3Config.initial().toJson()));
      }
      await request.response.close();
    });
    final source = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    source.listen((request) async {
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
      client.getConfig(),
      throwsA(isA<ApiException>().having((error) => error.status, 'status', HttpStatus.found)),
    );
    await expectLater(
      client.events().first,
      throwsA(isA<ApiException>().having((error) => error.status, 'status', HttpStatus.found)),
    );
    expect(destinationHits, 0);
  });
}
