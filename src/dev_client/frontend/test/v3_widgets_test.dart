import 'dart:convert';
import 'dart:typed_data';

import 'package:fengshen_dev_client/app_state.dart';
import 'package:fengshen_dev_client/engine_client.dart';
import 'package:fengshen_dev_client/models.dart';
import 'package:fengshen_dev_client/pages/config_page.dart';
import 'package:fengshen_dev_client/pages/run_page.dart';
import 'package:fengshen_dev_client/pages/tasks_page.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/widgets/task_wizard_dialog.dart';
import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'v3_fixtures.dart';

class _MemoryImage extends XFile {
  final Uint8List bytes;
  _MemoryImage(super.path, this.bytes);

  @override
  Future<int> length() => Future.value(bytes.length);

  @override
  Future<Uint8List> readAsBytes() => Future.value(bytes);
}

final testImage = _MemoryImage(
  r'W:\input\portrait.png',
  base64Decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII='),
);

class V3WidgetHarness {
  V3Config config;
  V3Job currentJob;
  Map<String, dynamic>? createdBody;
  Map<String, dynamic>? savedBody;
  late final EngineClient client;
  late final AppState state;

  V3WidgetHarness({V3Config? config, V3Job? job})
      : config = config ?? V3Config.initial(),
        currentJob = job ?? v3Job(config: config ?? V3Config.initial()) {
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
          final template = this.config.templates.firstWhere(
            (item) => item.id == createdBody!['template_id'] &&
                item.version == createdBody!['template_version'],
          );
          final input = PortraitVideoInput(
            image: v3ImageRef,
            templateId: template.id,
            templateVersion: template.version,
            resolution: createdBody!['resolution'] as String,
            durationSeconds: createdBody!['duration_seconds'] as int,
            ratio: createdBody!['ratio'] as String,
          );
          currentJob = v3Job(
            name: createdBody!['name'] as String,
            imagePath: createdBody!['image_path'] as String,
            status: createdBody!['run_now'] == true ? 'running' : 'queued',
            config: this.config,
            input: input,
            template: template,
          );
          return response({'task': currentJob.toJson()}, 201);
        case 'POST /api/tasks/job-1/run':
          currentJob = currentJob.copyWith(
            status: 'running', phase: 'video_generation', stage: 'fake 任务运行中',
          );
          return response({'task': currentJob.toJson()}, 202);
        case 'POST /api/tasks/job-1/cancel':
          currentJob = currentJob.copyWith(
            status: 'running',
            phase: 'video_generation',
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
  PortraitImagePicker? imagePicker,
}) async {
  await tester.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Builder(builder: (context) => Scaffold(
      body: Center(
        child: FilledButton(
          key: const Key('open_wizard'),
          onPressed: () => showDialog<V3Job>(
            context: context,
            builder: (_) => TaskWizardDialog(state: harness.state, imagePicker: imagePicker),
          ),
          child: const Text('打开向导'),
        ),
      ),
    )),
  ));
  await tester.tap(find.byKey(const Key('open_wizard')));
  await tester.pumpAndSettle();
}

Future<void> pickImage(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('wizard_add_image')));
  await tester.pumpAndSettle();
}

String selectableText(WidgetTester tester) => tester
    .widgetList<SelectableText>(find.byType(SelectableText))
    .map((widget) => widget.data ?? '')
    .join('\n');

