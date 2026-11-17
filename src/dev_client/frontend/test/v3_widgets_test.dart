import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:fengshen_dev_client/modes/ai/app_shell.dart';
import 'package:fengshen_dev_client/modes/ai/app_state.dart';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/pages/generation_page.dart';
import 'package:fengshen_dev_client/modes/ai/pages/run_page.dart';
import 'package:fengshen_dev_client/modes/ai/pages/templates_page.dart';
import 'package:fengshen_dev_client/modes/ai/pages/versions_page.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/work_mode.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/styled_dropdown.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/task_wizard_dialog.dart';
import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

class _MemoryImage extends XFile {
  final Uint8List bytes;
  _MemoryImage(super.path, this.bytes);

  @override
  Future<int> length() => Future.value(bytes.length);

  @override
  Future<Uint8List> readAsBytes() => Future.value(bytes);
}

final testImageBytes = base64Decode(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
);

final testImage = _MemoryImage(r'W:\input\portrait.png', testImageBytes);

final initialDetail = TemplateDetail(
  template: const TextTemplateDetailInfo(
    id: 'portrait-default',
    version: 1,
    name: '默认正脸模板',
    visualRequirement: '明亮室内，人物保持正脸',
    cameraRequirement: '固定机位，中近景',
    dialogueText: '欢迎收看本期内容。',
  ),
  generation: const GenerationConfig(
    resolution: '768P',
    credits: 1,
    durationSeconds: 4,
    ratio: '9:16',
    outputResolution: 'original',
    autoDownload: true,
  ),
  savedAt: DateTime.utc(2026, 1, 2, 3, 4, 5),
);

Map<String, dynamic> summaryJson(TemplateDetail detail) => {
      'id': detail.template.id,
      'version': detail.template.version,
      'name': detail.template.name,
      'saved_at': detail.savedAt?.toIso8601String(),
    };

Map<String, dynamic> detailJson(TemplateDetail detail) => {
      'template': {
        ...summaryJson(detail),
        'visual_requirement': detail.template.visualRequirement,
        'camera_requirement': detail.template.cameraRequirement,
        'dialogue_text': detail.template.dialogueText,
      },
      'generation': detail.generation.toJson(),
      'saved_at': detail.savedAt?.toIso8601String(),
    };

TemplateDetail detailWith({
  String id = 'portrait-default',
  int version = 1,
  String name = '默认正脸模板',
  GenerationConfig generation = const GenerationConfig(),
}) =>
    TemplateDetail(
      template: TextTemplateDetailInfo(
        id: id,
        version: version,
        name: name,
        visualRequirement: initialDetail.template.visualRequirement,
        cameraRequirement: initialDetail.template.cameraRequirement,
        dialogueText: initialDetail.template.dialogueText,
      ),
      generation: generation,
      savedAt: initialDetail.savedAt,
    );

http.Response jsonResponse(Object value, [int status = 200]) => http.Response.bytes(
      utf8.encode(jsonEncode(value)),
      status,
      headers: {'content-type': 'application/json; charset=utf-8'},
    );

class WidgetHarness {
  final List<TemplateDetail> currentDetails;
  final List<TemplateDetail> archivedDetails;
  Map<String, dynamic> generationPolicy;
  Map<String, dynamic>? createdBody;
  Map<String, dynamic>? generationBody;
  Map<String, dynamic>? generationPolicyPut;
  int detailFetches = 0;
  late final EngineClient client;
  late final AppState state;

