import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/pages/history_page.dart';
import 'package:fengshen_build_manager/pages/overview_page.dart';
import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/services/repo_info.dart';
import 'package:fengshen_build_manager/theme.dart';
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

class _DegradedPreflight implements PreflightService {
  final List<CheckResult> _latest = [
    const CheckResult(id: 'go', label: 'Go', status: CheckStatus.ok),
    const CheckResult(
      id: 'inno',
      label: 'Inno Setup',
      status: CheckStatus.degraded,
      detail: '未找到 ISCC,安装包构建不可用',
      optional: true,
    ),
  ];

  @override
  Stream<CheckResult> checkAll(AppSettings settings) =>
      Stream.fromIterable(_latest);

  @override
  List<CheckResult> get latest => _latest;

  @override
  Future<void> requireFor(OperationSpec spec) async {}
}

void main() {
  late Directory tmp;
  late AppState app;

  setUp(() async {
    tmp = Directory.systemTemp.createTempSync('bm_ovhist_');
    File('${tmp.path}\\settings.json')
        .writeAsStringSync(jsonEncode({'schema': 1, 'repoRoot': ''}));
    app = AppState(
      dataRoot: tmp.path,
      runner: FakeProcessRunner(),
      identity: _FakeIdentity(),
    );
    await app.init();
  });

  tearDown(() async {
    await app.tasks.cancelAll();
    await app.sessions.stopAll(force: true);
    try {
      tmp.deleteSync(recursive: true);
    } catch (_) {}
  });

  Future<void> pumpPage(WidgetTester tester, Widget page) async {
    tester.view.physicalSize = const Size(1500, 2000);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: page),
    ));
    await tester.pumpAndSettle();
  }

  group('OverviewPage', () {
    testWidgets('展示仓库/版本/HEAD/tag 与工作区状态', (tester) async {
      app.settings = app.settings.copyWith(repoRoot: r'W:\repo');
      app.gitInfo = GitInfo(
        head: 'a' * 40,
        branch: 'r3',
        dirty: true,
        statusLines: const [' M src/a.dart'],
      );
      app.versionInfo = const VersionInfo(
        version: '3.13.3',
        build: 17,
        raw: '{"version":"3.13.3","build":17}',
      );
      app.latestTag = 'v3.13.3';
      await pumpPage(tester, OverviewPage(app: app));
      expect(find.text(r'W:\repo'), findsOneWidget);
      expect(find.text('r3'), findsOneWidget);
      expect(find.text('aaaaaaaa'), findsOneWidget);
      expect(find.text('3.13.3+17'), findsOneWidget);
      expect(find.text('v3.13.3'), findsOneWidget);
      expect(find.text('1 个文件有变更'), findsOneWidget);
    });

    testWidgets('失败任务摘要与预检降级项展示', (tester) async {
      final failed = TaskRecord(
        id: 'task-failed-1',
        operationId: 'client.user.releaseBuild',
        target: 'user',
        status: TaskStatus.failed,
        createdAt: DateTime.now().toUtc(),
        finishedAt: DateTime.now().toUtc(),
        error: 'Release 构建失败: 哨兵缺失',
      );
      // 落盘与重载是真实 I/O,须 runAsync;随后换带降级预检的 AppState。
      await tester.runAsync(() async {
        File('${tmp.path}\\tasks.jsonl')
            .writeAsStringSync('${jsonEncode(failed.toJson())}\n');
        await app.tasks.init();
      });
      app = AppState(
        dataRoot: tmp.path,
        runner: FakeProcessRunner(),
        identity: _FakeIdentity(),
        preflight: _DegradedPreflight(),
      );
      await tester.runAsync(() => app.init());
      await pumpPage(tester, OverviewPage(app: app));
      expect(find.textContaining('Release 构建失败'), findsWidgets);

      await tester.tap(find.text('运行预检'));
      await tester.pumpAndSettle();
      expect(find.text('降级'), findsOneWidget);
      expect(find.textContaining('未找到 ISCC'), findsOneWidget);
    });
  });

  group('HistoryPage', () {
    late TaskRecord succeeded;
    late TaskRecord failed;

    setUp(() {
      final logPath = '${tmp.path}\\task-ok.log';
      File(logPath).writeAsStringSync(
        '[#0][out] 第一行日志\n[#1][err] 错误上下文\n',
        encoding: utf8,
      );
      succeeded = TaskRecord(
        id: 'task-ok',
        operationId: 'server.prod.update',
        target: 'prod',
        status: TaskStatus.succeeded,
        risk: RiskLevel.cloudWrite,
        head: 'b' * 40,
        environmentName: 'prod',
        workingDirectory: r'W:\repo\src\billing_server',
        arguments: const ['-Function', 'fengshen-cardkey'],
        createdAt: DateTime.now().toUtc(),
        startedAt: DateTime.now().toUtc(),
        finishedAt: DateTime.now().toUtc(),
        exitCode: 0,
        pid: 4321,
        logPath: logPath,
        artifacts: [
          ArtifactRef(
            kind: 'zip',
            path: r'W:\out\合集.zip',
            bytes: 1024,
            sha256: 'c' * 64,
            hashVerified: true,
          ),
        ],
      );
      failed = TaskRecord(
        id: 'task-bad',
        operationId: 'assets.install',
        target: 'local',
        status: TaskStatus.failed,
        createdAt: DateTime.now().toUtc(),
        finishedAt: DateTime.now().toUtc(),
        error: '分类缺失: fonts',
      );
      // 同步播种历史文件;异步重载放到测试体内 runAsync。
      File('${tmp.path}\\tasks.jsonl').writeAsStringSync(
        '${jsonEncode(succeeded.toJson())}\n${jsonEncode(failed.toJson())}\n',
      );
    });

    Future<void> loadHistory(WidgetTester tester) async {
      await tester.runAsync(() => app.tasks.init());
      await pumpPage(tester, HistoryPage(app: app));
    }

    testWidgets('状态与文本筛选缩小任务列表', (tester) async {
      await loadHistory(tester);
      expect(find.text('日常代码更新'), findsOneWidget);
      expect(find.text('资源安装'), findsOneWidget);

      await tester.enterText(find.byType(TextField), 'assets');
      await tester.pumpAndSettle();
      expect(find.text('日常代码更新'), findsNothing);
      expect(find.text('资源安装'), findsOneWidget);

      await tester.enterText(find.byType(TextField), '');
      await tester.pumpAndSettle();
      await tester.tap(find.text('全部'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('失败').last);
      await tester.pumpAndSettle();
      expect(find.text('日常代码更新'), findsNothing);
      expect(find.text('资源安装'), findsOneWidget);
    });

    testWidgets('详情展示执行上下文、落盘日志与产物(需求 10.5)', (tester) async {
      await loadHistory(tester);
      await tester.tap(find.text('日常代码更新'));
      await tester.pumpAndSettle();
      expect(find.text('server.prod.update'), findsOneWidget);
      expect(find.text('b' * 40), findsOneWidget);
      expect(find.text(r'W:\repo\src\billing_server'), findsOneWidget);
      expect(find.text('-Function fengshen-cardkey'), findsOneWidget);
      expect(find.text('4321'), findsOneWidget);
      // 日志来自落盘文件,FutureBuilder 需要真实 I/O 窗口。
      for (var i = 0; i < 20; i++) {
        await tester.runAsync(
            () => Future<void>.delayed(const Duration(milliseconds: 30)));
        await tester.pump(const Duration(milliseconds: 20));
        if (find.textContaining('第一行日志').evaluate().isNotEmpty) break;
      }
      expect(find.textContaining('第一行日志'), findsOneWidget);
      expect(find.textContaining('错误上下文'), findsOneWidget);
      expect(find.text(r'W:\out\合集.zip'), findsOneWidget);
      expect(find.text('哈希已核验'), findsOneWidget);
    });
  });
}