void main() {
  testWidgets('ConfigPage edits the portrait fake matrix and preserves strict templates', (tester) async {
    setSurface(tester);
    final harness = V3WidgetHarness();
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(ConfigPage(state: harness.state)));

    await selectDropdown(tester, 'config_submit_mode', 'pending · Status 有界轮询');
    await selectDropdown(tester, 'config_image_error', 'failure · 正脸校验失败并短路');
    await selectDropdown(tester, 'config_refine_error', 'failure · 微调失败，不创建视频任务');
    await selectDropdown(tester, 'config_submit_error', 'unknown · 结果未知 / needs_review');
    await selectDropdown(tester, 'config_status_error', 'temporary · 上限内恢复');
    await selectDropdown(tester, 'config_final_error', 'failure · 异步失败');
    await selectDropdown(tester, 'config_cancel_mode', 'error · 取消错误并继续');
    await tester.enterText(find.byKey(const Key('config_pending_polls')), '5');
    await tester.enterText(find.byKey(const Key('config_duration_seconds')), '8');
    await tester.ensureVisible(find.byKey(const Key('save_v3_config')));
    await tester.tap(find.byKey(const Key('save_v3_config')));
    await tester.pumpAndSettle();

    expect(harness.savedBody, isNotNull);
    expect(harness.savedBody!.keys, {'contract_version', 'fake', 'templates', 'generation', 'render'});
    expect(harness.savedBody!['contract_version'], 2);
    final fake = harness.savedBody!['fake'] as Map<String, dynamic>;
    expect(fake['submit_mode'], 'pending');
    expect(fake['image_error'], 'failure');
    expect(fake['refine_error'], 'failure');
    expect(fake['pending_polls'], 5);
    expect(fake['submit_error'], 'unknown');
    expect(fake['status_error'], 'temporary');
    expect(fake['final_error'], 'failure');
    expect(fake['cancel_mode'], 'error');
    expect(fake.containsKey('artifact_kind'), isFalse);
    expect(harness.savedBody!['templates'], V3Config.initial().toJson()['templates']);
    expect((harness.savedBody!['generation'] as Map<String, dynamic>)['duration_seconds'], 8);
    expect(harness.savedBody!.containsKey('endpoint'), isFalse);
    expect(harness.savedBody!.containsKey('token'), isFalse);
    expect(find.text('V3 本地配置已严格校验并保存；旧任务仍使用原快照'), findsOneWidget);
  });

  testWidgets('wizard creates a single-image video job with the selected template', (tester) async {
    setSurface(tester);
    final initial = V3Config.initial();
    const second = TextTemplate(
      id: 'portrait-studio',
      version: 3,
      name: '演播室口播',
      visualRequirement: '简洁演播室背景，人物正面看向镜头',
      cameraRequirement: '缓慢推近，原始运镜保持不变',
      dialogueText: '欢迎收看本期内容。',
    );
    final config = initial.copyWith(templates: [...initial.templates, second]);
    final harness = V3WidgetHarness(config: config);
    addTearDown(harness.dispose);
    await openWizard(tester, harness, imagePicker: () async => testImage);
    await tester.enterText(find.byKey(const Key('wizard_task_name')), '单图正脸视频');
    await pickImage(tester);
    expect(find.byKey(const Key('wizard_image_preview')), findsOneWidget);
    await selectDropdown(tester, 'wizard_template', '演播室口播 · v3');
    expect(find.text('缓慢推近，原始运镜保持不变'), findsOneWidget);
    await selectDropdown(tester, 'wizard_resolution', '2K');
    await selectDropdown(tester, 'wizard_ratio', '16:9');
    await tester.enterText(find.byKey(const Key('wizard_duration_seconds')), '6');
    await tester.tap(find.byKey(const Key('wizard_next')));
    await tester.pumpAndSettle();
    expect(find.text('确认 fake 场景 · 2/2'), findsOneWidget);
    expect(find.text('演播室口播 · portrait-studio · v3'), findsOneWidget);
    await tester.tap(find.byKey(const Key('create_v3_job')));
    await tester.pumpAndSettle();

    expect(harness.createdBody, isNotNull);
    expect(harness.createdBody!['name'], '单图正脸视频');
    expect(harness.createdBody!['image_path'], testImage.path);
    expect(harness.createdBody!['template_id'], 'portrait-studio');
    expect(harness.createdBody!['template_version'], 3);
    expect(harness.createdBody!['resolution'], '2K');
    expect(harness.createdBody!['ratio'], '16:9');
    expect(harness.createdBody!['duration_seconds'], 6);
    expect(harness.createdBody!['run_now'], isTrue);
    expect(harness.createdBody!.containsKey('prompt'), isFalse);
    expect(harness.createdBody!.containsKey('materials'), isFalse);
    expect(harness.createdBody!.containsKey('execution_snapshot'), isFalse);
    expect(harness.state.selectedJob!.status, 'running');
    expect(harness.state.selectedJob!.template.cameraRequirement, second.cameraRequirement);
    expect(harness.state.selectedJob!.offlineFake, isTrue);
    expect(find.byType(TaskWizardDialog), findsNothing);
  });

  testWidgets('wizard requires a local image before confirmation', (tester) async {
    setSurface(tester);
    final harness = V3WidgetHarness();
    addTearDown(harness.dispose);
    await openWizard(tester, harness, imagePicker: () async => testImage);
    await tester.tap(find.byKey(const Key('wizard_next')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('wizard_image_error')), findsOneWidget);
    expect(find.text('请选择一张 PNG/JPEG 正脸截图'), findsOneWidget);
    expect(harness.createdBody, isNull);
  });

  testWidgets('wizard can save a pending queued job without running it', (tester) async {
    setSurface(tester);
    final config = V3Config.initial().copyWith(
      fake: V3Config.initial().fake.copyWith(submitMode: 'pending', refineError: 'failure'),
    );
    final harness = V3WidgetHarness(config: config);
    addTearDown(harness.dispose);
    await openWizard(tester, harness, imagePicker: () async => testImage);
    await pickImage(tester);
    await tester.tap(find.byKey(const Key('wizard_next')));
    await tester.pumpAndSettle();
    expect(find.text('pending'), findsOneWidget);
    expect(find.text('failure'), findsOneWidget);
    await tester.tap(find.byKey(const Key('wizard_run_now')));
    await tester.tap(find.byKey(const Key('create_v3_job')));
    await tester.pumpAndSettle();

    expect(harness.createdBody!['run_now'], isFalse);
    expect(harness.state.selectedJob!.status, 'queued');
    expect(harness.state.selectedJob!.config.fake.submitMode, 'pending');
    expect(harness.state.selectedJob!.config.fake.refineError, 'failure');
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

  testWidgets('RunPage presents refinement, original camera, cancellation and video delivery', (tester) async {
    setSurface(tester);
    final delivered = v3Job(
      status: 'succeeded',
      stage: '离线 fake 本地交付完成；不计真实链验收',
      refinement: v3Refinement,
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
    expect(find.text('offline_fake=true · 仅演示本地状态机，不计真实 Provider 链验收'), findsOneWidget);
    final scrollable = find.descendant(
      of: find.byKey(const Key('run-page-scroll')),
      matching: find.byType(Scrollable),
    ).first;
    await tester.scrollUntilVisible(
      find.text('未伪造取消成功；任务会继续有界轮询并可能成功交付。'), 250,
      scrollable: scrollable,
    );
    expect(find.text('unsupported · fake 不支持取消，任务继续'), findsOneWidget);
    await tester.scrollUntilVisible(
      find.byKey(const Key('artifact_artifact-1')), 250,
      scrollable: scrollable,
    );
    await tester.pumpAndSettle();

    expect(find.text('video Artifact 与本地交付 (1)'), findsOneWidget);
    expect(find.text('video · schema v1'), findsOneWidget);
    final text = selectableText(tester);
    expect(text, contains(v3Refinement.finalPrompt.text));
    expect(text, contains(delivered.template.cameraRequirement));
    expect(text, contains(v3Artifact.sourcePath));
    expect(text, contains(v3Artifact.deliveryPath));
    expect(text, contains(v3Artifact.deliverySHA256));
    expect(text, contains(v3Artifact.sha256));
  });
}
