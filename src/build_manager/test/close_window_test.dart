import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/main.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:fengshen_build_manager/services/session_controller.dart';
import 'package:fengshen_build_manager/services/task_controller.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

class _FakeIdentity extends WindowsProcessIdentity {
  @override
  Future<ProcessDescriptor?> inspect(int pid) async => null;

  @override
  Future<void> terminateOwnedTree(ProcessDescriptor expected) async {}

  @override
  Future<int?> portOwner(int port) async => null;
}

void main() {
  late Directory tmp;
  late FakeProcessRunner runner;
  late AppState app;
  late List<MethodCall> wmCalls;

  setUp(() async {
    tmp = Directory.systemTemp.createTempSync('bm_close_');
    File('${tmp.path}\\settings.json')
        .writeAsStringSync(jsonEncode({'schema': 1, 'repoRoot': ''}));
    runner = FakeProcessRunner();
    app = AppState(
      dataRoot: tmp.path,
      runner: runner,
      identity: _FakeIdentity(),
    );
    await app.init();
    wmCalls = [];
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(const MethodChannel('window_manager'),
            (call) async {
      wmCalls.add(call);
      return null;
    });
  });

  tearDown(() async {
    await app.tasks.cancelAll();
    await app.sessions.stopAll(force: true);
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(const MethodChannel('window_manager'), null);
    try {
      tmp.deleteSync(recursive: true);
    } catch (_) {}
  });

  bool destroyed() => wmCalls.any((c) => c.method == 'destroy');

  Future<void> pumpApp(WidgetTester tester) async {
    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(BuildManagerApp(app: app));
    await tester.pumpAndSettle();
  }

  /// 模拟原生侧投递 close 事件(window_manager 0.5.2 的 onEvent 协议)。
  Future<void> fireClose(WidgetTester tester) async {
    final data = const StandardMethodCodec().encodeMethodCall(
      const MethodCall('onEvent', {'eventName': 'close'}),
    );
    await tester.binding.defaultBinaryMessenger
        .handlePlatformMessage('window_manager', data, (_) {});
    await tester.pumpAndSettle();
  }

  Future<void> startBlockedTask(WidgetTester tester) async {
    app.tasks.registerAdapter('server.local.selfTest', (ctx) async {
      final outcome = await ctx.run(CommandSpec(
        executable: 'fake-go',
        arguments: const ['test'],
        label: '假自检',
      ));
      return TaskResult(success: outcome.exitCode == 0);
    });
    await tester.runAsync(() => app.tasks.start(
          operationById('server.local.selfTest')!,
          const OperationInput(params: {'address': '127.0.0.1:18090'}),
        ));
    await tester.pump();
  }

  Future<void> startFakeSession(WidgetTester tester) async {
    await tester.runAsync(() => app.sessions.start(
          const SessionSpec(
            kind: SessionKind.releaseClient,
            target: 'user',
            label: '用户版 Release',
          ),
          (ctx) async {
            final process = await ctx.startProcess(CommandSpec(
              executable: 'fake-ui.exe',
              label: '假 Release',
            ));
            return SessionLaunch(process: process);
          },
        ));
    await tester.pump();
  }

  testWidgets('空闲时关窗直接销毁,不弹确认', (tester) async {
    await pumpApp(tester);
    await fireClose(tester);
    expect(find.text('仍有运行中的任务或会话'), findsNothing);
    expect(destroyed(), isTrue);
  });

  testWidgets('有任务时关窗拦截:返回不退出,取消任务并退出留下取消历史',
      (tester) async {
    await pumpApp(tester);
    await startBlockedTask(tester);
    expect(app.tasks.activeTasks, hasLength(1));

    await fireClose(tester);
    expect(find.text('仍有运行中的任务或会话'), findsOneWidget);
    expect(find.textContaining('任务: 本地构建自检'), findsOneWidget);
    await tester.tap(find.text('返回'));
    await tester.pumpAndSettle();
    expect(destroyed(), isFalse);
    expect(app.tasks.activeTasks, hasLength(1));

    await fireClose(tester);
    await tester.tap(find.text('取消任务并退出'));
    // 取消后任务收尾落盘是真实 I/O,交替推进直到销毁与历史就位。
    for (var i = 0; i < 50 && !destroyed(); i++) {
      await tester
          .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 30)));
      await tester.pump(const Duration(milliseconds: 20));
    }
    expect(destroyed(), isTrue);
    for (var i = 0; i < 50; i++) {
      if (app.tasks.history.isNotEmpty) break;
      await tester
          .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 30)));
      await tester.pump(const Duration(milliseconds: 20));
    }
    expect(app.tasks.history.single.status, TaskStatus.cancelled);
  });

  testWidgets('保留会话退出:进程不终止,下次启动标记未接管', (tester) async {
    await pumpApp(tester);
    await startFakeSession(tester);
    expect(app.sessions.activeSessions, hasLength(1));

    await fireClose(tester);
    expect(find.textContaining('会话:'), findsOneWidget);
    await tester.tap(find.text('保留会话退出'));
    for (var i = 0; i < 50 && !destroyed(); i++) {
      await tester
          .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 30)));
      await tester.pump(const Duration(milliseconds: 20));
    }
    expect(destroyed(), isTrue);
    expect(runner.handles.single.cancelled, isFalse);

    // 退出后的历史状态:新实例重启不得自动接管旧 PID。
    final reborn = AppState(
      dataRoot: tmp.path,
      runner: FakeProcessRunner(),
      identity: _FakeIdentity(),
    );
    await tester.runAsync(() => reborn.init());
    expect(reborn.sessions.history.single.status, SessionStatus.notTakenOver);
    expect(reborn.sessions.activeSessions, isEmpty);
  });

  testWidgets('停止会话并退出:终止进程后销毁', (tester) async {
    await pumpApp(tester);
    await startFakeSession(tester);

    await fireClose(tester);
    await tester.tap(find.text('停止会话并退出'));
    for (var i = 0; i < 50 && !destroyed(); i++) {
      await tester
          .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 30)));
      await tester.pump(const Duration(milliseconds: 20));
    }
    expect(destroyed(), isTrue);
    expect(runner.handles.single.cancelled, isTrue);
  });
}