  WidgetHarness({
    List<TemplateDetail>? details,
    List<TemplateDetail> archived = const [],
    this.generationPolicy = const {},
  })  : currentDetails = details ?? [initialDetail],
        archivedDetails = archived {
    final mock = MockClient((request) async {
      final path = request.url.path;
      final allDetails = [...currentDetails, ...archivedDetails];
      if (request.method == 'GET' && path == '/api/generation-config') {
        return jsonResponse({'config': generationPolicy, 'version': 1});
      }
      if (request.method == 'PUT' && path == '/api/generation-config') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        generationPolicyPut = body;
        final config = Map<String, dynamic>.from(body['config'] as Map);
        config['version'] =
            (config['version'] is num ? (config['version'] as num).toInt() : 0) + 1;
        generationPolicy = config;
        return jsonResponse({'config': config, 'api_key_set': true});
      }
      if (request.method == 'GET' && path == '/api/generation/status') {
        return jsonResponse({'connected': true, 'face_detection_available': true});
      }
      if (request.method == 'GET' && path == '/api/templates') {
        return jsonResponse({
          'templates': currentDetails.map(summaryJson).toList(),
          'total': currentDetails.length,
          'page': 1,
          'page_size': 20,
        });
      }
      if (request.method == 'GET' && path.startsWith('/api/templates/')) {
        final parts = path.split('/');
        final id = Uri.decodeComponent(parts[3]);
        if (parts.length == 5 && parts[4] == 'history') {
          final history = allDetails.where((item) => item.template.id == id).toList()
            ..sort((a, b) => b.template.version.compareTo(a.template.version));
          return jsonResponse({'history': history.map(summaryJson).toList()});
        }
        if (parts.length == 5 && parts[4] == 'diff') {
          final from = int.parse(request.url.queryParameters['from']!);
          final to = int.parse(request.url.queryParameters['to']!);
          return jsonResponse({
            'from': detailJson(allDetails.firstWhere(
              (item) => item.template.id == id && item.template.version == from,
            )),
            'to': detailJson(allDetails.firstWhere(
              (item) => item.template.id == id && item.template.version == to,
            )),
          });
        }
        if (parts.length == 5) {
          final version = int.parse(parts[4]);
          detailFetches++;
          final detail = allDetails.firstWhere(
            (item) => item.template.id == id && item.template.version == version,
          );
          return jsonResponse(detailJson(detail));
        }
      }
      if (request.method == 'POST' && path == '/api/templates') {
        createdBody = jsonDecode(request.body) as Map<String, dynamic>;
        final detail = TemplateDetail(
          template: TextTemplateDetailInfo(
            id: createdBody!['id'] as String,
            version: 1,
            name: createdBody!['name'] as String,
            visualRequirement: createdBody!['visual_requirement'] as String,
            cameraRequirement: createdBody!['camera_requirement'] as String,
            dialogueText: createdBody!['dialogue_text'] as String,
          ),
          generation: GenerationConfig.fromJson(
            createdBody!['generation'] as Map<String, dynamic>,
          ),
          savedAt: initialDetail.savedAt,
        );
        currentDetails.add(detail);
        return jsonResponse(detailJson(detail), 201);
      }
      if (request.method == 'PUT' && path.endsWith('/generation')) {
        generationBody = jsonDecode(request.body) as Map<String, dynamic>;
        final id = Uri.decodeComponent(path.split('/')[3]);
        final previous = currentDetails.firstWhere((item) => item.template.id == id);
        final saved = detailWith(
          id: id,
          version: previous.template.version + 1,
          name: previous.template.name,
          generation: GenerationConfig.fromJson(generationBody!),
        );
        currentDetails
          ..removeWhere((item) => item.template.id == id)
          ..add(saved);
        return jsonResponse(detailJson(saved));
      }
      return jsonResponse({'error': 'unexpected ${request.method} $path'}, 404);
    });
    client = EngineClient(
      httpClient: mock,
      eventsHttpClient: MockClient((_) async => http.Response('', 200)),
      baseUrl: 'http://127.0.0.1:45678',
      token: 'widget-local-token',
    );
    state = AppState(client, enablePolling: false);
    state.templates = currentDetails
        .map((detail) => TemplateSummary(
              id: detail.template.id,
              version: detail.template.version,
              name: detail.template.name,
              savedAt: detail.savedAt,
            ))
        .toList();
    state.templateTotal = state.templates.length;
    if (state.templates.isNotEmpty) {
      state.selectedTemplateId = state.templates.first.id;
    }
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

Future<List<PortraitVideoDraft?>> openWizard(
  WidgetTester tester,
  WidgetHarness harness, {
  required PortraitImagePicker imagePicker,
}) async {
  final box = <PortraitVideoDraft?>[];
  await tester.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Builder(
      builder: (context) => Scaffold(
        body: Center(
          child: FilledButton(
            key: const Key('open-wizard'),
            onPressed: () async => box.add(await showTaskWizard(
                context, harness.state,
                imagePicker: imagePicker)),
            child: const Text('打开向导'),
          ),
        ),
      ),
    ),
  ));
  await tester.tap(find.byKey(const Key('open-wizard')));
  await tester.pumpAndSettle();
  return box;
}

Future<void> pickImage(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('portrait-image-picker')));
  await tester.pumpAndSettle();
}

