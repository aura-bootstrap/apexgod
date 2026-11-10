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

Map<String, dynamic> policyJson({int min = 20, int max = 120, int def = 60, int version = 1}) {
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
      case '/api/model-center/capabilities':
        return jsonResponse({'center_inference_available': false, 'custom_url_model_configurable': false});
      case '/api/highlight-config':
        return jsonResponse({'config': {'version': 1, 'model_execution': 'local'}});
      case '/api/tasks':
        if (r.method == 'GET') return jsonResponse({'tasks': [], 'total': 0});
        if (conflict) {
          return jsonResponse({
            'error': {'code': 'highlight_export_policy_changed', 'message': '策略已更新'}, ...policy,
          }, 409);
        }
        return jsonResponse({'task': {'id': 7, 'status': 'created'}});
      case '/api/config/history': return jsonResponse([]);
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
      'export': {'duration_sec': 75, ...p},
    };
    TaskInfo task(Map<String, dynamic> params) => TaskInfo.fromJson({
      'task_mode': 'highlight', 'params_json': jsonEncode(params),
    });
    final result = task({'highlight_center_execution': snapshot}).highlightExecution!;
    expect(result.isAmbiguous, isFalse);
    expect(result.modelExecution, 'center');
    expect(result.frozenExport?.durationSec, 75);
    expect(result.executionLabel, contains('75 秒/条'));
    expect(result.executionLabel, contains('策略 v1'));
    expect(task({'highlight_center_execution': snapshot, 'highlight_execution': {}})
        .highlightExecution!.isAmbiguous, isTrue);
    snapshot['export'] = {'duration_sec': 75.5, ...p};
    expect(task({'highlight_center_execution': snapshot}).highlightExecution!.isAmbiguous, isTrue);
  });
  test('policy DTO rejects noninteger fields, invalid refs and mismatched hashes', () {
    expect(HighlightExportPolicyResponse.fromJson(policyJson()).policy.defaultSeconds, 60);
    expect(HighlightExportPolicyResponse.fromJson(policyJson(min: 1, max: 600, def: 600)).policy.maxSeconds, 600);
    for (final invalid in [policyJson(min: 0), policyJson(max: 601), policyJson(min: 61), policyJson(max: 59)]) {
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
        'POST /api/tasks', 'GET /api/tasks', 'GET /api/config/history',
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
      ('highlight', 'center', 0, ref), ('highlight', 'center', 601, ref),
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
        exportDurationSec: 75, exportPolicyRef: p.policyRef);
    expect(jsonDecode(f.creates.last.body), containsPair('model_execution', 'center'));
    expect(jsonDecode(f.creates.last.body), containsPair('export_duration_sec', 75));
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
    f.policy = policyJson(min: 30, max: 90, def: 45, version: 2);
    await expectLater(f.client.createTask(taskMode: 'highlight', modelExecution: 'center', srcDir: 's',
        exportDurationSec: 75, exportPolicyRef: p.policyRef),
        throwsA(isA<HighlightExportPolicyChangedException>()
          .having((e) => e.code, 'code', 'highlight_export_policy_changed')
          .having((e) => e.currentPolicy?.policy.maxSeconds, 'new range', 90)));
    expect(f.creates, hasLength(4));
  });

  test('state explicit center bypasses old inventory gate; copy validates current policy without mutation', () async {
    final f = Fixture();
    addTearDown(() async { f.state.dispose(); await f.client.dispose(); });
    final p = HighlightExportPolicyResponse.fromJson(f.policy);
    await f.state.createTask(taskMode: 'highlight', modelExecution: 'center', srcDir: 's',
        exportDurationSec: 75, exportPolicyRef: p.policyRef);
    expect(f.creates, hasLength(1));
    expect(f.requests.any((r) => r.url.path == '/api/highlight-config'), isFalse);
    expect(f.state.selectedTaskId, 7);
    f.policy = policyJson(min: 80, max: 120, def: 90, version: 2);
    await expectLater(f.state.createTask(taskMode: 'highlight', modelExecution: 'center', name: '复制新建', srcDir: 's',
        exportDurationSec: 75, exportPolicyRef: p.policyRef), throwsA(isA<HighlightExportPolicyChangedException>()));
    expect(f.creates, hasLength(1));
    expect(f.state.selectedTaskId, 7);
    final fresh = HighlightExportPolicyResponse.fromJson(f.policy);
    await expectLater(f.state.createTask(taskMode: 'highlight', modelExecution: 'center', srcDir: 's',
        exportDurationSec: 75, exportPolicyRef: fresh.policyRef), throwsA(isA<ApiException>()));
    expect(f.creates, hasLength(1));
  });

  testWidgets('wizard defaults one, preserves invalid refreshed input, retains all fields on conflict and requires click', (t) async {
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
            HighlightExportPolicyResponse.fromJson(policyJson(min: 80, max: 120, def: 90, version: 2)));
      }
    });
    await toInfo(t);
    expect(find.widgetWithText(TextField, '1'), findsOneWidget);
    expect(find.widgetWithText(TextField, '60'), findsOneWidget);
    expect(find.textContaining('最小 20 秒'), findsOneWidget);
    for (final invalid in ['0', '-1', '75.5', 'abc', '', '121']) {
      await t.enterText(find.widgetWithText(TextField, '本次每条成片时长（秒）'), invalid);
      await t.pump();
      expect(t.widget<TextField>(find.widgetWithText(TextField, '本次每条成片时长（秒）'))
          .controller!.text, invalid);
      expect(t.widget<FilledButton>(find.widgetWithText(FilledButton, '下一步')).onPressed, isNull);
    }
    await t.enterText(find.widgetWithText(TextField, '项目名字'), '保留名字');
    await t.enterText(find.widgetWithText(TextField, '本次每条成片时长（秒）'), '75');
    client.readPolicy = () async => HighlightExportPolicyResponse.fromJson(policyJson(max: 70, def: 50, version: 2));
    await t.ensureVisible(find.text('刷新策略'));
    await t.tap(find.text('刷新策略'));
    await t.pumpAndSettle();
    expect(find.widgetWithText(TextField, '75'), findsOneWidget);
    expect(find.textContaining('请输入 20..70 范围内的整数秒'), findsOneWidget);
    client.readPolicy = () async => HighlightExportPolicyResponse.fromJson(policyJson());
    await t.tap(find.text('刷新策略'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('75 秒'), findsWidgets);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(submitted, hasLength(1));
    expect(find.textContaining('策略已更新'), findsOneWidget);
    expect(find.widgetWithText(TextField, '75'), findsOneWidget);
    expect(find.widgetWithText(TextField, '保留名字'), findsOneWidget);
    expect(find.textContaining('请输入 80..120'), findsOneWidget);
    await t.enterText(find.widgetWithText(TextField, '本次每条成片时长（秒）'), '95');
    await t.pump();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(submitted, hasLength(1));
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(submitted, hasLength(2));
    expect(submitted.last.modelExecution, 'center');
    expect(submitted.last.exportDurationSec, 95);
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
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(f.creates, hasLength(2));
    expect(f.state.selectedTaskId, 7);
    expect(find.byType(AlertDialog), findsNothing);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('task details show frozen center duration and policy in existing summary', (t) async {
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
        'export': {'duration_sec': 75, ...policyJson()},
      }}),
    })];
    f.state.selectedTaskId = 17;
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(),
        home: Scaffold(body: RunPage(state: f.state))));
    await t.pumpAndSettle();
    final label = t.widget<Text>(find.byKey(const Key('run-highlight-execution'))).data!;
    expect(label, contains('本机模型中心'));
    expect(label, contains('75 秒/条'));
    expect(label, contains('策略 v1'));
    expect(label, isNot(contains('无法判定')));
  });

  testWidgets('narrow wizard scrolls policy and confirmation without overflow', (t) async {
    t.view.physicalSize = const Size(430, 780);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    final client = WizardClient();
    final state = AppState(client)..ffmpegReady = true;
    addTearDown(() async { state.dispose(); await client.dispose(); });
    await openWizard(t, state);
    await t.pumpAndSettle();
    await toInfo(t);
    await t.ensureVisible(find.widgetWithText(TextField, '本次每条成片时长（秒）'));
    expect(t.takeException(), isNull);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('冻结时长'), findsOneWidget);
    expect(t.takeException(), isNull);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
  });

  testWidgets('policy failure has no fallback, retries, and cancelled late policy cannot affect reopened wizard', (t) async {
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
    pending.complete(HighlightExportPolicyResponse.fromJson(policyJson()));
    await t.pumpAndSettle();
    await toInfo(t);
    expect(find.textContaining('导出策略加载失败'), findsOneWidget);
    expect(find.widgetWithText(TextField, '60'), findsNothing);
    client.readPolicy = () async => HighlightExportPolicyResponse.fromJson(policyJson(def: 45));
    await t.ensureVisible(find.text('重试加载策略'));
    await t.tap(find.text('重试加载策略'));
    await t.pumpAndSettle();
    expect(find.widgetWithText(TextField, '45'), findsOneWidget);
    expect(t.takeException(), isNull);
  });
}
