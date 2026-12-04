import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/highlight_diagnostics.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';

Map<String, dynamic> _policyJson({int version = 1}) {
  final policy = <String, dynamic>{
    'schema': 1,
    'export_duration_seconds': <String, dynamic>{'min': 3, 'max': 60, 'default': 60},
  };
  return {
    'policy': policy,
    'policy_ref': <String, dynamic>{
      'kind': 'highlight_export', 'version': version,
      'sha256': sha256.convert(utf8.encode(jsonEncode(policy))).toString(),
    },
  };
}

/// 中心链创建门禁只依赖导出策略:highlight-config 预检与 model-center/capabilities
/// 路由都已随直连/云端链路下线,任何残留读取都会被这里的 fail() 抓住。
class _Fixture {
  final requests = <http.Request>[];
  Map<String, dynamic> policy = _policyJson();
  int? policyFailure;
  bool rejectCreate = false;
  late final EngineClient client;
  late final AppState state;

  _Fixture() {
    client = EngineClient(httpClient: MockClient((request) async {
      requests.add(request);
      expect(request.headers['X-Fengshen-Token'], 'local-test-token');
      final path = request.url.path;
      if (request.method == 'GET' && path == '/api/highlight-export-policy') {
        return _json(policy, policyFailure ?? 200);
      }
      if (request.method == 'POST' && path == '/api/tasks') {
        if (rejectCreate) {
          return _json({
            'error': {
              'code': 'highlight_legacy_snapshot_unsupported',
              'message':
                  'highlight_legacy_snapshot_unsupported api_key=secret 台词原文 provider=volcano',
            },
          }, 422);
        }
        return _json({'task': {'id': 42, 'status': 'created'}});
      }
      if (request.method == 'POST' && path == '/api/tasks/17/run') {
        expect(jsonDecode(request.body), isEmpty);
        return _json({'status': 'queued'});
      }
      if (request.method == 'GET' && path == '/api/tasks') {
        return _json({'tasks': [], 'total': 0});
      }
      if (request.method == 'GET' && path == '/api/config/history') {
        return _json([]);
      }
      if (request.method == 'GET' && path == '/api/run/state') {
        return _json({'running': false, 'queued': 1});
      }
      fail('Unexpected request: ${request.method} $path');
    }))..attach('http://127.0.0.1:18100', 'local-test-token');
    state = AppState(client);
    addTearDown(() async {
      state.dispose();
      await client.dispose();
    });
  }

  List<http.Request> get creates => requests.where((r) =>
      r.method == 'POST' && r.url.path == '/api/tasks').toList();

  Future<TaskInfo> createHighlight({bool runNow = false, String name = ''}) async {
    final ref = HighlightExportPolicyResponse.fromJson(policy).policyRef;
    return state.createTask(
      taskMode: 'highlight', modelExecution: 'center', srcDir: r'W:\fixture',
      name: name, runNow: runNow, exportDurationSec: 37, exportPolicyRef: ref,
    );
  }
}

http.Response _json(Object body, [int status = 200]) => http.Response(
    jsonEncode(body), status, headers: {'content-type': 'application/json; charset=utf-8'});

