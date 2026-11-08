import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';

void main() {
  test('local center routes use token, empty open body and raw Status URL', () async {
    final calls = <String>[];
    final client = EngineClient(httpClient: MockClient((request) async {
      calls.add('${request.method} ${request.url.path}');
      expect(request.headers['X-Fengshen-Token'], 'local');
      if (request.method == 'POST') expect(jsonDecode(request.body), isEmpty);
      return http.Response(jsonEncode({'url': 'http://127.0.0.1:12345/'}), 200);
    }));
    client.attach('http://127.0.0.1:9999', 'local');
    await client.modelCenterStatus();
    await client.modelCenterCapabilities();
    expect((await client.openModelCenter())['url'], 'http://127.0.0.1:12345/');
    expect(calls, ['GET /api/model-center/status', 'GET /api/model-center/capabilities', 'POST /api/model-center/open']);
  });
}
