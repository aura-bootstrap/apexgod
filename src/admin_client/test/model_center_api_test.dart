import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_admin_client/api.dart';

void main() {
  test('center uses local token and raw Status, never admin envelope or upstream session', () async {
    final calls = <String>[];
    final api = AdminApi('http://127.0.0.1:9999', 'upstream-secret', localToken: 'local',
      clientFactory: () => MockClient((request) async {
        calls.add('${request.method} ${request.url.path}');
        expect(request.headers['X-Fengshen-Token'], 'local');
        expect(request.headers.containsKey('Authorization'), isFalse);
        expect(request.followRedirects, isFalse);
        if (request.method == 'POST') expect(jsonDecode(request.body), isEmpty);
        return http.Response(jsonEncode({'health_state': 'healthy', 'url': 'http://[::1]:12345/'}), 200);
      }));
    await api.modelCenterStatus();
    expect((await api.openModelCenter())['url'], 'http://[::1]:12345/');
    expect(calls, ['GET /api/model-center/status', 'POST /api/model-center/open']);
  });

  test('non-JSON HTTP errors report status without parser internals', () async {
    final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async =>
      http.Response('404 page not found', 404)));
    await expectLater(api.openModelCenter(), throwsA(isA<ApiException>()
      .having((e) => e.status, 'status', 404)
      .having((e) => e.code, 'code', 'center_request_failed')
      .having((e) => e.message, 'message', contains('HTTP 404'))));
  });

  for (final body in ['not JSON', '[]', 'null']) {
    test('invalid successful center response is rejected: $body', () async {
      final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async =>
        http.Response(body, 200)));
      await expectLater(api.modelCenterStatus(), throwsA(isA<ApiException>()
        .having((e) => e.code, 'code', 'center_invalid_response')));
    });
  }

  test('nested engine error preserves its stable code and Chinese message', () async {
    final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async =>
      http.Response.bytes(utf8.encode(jsonEncode({'error': {'code': 'center_missing', 'message': '模型中心二进制未安装'}})), 503)));
    await expectLater(api.openModelCenter(), throwsA(isA<ApiException>()
      .having((e) => e.code, 'code', 'center_missing')
      .having((e) => e.message, 'message', '模型中心二进制未安装')));
  });

  test('local center errors are not successful admin responses', () async {
    final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async =>
      http.Response.bytes(utf8.encode(jsonEncode({'code': 'center_missing', 'message': '中心未交付'})), 503)));
    await expectLater(api.openModelCenter(), throwsA(isA<ApiException>().having((e) => e.code, 'code', 'center_missing')));
  });
}
