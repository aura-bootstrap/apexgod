import 'dart:convert';
import 'dart:io';

import 'package:archive/archive.dart';
import 'package:crypto/crypto.dart';
import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/release.dart';
import 'package:fengshen_build_manager/pages/release_page.dart';
import 'package:fengshen_build_manager/services/component_manifest.dart';
import 'package:fengshen_build_manager/services/repo_info.dart';
import 'package:fengshen_build_manager/theme.dart';
import 'package:fengshen_build_manager/widgets/common.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

const String kVersion = '3.99.0';
const int kBuild = 1;

Future<void> _git(List<String> args) async {
  final result = await Process.run('git', args, runInShell: false);
  if (result.exitCode != 0) {
    throw StateError('git ${args.join(' ')} 失败: ${result.stderr}');
  }
}

/// 临时真实 git 仓库(r3、干净、无 tag);git 写入仅发生在临时目录。
Future<String> _initGitRepo(String path) async {
  Directory(path).createSync(recursive: true);
  final init =
      await Process.run('git', ['init', '-b', 'r3', path], runInShell: false);
  if (init.exitCode != 0) {
    await _git(['init', path]);
  }
  await _git(['-C', path, 'config', 'user.email', 'bm-test@example.com']);
  await _git(['-C', path, 'config', 'user.name', 'BM Test']);
  // 与真实仓库一致:release/ 产物目录不入库,发布后工作区仍须干净。
  File('$path\\.gitignore').writeAsStringSync('release/\n');
  File('$path\\version.json')
      .writeAsStringSync('{"version":"$kVersion","build":$kBuild}');
  await _git(['-C', path, 'add', 'version.json', '.gitignore']);
  await _git(['-C', path, 'commit', '-m', 'init']);
  await _git(['-C', path, 'branch', '-M', 'r3']);
  return path;
}

Future<String> _writeFixture(String repo, String head) async {
  final dir =
      '$repo\\release\\v3\\${releaseFinalDirName(kVersion, kBuild, head)}';
  Directory(dir).createSync(recursive: true);
  final archive = Archive();
  final channels = <Map<String, Object?>>[];
  final entries = <String, List<int>>{};
  for (final ch in const ['user', 'dev', 'admin']) {
    final base = 'fengshen-$ch-v$kVersion-installer';
    final names = [
      '$base.exe',
      if (ch != 'admin') '$base-1.bin',
    ];
    final artifacts = <Map<String, Object?>>[];
    for (final name in names) {
      final bytes = utf8.encode('fake $ch artifact $name');
      entries['output/$ch/$name'] = bytes;
      artifacts.add({
        'path': 'output/$ch/$name',
        'size_bytes': bytes.length,
        'sha256': sha256.convert(bytes).toString(),
      });
    }
    channels.add({
      'channel': ch,
      'source_commit': head,
      'components': const [],
      'artifacts': artifacts,
    });
  }
  final manifestText = jsonEncode({
    'version': kVersion,
    'build': kBuild,
    'source_commit': head,
    'channels': channels,
  });
  archive.addFile(ArchiveFile.string('manifest.json', manifestText));
  for (final entry in entries.entries) {
    archive.addFile(ArchiveFile.bytes(entry.key, entry.value));
  }
  File('$dir\\${releaseZipName(kVersion, kBuild)}')
      .writeAsBytesSync(ZipEncoder().encode(archive));
  File('$dir\\manifest.json').writeAsStringSync(manifestText);
  return dir;
}

void _wireRunner(
  FakeProcessRunner runner,
  String repo,
  String head, {
  bool holdOpen = false,
}) {
  final makeAll = '$repo\\installer\\make_all.ps1';
  runner.onStart = (cmd, h) async {
    if (cmd.arguments.contains(makeAll)) {
      final dir = await _writeFixture(repo, head);
      h.emit('Component parts: C:\\Temp\\fsv3p-${head.substring(0, 12)}');
      h.emit('== user: ui, engine, resource_center, model_center, model_weights');
      h.emit('BUILD_UI_OK');
      h.emit('ASSEMBLE_CHANNEL_OK');
      h.emit('BUILD_INSTALLER_OK');
      h.emit('== dev: ui, engine, resource_center, model_center, model_weights, dev_server');
      h.emit('== admin: ui, engine');
      h.emit('Version projections OK: v$kVersion+$kBuild');
      h.emit('V3 release group ready: $dir');
      if (!holdOpen) h.exitWith(0);
    } else if (cmd.arguments.any((a) => a.endsWith('version.ps1'))) {
      h.emit('Version projections OK: v$kVersion+$kBuild');
      h.exitWith(0);
    } else {
      h.exitWith(0);
    }
  };
}

