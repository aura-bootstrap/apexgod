import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/services/resource_locks.dart';
import 'package:fengshen_build_manager/theme.dart';
import 'package:fengshen_build_manager/widgets/settings_dialog.dart';

import 'helpers/fake_process.dart';

const _repoMarkers = [
  'installer',
  'src/user_client',
  'src/dev_client',
  'src/admin_client',
  'src/billing_server',
];

String _join(String root, String relative) =>
    '$root${Platform.pathSeparator}${relative.replaceAll('/', Platform.pathSeparator)}';

void main() {
  late Directory tempDir;
  late AppState app;

  setUp(() async {
    tempDir = Directory.systemTemp.createTempSync('bm_settings_');
    File('${tempDir.path}${Platform.pathSeparator}settings.json')
        .writeAsStringSync(jsonEncode({
      'repoRoot': '',
      'centerRepo': r'W:\legacy\model-center',
      'centerCommit': 'legacy-commit',
    }));
    app = AppState(dataRoot: tempDir.path, runner: FakeProcessRunner());
    await app.init();
  });

  tearDown(() {
    if (tempDir.existsSync()) tempDir.deleteSync(recursive: true);
  });

  Directory makeRepo(String name) {
    final repo = Directory(_join(tempDir.path, name))
      ..createSync(recursive: true);
    for (final marker in _repoMarkers) {
      Directory(_join(repo.path, marker)).createSync(recursive: true);
    }
    return repo;
  }

  Future<void> openDialog(WidgetTester tester) async {
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Builder(
          builder: (context) => FilledButton(
            onPressed: () => showSettingsDialog(context, app),
            child: const Text('打开设置'),
          ),
        ),
      ),
    ));
    await tester.tap(find.text('打开设置'));
    await tester.pumpAndSettle();
  }

  testWidgets('不再显示独立模型中心仓库与 commit 设置', (tester) async {
    await openDialog(tester);
    expect(find.widgetWithText(TextField, 'model-center 仓库'), findsNothing);
    expect(find.widgetWithText(TextField, 'model-center Commit'), findsNothing);
    expect(app.settings.extras, isNot(contains('centerRepo')));
    expect(app.settings.extras, isNot(contains('centerCommit')));
  });

  testWidgets('无效仓库根与监听地址显示校验错误且不保存', (tester) async {
    final notRepo = Directory(_join(tempDir.path, 'empty'))
      ..createSync(recursive: true);
    await openDialog(tester);

    await tester.enterText(
        find.widgetWithText(TextField, '仓库根目录'), notRepo.path);
    await tester.enterText(find.widgetWithText(TextField, '监听地址'), 'bad-address');
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();

    expect(find.textContaining('仓库根目录无效'), findsWidgets);
    expect(find.textContaining('监听地址无效'), findsWidgets);
    expect(find.text('设置'), findsOneWidget, reason: '校验失败时对话框保持打开');
    expect(app.settings.repoRoot, '');
  });

  testWidgets('保存更新设置并持久化', (tester) async {
    final repo = makeRepo('repo');
    await openDialog(tester);

    await tester.enterText(find.widgetWithText(TextField, '仓库根目录'), repo.path);
    await tester.enterText(find.widgetWithText(TextField, 'AWS Region'), 'us-east-1');
    // 保存与仓库信息刷新是真实 I/O,FakeAsync 里不会完成,须 runAsync 真时等待。
    await tester.runAsync(() async {
      await tester.tap(find.text('保存'));
      var tries = 0;
      while (app.settings.repoRoot != repo.path && tries < 250) {
        await Future<void>.delayed(const Duration(milliseconds: 20));
        tries++;
      }
      // 等仓库信息刷新(真实 git)收尾,对话框才会 pop;避免测试结束后才关闭。
      await Future<void>.delayed(const Duration(milliseconds: 500));
    });
    await tester.pumpAndSettle();

    expect(find.text('设置'), findsNothing, reason: '保存成功后关闭对话框');
    expect(app.settings.repoRoot, repo.path);
    expect(app.settings.aws.region, 'us-east-1');
    final saved = jsonDecode(
      File('${tempDir.path}${Platform.pathSeparator}settings.json')
          .readAsStringSync(encoding: utf8),
    ) as Map<String, Object?>;
    expect(saved['repoRoot'], repo.path);
    expect((saved['aws'] as Map)['region'], 'us-east-1');
    expect(saved, isNot(contains('centerRepo')));
    expect(saved, isNot(contains('centerCommit')));
  });

  testWidgets('正式发版持锁时禁止保存', (tester) async {
    app.locks.acquire([ResourceLockManager.repoReleaseKey], 'release-task');
    app.notifyListeners();
    await openDialog(tester);

    expect(find.textContaining('正式发版进行中'), findsOneWidget);
    final save = tester.widget<FilledButton>(find.widgetWithText(FilledButton, '保存'));
    expect(save.onPressed, isNull);

    app.locks.releaseAll('release-task');
    app.notifyListeners();
    await tester.pump();
    final unlocked =
        tester.widget<FilledButton>(find.widgetWithText(FilledButton, '保存'));
    expect(unlocked.onPressed, isNotNull);
  });

  testWidgets('设置损坏警告在对话框中展示', (tester) async {
    app.settingsWarning = '设置文件损坏,已回落默认值';
    app.notifyListeners();
    await openDialog(tester);
    expect(find.textContaining('设置文件损坏'), findsOneWidget);
  });
}