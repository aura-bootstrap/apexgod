import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_build_manager/app_shell.dart';
import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/main.dart';
import 'package:fengshen_build_manager/theme.dart';

import 'helpers/fake_process.dart';

void main() {
  late Directory tempDir;

  setUp(() {
    tempDir = Directory.systemTemp.createTempSync('bm_shell_');
  });

  tearDown(() {
    if (tempDir.existsSync()) tempDir.deleteSync(recursive: true);
  });

  Future<void> pumpApp(WidgetTester tester, Size size) async {
    tester.view.physicalSize = size;
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    // 空 repoRoot 避免 init 期间调用真实 git。
    File('${tempDir.path}${Platform.pathSeparator}settings.json')
        .writeAsStringSync(jsonEncode({'repoRoot': ''}));
    final app = AppState(dataRoot: tempDir.path, runner: FakeProcessRunner());
    // testWidgets 的 FakeAsync  zone 里真实文件 IO 不会完成,须 runAsync。
    await tester.runAsync(() => app.init());
    await tester.pumpWidget(BuildManagerApp(app: app));
    await tester.pumpAndSettle();
  }

  testWidgets('启动直接进入主壳,无登录/卡密/授权', (tester) async {
    await pumpApp(tester, const Size(1180, 760));

    expect(find.text(kAppDisplayName), findsWidgets);
    expect(find.textContaining('登录'), findsNothing);
    expect(find.textContaining('卡密'), findsNothing);
    expect(find.textContaining('授权'), findsNothing);
  });

  testWidgets('提供七个管理入口', (tester) async {
    await pumpApp(tester, const Size(1180, 760));

    for (final item in kNavItems) {
      expect(find.text(item.label), findsWidgets, reason: item.label);
    }
    expect(kNavItems.length, 7);
  });

  testWidgets('主题令牌可经 context.tokens 访问', (tester) async {
    await pumpApp(tester, const Size(1180, 760));

    final element = tester.element(find.text(kAppDisplayName).first);
    expect(element.tokens, isA<AppTokens>());
    expect(Theme.of(element).useMaterial3, isTrue);
  });

  testWidgets('点击导航切换内容区', (tester) async {
    await pumpApp(tester, const Size(1180, 760));

    await tester.tap(find.text('服务器').first);
    await tester.pumpAndSettle();
    // 侧栏保留入口,内容区切到服务器页(本地测试沙盒卡片为其独有内容)。
    expect(find.text('服务器'), findsOneWidget);
    expect(find.text('本地测试沙盒'), findsOneWidget);
  });

  testWidgets('窄屏使用抽屉导航', (tester) async {
    await pumpApp(tester, const Size(800, 600));

    expect(find.byType(AppBar), findsOneWidget);
    await tester.tap(find.byTooltip('Open navigation menu'));
    await tester.pumpAndSettle();
    expect(find.text('正式发布'), findsWidgets);
  });
}