void main() {
  test('中心高光创建只读导出策略，绝不触碰已下线的预检路由', () async {
    final f = _Fixture();
    await f.createHighlight();
    expect(f.creates, hasLength(1));
    expect(f.requests.map((r) => r.url.path).take(2), [
      '/api/highlight-export-policy', '/api/tasks',
    ]);
    final body = jsonDecode(f.creates.single.body) as Map;
    expect(body['task_mode'], 'highlight');
    expect(body['model_execution'], 'center');
    expect(body['export_duration_sec'], 37);
    expect(body.containsKey('highlight_execution'), isFalse);
    expect(f.requests.every((r) =>
        !r.url.path.contains('highlight-config') &&
        !r.url.path.contains('capabilities')), isTrue);
  });

  test('普通任务创建不读任何高光预检', () async {
    final f = _Fixture()..policyFailure = 503;
    await f.state.createTask(srcDir: r'W:\ordinary');
    expect(f.creates, hasLength(1));
    expect(jsonDecode(f.creates.single.body), isNot(contains('task_mode')));
    expect(f.requests.any((r) => r.url.path.contains('highlight')), isFalse);
  });

  test('普通任务创建 wire 只含字幕五叶并保留 false/none', () async {
    final f = _Fixture();
    await f.state.createTask(
      srcDir: r'W:\subtitle',
      subtitle: const SubtitleTaskOptions(
        mode: 'remove',
        conversion: 'none',
        rewrite: false,
        overrideFont: false,
      ),
    );
    final body = jsonDecode(f.creates.single.body) as Map<String, dynamic>;
    expect(body['subtitle'], {
      'mode': 'remove',
      'text': {'conversion': 'none', 'rewrite': false},
      'style': {
        'override_font': false,
        'font_file': 'SourceHanSansCN-Regular.otf',
      },
    });
    expect((body['subtitle'] as Map).keys, {'mode', 'text', 'style'});
    expect((body['subtitle']['text'] as Map).keys, {'conversion', 'rewrite'});
    expect((body['subtitle']['style'] as Map).keys,
        {'override_font', 'font_file'});
  });

  test('旧调用不传字幕时不改变既有请求', () async {
    final f = _Fixture();
    await f.client.createTask(srcDir: r'W:\legacy');
    final body = jsonDecode(f.creates.single.body) as Map<String, dynamic>;
    expect(body.containsKey('subtitle'), isFalse);
  });

  test('策略预检失败绝不发出创建请求', () async {
    final f = _Fixture()..policyFailure = 503;
    await expectLater(f.createHighlight(), throwsA(isA<ApiException>()));
    expect(f.creates, isEmpty);
    expect(f.state.selectedTaskId, 0);
    expect(f.state.taskList, isEmpty);
  });

  for (final snapshot in [
    null,
    {'model_execution': 'local', 'score_route': 'loopback'},
    {'model_execution': 'cloud', 'score_route': 'highlight_api'},
  ]) {
    test('续跑不读全局配置也不改写冻结快照 snapshot=$snapshot', () async {
      final f = _Fixture()..policyFailure = 503;
      final task = TaskInfo.fromJson({
        'id': 17, 'task_mode': 'highlight', 'status': 'stopped',
        'params_json': jsonEncode({if (snapshot != null) 'highlight_execution': snapshot}),
      });
      f.state.taskList = [task];
      final before = task.highlightExecution;
      expect(await f.state.runTask(17), 'queued');
      expect(f.requests.any((r) => r.url.path.contains('highlight')), isFalse);
      expect(f.creates, isEmpty);
      expect(task.highlightExecution, before);
    });
  }

  test('字幕任务快照续跑只发 run，不重建或改写五叶', () async {
    final f = _Fixture()..policyFailure = 503;
    const subtitle = SubtitleTaskOptions(
      mode: 'remaster', conversion: 't2s', rewrite: true,
      overrideFont: true, fontFile: 'NotoSansCJK.ttc',
    );
    final task = TaskInfo.fromJson({
      'id': 17,
      'status': 'stopped',
      'params_json': jsonEncode({'subtitle': subtitle.toJson()}),
    });
    f.state.taskList = [task];
    expect(task.subtitle.toJson(), subtitle.toJson());
    expect(await f.state.runTask(17), 'queued');
    expect(f.creates, isEmpty);
    expect(f.requests.where((r) => r.url.path == '/api/tasks/17/run'),
        hasLength(1));
    expect(task.subtitle.toJson(), subtitle.toJson());
  });

  test('历史执行档一律判为不可续跑的 legacy，而不是无法判定', () {
    for (final identity in [
      {'model_execution': 'local', 'score_route': 'loopback'},
      {'model_execution': 'cloud', 'score_route': 'highlight_api'},
      {'model_execution': 'cloud', 'score_route': 'direct'},
      <String, dynamic>{},
    ]) {
      final snapshot = HighlightTaskSnapshot.fromParams({
        'highlight_execution': {
          'analysis_chain': 'audio_text_v1',
          'scoring': {'provider': 'volcano'},
          'local_vision': {'enabled': true},
          ...identity,
        },
      });
      expect(snapshot.kind, HighlightSnapshotKind.legacy);
      expect(snapshot.isLegacy, isTrue);
      expect(snapshot.isAmbiguous, isFalse);
    }
  });

  test('后端拒绝的诊断只回稳定码文案，不泄漏秘密、台词或 Provider', () async {
    final f = _Fixture()..rejectCreate = true;
    await expectLater(f.createHighlight(), throwsA(isA<ApiException>()
        .having((e) => highlightDiagnostic(e), 'reason', highlightLegacySnapshotMessage)));
    expect(f.creates, hasLength(1));
    expect(highlightDiagnostic('api_key=secret 台词原文 provider=volcano'),
        isNot(anyOf(contains('secret'), contains('台词'), contains('volcano'))));
  });
}