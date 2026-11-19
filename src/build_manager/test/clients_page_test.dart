import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/operations/client_ops.dart';
import 'package:fengshen_build_manager/operations/clients.dart';
import 'package:fengshen_build_manager/pages/clients_page.dart';
import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/theme.dart';
import 'package:fengshen_build_manager/widgets/common.dart';
import 'package:flutter/material.dart';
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
  late Directory repo;
  late FakeProcessRunner runner;
  late AppState app;

  setUp(() async {
    tmp = Directory.systemTemp.createTempSync('bm_page_data_');
    repo = Directory.systemTemp.createTempSync('bm_page_repo_');
    for (final marker in [
      'installer',
      'src/user_client',
      'src/dev_client',
      'src/admin_client',
      'src/billing_server',
    ]) {
      Directory('${repo.path}\\$marker').createSync(recursive: true);
    }
    File('${repo.path}\\version.json')
        .writeAsStringSync('{"version":"3.13.3","build":17}');
    // repoRoot 留空避免 init 触发真实 git 读取;页面渲染前再注入假仓库路径。
    File('${tmp.path}\\settings.json')
        .writeAsStringSync('{"schema":1,"repoRoot":""}');
    runner = FakeProcessRunner();
    app = AppState(
      dataRoot: tmp.path,
      runner: runner,
      identity: _FakeIdentity(),
    );
    await app.init();
    app.settings = AppSettings(repoRoot: repo.path);
    registerClientOperations(app);
  });

  tearDown(() async {
    await app.tasks.cancelAll();
    await app.sessions.stopAll(force: true);
    try {
      tmp.deleteSync(recursive: true);
    } catch (_) {}
    try {
      repo.deleteSync(recursive: true);
    } catch (_) {}
  });

  Future<void> pumpPage(WidgetTester tester) async {
    tester.view.physicalSize = const Size(1500, 1200);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(() {
      tester.view.resetPhysicalSize();
      tester.view.resetDevicePixelRatio();
    });
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ClientsPage(app: app)),
    ));
    await tester.pump();
  }

  Finder cardOf(String title) =>
      find.byWidgetPredicate((w) => w is SectionCard && w.title == title);

  testWidgets('三张渠道卡独立渲染工程路径与日志区', (tester) async {
    await pumpPage(tester);
    for (final ch in ClientChannel.values) {
      final target = ClientTarget(ch, repo.path);
      expect(find.text(target.displayName), findsOneWidget);
      expect(find.text(target.packageRoot), findsOneWidget);
    }
    expect(find.byType(LogViewer), findsNWidgets(3));
    expect(find.text('没有运行中的调试会话,请先启动调试'), findsNWidgets(3));
    expect(find.text('空闲'), findsNWidgets(3));
  });

  testWidgets('无调试会话时热重载/热重启禁用', (tester) async {
    await pumpPage(tester);
    for (final label in ['热重载', '热重启']) {
      final buttons = tester
          .widgetList<OutlinedButton>(find.widgetWithText(OutlinedButton, label));
      expect(buttons.length, 3);
      for (final button in buttons) {
        expect(button.onPressed, isNull, reason: '$label 应禁用');
      }
    }
  });

  testWidgets('client:<ch> 被其他任务持有时该端按钮禁用,其他端可用',
      (tester) async {
    await pumpPage(tester);
    // 真实任务持锁:releaseBuild 的假 powershell 不退出,任务保持运行。
    // tasks.start 有真实落盘 I/O,FakeAsync 里不会完成,须 runAsync。
    final task = (await tester.runAsync(() => app.tasks.start(
      operationById('client.user.releaseBuild')!,
      const OperationInput(),
    )))!;
    await tester.pump();
    expect(app.locks.holderOf('client:user'), task.id);

    // 只断言操作按钮(OutlinedButton/FilledButton);LogViewer 内的 IconButton
    // 实际构建 _IconButtonM3,也是 ButtonStyleButton 子类,须按具体类型排除。
    final userButtons = tester.widgetList<ButtonStyleButton>(
      find.descendant(
        of: cardOf('用户版'),
        matching: find.byWidgetPredicate(
            (w) => w is OutlinedButton || w is FilledButton),
      ),
    );
    expect(userButtons, isNotEmpty);
    for (final button in userButtons) {
      expect(button.onPressed, isNull, reason: '用户版按钮应全部禁用');
    }

    final devButtons = tester.widgetList<ButtonStyleButton>(
      find.descendant(
        of: cardOf('开发版'),
        matching: find.byWidgetPredicate(
            (w) => w is OutlinedButton || w is FilledButton),
      ),
    );
    expect(devButtons.any((b) => b.onPressed != null), isTrue,
        reason: '开发版不受用户版锁影响');
    expect(find.byTooltip('资源正被 ${task.id} 占用'), findsWidgets);
  });

  testWidgets('killRestart 确认框显示目标、PID 与所有权核验', (tester) async {
    await pumpPage(tester);
    final target = ClientTarget(ClientChannel.user, repo.path);
    await tester.tap(find.descendant(
      of: cardOf('用户版'),
      matching: find.text('终止并重启'),
    ));
    await tester.pumpAndSettle();
    expect(find.text('杀进程后重新启动'), findsOneWidget);
    expect(find.textContaining('工作区: ${target.packageRoot}'), findsOneWidget);
    expect(find.textContaining('所有权核验'), findsOneWidget);
    expect(find.textContaining('当前没有运行中的调试会话'), findsOneWidget);
    expect(find.text('终止进程'), findsOneWidget);
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(find.text('杀进程后重新启动'), findsNothing);
    expect(app.tasks.history, isEmpty);
  });

  testWidgets('仓库根未设置时显示配置提示', (tester) async {
    app.settings = const AppSettings();
    await pumpPage(tester);
    expect(find.textContaining('仓库根目录未设置'), findsOneWidget);
    expect(find.byType(SectionCard), findsNothing);
  });
}