void main() {
  late Directory tmp;
  late FakeProcessRunner runner;
  AppState? app;

  setUp(() {
    tmp = Directory.systemTemp.createTempSync('bm_release_page_');
    runner = FakeProcessRunner();
    app = null;
  });

  tearDown(() async {
    await app?.tasks.cancelAll();
    await Future<void>.delayed(const Duration(milliseconds: 30));
    try {
      tmp.deleteSync(recursive: true);
    } catch (_) {}
  });

  Future<AppState> makeApp(String repo) async {
    File('${tmp.path}${Platform.pathSeparator}settings.json')
        .writeAsStringSync(jsonEncode({'schema': 1, 'repoRoot': repo}));
    final state = AppState(dataRoot: tmp.path, runner: runner);
    await state.init();
    registerReleaseAdapters(state);
    return state;
  }

  Future<void> pumpPage(WidgetTester tester) async {
    tester.view.physicalSize = const Size(1280, 2200);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ReleasePage(app: app!)),
    ));
    await tester.pump();
  }

  Future<void> realWait(WidgetTester tester, [int ms = 120]) async {
    await tester
        .runAsync(() => Future<void>.delayed(Duration(milliseconds: ms)));
    // 推进假时钟以触发 FakeProcessRunner 的 1ms onStart 定时器。
    await tester.pump(const Duration(milliseconds: 20));
  }

  Future<void> waitForGates(WidgetTester tester) async {
    for (var i = 0; i < 40; i++) {
      await realWait(tester);
      if (find.text('门禁评估中…').evaluate().isEmpty) return;
    }
  }

  Future<void> openDialog(WidgetTester tester) async {
    await tester.tap(find.text('开始正式发版'));
    await tester.pumpAndSettle();
    expect(find.byType(Dialog), findsOneWidget);
  }

  Future<void> tapConfirm(WidgetTester tester) async {
    final target = find.widgetWithText(FilledButton, '确认执行');
    expect(target, findsOneWidget);
    await tester.tap(target);
    await tester.pump();
  }

  Future<TaskRecord> waitForFinish(WidgetTester tester) async {
    for (var i = 0; i < 100; i++) {
      await realWait(tester, 60);
      final done = app!.tasks.history
          .where((r) => r.operationId == 'release.formal' && !r.isActive)
          .firstOrNull;
      if (done != null) {
        // 完成通知在收尾落盘/关闭日志之后才发;等页面真正切到结果卡。
        for (var j = 0; j < 40; j++) {
          if (find.text('发布结果').evaluate().isNotEmpty ||
              find.text('发布失败').evaluate().isNotEmpty ||
              find.text('发布已取消').evaluate().isNotEmpty) {
            break;
          }
          await realWait(tester);
        }
        return done;
      }
    }
    throw StateError('发布任务未在限时内结束');
  }

  testWidgets('门禁失败展示问题且禁止启动', (tester) async {
    final repo = '${tmp.path}\\nogit';
    Directory(repo).createSync(recursive: true);
    app = (await tester.runAsync(() => makeApp(repo)))!;
    _wireRunner(runner, repo, 'a' * 40);
    await pumpPage(tester);
    await waitForGates(tester);
    expect(find.textContaining('读取 Git 信息失败'), findsWidgets);
    expect(find.textContaining('门禁未通过,禁止出包'), findsOneWidget);
    expect(find.byType(OperationButton), findsNothing);
    final button = tester.widget<FilledButton>(
      find.widgetWithText(FilledButton, '开始正式发版'),
    );
    expect(button.onPressed, isNull);
  });

  testWidgets('门禁通过:确认摘要含版本与 HEAD,结果表渲染哈希复核徽章', (tester) async {
    final repo =
        (await tester.runAsync(() => _initGitRepo('${tmp.path}\\repo')))!;
    final head = (await tester.runAsync(() => gitHead(repo)))!;
    expect(head, matches(RegExp(r'^[0-9a-f]{40}$')));
    app = (await tester.runAsync(() => makeApp(repo)))!;
    _wireRunner(runner, repo, head);
    await pumpPage(tester);
    await waitForGates(tester);
    expect(find.text('r3(要求 r3)'), findsOneWidget);
    expect(find.textContaining(kVersion), findsWidgets);
    expect(find.byType(OperationButton), findsOneWidget);

    await openDialog(tester);
    expect(find.textContaining(head), findsWidgets);
    expect(find.textContaining('v$kVersion+$kBuild'), findsWidgets);
    expect(find.textContaining('不提交、不推送、不打 tag'), findsWidgets);
    await tapConfirm(tester);

    final finished = await waitForFinish(tester);
    expect(finished.status, TaskStatus.succeeded, reason: finished.error);
    expect(finished.remoteEffect, RemoteEffect.none);
    await realWait(tester);
    expect(
      find.textContaining(releaseZipName(kVersion, kBuild)),
      findsWidgets,
    );
    expect(find.text('哈希已复核'), findsWidgets);
    expect(find.text('未复核'), findsNothing);
    expect(find.text('打开目录'), findsOneWidget);
    final zip = finished.artifacts.where((a) => a.kind == 'zip').single;
    final diskSha = (await tester.runAsync(() => sha256OfFile(zip.path)))!;
    expect(zip.sha256, diskSha);
    expect(find.textContaining(zip.sha256), findsWidgets);
  });

  testWidgets('运行中展示发版进行中横幅、阶段与实时日志', (tester) async {
    final repo =
        (await tester.runAsync(() => _initGitRepo('${tmp.path}\\repo')))!;
    final head = (await tester.runAsync(() => gitHead(repo)))!;
    app = (await tester.runAsync(() => makeApp(repo)))!;
    _wireRunner(runner, repo, head, holdOpen: true);
    await pumpPage(tester);
    await waitForGates(tester);
    await openDialog(tester);
    await tapConfirm(tester);
    for (var i = 0; i < 40; i++) {
      await realWait(tester, 60);
      if (find.textContaining('发布集合就绪').evaluate().isNotEmpty) break;
    }
    expect(find.text('发版进行中'), findsWidgets);
    expect(find.textContaining('当前阶段:'), findsOneWidget);
    expect(find.textContaining('发布集合就绪'), findsWidgets);
    expect(find.byType(LogViewer), findsOneWidget);
    expect(find.text('开始正式发版'), findsNothing);
    runner.handles.last.exitWith(0);
    final finished = await waitForFinish(tester);
    expect(finished.status, TaskStatus.succeeded, reason: finished.error);
  });

  testWidgets('SkipComponents 勾选后确认摘要含风险提示并转发组件数组', (tester) async {
    final repo =
        (await tester.runAsync(() => _initGitRepo('${tmp.path}\\repo')))!;
    final head = (await tester.runAsync(() => gitHead(repo)))!;
    app = (await tester.runAsync(() => makeApp(repo)))!;
    _wireRunner(runner, repo, head);
    await pumpPage(tester);
    await waitForGates(tester);
    await tester.tap(find.byType(CheckboxListTile));
    await tester.pump();
    await openDialog(tester);
    expect(find.textContaining('SkipComponents: 是'), findsWidgets);
    expect(find.textContaining('复用既有组件产物'), findsWidgets);
    await tapConfirm(tester);
    final finished = await waitForFinish(tester);
    expect(finished.status, TaskStatus.succeeded, reason: finished.error);
    final cmd = runner.commands.last;
    expect(cmd.arguments, contains('$repo\\installer\\make_all.ps1'));
    for (final component in kReleaseSkipComponents) {
      expect(cmd.arguments, contains(component));
    }
  });
}