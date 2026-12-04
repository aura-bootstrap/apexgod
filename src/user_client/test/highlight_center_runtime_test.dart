import 'dart:async';
import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/pages/tasks_page.dart';
import 'package:fengshen_user_client/modes/traditional/pages/run_page.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/task_wizard_dialog.dart';
import 'package:fengshen_user_client/theme.dart';

Map<String, dynamic> policyJson({int min = 3, int max = 60, int def = 60, int version = 1}) {
  final policy = <String, dynamic>{'schema': 1, 'export_duration_seconds': <String, dynamic>{'min': min, 'max': max, 'default': def}};
  return {
    'policy': policy,
    'policy_ref': <String, dynamic>{'kind': 'highlight_export', 'version': version,
      'sha256': sha256.convert(utf8.encode(jsonEncode(policy))).toString()},
  };
}

http.Response jsonResponse(Object value, [int status = 200]) => http.Response(
    jsonEncode(value), status, headers: {'content-type': 'application/json; charset=utf-8'});

class Fixture {
  final requests = <http.Request>[];
  Map<String, dynamic> policy = policyJson();
  bool conflict = false;
  late final EngineClient client = EngineClient(httpClient: MockClient((r) async {
    requests.add(r);
    expect(r.headers['X-Fengshen-Token'], 'test-token');
    switch (r.url.path) {
      case '/api/cardkey/reconcile': return jsonResponse({'active': true, 'status': 'active'});
      case '/api/scan/files': return jsonResponse({'files': [
        {'name': '1.mp4', 'path': r'W:\素材/1.mp4', 'size': 1024},
      ]});
      case '/api/highlight-export-policy': return jsonResponse(policy);
      case '/api/tasks':
        if (r.method == 'GET') return jsonResponse({'tasks': [], 'total': 0});
        if (conflict) {
          return jsonResponse({
            'error': {'code': 'highlight_export_policy_changed', 'message': '策略已更新'}, ...policy,
          }, 409);
        }
        return jsonResponse({'task': {'id': 7, 'status': 'created'}});
      default: throw StateError('unexpected ${r.method} ${r.url.path}');
    }
  }))..attach('http://127.0.0.1:18100', 'test-token');
  late final AppState state = AppState(client);
  List<http.Request> get creates => requests.where((r) => r.method == 'POST' && r.url.path == '/api/tasks').toList();
}

class WizardClient extends EngineClient {
  Future<HighlightExportPolicyResponse> Function()? readPolicy;
  @override
  Future<HighlightExportPolicyResponse> highlightExportPolicy() async =>
      readPolicy == null ? HighlightExportPolicyResponse.fromJson(policyJson()) : await readPolicy!();
  @override
  Future<List<Map<String, dynamic>>> scanFiles(String dir) async => [
    {'name': '1.mp4', 'path': '$dir/1.mp4', 'size': 1024},
  ];
}

Future<void> openWizard(WidgetTester t, AppState state,
    {Future<void> Function(TaskWizardResult)? submit}) async {
  await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body: Builder(
    builder: (c) => TextButton(onPressed: () => showTaskWizard(c, state, onSubmit: submit), child: const Text('open')),
  ))));
  await t.tap(find.text('open'));
  await t.pumpAndSettle();
  await t.tap(find.text('高光切片'));
  await t.pump();
}

Future<void> toInfo(WidgetTester t) async {
  await t.enterText(find.widgetWithText(TextField, '素材目录'), r'W:\素材');
  await t.pump();
  await t.tap(find.text('下一步'));
  await t.pumpAndSettle();
  await t.tap(find.text('手动选取'));
  await t.pumpAndSettle();
  await t.tap(find.text('确定'));
  await t.pumpAndSettle();
  await t.tap(find.text('下一步'));
  await t.pumpAndSettle();
}

