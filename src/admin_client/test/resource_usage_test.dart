import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/token_store.dart';

class _UsageApi extends AdminApi {
  _UsageApi() : super('', '');
  Map<String, dynamic> usage = {
    'cpu_usage': 13.0,
    'gpu_usage': 6.0,
    'mem_usage': 68.0,
  };
  int calls = 0;

  @override
  Future<Session> login(String u, String p) async =>
      Session('tok-$u', 'root', 'root');

  @override
  Future<Map<String, dynamic>> resourceUsage() async {
    calls++;
    return usage;
  }
}

void main() {
  setUp(clearAuth);

  test('resourceUsage 用本地令牌取原始 JSON,不走 admin 信封或上游会话', () async {
    final api = AdminApi('http://127.0.0.1:9999', 'upstream-secret',
        localToken: 'local',
        clientFactory: () => MockClient((request) async {
              expect(request.method, 'GET');
              expect(request.url.path, '/api/resource-usage');
              expect(request.headers['X-Fengshen-Token'], 'local');
              expect(request.headers.containsKey('Authorization'), isFalse);
              expect(request.followRedirects, isFalse);
              return http.Response(
                  jsonEncode({
                    'cpu_usage': 13,
                    'gpu_usage': 6,
                    'mem_usage': 68,
                    'process_count': 0,
                  }),
                  200);
            }));
    final j = await api.resourceUsage();
    expect(j['cpu_usage'], 13);
    expect(j['gpu_usage'], 6);
    expect(j['mem_usage'], 68);
  });

  test('resourceUsage 非 2xx 抛 ApiException', () async {
    final api = AdminApi('http://127.0.0.1:9999', '',
        localToken: 'local',
        clientFactory: () =>
            MockClient((_) async => http.Response('nope', 503)));
    await expectLater(
        api.resourceUsage(),
        throwsA(isA<ApiException>()
            .having((e) => e.status, 'status', 503)));
  });

  testWidgets('AdminState 每秒采样整机占用并截断,停止后归零', (t) async {
    final api = _UsageApi();
    final st = AdminState();
    st.apiFactory = (_, _) => api;
    await st.login('root', 'pw');
    expect(st.loggedIn, isTrue);

    st.startUsagePolling();
    await t.pump();
    expect(api.calls, 1);
    expect(st.cpuUsage, 13);
    expect(st.gpuUsage, 6);
    expect(st.memUsage, 68);

    api.usage = {'cpu_usage': 150.0, 'gpu_usage': -5.0, 'mem_usage': 68.0};
    await t.pump(const Duration(seconds: 1));
    await t.pump();
    expect(api.calls, 2);
    expect(st.cpuUsage, 100);
    expect(st.gpuUsage, 0);
    expect(st.memUsage, 68);

    st.stopUsagePolling();
    expect(st.cpuUsage, 0);
    expect(st.gpuUsage, 0);
    expect(st.memUsage, 0);
    st.dispose();
  });
}