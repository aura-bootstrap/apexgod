import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';

Map<String, dynamic> policyJson({int min = 3, int max = 60, int def = 60, int version = 7}) {
  final policy = <String, dynamic>{
    'schema': 1,
    'export_duration_seconds': <String, dynamic>{'min': min, 'max': max, 'default': def},
  };
  return {
    'policy': policy,
    'policy_ref': <String, dynamic>{
      'kind': 'highlight_export',
      'version': version,
      'sha256': sha256.convert(utf8.encode(jsonEncode(policy))).toString(),
    },
  };
}

http.Response jsonResponse(Object value, [int status = 200]) => http.Response(
    jsonEncode(value), status,
    headers: {'content-type': 'application/json; charset=utf-8'});

void main() {
  final ref = HighlightExportPolicyRef.fromJson(policyJson()['policy_ref']);

  for (final mode in ['standard', 'highlight']) {
    test('默认 off 显式冻结五叶且保持 $mode 路由字节契约', () async {
      final client = EngineClient(httpClient: MockClient((request) async {
        expect(request.method, 'POST');
        expect(request.url.toString(), 'http://127.0.0.1:18100/api/tasks');
        expect(request.headers['X-Fengshen-Token'], 'local-token');
        expect(request.body,
            '{"name":"","src_dir":"episodes","episode_regex":"","episode_files":[],"master_file":"","out_dir":"","target":0,"run_now":false,"subtitle":{"mode":"off","text":{"conversion":"none","rewrite":false},"style":{"override_font":false,"font_file":"SourceHanSansCN-Regular.otf"}}${mode == 'highlight' ? ',"task_mode":"highlight"' : ''}}');
        return jsonResponse({'task': {'id': 42, 'status': 'created'}}, 201);
      }))..attach('http://127.0.0.1:18100', 'local-token');
      addTearDown(client.dispose);
      expect((await client.createTask(srcDir: 'episodes', taskMode: mode)).id, 42);
    });
  }

  for (final seconds in [null, 3, 37, 60, 900]) {
    test('中心高光契约发送 duration=$seconds,不做策略预检也不回落云端', () async {
      final requests = <http.Request>[];
      final client = EngineClient(httpClient: MockClient((request) async {
        requests.add(request);
        expect(request.url.path, '/api/tasks');
        expect(request.method, 'POST');
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        expect(body['task_mode'], 'highlight');
        expect(body['model_execution'], 'center');
        expect(body['export_policy_ref'], {
          'kind': 'highlight_export', 'version': 7, 'sha256': ref.sha256,
        });
        if (seconds == null) {
          expect(body.containsKey('export_duration_sec'), isFalse);
        } else {
          expect(body['export_duration_sec'], seconds);
          expect(body['export_duration_sec'], isA<int>());
        }
        expect(body.containsKey('export_policy'), isFalse);
        return jsonResponse({'task': {'id': 42, 'status': 'created', 'task_mode': 'highlight'}}, 201);
      }))..attach('http://127.0.0.1:18100', 'local-token');
      addTearDown(client.dispose);
      final task = await client.createTask(
        srcDir: 'episodes', target: 1, taskMode: 'highlight',
        modelExecution: 'center', exportDurationSec: seconds, exportPolicyRef: ref,
      );
      expect(task.id, 42);
      expect(requests.map((r) => '${r.method} ${r.url.path}'), ['POST /api/tasks']);
    });
  }

  test('非法路由在发请求前被拒:导出字段不得漏到旧路由', () async {
    var requests = 0;
    final client = EngineClient(httpClient: MockClient((request) async {
      requests++;
      return jsonResponse({'task': {'id': 1}}, 201);
    }))..attach('http://127.0.0.1:18100', 'local-token');
    addTearDown(client.dispose);
    final bad = <Future<TaskInfo> Function()>[
      () => client.createTask(srcDir: 's', modelExecution: 'center', exportPolicyRef: ref),
      () => client.createTask(srcDir: 's', taskMode: 'highlight', exportPolicyRef: ref),
      () => client.createTask(srcDir: 's', taskMode: 'highlight',
          modelExecution: 'center', exportDurationSec: 37),
      () => client.createTask(srcDir: 's', taskMode: 'highlight',
          modelExecution: 'local', exportPolicyRef: ref),
      () => client.createTask(srcDir: 's', taskMode: 'highlight',
          modelExecution: 'center', exportDurationSec: 2, exportPolicyRef: ref),
      () => client.createTask(srcDir: 's', taskMode: 'highlight',
          modelExecution: 'center', exportDurationSec: 901, exportPolicyRef: ref),
    ];
    for (final call in bad) {
      await expectLater(call(), throwsArgumentError);
    }
    expect(requests, 0);
  });

  test('策略端点解码信封并校验摘要一致', () async {
    final client = EngineClient(httpClient: MockClient((request) async {
      expect(request.url.path, '/api/highlight-export-policy');
      expect(request.method, 'GET');
      return jsonResponse(policyJson(min: 5, max: 20, def: 15, version: 9));
    }))..attach('http://127.0.0.1:18100', 'local-token');
    addTearDown(client.dispose);
    final policy = await client.highlightExportPolicy();
    expect(policy.policy.minSeconds, 5);
    expect(policy.policy.maxSeconds, 20);
    expect(policy.policy.defaultSeconds, 15);
    expect(policy.policyRef.version, 9);
    expect(policy.policyRef.matches(
        HighlightExportPolicyRef.fromJson(policyJson(min: 5, max: 20, def: 15, version: 9)['policy_ref'])),
        isTrue);
  });

  test('409 策略变化携带当前策略,坏策略保持不可用', () async {
    for (final valid in [true, false]) {
      final client = EngineClient(httpClient: MockClient((request) async {
        final body = <String, dynamic>{
          'error': {'code': 'highlight_export_policy_changed', 'message': '策略已更新'},
        };
        if (valid) {
          body.addAll(policyJson(min: 5, max: 20, def: 15, version: 8));
        } else {
          body['policy'] = {'schema': 1};
        }
        return jsonResponse(body, 409);
      }))..attach('http://127.0.0.1:18100', 'local-token');
      addTearDown(client.dispose);
      await expectLater(
        client.createTask(srcDir: 's', taskMode: 'highlight',
            modelExecution: 'center', exportPolicyRef: ref),
        throwsA(isA<HighlightExportPolicyChangedException>()
            .having((e) => e.status, 'status', 409)
            .having((e) => e.code, 'code', 'highlight_export_policy_changed')
            .having((e) => e.message, 'message', '策略已更新')
            .having((e) => e.currentPolicy?.policy.maxSeconds, 'max', valid ? 20 : null)),
      );
    }
  });

  test('中心错误码透传到 ApiException.code,诊断文案不拼原始错误', () async {
    for (final code in [
      'center_binding_missing',
      'center_component_missing',
      'center_runtime_unavailable',
      'highlight_export_policy_missing',
    ]) {
      final client = EngineClient(httpClient: MockClient((request) async {
        return jsonResponse({'error': {'code': code, 'message': '原始细节不得外泄'}}, 422);
      }))..attach('http://127.0.0.1:18100', 'local-token');
      addTearDown(client.dispose);
      await expectLater(
        client.createTask(srcDir: 's', taskMode: 'highlight',
            modelExecution: 'center', exportPolicyRef: ref),
        throwsA(isA<ApiException>()
            .having((e) => e.code, 'code', code)
            .having((e) => e.message, 'message', '原始细节不得外泄')),
      );
    }
  });

  test('引用 DTO 只序列化给定身份,不臆造策略', () {
    expect(ref.toJson(), {
      'kind': 'highlight_export', 'version': 7, 'sha256': ref.sha256,
    });
    expect(ref.sha256,
        HighlightExportPolicy.fromJson(policyJson()['policy']).sha256Hex);
    expect(
        ref.matches(
            HighlightExportPolicyRef.fromJson(policyJson(version: 8)['policy_ref'])),
        isFalse);
  });
}
