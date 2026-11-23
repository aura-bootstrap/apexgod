import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/assets.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/pages/assets_page.dart';
import 'package:fengshen_build_manager/services/manifest_roots.dart';
import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:fengshen_build_manager/settings.dart';
import 'package:fengshen_build_manager/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

class _FakeIdentity implements ProcessIdentity {
  @override
  Future<ProcessDescriptor?> inspect(int pid) async =>
      ProcessDescriptor(pid: pid);

  @override
  Future<void> terminateOwnedTree(ProcessDescriptor expected) async {}

  @override
  Future<int?> portOwner(int port) async => null;
}

class _OkPreflight implements PreflightService {
  static const _ids = [
    'repoRoot', 'powershell', 'git', 'go', 'flutter', 'python',
    'aws', 'sam', 'inno', 'modelCenterSource', 'assetsSource',
    'nativeComponentsRoot', 'scripts',
  ];

  @override
  Stream<CheckResult> checkAll(AppSettings settings) => Stream.fromIterable(
      [for (final id in _ids) CheckResult(id: id, label: id, status: CheckStatus.ok)]);

  @override
  List<CheckResult> get latest =>
      [for (final id in _ids) CheckResult(id: id, label: id, status: CheckStatus.ok)];

  @override
  Future<void> requireFor(OperationSpec spec) async {}
}

