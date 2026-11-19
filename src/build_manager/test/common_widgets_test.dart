import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/services/log_redactor.dart';
import 'package:fengshen_build_manager/services/task_controller.dart';
import 'package:fengshen_build_manager/theme.dart';
import 'package:fengshen_build_manager/widgets/common.dart';

import 'helpers/fake_process.dart';

void main() {
  late Directory tempDir;
  late AppState app;

  setUp(() async {
    tempDir = Directory.systemTemp.createTempSync('bm_widgets_');
    // 空 repoRoot 避免 init 期间调用真实 git。
    File('${tempDir.path}${Platform.pathSeparator}settings.json')
        .writeAsStringSync(jsonEncode({'repoRoot': ''}));
    app = AppState(dataRoot: tempDir.path, runner: FakeProcessRunner());
    await app.init();
  });

  tearDown(() async {
    await app.tasks.cancelAll();
    await app.sessions.stopAll(force: true);
    try {
      tempDir.deleteSync(recursive: true);
    } catch (_) {}
  });

  Widget wrap(Widget child) => MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(body: child),
      );

  // 任务落盘是真实文件 I/O,pumpAndSettle 可能在 I/O 完成前返回;按条件轮询。
  Future<void> pumpUntil(WidgetTester tester, bool Function() condition) async {
    var tries = 0;
    while (!condition() && tries < 200) {
      await tester.pump(const Duration(milliseconds: 20));
      tries++;
    }
    await tester.pumpAndSettle();
  }

  testWidgets('RiskBadge 展示五级中文风险标签', (tester) async {
    await tester.pumpWidget(wrap(Row(
      children: [for (final risk in RiskLevel.values) RiskBadge(risk: risk)],
    )));
    for (final label in ['只读', '本地构建', '本地写入', '终止进程', '云端写入']) {
      expect(find.text(label), findsOneWidget, reason: label);
    }
  });

  testWidgets('风险确认:取消为 false,确认为 true,且每次都需重新确认', (tester) async {
    bool? confirmed;
    await tester.pumpWidget(wrap(Builder(
      builder: (context) => FilledButton(
        onPressed: () async {
          confirmed = await showRiskConfirmation(
            context,
            title: '正式 V3 发布',
            summary: '将复用权威脚本出包\n目标: repo',
            risk: RiskLevel.localWrite,
          );
        },
        child: const Text('打开确认'),
      ),
    )));

    await tester.tap(find.text('打开确认'));
    await tester.pumpAndSettle();
    expect(find.text('正式 V3 发布'), findsOneWidget);
    expect(find.text('本地写入'), findsOneWidget);
    expect(find.textContaining('将复用权威脚本出包'), findsOneWidget);
    expect(find.textContaining('目标: repo'), findsOneWidget);

    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(confirmed, isFalse);

    await tester.tap(find.text('打开确认'));
    await tester.pumpAndSettle();
    expect(find.text('确认执行'), findsOneWidget, reason: '确认不被记住,再次弹出');
    await tester.tap(find.text('确认执行'));
    await tester.pumpAndSettle();
    expect(confirmed, isTrue);
  });

  testWidgets('LogViewer 累积流式日志并支持复制全部', (tester) async {
    final calls = <MethodCall>[];
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
      calls.add(call);
      return null;
    });
    addTearDown(() => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, null));

    final controller = StreamController<LogLine>.broadcast();
    addTearDown(controller.close);
    await tester.pumpWidget(wrap(LogViewer(stream: controller.stream, height: 200)));

    controller.add(LogLine(0, 'out', '第一行日志'));
    controller.add(LogLine(1, 'err', '第二行错误'));
    await tester.pump();
    expect(find.textContaining('第一行日志'), findsOneWidget);
    expect(find.textContaining('第二行错误'), findsOneWidget);
    expect(find.text('2 行'), findsOneWidget);

    await tester.tap(find.byTooltip('复制日志'));
    await tester.pump();
    final clips = calls.where((c) => c.method == 'Clipboard.setData').toList();
    expect(clips, isNotEmpty);
    final text = (clips.last.arguments as Map)['text'] as String;
    expect(text, contains('第一行日志'));
    expect(text, contains('第二行错误'));
  });

  testWidgets('LogViewer 切换流实例后重新订阅', (tester) async {
    final a = StreamController<LogLine>.broadcast();
    final b = StreamController<LogLine>.broadcast();
    addTearDown(a.close);
    addTearDown(b.close);

    await tester.pumpWidget(wrap(LogViewer(stream: a.stream, height: 200)));
    a.add(LogLine(0, 'out', '旧流内容'));
    await tester.pump();
    expect(find.textContaining('旧流内容'), findsOneWidget);

    await tester.pumpWidget(wrap(LogViewer(stream: b.stream, height: 200)));
    b.add(LogLine(0, 'out', '新流内容'));
    await tester.pump();
    expect(find.textContaining('新流内容'), findsOneWidget);

    a.add(LogLine(1, 'out', '旧流后续'));
    await tester.pump();
    expect(find.textContaining('旧流后续'), findsNothing);
  });

  testWidgets('LogViewer 超过两万行时丢弃最旧日志', (tester) async {
    final controller = StreamController<LogLine>.broadcast();
    addTearDown(controller.close);
    await tester.pumpWidget(wrap(LogViewer(stream: controller.stream, height: 200)));
    for (var i = 0; i <= 20000; i++) {
      controller.add(LogLine(i, 'out', '行-$i'));
    }
    await tester.pump();
    expect(find.text('20000 行'), findsOneWidget);
    expect(find.textContaining('行-0'), findsNothing);
  });

  testWidgets('OperationButton 锁占用时禁用,释放后可启动任务', (tester) async {
    final spec = operationById('server.local.selfTest')!;
    const params = {'address': '127.0.0.1:18090'};
    app.tasks.registerAdapter(spec.id, (ctx) async => const TaskResult(success: true));
    TaskRecord? started;

    await tester.pumpWidget(wrap(OperationButton(
      app: app,
      spec: spec,
      params: params,
      onStarted: (record) => started = record,
    )));
    expect(
      tester.widget<FilledButton>(find.byType(FilledButton)).onPressed,
      isNotNull,
    );

    app.locks.acquire(spec.locksFor(params), 'other-task');
    app.notifyListeners();
    await tester.pump();
    expect(
      tester.widget<FilledButton>(find.byType(FilledButton)).onPressed,
      isNull,
      reason: '锁被其他持有者占用时禁用',
    );

    app.locks.releaseAll('other-task');
    app.notifyListeners();
    await tester.pump();
    expect(
      tester.widget<FilledButton>(find.byType(FilledButton)).onPressed,
      isNotNull,
    );

    // tasks.start 有真实落盘 I/O,FakeAsync 里不会完成,须 runAsync 真时等待。
    await tester.runAsync(() async {
      await tester.tap(find.byType(FilledButton));
      var tries = 0;
      while (started == null && tries < 250) {
        await Future<void>.delayed(const Duration(milliseconds: 20));
        tries++;
      }
      // 等任务收尾落盘并关闭日志文件,否则 tearDown 删目录会撞文件占用。
      tries = 0;
      while (started != null &&
          !app.tasks.history.any((r) => r.id == started!.id) &&
          tries < 250) {
        await Future<void>.delayed(const Duration(milliseconds: 20));
        tries++;
      }
      await Future<void>.delayed(const Duration(milliseconds: 200));
    });
    await tester.pumpAndSettle();
    expect(started, isNotNull);
    expect(started!.operationId, spec.id);
  });

  testWidgets('未注册适配器的操作按钮禁用', (tester) async {
    final spec = operationById('server.local.health')!;
    await tester.pumpWidget(wrap(OperationButton(app: app, spec: spec)));
    expect(
      tester.widget<FilledButton>(find.byType(FilledButton)).onPressed,
      isNull,
    );
  });

  testWidgets('需确认操作:取消不启动,确认后启动并展示默认摘要', (tester) async {
    final spec = operationById('server.local.init')!;
    const params = {'address': '127.0.0.1:18090'};
    var calls = 0;
    app.tasks.registerAdapter(spec.id, (ctx) async {
      calls++;
      return const TaskResult(success: true);
    });

    await tester.pumpWidget(wrap(OperationButton(app: app, spec: spec, params: params)));
    await tester.tap(find.byType(FilledButton));
    await tester.pumpAndSettle();
    expect(find.text('本地写入'), findsOneWidget);
    expect(find.textContaining('127.0.0.1:18090'), findsOneWidget);

    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(calls, 0);

    await tester.tap(find.byType(FilledButton));
    await tester.pumpAndSettle();
    // 先让对话框 pop 动画走完(假时钟),tasks.start 才会被调用;
    // 其落盘 I/O 再交给 runAsync 真时等待。
    await tester.tap(find.text('确认执行'));
    await tester.pumpAndSettle();
    // 确认后 tasks.start 在假时钟区发起真实落盘 I/O:原生完成要 runAsync,
    // 其续体排在假微任务队列要 pump,两者交替推进直到适配器被调用。
    var tries = 0;
    while (calls < 1 && tries < 100) {
      await tester
          .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 30)));
      await tester.pump(const Duration(milliseconds: 20));
      tries++;
    }
    await tester.pumpAndSettle();
    expect(calls, 1);
  });

  testWidgets('确认期间锁被占用时启动失败并提示资源冲突', (tester) async {
    final spec = operationById('server.local.init')!;
    const params = {'address': '127.0.0.1:18090'};
    app.tasks.registerAdapter(spec.id, (ctx) async => const TaskResult(success: true));

    await tester.pumpWidget(wrap(OperationButton(app: app, spec: spec, params: params)));
    await tester.tap(find.byType(FilledButton));
    await tester.pumpAndSettle();

    app.locks.acquire(spec.locksFor(params), 'other-task');
    app.notifyListeners();
    await tester.pump();

    await tester.tap(find.text('确认执行'));
    await pumpUntil(
        tester, () => find.textContaining('资源冲突').evaluate().isNotEmpty);
    expect(find.textContaining('资源冲突'), findsOneWidget);
    expect(app.tasks.history.where((r) => r.operationId == spec.id), isEmpty);
  });

  testWidgets('ArtifactTile 展示产物信息与核验徽章', (tester) async {
    await tester.pumpWidget(wrap(ArtifactTile(
      artifact: ArtifactRef(
        kind: 'zip',
        path: r'C:\out\合集.zip',
        bytes: 2048,
        sha256: 'abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890',
        hashVerified: true,
      ),
    )));
    expect(find.text('zip'), findsOneWidget);
    expect(find.text(r'C:\out\合集.zip'), findsOneWidget);
    expect(find.text('2.0 KB'), findsOneWidget);
    expect(find.text('abcdef123456'), findsOneWidget);
    expect(find.text('哈希已核验'), findsOneWidget);
  });

  testWidgets('SectionCard 展示标题、尾部控件与内容', (tester) async {
    await tester.pumpWidget(wrap(SectionCard(
      title: '区块标题',
      trailing: const Text('尾部'),
      child: const Text('内容'),
    )));
    expect(find.text('区块标题'), findsOneWidget);
    expect(find.text('尾部'), findsOneWidget);
    expect(find.text('内容'), findsOneWidget);
  });
}