Future<void> enterOutput(WidgetTester tester) async {
  final output = find.byKey(const Key('output-dir'));
  await tester.scrollUntilVisible(output, 250,
      scrollable: find
          .descendant(
              of: find.byKey(const Key('task-wizard-scroll')),
              matching: find.byType(Scrollable))
          .first);
  await tester.enterText(output, r'W:\videos');
}

Future<void> selectStyledDropdown(WidgetTester tester, String key, String option) async {
  await tester.ensureVisible(find.byKey(Key(key)));
  await tester.tap(find.byKey(Key(key)));
  await tester.pumpAndSettle();
  await tester.tap(find.text(option).last);
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('sidebar separates workspace pages from user configuration without activation UI', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    harness.state.engineConnected = true;
    harness.state.generationStatusChecked = true;
    harness.state.generationConnected = true;
    harness.state.faceDetectionAvailable = true;
    harness.state.toolsStatusChecked = true;
    harness.state.ffmpegPhase = 'ready';
    harness.state.ffmpegReady = true;
    harness.state.ffmpegOpenCLChecked = true;
    harness.state.ffmpegOpenCL = true;
    harness.state.ffmpegCpuUsage = 7;
    harness.state.ffmpegGpuUsage = 23;
    harness.state.ffmpegMemUsage = 41;
    harness.state.running = true;
    harness.state.stage = '上传图片';
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: AppShell(
        state: harness.state,
        currentNav: 'tasks',
        onNav: (_) {},
        workMode: WorkMode.ai,
        onSwitchWorkMode: (_) async => null,
        child: const Placeholder(),
      ),
    ));

    expect(navWorkspace.map((item) => item.id), ['tasks', 'run']);
    expect(navUserConfig.map((item) => item.id),
        ['templates', 'generation', 'highlight', 'versions']);
    expect(tester.getSize(find.byKey(const Key('app-sidebar'))).width, 236);
    expect(find.byKey(const Key('sidebar-brand-logo')), findsOneWidget);
    expect(find.text('挂载生成器'), findsOneWidget);
    expect(find.text('峰神引擎-挂载生成器'), findsOneWidget);
    expect(find.text('开发版 v$kAppVersion'), findsNWidgets(2));
    expect(find.byKey(const Key('nav-group-workspace')), findsOneWidget);
    expect(find.byKey(const Key('nav-group-user-config')), findsOneWidget);
    final brandY = tester.getTopLeft(find.byKey(const Key('sidebar-brand-logo'))).dy;
    final workspaceY = tester.getTopLeft(find.text('工作区')).dy;
    final runY = tester.getTopLeft(find.text('运行')).dy;
    final userConfigY = tester.getTopLeft(find.text('用户配置')).dy;
    final templatesY = tester.getTopLeft(find.text('模板管理')).dy;
    expect(brandY, lessThan(workspaceY));
    expect(workspaceY, lessThan(runY));
    expect(runY, lessThan(userConfigY));
    expect(userConfigY, lessThan(templatesY));
    expect(find.text('无需激活 · 在线生成保留活动配额、限流与审计'), findsNothing);
    expect(find.text('未激活'), findsNothing);
    expect(find.text('立即激活 ›'), findsNothing);
    expect(find.text('商业授权'), findsNothing);
    expect(find.text('引擎连接状态'), findsNothing);
    expect(find.text('FFmpeg 已连接'), findsNothing);
    expect(find.text('OpenCL 可用'), findsNothing);
    expect(find.text('OpenCV 已连接'), findsNothing);
    expect(find.text('CPU 7%'), findsOneWidget);
    expect(find.text('GPU 23%'), findsOneWidget);
    expect(find.text('MEM 41%'), findsOneWidget);
    expect(
      tester.getTopLeft(find.ancestor(
        of: find.text('CPU 7%'),
        matching: find.byType(Row),
      ).first).dx,
      8,
    );
    expect(find.text('运行中 · 上传图片'), findsOneWidget);
    final workMode = find.byKey(const Key('work-mode-capsule'));
    expect(workMode, findsOneWidget);
    expect(
      find.descendant(of: workMode, matching: find.text('生成模式')),
      findsOneWidget,
    );
    expect(find.descendant(of: workMode, matching: find.byIcon(Icons.repeat)), findsOneWidget);
    expect(find.text('v$kAppVersion'), findsNothing);
  });

  testWidgets('RunPage hides logs until a task is selected', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    await tester.pumpAndSettle();

    expect(find.text('运行'), findsOneWidget);
    expect(find.text('运行与交付'), findsNothing);
    expect(find.byKey(const Key('run-empty-selection')), findsOneWidget);
    expect(find.byKey(const Key('run-log-console')), findsNothing);
  });


  testWidgets('RunPage hides logs before a draft runs and shows them after run request', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    TaskInfo task(bool runRequested) => TaskInfo(
          sequence: 1,
          id: 'job-draft',
          name: '草稿任务',
          status: runRequested ? 'running' : 'queued',
          remoteStatus: runRequested ? 'running' : '',
          runRequested: runRequested,
          createdAt: DateTime.utc(2026, 1, 2, 3, 4, 5),
          updatedAt: DateTime.utc(2026, 1, 2, 3, 4, 5),
        );
    harness.state.taskList = [task(false)];
    harness.state.selectedTaskId = 'job-draft';
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('run-log-console')), findsNothing);

    harness.state.taskList = [task(true)];
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    expect(find.text('任务状态变化和引擎日志会显示在这里'), findsOneWidget);
  });

  testWidgets('RunPage log follow toggle pauses on scroll-up and resumes on tap',
      (tester) async {
    setSurface(tester);
    tester.view.physicalSize = const Size(1440, 1600);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    harness.state.taskList = [
      TaskInfo(
        sequence: 1,
        id: 'job-follow',
        name: '跟随任务',
        status: 'running',
        remoteStatus: 'running',
        runRequested: true,
        createdAt: DateTime.utc(2026, 1, 2, 3, 4, 5),
        updatedAt: DateTime.utc(2026, 1, 2, 3, 4, 5),
      ),
    ];
    harness.state.selectedTaskId = 'job-follow';
    for (var i = 0; i < 80; i++) {
      harness.state.logs.add(LogLine('12:50:00', '日志行 $i', LogKind.plain));
    }
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    final logList = find.descendant(
        of: find.byKey(const Key('run-log-console')),
        matching: find.byType(Scrollable));
    // pumpWidget 会重建 ScrollPosition,逐次实时取,避免持有失效对象
    ScrollPosition logPos() => tester.state<ScrollableState>(logList).position;
    expect(logPos().pixels, logPos().maxScrollExtent);

    await tester.drag(logList, const Offset(0, 120));
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.byIcon(Icons.vertical_align_top), findsOneWidget);
    final pausedPixels = logPos().pixels;
    expect(pausedPixels, lessThan(logPos().maxScrollExtent));

    for (var i = 0; i < 5; i++) {
      harness.state.logs.add(LogLine('12:50:01', '新日志 $i', LogKind.plain));
    }
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    await tester.pump(const Duration(milliseconds: 100));
    expect(logPos().pixels, pausedPixels);
    expect(find.byIcon(Icons.vertical_align_top), findsOneWidget);

    await tester.tap(find.byKey(const Key('run-log-follow')));
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    expect(logPos().pixels, logPos().maxScrollExtent);
  });

  testWidgets('RunPage log zoom window enlarges font with independent follow and exits back to inline',
      (tester) async {
    setSurface(tester);
    tester.view.physicalSize = const Size(1440, 1600);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    harness.state.taskList = [
      TaskInfo(
        sequence: 1,
        id: 'job-zoom',
        name: '放大任务',
        status: 'running',
        remoteStatus: 'running',
        runRequested: true,
        createdAt: DateTime.utc(2026, 1, 2, 3, 4, 5),
        updatedAt: DateTime.utc(2026, 1, 2, 3, 4, 5),
      ),
    ];
    harness.state.selectedTaskId = 'job-zoom';
    for (var i = 0; i < 80; i++) {
      harness.state.logs.add(LogLine('12:50:00', '日志行 $i', LogKind.plain));
    }
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.byKey(const Key('run-log-console-zoom')), findsNothing);
    await tester.tap(find.byTooltip('放大查看日志'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    const zoomKey = Key('run-log-console-zoom');
    expect(find.byKey(zoomKey), findsOneWidget);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
    // 放大窗占满屏幕留边;日志字号 14,内嵌保持 12。
    // 两窗都跟随到底,取末行(屏内可见)断言字号;首行已滚出屏外被回收。
    expect(tester.getSize(find.byKey(zoomKey)), const Size(1344, 1504));
    RichText lineOf(Key k) => tester.widget<RichText>(find.descendant(
        of: find.byKey(k),
        matching: find.byWidgetPredicate((w) =>
            w is RichText && w.text.toPlainText() == '[12:50:00] 日志行 79')));
    expect(lineOf(zoomKey).text.style!.fontSize, 14);
    expect(lineOf(const Key('run-log-console')).text.style!.fontSize, 12);

    final zoomList = find.descendant(
        of: find.byKey(zoomKey), matching: find.byType(Scrollable));
    ScrollPosition zoomPos() => tester.state<ScrollableState>(zoomList).position;
    expect(zoomPos().pixels, zoomPos().maxScrollExtent);
    await tester.drag(zoomList, const Offset(0, 200));
    await tester.pump(const Duration(milliseconds: 100));
    expect(
        find.descendant(of: find.byKey(zoomKey), matching: find.byIcon(Icons.vertical_align_top)),
        findsOneWidget);
    // 内嵌控制台不受放大窗内操作影响,仍在跟随
    expect(find.byIcon(Icons.vertical_align_bottom), findsOneWidget);
    final paused = zoomPos().pixels;
    for (var i = 0; i < 5; i++) {
      harness.state.logs.add(LogLine('12:50:01', '新日志 $i', LogKind.plain));
    }
    await tester.pumpWidget(testApp(RunPage(state: harness.state)));
    await tester.pump(const Duration(milliseconds: 100));
    expect(zoomPos().pixels, paused);
    await tester.tap(find.byKey(const Key('run-log-follow-zoom')));
    await tester.pump(const Duration(milliseconds: 100));
    expect(zoomPos().pixels, zoomPos().maxScrollExtent);

    await tester.tap(find.descendant(
        of: find.byKey(zoomKey), matching: find.byTooltip('退出放大')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.byKey(zoomKey), findsNothing);
    expect(find.byKey(const Key('run-log-console')), findsOneWidget);
  });

  testWidgets('wizard single page returns a strict draft from wizard selections', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    expect(find.byType(StyledDropdown), findsNWidgets(4));
    expect(find.byKey(const Key('wizard-next')), findsNothing);
    expect(find.text('创建并运行'), findsOneWidget);
    expect(find.text('AI生成分辨率（影响 credit 计费）'), findsOneWidget);
    expect(find.text('成品分辨率只影响下载后的本地转换，不进入上游生成请求，也不改变 credit。'), findsOneWidget);
    expect(find.text('默认正脸模板 · v1'), findsOneWidget);

    await tester.enterText(find.byKey(const Key('task-name')), '本地测试');
    await pickImage(tester);
    expect(find.byKey(const Key('portrait-image-preview')), findsOneWidget);
    expect(find.text('待本机正脸校验'), findsOneWidget);
    await enterOutput(tester);
    await tester.ensureVisible(find.byKey(const Key('resolution-dropdown')));
    await tester.tap(find.byKey(const Key('resolution-dropdown')));
    await tester.pumpAndSettle();
    expect(find.text('480P · 1 credits'), findsOneWidget);
    expect(find.text('480p · 1 credits'), findsNothing);
    await tester.tap(find.text('2K · 2 credits').last);
    await tester.pumpAndSettle();
    await selectStyledDropdown(tester, 'ratio-dropdown', '9:16');
    await tester.ensureVisible(find.byKey(const Key('duration-seconds')));
    await tester.enterText(find.byKey(const Key('duration-seconds')), '15');
    await tester.tap(find.text('创建并运行'));
    await tester.pumpAndSettle();

    expect(tester.takeException(), isNull);
    expect(box, hasLength(1));
    final result = box.single!;
    expect(result.name, '本地测试');
    expect(result.localImagePath, testImage.path);
    expect(result.imageSHA256, sha256.convert(testImageBytes).toString());
    expect(result.templateId, 'portrait-default');
    expect(result.templateVersion, 1);
    expect(result.resolution, '2K');
    expect(result.ratio, '9:16');
    expect(result.durationSeconds, 15);
    expect(result.outputResolution, 'original');
    expect(result.outputDir, r'W:\videos');
    expect(result.runNow, isTrue);
  });

  testWidgets('wizard create-only keeps local policy defaults and runNow=false', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    await pickImage(tester);
    await enterOutput(tester);
    await tester.tap(find.text('仅创建'));
    await tester.pumpAndSettle();
    final result = box.single!;
    expect(result.resolution, '768P');
    expect(result.ratio, '16:9');
    expect(result.durationSeconds, 8);
    expect(result.outputResolution, 'original');
    expect(result.runNow, isFalse);
  });

  testWidgets('wizard resolution options follow the local generation policy', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness(generationPolicy: {'resolutions': ['2K']});
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    await pickImage(tester);
    await enterOutput(tester);
    await tester.ensureVisible(find.byKey(const Key('resolution-dropdown')));
    await tester.tap(find.byKey(const Key('resolution-dropdown')));
    await tester.pumpAndSettle();
    expect(find.text('768P · 1 credits'), findsNothing);
    await tester.tap(find.text('2K · 2 credits').last);
    await tester.pumpAndSettle();
    await tester.tap(find.text('仅创建'));
    await tester.pumpAndSettle();
    expect(box.single!.resolution, '2K');
  });

  testWidgets('wizard credits, duration, ratio and output defaults follow the local policy', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness(generationPolicy: {
      'resolutions': ['2K'],
      'resolution_credits': {'768P': 1, '2K': 3},
      'duration_seconds': {'min': 6, 'max': 12, 'default': 10},
      'allowed_ratios': ['9:16'],
      'allowed_output_resolutions': ['original', '1080P'],
      'default_output_resolution': '1080P',
    });
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    expect(find.text('2K · 3 credits'), findsOneWidget);
    expect(find.text('10'), findsOneWidget);
    expect(find.text('9:16'), findsOneWidget);
    await pickImage(tester);
    await enterOutput(tester);
    await tester.ensureVisible(find.byKey(const Key('output-resolution-dropdown')));
    await tester.tap(find.byKey(const Key('output-resolution-dropdown')));
    await tester.pumpAndSettle();
    expect(find.text('720P'), findsNothing);
    expect(find.text('4K'), findsNothing);
    await tester.tap(find.text('1080P').last);
    await tester.pumpAndSettle();
    await tester.tap(find.text('仅创建'));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    final result = box.single!;
    expect(result.resolution, '2K');
    expect(result.durationSeconds, 10);
    expect(result.ratio, '9:16');
    expect(result.outputResolution, '1080P');
  });

  testWidgets('wizard refuses a draft without an image', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    await enterOutput(tester);
    await tester.tap(find.text('仅创建'));
    await tester.pump();
    expect(find.text('请选择一张 PNG/JPEG 正脸截图'), findsOneWidget);
    expect(box, isEmpty);
  });

  testWidgets('wizard blocks creation when no local template exists', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness(details: []);
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    expect(find.text('请先在「模板管理」创建本地模板'), findsOneWidget);
    await pickImage(tester);
    await enterOutput(tester);
    await tester.tap(find.text('仅创建'));
    await tester.pump();
    expect(find.text('请选择一个文本模板'), findsOneWidget);
    expect(box, isEmpty);
  });

  testWidgets('wizard uses the new path and SHA-256 after swapping the image', (tester) async {
    setSurface(tester);
    final secondBytes = Uint8List.fromList([...testImageBytes, 0]);
    final secondImage = _MemoryImage(r'W:\input\second.png', secondBytes);
    final files = [testImage, secondImage];
    var picks = 0;
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => files[picks++]);
    await pickImage(tester);
    expect(find.text('更换截图'), findsOneWidget);
    await pickImage(tester);
    await enterOutput(tester);
    await tester.tap(find.text('仅创建'));
    await tester.pumpAndSettle();
    expect(picks, 2);
    expect(box.single!.localImagePath, secondImage.path);
    expect(box.single!.imageSHA256, sha256.convert(secondBytes).toString());
    expect(box.single!.imageSHA256, isNot(sha256.convert(testImageBytes).toString()));
  });

  testWidgets('wizard rejects non PNG/JPEG bytes without treating them as selected', (tester) async {
    setSurface(tester);
    final invalid = _MemoryImage(
        r'W:\input\fake.png', Uint8List.fromList(utf8.encode('not an image')));
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => invalid);
    await pickImage(tester);
    expect(find.text('请选择有效的 PNG/JPEG 截图'), findsOneWidget);
    expect(find.byKey(const Key('portrait-image-preview')), findsNothing);
    await enterOutput(tester);
    await tester.tap(find.text('仅创建'));
    await tester.pump();
    expect(box, isEmpty);
  });

  testWidgets('wizard shows the full template on demand and reuses the detail cache', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    await openWizard(tester, harness, imagePicker: () async => testImage);
    expect(find.byKey(const Key('template-summary')), findsOneWidget);
    expect(find.byKey(const Key('template-details')), findsNothing);
    expect(find.text('明亮室内，人物保持正脸'), findsNothing);

    await tester.tap(find.text('查看完整模板'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('template-details')), findsOneWidget);
    expect(find.text('明亮室内，人物保持正脸'), findsOneWidget);
    expect(find.text('固定机位，中近景'), findsOneWidget);
    expect(find.text('欢迎收看本期内容。'), findsOneWidget);
    expect(find.text('运镜需求（原文保留）'), findsOneWidget);
    await tester.tap(find.text('关闭'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('查看完整模板'));
    await tester.pumpAndSettle();
    expect(harness.detailFetches, 1);
  });

  testWidgets('wizard duration only accepts integers within 4～30', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    await pickImage(tester);
    await enterOutput(tester);
    await tester.ensureVisible(find.byKey(const Key('duration-seconds')));
    for (final invalid in ['3', '31', '4.5']) {
      await tester.enterText(find.byKey(const Key('duration-seconds')), invalid);
      await tester.tap(find.text('仅创建'));
      await tester.pump();
      expect(find.text('时长必须是 4～30 秒的整数'), findsOneWidget);
      expect(box, isEmpty);
    }
    await tester.enterText(find.byKey(const Key('duration-seconds')), '30');
    await tester.tap(find.text('仅创建'));
    await tester.pumpAndSettle();
    expect(box.single!.durationSeconds, 30);
  });

  testWidgets('TemplatesPage creates a local template without provider settings', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(TemplatesPage(state: harness.state)));
    await tester.tap(find.byKey(const Key('add-template-button')));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const Key('template-id-field')), 'studio-local');
    await tester.enterText(find.byKey(const Key('template-name-field')), '本地演播室');
    await tester.enterText(find.byKey(const Key('template-visual-field')), '简洁演播室背景');
    await tester.enterText(find.byKey(const Key('template-camera-field')), '缓慢推近');
    await tester.enterText(find.byKey(const Key('template-dialogue-field')), '本地模板台词');
    await tester.tap(find.byKey(const Key('save-template-button')));
    await tester.pumpAndSettle();

    expect(harness.createdBody, isNotNull);
    expect(harness.createdBody!.keys, {
      'id',
      'name',
      'visual_requirement',
      'camera_requirement',
      'dialogue_text',
      'generation',
    });
    expect(harness.createdBody!['generation'], const GenerationConfig().toJson());
    expect(harness.state.selectedTemplateId, 'studio-local');
    expect(harness.state.templates.any((item) => item.id == 'studio-local'), isTrue);
    expect(find.text('本地演播室'), findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('TemplatesPage 空模板首帧刷新不触发 build 期 setState', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    // 清空模板,迫使 initState 走首帧刷新分支;外层用监听 state 的
    // AnimatedBuilder 复现真实壳,build 期 notifyListeners 会在此暴露。
    harness.state.templates = [];
    harness.state.templateTotal = 0;
    harness.state.selectedTemplateId = '';
    await tester.pumpWidget(testApp(AnimatedBuilder(
      animation: harness.state,
      builder: (_, __) => TemplatesPage(state: harness.state),
    )));
    expect(tester.takeException(), isNull);
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });

  testWidgets('GenerationPage 策略区块自动保存,模板自动下载显式追加版本', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(GenerationPage(state: harness.state)));
    await tester.pumpAndSettle();
    // 策略四区块对齐管理版:无显式保存按钮,编辑防抖后自动 PUT。
    expect(find.byKey(const Key('save-generation-policy')), findsNothing);
    expect(find.byKey(const Key('resolution-row-480p')), findsOneWidget);
    await tester.enterText(find.byKey(const Key('credit-480p')), '3');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(harness.generationPolicyPut, isNotNull);
    expect(
      (harness.generationPolicyPut!['config'] as Map)['resolution_credits']['480p'],
      3,
    );
    // 模板自动下载为开发版独有区块:显式保存追加不可变模板版本。
    await tester.ensureVisible(find.byKey(const Key('generation-auto-download')));
    await tester.tap(find.byKey(const Key('generation-auto-download')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('save-generation-button')));
    await tester.pumpAndSettle();
    expect(harness.generationBody, isNotNull);
    expect(harness.generationBody!['auto_download'], isFalse);
    expect(harness.generationBody!['resolution'], '768P');
    expect(harness.state.selectedTemplateDetail!.template.version, 2);
    expect(find.textContaining('当前编辑：默认正脸模板 · portrait-default · v2'), findsOneWidget);
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
  });

  testWidgets('wizard keeps selections independent of the template generation snapshot', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    await harness.state.saveGeneration(
      'portrait-default',
      const GenerationConfig(
        resolution: '2K',
        credits: 2,
        durationSeconds: 12,
        ratio: '16:9',
        outputResolution: '720P',
        autoDownload: false,
      ),
    );
    final box = await openWizard(tester, harness, imagePicker: () async => testImage);
    expect(find.text('默认正脸模板 · v2'), findsOneWidget);
    expect(find.text('768P · 1 credits'), findsOneWidget);
    expect(find.text('8'), findsOneWidget);
    expect(find.text('原始尺寸'), findsOneWidget);
    await pickImage(tester);
    await enterOutput(tester);
    await tester.tap(find.text('仅创建'));
    await tester.pumpAndSettle();
    final result = box.single!;
    expect(result.templateVersion, 2);
    expect(result.resolution, '768P');
    expect(result.durationSeconds, 8);
    expect(result.outputResolution, 'original');
  });

  testWidgets('VersionsPage reads immutable history and compares two versions offline', (tester) async {
    setSurface(tester);
    final current = detailWith(
      version: 2,
      generation: const GenerationConfig(resolution: '2K', credits: 2),
    );
    final harness = WidgetHarness(details: [current], archived: [initialDetail]);
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(VersionsPage(state: harness.state)));
    await tester.pumpAndSettle();

    expect(find.text('版本管理'), findsOneWidget);
    expect(find.text('当前版本 2'), findsOneWidget);
    expect(find.text('v2'), findsOneWidget);
    expect(find.text('v1'), findsOneWidget);
    expect(find.byKey(const Key('current-version-chip-2')), findsOneWidget);
    expect(find.byKey(const Key('single-version-panel')), findsOneWidget);
    await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await tester.tap(find.byKey(const Key('version-item-1')));
    await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('diff-panel')), findsOneWidget);
    expect(find.byKey(const Key('sign-chip-1')), findsOneWidget);
    expect(find.byKey(const Key('sign-chip-2')), findsOneWidget);
    expect(find.textContaining('"resolution": "768P"'), findsOneWidget);
    expect(find.textContaining('"resolution": "2K"'), findsOneWidget);
  });

  testWidgets('GenerationPage 导航工作区列出区块图标并可隐藏', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness();
    addTearDown(harness.dispose);
    await tester.pumpWidget(testApp(GenerationPage(state: harness.state)));
    await tester.pumpAndSettle();
    for (final id in [
      'generation-resolutions',
      'generation-duration',
      'generation-ratios',
      'generation-output',
      'generation-delivery',
    ]) {
      expect(find.byKey(Key('config-section-nav-$id')), findsOneWidget);
    }
    expect(find.byIcon(Icons.view_module_outlined), findsWidgets);
    expect(find.byIcon(Icons.schedule_outlined), findsWidgets);

    await tester.tap(find.byKey(const Key('config-section-nav-generation-duration')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('duration-min')), findsOneWidget);

    await tester.tap(find.byKey(const Key('config-navigation-toggle')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-section-nav-generation-duration')), findsNothing);
    expect(find.byKey(const Key('duration-min')), findsOneWidget);
    await tester.tap(find.byKey(const Key('config-navigation-toggle')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('config-section-nav-generation-duration')), findsOneWidget);
  });

  testWidgets('wizard preview degrades to inline hint when image bytes fail to decode', (tester) async {
    setSurface(tester);
    final harness = WidgetHarness(details: [detailWith(version: 3)]);
    addTearDown(harness.dispose);
    final broken = _MemoryImage(
        r'W:\input\broken.png',
        Uint8List.fromList(
            [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 1, 2, 3]));
    await openWizard(tester, harness, imagePicker: () async => broken);
    await pickImage(tester);
    await tester.pump(const Duration(milliseconds: 100));

    expect(find.byKey(const Key('portrait-image-preview')), findsOneWidget);
    expect(find.text('截图预览失败'), findsOneWidget);
  });
}
