import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';

void main() {
  const ref = HighlightExportPolicyRef(
    kind: 'highlight_export',
    version: 7,
    sha256: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
  );

  for (final mode in [TaskMode.standard, TaskMode.highlight]) {
    test('omitted contract preserves exact ${mode.name} request bytes', () async {
      final client = EngineClient(httpClient: MockClient((request) async {
        expect(request.method, 'POST');
        expect(request.url.toString(), 'http://127.0.0.1:18100/api/tasks');
        expect(request.headers['X-Fengshen-Token'], 'local-token');
        expect(request.body,
            '{"name":"","src_dir":"episodes","episode_regex":"","episode_files":[],"master_file":"","out_dir":"","target":0,"run_now":false${mode == TaskMode.highlight ? ',"task_mode":"highlight"' : ''}}');
        return http.Response('{"task":{"id":42,"status":"created"}}', 201);
      }))..attach('http://127.0.0.1:18100', 'local-token');
      addTearDown(client.dispose);
      expect((await client.createTask(srcDir: 'episodes', taskMode: mode)).id, 42);
    });
  }

  for (final seconds in [null, 1, 37, 600]) {
    test('typed center contract sends optional duration=$seconds without preflight or fallback', () async {
      var requests = 0;
      final client = EngineClient(httpClient: MockClient((request) async {
        requests++;
        expect(request.url.toString(), 'http://127.0.0.1:18100/api/tasks');
        expect(request.method, 'POST');
        expect(request.headers['X-Fengshen-Token'], 'local-token');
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
        return http.Response('{"error":{"code":"highlight_export_policy_missing","message":"开发版无合法策略来源，中心执行未接通"}}', 503,
            headers: {'content-type': 'application/json; charset=utf-8'});
      }))..attach('http://127.0.0.1:18100', 'local-token');
      addTearDown(client.dispose);
      await expectLater(client.createTask(
        srcDir: 'episodes', target: 1, taskMode: TaskMode.highlight,
        modelExecution: HighlightModelExecution.center,
        exportDurationSec: seconds, exportPolicyRef: ref,
      ), throwsA(isA<ApiException>().having((e) => e.status, 'status', 503)
          .having((e) => e.message, 'diagnostic', contains('highlight_export_policy_missing'))));
      expect(requests, 1);
    });
  }

  test('DTO serializes supplied identity without inventing a policy', () {
    expect(ref.toJson(), {
      'kind': 'highlight_export', 'version': 7,
      'sha256': 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
    });
  });
}