void main() {
  test('schema2 frozen center snapshot uses its export and never current config or legacy decoder', () {
    final p = policyJson();
    final snapshot = {
      'schema': 2, 'model_execution': 'center', 'score_route': 'center',
      'analysis_chain': highlightAudioTextChain,
      'audio_feature_schema': highlightAudioFeatureSchema,
      'prompt_version': highlightAudioTextPrompt,
      'vision_enabled': false,
      'export': {'duration_sec': 37, ...p},
    };
    TaskInfo task(Map<String, dynamic> params) => TaskInfo.fromJson({
      'task_mode': 'highlight', 'params_json': jsonEncode(params),
    });
    final result = task({'highlight_center_execution': snapshot}).highlightExecution!;
    expect(result.isAmbiguous, isFalse);
    expect(result.kind, HighlightSnapshotKind.center);
    expect(result.frozenExport?.durationSec, 37);
    expect(task({'highlight_center_execution': snapshot, 'highlight_execution': {}})
        .highlightExecution!.isAmbiguous, isTrue);
    snapshot['export'] = {'duration_sec': 37.5, ...p};
    expect(task({'highlight_center_execution': snapshot}).highlightExecution!.isAmbiguous, isTrue);
  });
  test('policy DTO rejects noninteger fields, invalid refs and mismatched hashes', () {
    expect(HighlightExportPolicyResponse.fromJson(policyJson()).policy.defaultSeconds, 60);
    expect(HighlightExportPolicyResponse.fromJson(policyJson(min: 3, max: 60, def: 60)).policy.maxSeconds, 60);
    expect(HighlightExportPolicyResponse.fromJson(policyJson(min: 3, max: 900, def: 900)).policy.maxSeconds, 900);
    for (final invalid in [policyJson(min: 2), policyJson(max: 901), policyJson(min: 61), policyJson(max: 59)]) {
      expect(() => HighlightExportPolicyResponse.fromJson(invalid), throwsFormatException);
    }
    final schema = policyJson();
    schema['policy']['schema'] = 1.0;
    expect(() => HighlightExportPolicyResponse.fromJson(schema), throwsFormatException);
    for (final value in [20.0, '20', null, true]) {
      final j = policyJson();
      (j['policy']['export_duration_seconds'] as Map)['min'] = value;
      expect(() => HighlightExportPolicyResponse.fromJson(j), throwsFormatException);
    }
    for (final value in [0, 1.0, '1', null]) {
      final j = policyJson();
      j['policy_ref']['version'] = value;
      expect(() => HighlightExportPolicyResponse.fromJson(j), throwsFormatException);
    }
    for (final field in ['version', 'sha256', 'kind']) {
      final j = policyJson();
      j['policy_ref'][field] = field == 'version' ? 1.5 : 'invalid';
      expect(() => HighlightExportPolicyResponse.fromJson(j), throwsFormatException);
    }
    final mismatch = policyJson();
    mismatch['policy_ref']['sha256'] = 'a' * 64;
    expect(() => HighlightExportPolicyResponse.fromJson(mismatch), throwsFormatException);
  });

  for (final mode in ['', 'standard']) {
    test('ordinary $mode center sends exact body without policy or capabilities preflight', () async {
      final f = Fixture();
      addTearDown(() async { f.state.dispose(); await f.client.dispose(); });
      await f.state.createTask(taskMode: mode, modelExecution: 'center',
          name: '复制新建', srcDir: 's', episodeRegex: 'regex',
          episodeFiles: ['1.mp4'], masterFile: 'master.mp4', outDir: 'o', target: 2);
      expect(jsonDecode(f.creates.single.body), {
        'model_execution': 'center', 'name': '复制新建', 'src_dir': 's',
        'episode_regex': 'regex', 'episode_files': ['1.mp4'],
        'master_file': 'master.mp4', 'out_dir': 'o', 'target': 2, 'run_now': false,
      });
      expect(f.requests.map((r) => '${r.method} ${r.url.path}'), [
        'POST /api/tasks', 'GET /api/tasks',
      ]);
    });

    test('legacy ordinary $mode preserves exact request body', () async {
      final f = Fixture();
      addTearDown(f.client.dispose);
      await f.client.createTask(taskMode: mode, srcDir: 's');
      expect(jsonDecode(f.creates.single.body), {
        'name': '', 'src_dir': 's', 'episode_regex': '', 'episode_files': [],
        'master_file': '', 'out_dir': '', 'target': 0, 'run_now': false,
      });
    });
  }

  test('bad create routes and export fields are rejected before any request in API and state', () async {
    final f = Fixture();
    addTearDown(() async { f.state.dispose(); await f.client.dispose(); });
    final ref = HighlightExportPolicyResponse.fromJson(policyJson()).policyRef;
    final invalid = <(String, String, int?, HighlightExportPolicyRef?)>[
      ('unknown', '', null, null), ('unknown', 'center', null, null),
      ('standard', 'unknown', null, null), ('highlight', 'local', null, null),
      ('highlight', 'cloud', null, null), ('highlight', 'center', 60, null),
      ('highlight', 'center', 0, ref), ('highlight', 'center', 901, ref),
      for (final mode in ['', 'standard']) ...[
        (mode, 'center', 60, null), (mode, 'center', null, ref),
        (mode, 'center', 60, ref), (mode, '', 60, null), (mode, '', null, ref),
      ],
      ('highlight', '', 60, ref),
    ];
    for (final route in invalid) {
      await expectLater(f.client.createTask(taskMode: route.$1, modelExecution: route.$2,
          srcDir: 's', exportDurationSec: route.$3, exportPolicyRef: route.$4), throwsArgumentError);
      await expectLater(f.state.createTask(taskMode: route.$1, modelExecution: route.$2,
          srcDir: 's', exportDurationSec: route.$3, exportPolicyRef: route.$4), throwsArgumentError);
    }
    expect(f.requests, isEmpty);
  });

  test('API sends export only on explicit center; nested 409 carries current policy', () async {
    final f = Fixture();
    addTearDown(f.client.dispose);
    final p = await f.client.highlightExportPolicy();
    await f.client.createTask(taskMode: 'highlight', modelExecution: 'center', srcDir: 's',
        exportDurationSec: 37, exportPolicyRef: p.policyRef);
    expect(jsonDecode(f.creates.last.body), containsPair('model_execution', 'center'));
    expect(jsonDecode(f.creates.last.body), containsPair('export_duration_sec', 37));
    expect(jsonDecode(f.creates.last.body)['export_policy_ref'], p.policyRef.toJson());
    await f.client.createTask(taskMode: 'highlight', srcDir: 's');
    await f.client.createTask(srcDir: 's');
    for (final r in f.creates.skip(1)) {
      final body = jsonDecode(r.body) as Map;
      expect(body.containsKey('model_execution'), isFalse);
      expect(body.containsKey('export_duration_sec'), isFalse);
      expect(body.containsKey('export_policy_ref'), isFalse);
    }
    await expectLater(f.client.createTask(srcDir: 's', exportDurationSec: 60), throwsArgumentError);
    f.conflict = true;
    f.policy = policyJson(min: 10, max: 50, def: 45, version: 2);
    await expectLater(f.client.createTask(taskMode: 'highlight', modelExecution: 'center', srcDir: 's',
        exportDurationSec: 37, exportPolicyRef: p.policyRef),
        throwsA(isA<HighlightExportPolicyChangedException>()
          .having((e) => e.code, 'code', 'highlight_export_policy_changed')
          .having((e) => e.currentPolicy?.policy.maxSeconds, 'new range', 50)));
    expect(f.creates, hasLength(4));
  });

  test('state explicit center reads only export policy; copy validates current policy without mutation', () async {
    final f = Fixture();
    addTearDown(() async { f.state.dispose(); await f.client.dispose(); });
    final p = HighlightExportPolicyResponse.fromJson(f.policy);
    await f.state.createTask(taskMode: 'highlight', modelExecution: 'center', srcDir: 's',
        exportDurationSec: 37, exportPolicyRef: p.policyRef);
    expect(f.creates, hasLength(1));
    expect(f.requests.any((r) => r.url.path == '/api/highlight-config'), isFalse);
    expect(f.state.selectedTaskId, 7);
    f.policy = policyJson(min: 40, max: 60, def: 50, version: 2);
    await expectLater(f.state.createTask(taskMode: 'highlight', modelExecution: 'center', name: '复制新建', srcDir: 's',
        exportDurationSec: 37, exportPolicyRef: p.policyRef), throwsA(isA<HighlightExportPolicyChangedException>()));
    expect(f.creates, hasLength(1));
    expect(f.state.selectedTaskId, 7);
    final fresh = HighlightExportPolicyResponse.fromJson(f.policy);
    await expectLater(f.state.createTask(taskMode: 'highlight', modelExecution: 'center', srcDir: 's',
        exportDurationSec: 37, exportPolicyRef: fresh.policyRef), throwsA(isA<ApiException>()));
    expect(f.creates, hasLength(1));
  });

  testWidgets('wizard retains fields on policy conflict until another click', (t) async {
    t.view.physicalSize = const Size(1280, 1000);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    final client = WizardClient();
    final state = AppState(client)..ffmpegReady = true;
    addTearDown(() async { state.dispose(); await client.dispose(); });
    final submitted = <TaskWizardResult>[];
    await openWizard(t, state, submit: (r) async {
      submitted.add(r);
      if (submitted.length == 1) {
        throw HighlightExportPolicyChangedException('策略已更新',
            HighlightExportPolicyResponse.fromJson(policyJson(min: 10, max: 50, def: 45, version: 2)));
      }
    });
    await toInfo(t);
    expect(find.widgetWithText(TextField, '1'), findsOneWidget);
    // 选长/成片规则说明块已移除(284ceb06/90688057),不再渲染范围文案
    expect(find.textContaining('3–60 秒/条'), findsNothing);
    expect(find.widgetWithText(TextField, '本次每条成片时长（秒）'), findsNothing);
    await t.enterText(find.widgetWithText(TextField, '项目名字'), '保留名字');
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 5 步 · 字幕处理'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(submitted, hasLength(1));
    expect(find.textContaining('策略已更新'), findsOneWidget);
    expect(find.widgetWithText(TextField, '保留名字'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 5 步 · 字幕处理'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(submitted, hasLength(1));
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(submitted, hasLength(2));
    expect(submitted.last.modelExecution, 'center');
    expect(submitted.last.exportDurationSec, isNull);
    expect(submitted.last.exportPolicyRef?.version, 2);
    expect(submitted.last.episodeFiles, [r'W:\素材/1.mp4']);
    expect(find.text('创建任务'), findsNothing);
  });

  testWidgets('tasks page keeps dialog on actual POST 409, never resubmits until another click', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    final f = Fixture();
    f.state.ffmpegReady = true;
    f.state.cardkey = const CardkeyStatus(true, '', '', 0, 1893456000, 4, 'active');
    addTearDown(() async { f.state.dispose(); await f.client.dispose(); });
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(),
        home: Scaffold(body: TasksPage(state: f.state))));
    await t.tap(find.text('创建任务'));
    await t.pumpAndSettle();
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();
    await toInfo(t);
    await t.enterText(find.widgetWithText(TextField, '项目名字'), '冲突保留');
    await t.pump();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 5 步 · 字幕处理'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    f.conflict = true;
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(f.creates, hasLength(1));
    expect(f.state.selectedTaskId, 0);
    expect(find.widgetWithText(TextField, '冲突保留'), findsOneWidget);
    expect(find.textContaining('策略已更新'), findsOneWidget);
    await t.pump(const Duration(seconds: 1));
    expect(f.creates, hasLength(1));
    f.conflict = false;
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 5 步 · 字幕处理'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(f.creates, hasLength(2));
    expect(f.state.selectedTaskId, 7);
    expect(find.byType(AlertDialog), findsNothing);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('run page keeps no highlight execution summary for frozen center snapshot', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    final f = Fixture();
    addTearDown(() async { f.state.dispose(); await f.client.dispose(); });
    f.state.taskList = [TaskInfo.fromJson({
      'id': 17, 'name': '冻结高光', 'task_mode': 'highlight', 'target': 1,
      'params_json': jsonEncode({'highlight_center_execution': {
        'schema': 2, 'model_execution': 'center', 'score_route': 'center',
        'analysis_chain': highlightAudioTextChain,
        'audio_feature_schema': highlightAudioFeatureSchema,
        'prompt_version': highlightAudioTextPrompt, 'vision_enabled': false,
        'export': {'duration_sec': 37, ...policyJson()},
      }}),
    })];
    f.state.selectedTaskId = 17;
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(),
        home: Scaffold(body: RunPage(state: f.state))));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('run-highlight-execution')), findsNothing);
    expect(find.textContaining('本机模型中心'), findsNothing);
    expect(find.textContaining('两阶段：高光母版'), findsNothing);
  });

  testWidgets('narrow wizard scrolls info and confirmation without overflow', (t) async {
    t.view.physicalSize = const Size(430, 780);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    final client = WizardClient();
    final state = AppState(client)..ffmpegReady = true;
    addTearDown(() async { state.dispose(); await client.dispose(); });
    await openWizard(t, state);
    await t.pumpAndSettle();
    await toInfo(t);
    await t.ensureVisible(find.text('期望成片总数'));
    expect(t.takeException(), isNull);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 5 步 · 字幕处理'), findsOneWidget);
    expect(t.takeException(), isNull);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.ensureVisible(find.text('目标上限'));
    expect(find.text('目标上限'), findsOneWidget);
    expect(t.takeException(), isNull);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
  });

  testWidgets('policy failure has no fallback, and cancelled late policy cannot affect reopened wizard', (t) async {
    final pending = Completer<HighlightExportPolicyResponse>();
    final client = WizardClient()..readPolicy = () => pending.future;
    final state = AppState(client)..ffmpegReady = true;
    addTearDown(() async { state.dispose(); await client.dispose(); });
    await openWizard(t, state);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    client.readPolicy = () async => throw const FormatException('missing policy');
    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();
    // 已取消的旧向导的迟到策略不得泄漏进重开后的向导
    pending.complete(HighlightExportPolicyResponse.fromJson(policyJson()));
    await t.pumpAndSettle();
    await toInfo(t);
    // 策略失败无回落:不渲染默认时长框,信息步下一步禁用(导出策略说明块已移除)
    expect(find.textContaining('导出策略加载失败'), findsNothing);
    expect(find.widgetWithText(TextField, '60'), findsNothing);
    expect(t.widget<FilledButton>(find.byType(FilledButton)).onPressed, isNull);
    // 无重试按钮:重开向导重新加载策略后恢复可下一步
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    client.readPolicy = () async => HighlightExportPolicyResponse.fromJson(policyJson(def: 45));
    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();
    await toInfo(t);
    expect(t.widget<FilledButton>(find.byType(FilledButton)).onPressed, isNotNull);
    expect(t.takeException(), isNull);
  });
}
