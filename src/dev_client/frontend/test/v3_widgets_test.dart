import 'dart:convert';

import 'package:fengshen_dev_client/app_state.dart';
import 'package:fengshen_dev_client/engine_client.dart';
import 'package:fengshen_dev_client/models.dart';
import 'package:fengshen_dev_client/pages/config_page.dart';
import 'package:fengshen_dev_client/pages/run_page.dart';
import 'package:fengshen_dev_client/pages/tasks_page.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/widgets/task_wizard_dialog.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'v3_fixtures.dart';

class V3WidgetHarness {
  V3Config config;
  V3Job currentJob;
  Map<String, dynamic>? createdBody;
  Map<String, dynamic>? savedBody;
  late final EngineClient client;
  late final AppState state;

  V3WidgetHarness({V3Config? config, V3Job? job})
      : config = config ?? V3Config.initial(),
        currentJob = job ?? v3Job() {
    final mock = MockClient((request) async {
      http.Response response(Object value, [int status = 200]) => http.Response.bytes(
        utf8.encode(jsonEncode(value)),
        status,
        headers: {'content-type': 'application/json; charset=utf-8'},
      );
      switch ('${request.method} ${request.url.path}') {
        case 'PUT /api/config':
          savedBody = jsonDecode(request.body) as Map<String, dynamic>;
          this.config = V3Config.fromJson(savedBody!);
          return response({'config': this.config.toJson()});
        case 'GET /api/tasks':
          return response({'tasks': [currentJob.toJson()]});
        case 'POST /api/tasks':
          createdBody = jsonDecode(request.body) as Map<String, dynamic>;
          final materials = (createdBody!['materials'] as List)
              .map((value) => LocalMaterial.fromJson(Map<String, dynamic>.from(value as Map)))
              .toList();
          currentJob = v3Job(
            name: createdBody!['name'] as String,
            status: createdBody!['run_now'] == true ? 'running' : 'queued',
            config: this.config,
            materials: materials,
          );
          return response({'task': currentJob.toJson()}, 201);
        case 'POST /api/tasks/job-1/run':
          currentJob = currentJob.copyWith(status: 'running', stage: 'fake 任务运行中');
          return response({'task': currentJob.toJson()}, 202);
        case 'POST /api/tasks/job-1/cancel':
          currentJob = currentJob.copyWith(
            status: 'running',
            stage: '取消错误已记录；任务继续有界轮询',
            cancelRequested: true,
            cancelOutcome: 'error',
            cancelError: const V3Error('provider_failure', 'injected cancel failure'),
          );
          return response({'task': currentJob.toJson()}, 202);
        case 'GET /events':
          return http.Response('', 200);
        default:
          return response({'error': 'unexpected ${request.method} ${request.url.path}'}, 404);
      }
    });
    client = EngineClient(
      httpClient: mock,
      baseUrl: 'http://127.0.0.1:45678',
      token: 'widget-local-token',
    );
    state = AppState(client, enablePolling: false);
    state.config = this.config;
    state.jobs = [currentJob];
    state.selectedJobId = currentJob.id;
  }

  Future<void> dispose() async {
    state.dispose();
    await client.dispose();
  }
}

void setSurface(WidgetTester tester) {
  tester.view.devicePixelRatio = 1;
  tester.view.physicalSize = const Size(1440, 1200);
  addTearDown(tester.view.resetDevicePixelRatio);
  addTearDown(tester.view.resetPhysicalSize);
}

Widget testApp(Widget child) => MaterialApp(
  theme: buildAppTheme(),
  home: Scaffold(body: child),
);

Future<void> selectDropdown(WidgetTester tester, String key, String option) async {
  await tester.ensureVisible(find.byKey(Key(key)));
  await tester.tap(find.byKey(Key(key)));
  await tester.pumpAndSettle();
  await tester.tap(find.text(option).last);
  await tester.pumpAndSettle();
}

