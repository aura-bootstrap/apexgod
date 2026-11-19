import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/operations/billing.dart';
import 'package:fengshen_build_manager/pages/server_page.dart';
import 'package:fengshen_build_manager/services/repo_info.dart';
import 'package:fengshen_build_manager/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

void main() {
  late Directory temp;
  late AppState app;

  setUp(() async {
    temp = Directory.systemTemp.createTempSync('bm_server_page_');
    Directory('${temp.path}\\repo').createSync(recursive: true);
    app = AppState(
      dataRoot: '${temp.path}\\data',
      runner: FakeProcessRunner(),
    );
    await app.init();
    registerBillingAdapters(app);
    app.settings = app.settings.copyWith(repoRoot: '${temp.path}\\repo');
    app.gitInfo = GitInfo(head: 'f' * 40, branch: 'r3', dirty: false);
  });

  tearDown(() async {
    await app.tasks.cancelAll();
    await app.sessions.stopAll();
    try {
      temp.deleteSync(recursive: true);
    } catch (_) {}
  });

  Future<void> pumpPage(WidgetTester tester) async {
    tester.view.physicalSize = const Size(1400, 1100);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ServerPage(app: app)),
    ));
    await tester.pumpAndSettle();
  }

  testWidgets('渲染本地与生产两个分区及会话按钮', (tester) async {
    await pumpPage(tester);
    expect(find.text('本地测试沙盒'), findsOneWidget);
    expect(find.text('生产云端'), findsOneWidget);
    expect(find.text('本地'), findsOneWidget);
    expect(find.text('生产'), findsOneWidget);
    expect(find.text('启动'), findsOneWidget);
    expect(find.text('停止'), findsOneWidget);
    expect(find.text('重启'), findsOneWidget);
    expect(find.text('编译自检'), findsOneWidget);
    expect(find.text('初始化数据'), findsOneWidget);
    expect(find.text('健康检查'), findsOneWidget);
    expect(find.text('BuildOnly'), findsOneWidget);
    expect(find.text('预览变更集'), findsOneWidget);
    expect(find.text('日常更新'), findsOneWidget);
    final stop = tester.widget<OutlinedButton>(
        find.widgetWithText(OutlinedButton, '停止'));
    expect(stop.onPressed, isNull);
  });

  testWidgets('首次部署默认折叠,展开后才出现执行按钮', (tester) async {
    await pumpPage(tester);
    expect(find.byType(ExpansionTile), findsOneWidget);
    expect(find.text('执行首次部署'), findsNothing);
    await tester.tap(find.text('首次部署(高风险)'));
    await tester.pumpAndSettle();
    expect(find.text('执行首次部署'), findsOneWidget);
  });

  testWidgets('日常更新确认框展示 prod/Region/Function/HEAD', (tester) async {
    await pumpPage(tester);
    await tester.tap(find.text('日常更新'));
    await tester.pumpAndSettle();
    expect(find.textContaining('环境: prod'), findsOneWidget);
    expect(find.textContaining('Region: ap-east-1'), findsOneWidget);
    expect(find.textContaining('Function: fengshen-cardkey'), findsOneWidget);
    expect(find.textContaining('f' * 40), findsOneWidget);
    expect(find.textContaining('操作: 日常代码更新'), findsOneWidget);
    // 先让对话框 pop 动画走完(假时钟);tasks.start 的落盘 I/O 在假区发起,
    // 须 runAsync(原生完成)+pump(假微任务续体)交替推进。
    await tester.tap(find.text('确认执行'));
    await tester.pumpAndSettle();
    var tries = 0;
    while (app.tasks.activeTasks
            .every((t) => t.operationId != 'server.prod.update') &&
        tries < 100) {
      await tester
          .runAsync(() => Future<void>.delayed(const Duration(milliseconds: 30)));
      await tester.pump(const Duration(milliseconds: 20));
      tries++;
    }
    await tester.pump();
    expect(
      app.tasks.activeTasks
          .where((t) => t.operationId == 'server.prod.update')
          .length,
      1,
    );
  });

  testWidgets('保存监听地址写入设置', (tester) async {
    await pumpPage(tester);
    await tester.enterText(find.byType(TextField), '127.0.0.1:19099');
    // 保存是真实文件 I/O,FakeAsync 里不会完成,须 runAsync 真时等待。
    await tester.runAsync(() async {
      await tester.tap(find.text('保存地址'));
      var tries = 0;
      while (app.settings.localBilling.address != '127.0.0.1:19099' &&
          tries < 250) {
        await Future<void>.delayed(const Duration(milliseconds: 20));
        tries++;
      }
    });
    await tester.pumpAndSettle();
    expect(app.settings.localBilling.address, '127.0.0.1:19099');
  });

  testWidgets('无效监听地址被拒绝且不落盘', (tester) async {
    await pumpPage(tester);
    final before = app.settings.localBilling.address;
    await tester.enterText(find.byType(TextField), 'bad-address');
    await tester.tap(find.text('保存地址'));
    await tester.pumpAndSettle();
    expect(find.textContaining('监听地址无效'), findsOneWidget);
    expect(app.settings.localBilling.address, before);
  });
}