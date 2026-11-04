import 'dart:convert';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/runtime_config.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

void main() {
  test('运行环境只区分本地偏好存储，不决定服务器地址', () {
    for (final runtime in ['', 'prod', 'PROD']) {
      expect(
        isTestRuntime(<String, String>{runtimeEnvironmentVariable: runtime}),
        isFalse,
      );
    }
    expect(
      isTestRuntime(const <String, String>{
        runtimeEnvironmentVariable: 'TEST',
      }),
      isTrue,
    );
  });

  test('Flutter API 地址只指向本地引擎', () {
    final state = AdminState();
    expect(state.baseUrl, 'http://127.0.0.1');
    expect(state.api.baseUrl, state.baseUrl);
  });

  test('本地握手令牌只发往回环引擎', () async {
    final api = AdminApi(
      'http://127.0.0.1:12345',
      'local-handle',
      localToken: 'local-secret',
      clientFactory: () => MockClient((request) async {
        expect(request.headers['x-fengshen-token'], 'local-secret');
        expect(request.url.host, '127.0.0.1');
        return http.Response(
          '{"ok":true,"message":"{\\"username\\":\\"root\\",\\"role\\":\\"root\\"}"}',
          200,
          headers: {'content-type': 'application/json'},
        );
      }),
    );
    await api.me();
  });

  test('引擎冲突快照直接交给配置 store', () async {
    final api = AdminApi(
      'http://127.0.0.1:12345',
      'local-handle',
      clientFactory: () => MockClient((request) async => http.Response(
            jsonEncode({
              'ok': false,
              'code': 'CONFLICT',
              'message': '参数已被他人修改',
              'latest_payload': '{"dedup":{"enabled":true}}',
              'param_version': 9,
              'provider_secret_status': <String, dynamic>{},
            }),
            409,
            headers: {'content-type': 'application/json'},
          )),
    );
    try {
      await api.putParams({}, track: ConfigTrack.v2, baseVersion: 8);
      fail('应抛出冲突');
    } on ApiException catch (e) {
      expect(e.conflict, isTrue);
      expect(e.conflictSnapshot?.version, 9);
      expect(e.conflictSnapshot?.payload, '{"dedup":{"enabled":true}}');
    }
  });
}