Future<void> openWizard(
  WidgetTester tester,
  V3WidgetHarness harness, {
  List<LocalMaterial>? initialMaterials,
}) async {
  await tester.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Builder(builder: (context) => Scaffold(
      body: Center(
        child: FilledButton(
          key: const Key('open_wizard'),
          onPressed: () => showDialog<V3Job>(
            context: context,
            builder: (_) => TaskWizardDialog(
              state: harness.state,
              initialMaterials: initialMaterials,
            ),
          ),
          child: const Text('打开向导'),
        ),
      ),
    )),
  ));
  await tester.tap(find.byKey(const Key('open_wizard')));
  await tester.pumpAndSettle();
}

String selectableText(WidgetTester tester) => tester
    .widgetList<SelectableText>(find.byType(SelectableText))
    .map((widget) => widget.data ?? '')
    .join('\n');

void main() {
  testWidgets('ConfigPage edits the complete fake matrix and saves strict V3 JSON', (tester) async {
    setSurface(tester);
    final harness = V3WidgetHarness();
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(ConfigPage(state: harness.state)));

    await selectDropdown(tester, 'config_submit_mode', 'pending · Status 有界轮询');
    await selectDropdown(tester, 'config_artifact_kind', 'slice_plan · 白名单校验后受控渲染');
    await selectDropdown(tester, 'config_submit_error', 'unknown · 结果未知 / needs_review');
    await selectDropdown(tester, 'config_status_error', 'temporary · 上限内恢复');
    await selectDropdown(tester, 'config_final_error', 'failure · 异步失败');
    await selectDropdown(tester, 'config_cancel_mode', 'error · 取消错误并继续');
    await tester.enterText(find.byKey(const Key('config_pending_polls')), '5');
    await tester.ensureVisible(find.byKey(const Key('save_v3_config')));
    await tester.tap(find.byKey(const Key('save_v3_config')));
    await tester.pumpAndSettle();

    expect(harness.savedBody, isNotNull);
    expect(harness.savedBody!.keys, {'contract_version', 'fake', 'generation', 'render'});
    final fake = harness.savedBody!['fake'] as Map<String, dynamic>;
    expect(fake['submit_mode'], 'pending');
    expect(fake['artifact_kind'], 'slice_plan');
    expect(fake['pending_polls'], 5);
    expect(fake['submit_error'], 'unknown');
    expect(fake['status_error'], 'temporary');
    expect(fake['final_error'], 'failure');
    expect(fake['cancel_mode'], 'error');
    expect(harness.savedBody!.containsKey('endpoint'), isFalse);
    expect(harness.savedBody!.containsKey('token'), isFalse);
    expect(find.text('V3 本地配置已严格校验并保存；旧任务仍使用原快照'), findsOneWidget);
  });

  testWidgets('wizard creates an immediate video job without materials', (tester) async {
    setSurface(tester);
    final harness = V3WidgetHarness();
    addTearDown(harness.dispose);
    await openWizard(tester, harness);
    await tester.enterText(find.byKey(const Key('wizard_task_name')), 'video 直接交付');
    await tester.enterText(find.byKey(const Key('wizard_prompt')), 'local fake video prompt');
    await tester.tap(find.byKey(const Key('wizard_next')));
    await tester.pumpAndSettle();
    expect(find.text('确认 fake 场景 · 2/2'), findsOneWidget);
    expect(find.text('video 可直接交付 fake 字节，不选择材料也能验证完整 Artifact 链路。'), findsNothing);
    await tester.tap(find.byKey(const Key('create_v3_job')));
    await tester.pumpAndSettle();

    expect(harness.createdBody, isNotNull);
    expect(harness.createdBody!['name'], 'video 直接交付');
    expect(harness.createdBody!['prompt'], 'local fake video prompt');
    expect(harness.createdBody!['run_now'], isTrue);
    expect(harness.createdBody!['materials'], isEmpty);
    expect(harness.state.selectedJob!.status, 'running');
    expect(harness.state.selectedJob!.config.fake.artifactKind, 'video');
    expect(find.byType(TaskWizardDialog), findsNothing);
  });

  testWidgets('wizard creates a pending slice_plan job with local material declarations', (tester) async {
    setSurface(tester);
    final config = V3Config.initial().copyWith(
      fake: V3Config.initial().fake.copyWith(submitMode: 'pending', artifactKind: 'slice_plan'),
    );
    final harness = V3WidgetHarness(config: config);
    addTearDown(harness.dispose);
    await openWizard(tester, harness, initialMaterials: const [v3Material]);
    expect(find.text('source.mp4'), findsOneWidget);
    await tester.tap(find.byKey(const Key('wizard_next')));
    await tester.pumpAndSettle();
    expect(find.text('pending'), findsOneWidget);
    await tester.tap(find.byKey(const Key('create_v3_job')));
    await tester.pumpAndSettle();

    final materials = harness.createdBody!['materials'] as List;
    expect(materials.single['id'], 'source');
    expect(materials.single['path'], v3Material.path);
    expect(harness.state.selectedJob!.config.fake.submitMode, 'pending');
    expect(harness.state.selectedJob!.config.fake.artifactKind, 'slice_plan');
  });

  testWidgets('wizard rejects a slice_plan without local materials', (tester) async {
    setSurface(tester);
    final config = V3Config.initial().copyWith(
      fake: V3Config.initial().fake.copyWith(artifactKind: 'slice_plan'),
    );
    final harness = V3WidgetHarness(config: config);
    addTearDown(harness.dispose);
    await openWizard(tester, harness);
    await tester.tap(find.byKey(const Key('wizard_next')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('wizard_error')), findsOneWidget);
    expect(find.textContaining('slice_plan 至少需要一个本地材料'), findsOneWidget);
    expect(harness.createdBody, isNull);
  });

  testWidgets('TasksPage shows running state and records cancellation failure separately', (tester) async {
    setSurface(tester);
    final running = v3Job(status: 'running', stage: 'pending 轮询中', submitAttempts: 1, pollAttempts: 2);
    final harness = V3WidgetHarness(job: running);
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(AnimatedBuilder(
      animation: harness.state,
      builder: (_, __) => TasksPage(state: harness.state),
    )));
    expect(find.text('running · 运行中'), findsOneWidget);
    expect(find.text('Submit 1 · Poll 2'), findsOneWidget);
    await tester.tap(find.byKey(const Key('cancel_job-1')));
    await tester.pumpAndSettle();

    expect(harness.state.selectedJob!.status, 'running');
    expect(harness.state.selectedJob!.cancelOutcome, 'error');
    expect(harness.state.selectedJob!.cancelError!.message, 'injected cancel failure');
    expect(find.text('error · 取消请求失败，任务继续'), findsOneWidget);
    expect(selectableText(tester), contains('取消错误（独立结果）'));
    expect(selectableText(tester), contains('injected cancel failure'));
  });

  testWidgets('RunPage presents cancellation outcome, Artifact hashes and local delivery', (tester) async {
    setSurface(tester);
    final delivered = v3Job(
      status: 'succeeded',
      stage: '本地交付完成',
      artifacts: const [v3Artifact],
      submitAttempts: 1,
      pollAttempts: 3,
      cancelRequested: true,
      cancelOutcome: 'unsupported',
    );
    final harness = V3WidgetHarness(job: delivered);
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    expect(find.text('succeeded · 已交付'), findsOneWidget);
    await tester.ensureVisible(find.text('未伪造取消成功；任务会继续有界轮询并可能成功交付。'));
    expect(find.text('unsupported · fake 不支持取消，任务继续'), findsOneWidget);
    await tester.ensureVisible(find.byKey(const Key('artifact_artifact-1')));
    await tester.pumpAndSettle();

    expect(find.text('Artifact 与本地交付 (1)'), findsOneWidget);
    expect(find.text('video · schema v1'), findsOneWidget);
    final text = selectableText(tester);
    expect(text, contains(v3Artifact.sourcePath));
    expect(text, contains(v3Artifact.deliveryPath));
    expect(text, contains(v3Artifact.deliverySHA256));
    expect(text, contains(v3Artifact.sha256));
  });
}
