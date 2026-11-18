import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';

void main() {
  test('local center status uses token and raw Status URL', () async {
    final calls = <String>[];
    final client = EngineClient(httpClient: MockClient((request) async {
      calls.add('${request.method} ${request.url.path}');
      expect(request.headers['X-Fengshen-Token'], 'local');
      return http.Response(jsonEncode({'url': 'http://127.0.0.1:12345/'}), 200);
    }));
    client.attach('http://127.0.0.1:9999', 'local');
    expect((await client.modelCenterStatus())['url'], 'http://127.0.0.1:12345/');
    expect(calls, ['GET /api/model-center/status']);
  });
}
