import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_admin_client/api.dart';

Map<String, dynamic> exportSnapshotJson({int version = 3}) => {
  'version': version,
  'sha256': 'a' * 64,
  'policy': {
    'schema': 1,
    'export_duration_seconds': {'min': 20, 'max': 120, 'default': 60},
  },
  'saved_at': 1000,
  'actor': 'admin',
};

void main() {
  test('独立导出策略 API 使用管理鉴权、完整 payload 和真实历史数组形状', () async {
    final calls = <String>[];
    final canonicalBefore = jsonEncode(const HighlightConfig().toJson());
    final api = AdminApi('http://127.0.0.1:9999', 'session', localToken: 'local',
      clientFactory: () => MockClient((request) async {
        calls.add('${request.method} ${request.url.path}');
        expect(request.headers['Authorization'], 'Bearer session');
        expect(request.headers['X-Fengshen-Token'], 'local');
        if (request.method == 'PUT') {
          expect(jsonDecode(request.body), {
            'payload': exportSnapshotJson()['policy'], 'base_version': 3,
          });
        }
        final Object message = request.url.path.endsWith('/history')
            ? [{'version': 3, 'saved_at': 1000, 'actor': 'admin'}]
            : exportSnapshotJson();
        return http.Response(jsonEncode({'ok': true, 'message': jsonEncode(message)}), 200);
      }));
    final current = await api.highlightExportPolicy();
    expect(current.version, 3);
    expect(current.policy.min, 20);
    expect(current.policy.defaultSeconds, 60);
    expect(current.policy.max, 120);
    expect(current.sha256, 'a' * 64);
    expect(current.actor, 'admin');
    expect(current.savedAt, 1000);
    await api.putHighlightExportPolicy(current.policy, baseVersion: 3);
    final history = await api.highlightExportPolicyHistory();
    expect(history.single.version, 3);
    expect(history.single.savedAt, 1000);
    expect(history.single.actor, 'admin');
    expect((await api.highlightExportPolicyHistoryDetail(3)).policy.toJson(), current.policy.toJson());
    expect(calls, [
      'GET /admin/params/highlight-export',
      'PUT /admin/params/highlight-export',
      'GET /admin/params/highlight-export/history',
      'GET /admin/params/highlight-export/history/3',
    ]);
    expect(jsonEncode(const HighlightConfig().toJson()), canonicalBefore);
    expect(const HighlightConfig().toJson(), isNot(contains('export_duration_seconds')));
  });

  test('缺失、权限与冲突错误保持稳定码，不制造默认策略', () async {
    for (final (status, code) in [
      (404, 'highlight_export_policy_missing'), (403, 'FORBIDDEN'),
      (401, 'UNAUTHORIZED'), (409, 'CONFLICT'),
    ]) {
      final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async =>
        http.Response(jsonEncode({'ok': false, 'code': code, 'message': code}), status)));
      await expectLater(api.highlightExportPolicy(), throwsA(isA<ApiException>()
          .having((e) => e.code, 'code', code)));
    }
  });

  test('策略 DTO 严格拒绝缺字段、非整数、非法范围与无效版本', () {
    for (final value in [null, '20', 20.5, true]) {
      final json = exportSnapshotJson();
      (json['policy'] as Map)['export_duration_seconds'] = {'min': value, 'max': 120, 'default': 60};
      expect(() => HighlightExportPolicySnapshot.fromJson(json), throwsFormatException);
    }
    for (final policy in [
      const HighlightExportPolicy(min: 0, defaultSeconds: 60, max: 120),
      const HighlightExportPolicy(min: 70, defaultSeconds: 60, max: 120),
      const HighlightExportPolicy(min: 20, defaultSeconds: 121, max: 120),
      const HighlightExportPolicy(min: 20, defaultSeconds: 60, max: 601),
    ]) {
      expect(policy.validate(), isNotNull);
    }
    expect(const HighlightExportPolicy(min: 1, defaultSeconds: 1, max: 600).validate(), isNull);
    expect(() => HighlightExportPolicySnapshot.fromJson(exportSnapshotJson(version: 0)), throwsFormatException);
    expect(() => HighlightExportPolicySnapshot.fromJson({}), throwsFormatException);
  });
}
