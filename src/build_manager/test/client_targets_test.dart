import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/clients.dart';
import 'package:fengshen_build_manager/services/client_runtime_preparer.dart';
import 'package:fengshen_build_manager/services/component_manifest.dart';
import 'package:fengshen_build_manager/services/resource_locks.dart';
import 'package:fengshen_build_manager/settings.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

void main() {
  final repoRoot = detectRepoRoot(Directory.current.path);

  group('源码契约(读取真实脚本防漂移)', () {
    test('矩阵脚本与 ClientTarget 一致', () {
      expect(repoRoot, isNotNull, reason: '测试必须能定位仓库根');
      final matrix =
          File('$repoRoot\\installer\\components\\component_matrix.ps1')
              .readAsStringSync();
      for (final ch in ClientChannel.values) {
        final target = clientTarget(repoRoot!, ch);
        expect(matrix.contains("FrontendDir = Join-Path \$repo 'src/${ch.name}_client'"),
            isTrue, reason: '${ch.name} FrontendDir');
        expect(matrix.contains("'${target.runnerExeName}.exe'"), isTrue,
            reason: '${ch.name} SourceUiName');
        expect(matrix.contains("'${target.deployedUiName}'"), isTrue,
            reason: '${ch.name} DeployedUiName');
        expect(matrix.contains("'${target.releaseSubdir}'"), isTrue,
            reason: '${ch.name} ReleaseSubdir');
        expect(
            matrix.contains(
                "FlutterReleaseDir = Join-Path \$repo 'src/${ch.name}_client/build/windows/x64/runner/Release'"),
            isTrue,
            reason: '${ch.name} FlutterReleaseDir');
        expect(File(target.makeScript).existsSync(), isTrue,
            reason: '${ch.name} make.ps1');
      }
      expect(clientTarget(repoRoot!, ClientChannel.admin).releaseSubdir,
          'admin_client',
          reason: '管理版仅发布 Windows，不再保留额外 windows 目录层级');
    });

    test('三端 CMake BINARY_NAME 与 runnerExeName 一致', () {
      for (final ch in ClientChannel.values) {
        final target = clientTarget(repoRoot!, ch);
        final cmake =
            File('${target.packageRoot}\\windows\\CMakeLists.txt')
                .readAsStringSync();
        expect(cmake.contains('set(BINARY_NAME "${target.runnerExeName}")'),
            isTrue, reason: '${ch.name} BINARY_NAME');
      }
    });

    test('组件集合与矩阵 Get-ChannelComponents 一致', () {
      final matrix =
          File('$repoRoot\\installer\\components\\component_matrix.ps1')
              .readAsStringSync();
      for (final ch in ClientChannel.values) {
        final target = clientTarget(repoRoot!, ch);
        final line = RegExp("'${ch.name}' \\{ return @\\(([^)]+)\\) \\}")
            .firstMatch(matrix);
        expect(line, isNotNull, reason: '${ch.name} 组件行');
        final declared = line!
            .group(1)!
            .split(',')
            .map((s) => s.trim().replaceAll("'", ''))
            .toList();
        expect(target.components, declared, reason: '${ch.name} 组件集合');
      }
    });

    test('build_engine.ps1 参数与哨兵契约', () {
      final script =
          File('$repoRoot\\installer\\components\\build_engine.ps1')
              .readAsStringSync();
      expect(script.contains('[string]\$Channel'), isTrue);
      expect(script.contains('[string]\$Output'), isTrue);
      expect(script.contains('BUILD_ENGINE_OK'), isTrue);
      expect(script.contains("'engine/engine.exe'"), isTrue);
      // manifest 文件名由 component_manifest.ps1 统一定义。
      final manifestScript =
          File('$repoRoot\\installer\\components\\component_manifest.ps1')
              .readAsStringSync();
      expect(manifestScript.contains("'component-manifest.json'"), isTrue);
      expect(manifestScript.contains('source_commit'), isTrue);
    });
  });

  group('ClientRuntimePreparer', () {
    late Directory tmp;
    late FakeProcessRunner runner;
    late ResourceLockManager locks;
    late ClientRuntimePreparer preparer;
    const headA = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
    const headB = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';

    setUp(() {
      tmp = Directory.systemTemp.createTempSync('bm_engine_');
      runner = FakeProcessRunner();
      locks = ResourceLockManager();
      preparer = ClientRuntimePreparer(
        runner: runner,
        locks: locks,
        dataRoot: tmp.path,
      );
    });

    tearDown(() {
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    ClientTarget target(ClientChannel ch) =>
        ClientTarget(ch, repoRoot ?? tmp.path);

    Future<String> writePart(String dirName, String head, List<int> bytes) async {
      final partDir = '${preparer.cacheRoot}\\$dirName';
      final engineDir = Directory('$partDir\\engine')
        ..createSync(recursive: true);
      final enginePath = '${engineDir.path}\\engine.exe';
      File(enginePath).writeAsBytesSync(bytes);
      final hash = await sha256OfFile(enginePath);
      File('$partDir\\component-manifest.json').writeAsStringSync(jsonEncode({
        'schema': 1,
        'component': 'engine',
        'channel': 'shared',
        'source_commit': head,
        'built_at_utc': DateTime.now().toUtc().toIso8601String(),
        'part_dir': 'engine',
        'artifacts': [
          {'path': 'engine/engine.exe', 'sha256': hash, 'bytes': bytes.length},
        ],
      }));
      return hash;
    }

    void fakeBuildSuccess(String head, {String sentinel = 'BUILD_ENGINE_OK'}) {
      runner.onStart = (cmd, h) async {
        final outIdx = cmd.arguments.indexOf('-Output');
        final outDir = cmd.arguments[outIdx + 1];
        final engineDir = Directory('$outDir\\engine')
          ..createSync(recursive: true);
        final bytes = [9, 9, 9];
        File('${engineDir.path}\\engine.exe').writeAsBytesSync(bytes);
        final hash = await sha256OfFile('${engineDir.path}\\engine.exe');
        File('$outDir\\component-manifest.json').writeAsStringSync(jsonEncode({
          'schema': 1,
          'component': 'engine',
          'channel': 'shared',
          'source_commit': head,
          'built_at_utc': DateTime.now().toUtc().toIso8601String(),
          'part_dir': 'engine',
          'artifacts': [
            {
              'path': 'engine/engine.exe',
              'sha256': hash,
              'bytes': bytes.length,
            },
          ],
        }));
        h.emit(sentinel);
        h.exitWith(0);
      };
    }

    test('HEAD 匹配且哈希通过 → 复用,不触发构建', () async {
      final hash = await writePart('partA', headA, [1, 2, 3]);
      final targetDir = '${tmp.path}\\run\\dev\\Debug';
      final prep = await preparer.prepare(
        target: target(ClientChannel.dev),
        head: headA,
        targetDir: targetDir,
        owner: 'task-1',
      );
      expect(prep.reused, isTrue);
      expect(runner.commands, isEmpty);
      expect(prep.sha256, hash);
      expect(File('$targetDir\\engine.exe').existsSync(), isTrue);
      expect(await sha256OfFile('$targetDir\\engine.exe'), hash);
      expect(locks.holders, isEmpty);
    });

    test('缓存哈希被篡改 → 拒绝复用并重建', () async {
      await writePart('partA', headA, [1, 2, 3]);
      File('${preparer.cacheRoot}\\partA\\engine\\engine.exe')
          .writeAsBytesSync([4, 5, 6]);
      fakeBuildSuccess(headA);
      final prep = await preparer.prepare(
        target: target(ClientChannel.user),
        head: headA,
        targetDir: '${tmp.path}\\run\\user',
        owner: 'task-1',
      );
      expect(prep.reused, isFalse);
      expect(runner.commands.length, 1);
      expect(runner.commands.single.arguments.contains('-Channel'), isTrue);
      expect(runner.commands.single.arguments.contains('user'), isTrue);
    });

    test('陈旧 commit part 拒绝复用', () async {
      await writePart('partOld', headB, [1]);
      fakeBuildSuccess(headA);
      final prep = await preparer.prepare(
        target: target(ClientChannel.dev),
        head: headA,
        targetDir: '${tmp.path}\\run\\dev',
        owner: 'task-1',
      );
      expect(prep.reused, isFalse);
      expect(runner.commands.length, 1);
    });

    test('构建失败/缺哨兵 → 抛错且不复制', () async {
      runner.onStart = (cmd, h) {
        h.emit('看起来成功');
        h.exitWith(0); // 缺 BUILD_ENGINE_OK 哨兵
      };
      await expectLater(
        preparer.prepare(
          target: target(ClientChannel.dev),
          head: headA,
          targetDir: '${tmp.path}\\run\\dev',
          owner: 'task-1',
        ),
        throwsA(isA<EnginePreparationException>()),
      );
      expect(File('${tmp.path}\\run\\dev\\engine.exe').existsSync(), isFalse);
      expect(locks.holders, isEmpty);
    });

    test('三端复制隔离且哈希一致', () async {
      final hash = await writePart('partA', headA, [7, 7, 7]);
      final preps = <EnginePreparation>[];
      for (final ch in ClientChannel.values) {
        preps.add(await preparer.prepare(
          target: target(ch),
          head: headA,
          targetDir: '${tmp.path}\\run\\${ch.name}',
          owner: 'task-${ch.name}',
        ));
      }
      for (final prep in preps) {
        expect(prep.sha256, hash);
        expect(await sha256OfFile(prep.targetPath), hash);
      }
      expect(preps.map((p) => p.targetPath).toSet().length, 3);
      expect(runner.commands, isEmpty);
    });

    test('共享引擎并发构建锁:同一时刻只有一个构建', () async {
      var active = 0;
      var maxActive = 0;
      runner.onStart = (cmd, h) async {
        active++;
        maxActive = active > maxActive ? active : maxActive;
        final outIdx = cmd.arguments.indexOf('-Output');
        final outDir = cmd.arguments[outIdx + 1];
        final head = cmd.arguments.contains('user') ? headA : headB;
        final engineDir = Directory('$outDir\\engine')
          ..createSync(recursive: true);
        File('${engineDir.path}\\engine.exe').writeAsBytesSync([1]);
        final hash = await sha256OfFile('${engineDir.path}\\engine.exe');
        File('$outDir\\component-manifest.json').writeAsStringSync(jsonEncode({
          'schema': 1,
          'component': 'engine',
          'channel': 'shared',
          'source_commit': head,
          'built_at_utc': DateTime.now().toUtc().toIso8601String(),
          'part_dir': 'engine',
          'artifacts': [
            {'path': 'engine/engine.exe', 'sha256': hash, 'bytes': 1},
          ],
        }));
        await Future<void>.delayed(const Duration(milliseconds: 120));
        active--;
        h.emit('BUILD_ENGINE_OK');
        h.exitWith(0);
      };
      final futures = [
        preparer.prepare(
          target: target(ClientChannel.user),
          head: headA,
          targetDir: '${tmp.path}\\run\\user',
          owner: 'task-user',
        ),
        preparer.prepare(
          target: target(ClientChannel.dev),
          head: headB,
          targetDir: '${tmp.path}\\run\\dev',
          owner: 'task-dev',
        ),
      ];
      final results = await Future.wait(futures);
      expect(results.length, 2);
      expect(runner.commands.length, 2);
      expect(maxActive, 1);
      expect(locks.holders, isEmpty);
    }, timeout: const Timeout(Duration(seconds: 30)));
  });
}