Future<void> waitUntil(bool Function() cond,
    {Duration timeout = const Duration(seconds: 15)}) async {
  final deadline = DateTime.now().add(timeout);
  while (!cond()) {
    if (DateTime.now().isAfter(deadline)) {
      throw StateError('等待条件超时');
    }
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
}

String argAfter(CommandSpec cmd, String name) {
  final index = cmd.arguments.indexOf(name);
  expect(index, greaterThanOrEqualTo(0), reason: '缺少参数 $name');
  return cmd.arguments[index + 1];
}

String categoryPath(String root, String category) =>
    '$root\\${kAssetCategoryRelativePaths[category]!.replaceAll('/', '\\')}';

const _counts = {
  'voices': 2,
  'fonts': 1,
  'template_fusion_metadata': 1,
  'template_fusion_assets': 1,
  'runtime_bins': 2,
};

void writeSourceFixture(String source, {bool withFonts = true}) {
  void put(String relative, String content) {
    final file = File('$source\\$relative');
    file.parent.createSync(recursive: true);
    file.writeAsStringSync(content);
  }

  put('voices\\a.wav', 'a');
  put('voices\\b.wav', 'b');
  put('voices\\.hidden', 'skip');
  if (withFonts) put('fonts\\f.ttf', 'f');
  put('templates\\template_fusion_metadata\\m.json', '{}');
  put('templates\\template_fusion_assets\\sub\\x.png', 'x');
  put('runtime_bins\\ffmpeg\\ffmpeg.exe', 'f');
  put('runtime_bins\\ffmpeg\\ffprobe.exe', 'p');
}

void main() {
  final repoRoot = detectRepoRoot(Directory.current.path);

  group('源码契约(读取真实脚本防漂移)', () {
    test('setup_assets_root.ps1 参数名/哨兵/五类资源/清单规则', () {
      expect(repoRoot, isNotNull, reason: '测试必须能定位仓库根');
      final script =
          File('$repoRoot\\installer\\setup_assets_root.ps1').readAsStringSync();
      expect(script.contains('[string]\$Source'), isTrue);
      expect(script.contains('[string]\$Root'), isTrue);
      expect(script.contains('[string]\$Manifest'), isTrue);
      expect(script.contains('[switch]\$NoClean'), isTrue);
      expect(script.contains('ASSETS_INSTALL_OK'), isTrue);
      for (final category in kAssetCategories) {
        expect(script.contains("'$category'"), isTrue, reason: category);
      }
      for (final dir in kAssetsClientChannels.keys) {
        expect(script.contains("'$dir'"), isTrue, reason: dir);
      }
      expect(script.contains('FENGSHEN_DATA_DIR'), isTrue);
      expect(script.contains('assets_manifest.json'), isTrue);
      expect(script.contains('.fengshen\\slicer\\'), isTrue);
      expect(script.contains('file(s)'), isTrue);
      expect(script.contains('Missing assets category:'), isTrue);
    });
  });

  group('影响预览', () {
    late Directory tmp;
    late String source;
    late String root;
    late Map<String, String> env;
    late AppSettings settings;

    setUp(() {
      tmp = Directory.systemTemp.createTempSync('bm_assets_pv_');
      source = '${tmp.path}\\assets';
      root = '${tmp.path}\\root';
      env = {
        'USERPROFILE': '${tmp.path}\\home',
        'LOCALAPPDATA': '${tmp.path}\\local',
      };
      writeSourceFixture(source, withFonts: false);
      settings = AppSettings(
          repoRoot: '${tmp.path}\\repo', assetsSource: source, assetsRoot: root);
    });

    tearDown(() {
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    test('五类资源逐行:缺失分类标红,点文件不计入,嵌套文件计入', () async {
      final preview = await AssetsPreview.inspect(settings, environment: env);
      expect(preview.rows.length, 5);
      expect(preview.rows.map((r) => r.category).toList(), kAssetCategories);
      final byName = {for (final r in preview.rows) r.category: r};
      expect(byName['voices']!.exists, isTrue);
      expect(byName['voices']!.fileCount, 2);
      expect(byName['fonts']!.exists, isFalse);
      expect(byName['fonts']!.fileCount, 0);
      expect(byName['template_fusion_assets']!.fileCount, 1);
      expect(byName['runtime_bins']!.fileCount, 2);
      expect(preview.complete, isFalse);
      expect(preview.targetRoot, root);
      for (final category in kAssetCategories) {
        expect(preview.targetDirs[category], categoryPath(root, category));
        expect(byName[category]!.targetDir, categoryPath(root, category));
        expect(byName[category]!.sourcePath, categoryPath(source, category));
      }
      expect(preview.manifestPath,
          '${env['USERPROFILE']}\\.fengshen\\slicer\\user\\assets_manifest.json');
      expect(preview.cleanMode, contains('清理'));
    });

    test('NoClean 模式语义', () async {
      final preview =
          await AssetsPreview.inspect(settings, noClean: true, environment: env);
      expect(preview.cleanMode, '保留多余与陈旧文件');
      final summary = assetsInstallSummary(preview);
      expect(summary, contains('保留多余与陈旧文件'));
      for (final category in kAssetCategories) {
        expect(summary, contains(categoryPath(root, category)));
      }
    });

    test('确认摘要列出五个目标目录与清单位置', () async {
      final preview = await AssetsPreview.inspect(settings, environment: env);
      final summary = assetsInstallSummary(preview);
      for (final category in kAssetCategories) {
        expect(summary, contains(categoryPath(root, category)));
      }
      expect(summary, contains('整体替换'));
      expect(summary, contains(preview.manifestPath));
    });

    test('Manifest 优先级:显式覆盖 > 已安装客户端 > FENGSHEN_DATA_DIR > user',
        () {
      final override = '${tmp.path}\\custom\\m.json';
      Directory('${tmp.path}\\local\\Programs\\FengshenSlicerUser')
          .createSync(recursive: true);
      final withDataDir = {...env, 'FENGSHEN_DATA_DIR': '${tmp.path}\\data'};

      expect(
          resolveAssetsManifestPaths(settings,
              manifestOverride: override, environment: withDataDir),
          [override]);
      expect(resolveAssetsManifestPaths(settings, environment: withDataDir),
          ['${env['USERPROFILE']}\\.fengshen\\slicer\\user\\assets_manifest.json']);
      expect(resolveAssetsManifestPaths(settings, environment: env),
          ['${env['USERPROFILE']}\\.fengshen\\slicer\\user\\assets_manifest.json']);

      Directory('${tmp.path}\\local\\Programs\\FengShenSlicerDev')
          .createSync(recursive: true);
      expect(resolveAssetsManifestPaths(settings, environment: withDataDir), [
        '${env['USERPROFILE']}\\.fengshen\\slicer\\user\\assets_manifest.json',
        '${env['USERPROFILE']}\\.fengshen\\slicer\\dev\\assets_manifest.json',
      ]);

      Directory('${tmp.path}\\local\\Programs').deleteSync(recursive: true);
      expect(
          resolveAssetsManifestPaths(settings,
              environment: {...env, 'FENGSHEN_DATA_DIR': '${tmp.path}\\data'}),
          ['${tmp.path}\\data\\assets_manifest.json']);
    });

    test('Source 留空时回落到仓库 assets 目录', () {
      final fallback = AppSettings(
          repoRoot: '${tmp.path}\\repo', assetsSource: '', assetsRoot: root);
      expect(resolveAssetsSource(fallback), '${tmp.path}\\repo\\assets');
      final preview = AssetsPreview.previewSync(fallback, environment: env);
      expect(preview.sourceRoot, '${tmp.path}\\repo\\assets');
      expect(preview.rows.every((r) => !r.exists), isTrue);
    });

    test('Root 留空时读取清单,原生组件目录由同一根推导', () {
      final manifest = File(
          '${env['USERPROFILE']}\\.fengshen\\slicer\\user\\assets_manifest.json')
        ..createSync(recursive: true);
      manifest.writeAsStringSync(jsonEncode({'schema': 1, 'root': root}));
      final fromManifest = AppSettings(
          repoRoot: '${tmp.path}\\repo', assetsSource: source);
      final preview = AssetsPreview.previewSync(fromManifest, environment: env);
      expect(preview.targetRoot, root);
      expect(resolveModelWeightsRoot(fromManifest, environment: env),
          '$root\\models');
      expect(resolveNativeComponentsRoot(fromManifest, environment: env),
          '$root\\runtime_bins\\model-center\\components');
    });

    test('统一清单显式覆盖与环境隔离优先于渠道目录', () {
      final overrideRoot = '${tmp.path}\\override-root';
      final override = File('${tmp.path}\\override.json')
        ..writeAsStringSync(jsonEncode({'schema': 1, 'root': overrideRoot}));
      final dataRoot = '${tmp.path}\\data-root';
      final isolated = {
        ...env,
        'FENGSHEN_ASSETS_MANIFEST': override.path,
        'FENGSHEN_DATA_DIR': dataRoot,
      };
      expect(resolveFengshenManifestRoot(environment: isolated), overrideRoot);
      expect(
          fengshenManifestCandidates(
              manifestOverride: override.path, environment: isolated),
          [override.path]);
      final fromManifest = AppSettings(
          repoRoot: '${tmp.path}\\repo', assetsSource: source);
      expect(resolveModelWeightsRoot(fromManifest, environment: isolated),
          '$overrideRoot\\models');
    });
  });

  group('安装适配器', () {
    late Directory tmp;
    late FakeProcessRunner runner;
    late AppState app;
    late String source;
    late String root;
    late String manifestPath;

    setUp(() async {
      tmp = Directory.systemTemp.createTempSync('bm_assets_in_');
      File('${tmp.path}\\settings.json')
          .writeAsStringSync(jsonEncode({'repoRoot': ''}));
      runner = FakeProcessRunner();
      app = AppState(
          dataRoot: tmp.path, runner: runner, identity: _FakeIdentity());
      await app.init();
      registerAssetsAdapters(app);
      source = '${tmp.path}\\assets';
      root = '${tmp.path}\\root';
      manifestPath = '${tmp.path}\\manifests\\assets_manifest.json';
      writeSourceFixture(source);
      app.settings = withAssetsOptions(
        AppSettings(repoRoot: '${tmp.path}\\repo'),
        assetsSource: source,
        assetsRoot: root,
        manifestOverride: manifestPath,
        noClean: false,
      );
    });

    tearDown(() async {
      await app.tasks.cancelAll();
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    Future<TaskRecord> runInstall() async {
      final record = await app.tasks.start(
        operationById('assets.install')!,
        OperationInput(params: {'root': root}, confirmed: true),
      );
      await waitUntil(() {
        final r = app.tasks.taskById(record.id);
        return r != null && !r.isActive;
      });
      return app.tasks.taskById(record.id)!;
    }

    void fakeInstall({bool sentinel = true, bool writeManifest = true}) {
      runner.onStart = (cmd, h) {
        final targetRoot = argAfter(cmd, '-Root');
        for (final entry in _counts.entries) {
          Directory(categoryPath(targetRoot, entry.key))
              .createSync(recursive: true);
          h.emit('${entry.key}: ${entry.value} file(s)');
        }
        if (writeManifest && cmd.arguments.contains('-Manifest')) {
          final m = argAfter(cmd, '-Manifest');
          File(m).parent.createSync(recursive: true);
          File(m).writeAsStringSync('{"schema":1,"entries":[]}');
          h.emit('MANIFEST $m entries=6 root=$targetRoot');
        }
        if (sentinel) h.emit('ASSETS_INSTALL_OK');
        h.exitWith(0);
      };
    }

    test('安装成功:哨兵+实际清单+分类计数,参数显式', () async {
      fakeInstall();
      final record = await runInstall();
      expect(record.status, TaskStatus.succeeded, reason: record.error);
      final cmd = runner.commands.single;
      expect(cmd.executable, 'powershell.exe');
      expect(cmd.arguments[4],
          '${app.settings.repoRoot}\\installer\\setup_assets_root.ps1');
      expect(argAfter(cmd, '-Source'), source);
      expect(argAfter(cmd, '-Root'), root);
      expect(argAfter(cmd, '-Manifest'), manifestPath);
      expect(cmd.arguments.contains('-NoClean'), isFalse);

      expect(record.artifacts.length, 1);
      final artifact = record.artifacts.single;
      expect(artifact.kind, 'assets-manifest');
      expect(artifact.path, manifestPath);
      expect(artifact.hashVerified, isTrue);
      expect(artifact.extras['categoryCounts'], _counts);
      final log = File(record.logPath).readAsStringSync();
      expect(log, contains('分类计数 voices=2'));
      expect(log, contains('清单已写入: $manifestPath'));
    });

    test('-NoClean 仅在选择保留模式时出现', () async {
      app.settings = withAssetsOptions(
        app.settings,
        assetsSource: source,
        assetsRoot: root,
        manifestOverride: manifestPath,
        noClean: true,
      );
      fakeInstall();
      final record = await runInstall();
      expect(record.status, TaskStatus.succeeded, reason: record.error);
      expect(runner.commands.single.arguments.contains('-NoClean'), isTrue);
    });

    test('未选择 NoClean 且无 Manifest 覆盖时不传相应参数', () async {
      app.settings = withAssetsOptions(
        app.settings,
        assetsSource: source,
        assetsRoot: root,
        manifestOverride: '',
        noClean: false,
      );
      // 无覆盖时清单走脚本默认规则;假脚本按 -Root 侧写入避免触碰真实用户目录。
      runner.onStart = (cmd, h) {
        expect(cmd.arguments.contains('-Manifest'), isFalse);
        expect(cmd.arguments.contains('-NoClean'), isFalse);
        for (final entry in _counts.entries) {
          h.emit('${entry.key}: ${entry.value} file(s)');
        }
        h.emit('ASSETS_INSTALL_OK');
        h.exitWith(0);
      };
      final record = await runInstall();
      // 默认清单位置由真实环境决定,此处只验证参数形态与哨兵判定路径。
      expect(record.exitCode, 0);
    });

    test('缺哨兵且日志指出失败分类 → 失败并给出分类提示', () async {
      runner.onStart = (cmd, h) {
        h.emit('voices: 2 file(s)');
        h.emit('Missing assets category: $source\\fonts');
        h.exitWith(1);
      };
      final record = await runInstall();
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('fonts'));
      expect(record.error, contains('失败分类/路径'));
      expect(record.error, contains('未完成分类'));
    });

    test('有哨兵但清单未写入 → 失败', () async {
      fakeInstall(writeManifest: false);
      final record = await runInstall();
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('清单未写入'));
    });

    test('源分类缺失 → 中止且不启动脚本', () async {
      Directory('$source\\fonts').deleteSync(recursive: true);
      fakeInstall();
      final record = await runInstall();
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('缺少资源分类'));
      expect(record.error, contains('fonts'));
      expect(runner.commands, isEmpty);
    });

    test('assets.preview 只读:成功且不创建目标目录', () async {
      final record = await app.tasks.start(
          operationById('assets.preview')!, const OperationInput());
      await waitUntil(() {
        final r = app.tasks.taskById(record.id);
        return r != null && !r.isActive;
      });
      final finished = app.tasks.taskById(record.id)!;
      expect(finished.status, TaskStatus.succeeded, reason: finished.error);
      expect(Directory(root).existsSync(), isFalse);
      final log = File(finished.logPath).readAsStringSync();
      for (final category in kAssetCategories) {
        expect(log, contains(category));
      }
      expect(runner.commands, isEmpty);
    });
  });

  group('Widget', () {
    testWidgets('AssetsPage 安装确认框列出五个目标目录与清理模式',
        (tester) async {
      final tmp = Directory.systemTemp.createTempSync('bm_assets_ui_');
      File('${tmp.path}\\settings.json')
          .writeAsStringSync(jsonEncode({'repoRoot': ''}));
      final source = '${tmp.path}\\assets';
      final root = '${tmp.path}\\root';
      writeSourceFixture(source);
      final app = AppState(
        dataRoot: tmp.path,
        runner: FakeProcessRunner(),
        identity: _FakeIdentity(),
        preflight: _OkPreflight(),
      );
      await tester.runAsync(() => app.init());
      registerAssetsAdapters(app);
      app.settings = withAssetsOptions(
        AppSettings(repoRoot: '${tmp.path}\\repo'),
        assetsSource: source,
        assetsRoot: root,
        manifestOverride: '',
        noClean: false,
      );
      addTearDown(() async {
        await app.tasks.cancelAll();
        try {
          tmp.deleteSync(recursive: true);
        } catch (_) {}
      });

      // ListView 懒构建:视口必须高到让"安装"卡进入构建范围。
      tester.view.physicalSize = const Size(1400, 1800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);
      await tester.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(body: AssetsPage(app: app)),
      ));
      await tester.pumpAndSettle();

      await tester.tap(find.text('安装资源'));
      await tester.pumpAndSettle();

      for (final category in kAssetCategories) {
        expect(find.textContaining(categoryPath(root, category)), findsWidgets,
            reason: '确认框必须列出目标目录 $category');
      }
      expect(find.textContaining('整体替换'), findsWidgets);
      expect(find.textContaining('清单写入位置'), findsWidgets);
    });
  });
}