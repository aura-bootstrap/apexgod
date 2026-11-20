import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/operations/client_ops.dart';
import 'package:fengshen_build_manager/operations/clients.dart';
import 'package:fengshen_build_manager/services/component_manifest.dart';
import 'package:fengshen_build_manager/services/process_identity.dart';
import 'package:fengshen_build_manager/services/repo_info.dart';
import 'package:fengshen_build_manager/services/resource_locks.dart';
import 'package:fengshen_build_manager/services/session_controller.dart';
import 'package:fengshen_build_manager/settings.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

class _FakeIdentity extends WindowsProcessIdentity {
  final Map<int, ProcessDescriptor> table = {};
  final List<int> terminated = [];
  void Function(int pid)? onTerminate;

  @override
  Future<ProcessDescriptor?> inspect(int pid) async => table[pid];

  @override
  Future<void> terminateOwnedTree(ProcessDescriptor expected) async {
    terminated.add(expected.pid);
    onTerminate?.call(expected.pid);
  }

  @override
  Future<int?> portOwner(int port) async => null;
}

Future<void> _waitUntil(bool Function() condition,
    {Duration timeout = const Duration(seconds: 5)}) async {
  final deadline = DateTime.now().add(timeout);
  while (!condition()) {
    if (DateTime.now().isAfter(deadline)) {
      throw StateError('等待条件超时');
    }
    await Future<void>.delayed(const Duration(milliseconds: 10));
  }
}

void main() {
  final realRepo = detectRepoRoot(Directory.current.path);

  group('源码契约(读取真实脚本防漂移)', () {
    test('build_ui.ps1 参数、哨兵与 part 布局', () {
      expect(realRepo, isNotNull);
      final script =
          File('$realRepo\\installer\\components\\build_ui.ps1').readAsStringSync();
      expect(script.contains(r'[string]$Channel'), isTrue);
      expect(script.contains(r'[string]$Version'), isTrue);
      expect(script.contains(r'[int]$Build'), isTrue);
      expect(script.contains(r'[string]$Output'), isTrue);
      expect(script.contains(r'[switch]$Clean'), isTrue);
      expect(script.contains(r'[switch]$RequireFresh'), isTrue);
      expect(script.contains(r'$RequireFresh -and -not $Clean'), isTrue);
      expect(script.contains('BUILD_UI_OK'), isTrue);
      expect(script.contains(r"Join-Path $outputRoot 'ui'"), isTrue);
      expect(script.contains("'ui/data/app.so'"), isTrue);
    });

    test('三端 make.ps1 参数与 build_installer 哨兵', () {
      for (final ch in ClientChannel.values) {
        final make = File('$realRepo\\installer\\${ch.name}_client\\make.ps1')
            .readAsStringSync();
        expect(make.contains(r'[string]$ReleaseDir'), isTrue,
            reason: '${ch.name} ReleaseDir');
        expect(make.contains(r'[string]$OutputDir'), isTrue,
            reason: '${ch.name} OutputDir');
        expect(make.contains('build_installer.ps1'), isTrue);
      }
      final installer =
          File('$realRepo\\installer\\components\\build_installer.ps1')
              .readAsStringSync();
      expect(installer.contains('BUILD_INSTALLER_OK'), isTrue);
      expect(installer.contains('Get-InstallerBaseName'), isTrue);
    });

    test('三端 setup.iss 安装包名投影版本', () {
      for (final ch in ClientChannel.values) {
        final iss = File('$realRepo\\installer\\${ch.name}_client\\setup.iss')
            .readAsStringSync();
        final match = RegExp(r'^OutputBaseFilename=([^\r\n]+)', multiLine: true)
            .firstMatch(iss);
        expect(match, isNotNull, reason: '${ch.name} OutputBaseFilename');
        expect(match!.group(1)!.endsWith('-v{#MyAppVersion}-installer'), isTrue);
      }
    });

    test('三端 UI 从 exe 同目录查找 engine.exe', () {
      for (final name in ['user_client', 'dev_client']) {
        final main = File('$realRepo\\src\\$name\\lib\\main.dart').readAsStringSync();
        expect(main.contains('engine.exe'), isTrue, reason: name);
        expect(main.contains('exeDir'), isTrue, reason: name);
      }
    });
  });

  late Directory tmp;
  late Directory repo;
  late FakeProcessRunner runner;
  late _FakeIdentity identity;
  late AppState app;

  setUp(() {
    tmp = Directory.systemTemp.createTempSync('bm_ops_data_');
    repo = Directory.systemTemp.createTempSync('bm_ops_repo_');
    runner = FakeProcessRunner();
    identity = _FakeIdentity();
    app = AppState(dataRoot: tmp.path, runner: runner, identity: identity);
    app.settings = AppSettings(repoRoot: repo.path);
    registerClientOperations(
      app,
      hotResponseTimeout: const Duration(seconds: 2),
      debugReadyTimeout: const Duration(seconds: 3),
      settleTimeout: const Duration(seconds: 3),
    );
  });

  tearDown(() async {
    await app.sessions.stopAll(force: true);
    await app.tasks.cancelAll();
    try {
      tmp.deleteSync(recursive: true);
    } catch (_) {}
    try {
      repo.deleteSync(recursive: true);
    } catch (_) {}
  });

  /// 临时 git 仓库仅供 gitHead 读取本地 HEAD;不触发任何真实构建。
  Future<String> makeGitRepo() async {
    for (final args in [
      ['init', '-q', repo.path],
      ['-C', repo.path, 'config', 'user.email', 'test@example.com'],
      ['-C', repo.path, 'config', 'user.name', 'test'],
      ['-C', repo.path, 'commit', '-q', '--allow-empty', '-m', 'init'],
    ]) {
      final result = await Process.run('git', args, runInShell: false);
      if (result.exitCode != 0) {
        throw StateError('git ${args.join(' ')} 失败: ${result.stderr}');
      }
    }
    return gitHead(repo.path);
  }

  Future<String> writeEnginePart(String head) async {
    final partDir = '${app.enginePreparer.cacheRoot}\\partA';
    Directory('$partDir\\engine').createSync(recursive: true);
    final enginePath = '$partDir\\engine\\engine.exe';
    File(enginePath).writeAsBytesSync([1, 2, 3]);
    final hash = await sha256OfFile(enginePath);
    File('$partDir\\component-manifest.json').writeAsStringSync(jsonEncode({
      'schema': 1,
      'component': 'engine',
      'channel': 'shared',
      'source_commit': head,
      'built_at_utc': DateTime.now().toUtc().toIso8601String(),
      'part_dir': 'engine',
      'artifacts': [
        {'path': 'engine/engine.exe', 'sha256': hash, 'bytes': 3},
      ],
    }));
    return hash;
  }

  void fakeFlutterMachine() {
    runner.onStart = (cmd, h) {
      if (cmd.executable != 'flutter') return;
      h.emit('[{"event":"daemon.connected","params":{"version":"1.0"}}]');
      h.emit('[{"event":"app.start","params":{"appId":"app-1"}}]');
      h.emit('[{"event":"app.started","params":{"appId":"app-1"}}]');
      h.emit('[{"event":"app.log","params":{"appId":"app-1","log":"应用日志"}}]');
    };
  }

  FakeProcessHandle handleForPid(int pid) => runner.handles[pid - 1000];

  List<FakeProcessHandle> flutterHandles() => [
        for (var i = 0; i < runner.commands.length; i++)
          if (runner.commands[i].executable == 'flutter') runner.handles[i],
      ];

  Future<int> waitForRestartRequest(FakeProcessHandle h,
      {required bool fullRestart}) async {
    int? found;
    await _waitUntil(() {
      for (final line in h.stdinText.split('\n')) {
        if (line.trim().isEmpty) continue;
        final Object? decoded;
        try {
          decoded = jsonDecode(line);
        } catch (_) {
          continue;
        }
        final Object? message =
            decoded is List && decoded.length == 1 ? decoded.single : decoded;
        if (message is Map<String, Object?> &&
            message['method'] == 'app.restart' &&
            (message['params'] as Map)['fullRestart'] == fullRestart) {
          found = message['id'] as int;
          return true;
        }
      }
      return false;
    });
    return found!;
  }

  Future<SessionRecord> startDebug(ClientChannel ch) async {
    final target = ClientTarget(ch, repo.path);
    final record = await app.sessions.start(
      SessionSpec(
        kind: SessionKind.flutterDebug,
        target: ch.name,
        locks: [clientDebugLockKey(ch)],
        workingDirectory: target.packageRoot,
      ),
      flutterDebugStarter(app, target,
          readyTimeout: const Duration(seconds: 3)),
    );
    await _waitUntil(() {
      final status = app.sessions.sessionById(record.id)?.status;
      return status == SessionStatus.running || status == SessionStatus.failed;
    });
    return app.sessions.sessionById(record.id)!;
  }

  Future<TaskRecord> runTask(String operationId,
      {bool confirmed = false}) async {
    final record = await app.tasks.start(
      operationById(operationId)!,
      OperationInput(confirmed: confirmed),
    );
    await _waitUntil(() => !app.tasks.taskById(record.id)!.isActive);
    return app.tasks.taskById(record.id)!;
  }

  group('调试会话与热操作', () {
    test('启动调试: 引擎就位、--machine 参数、appId 与就绪', () async {
      final head = await makeGitRepo();
      final hash = await writeEnginePart(head);
      fakeFlutterMachine();
      final target = ClientTarget(ClientChannel.user, repo.path);
      final session = await startDebug(ClientChannel.user);
      expect(session.status, SessionStatus.running);
      expect(session.appId, 'app-1');
      expect(session.rootPid, isNotNull);
      expect(session.pidFile,
          '${tmp.path}\\sessions\\${session.id}.pid');
      expect(Directory('${tmp.path}\\sessions').existsSync(), isTrue);
      final engine = File('${target.debugDir}\\engine.exe');
      expect(engine.existsSync(), isTrue);
      expect(await sha256OfFile(engine.path), hash);
      final cmd = runner.commands.single;
      expect(cmd.executable, 'flutter');
      expect(cmd.arguments.sublist(0, 6),
          ['run', '-d', 'windows', '--hot', '--machine', '--pid-file']);
      expect(cmd.arguments.last, session.pidFile);
      expect(cmd.workingDirectory, target.packageRoot);
      expect(app.locks.holderOf(clientDebugLockKey(ClientChannel.user)),
          session.id);
    });

    test('热重载: fullRestart=false 且匹配响应 → 成功', () async {
      final head = await makeGitRepo();
      await writeEnginePart(head);
      fakeFlutterMachine();
      await startDebug(ClientChannel.user);
      final handle = flutterHandles().single;
      final taskFuture = runTask('client.user.hotReload');
      final id = await waitForRestartRequest(handle, fullRestart: false);
      handle.emit('[{"id":$id,"result":true}]');
      final task = await taskFuture;
      expect(task.status, TaskStatus.succeeded, reason: task.error);
      expect(handle.stdinText.contains('"fullRestart":false'), isTrue);
      expect(task.remoteEffect, RemoteEffect.none);
    });

    test('热重启: fullRestart=true', () async {
      final head = await makeGitRepo();
      await writeEnginePart(head);
      fakeFlutterMachine();
      await startDebug(ClientChannel.dev);
      final handle = flutterHandles().single;
      final taskFuture = runTask('client.dev.hotRestart');
      final id = await waitForRestartRequest(handle, fullRestart: true);
      handle.emit('[{"id":$id,"result":{"code":0}}]');
      final task = await taskFuture;
      expect(task.status, TaskStatus.succeeded, reason: task.error);
      expect(handle.stdinText.contains('"fullRestart":true'), isTrue);
    });

    test('错误响应 → 任务失败', () async {
      final head = await makeGitRepo();
      await writeEnginePart(head);
      fakeFlutterMachine();
      await startDebug(ClientChannel.user);
      final handle = flutterHandles().single;
      final taskFuture = runTask('client.user.hotReload');
      final id = await waitForRestartRequest(handle, fullRestart: false);
      handle.emit('[{"id":$id,"error":"reload rejected"}]');
      final task = await taskFuture;
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('reload rejected'), isTrue);
    });

    test('无会话 → 失败并提示启动调试', () async {
      final task = await runTask('client.admin.hotReload');
      expect(task.status, TaskStatus.failed);
      expect(task.error, '该渠道没有运行中的调试会话,请先启动调试');
      expect(runner.commands, isEmpty);
    });

    test('响应超时 → 失败', () async {
      registerClientOperations(app,
          hotResponseTimeout: const Duration(milliseconds: 200));
      final head = await makeGitRepo();
      await writeEnginePart(head);
      fakeFlutterMachine();
      await startDebug(ClientChannel.user);
      final task = await runTask('client.user.hotReload');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('超时'), isTrue);
    });

    test('killRestart: 进程身份不匹配拒绝终止', () async {
      final head = await makeGitRepo();
      await writeEnginePart(head);
      fakeFlutterMachine();
      final session = await startDebug(ClientChannel.user);
      identity.table[session.rootPid!] = ProcessDescriptor(
        pid: session.rootPid!,
        executablePath: 'flutter',
        commandLine: 'flutter run -d windows (cwd=W:\\other\\repo\\src\\user_client)',
      );
      final task = await runTask('client.user.killRestart', confirmed: true);
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('进程身份不匹配,拒绝终止'), isTrue);
      expect(identity.terminated, isEmpty);
      expect(app.sessions.sessionById(session.id)!.status,
          SessionStatus.running);
    });

    test('killRestart: 所有权匹配 → 终止旧树并启动新会话', () async {
      final head = await makeGitRepo();
      await writeEnginePart(head);
      fakeFlutterMachine();
      final target = ClientTarget(ClientChannel.user, repo.path);
      final session = await startDebug(ClientChannel.user);
      final oldPid = session.rootPid!;
      identity.table[oldPid] = ProcessDescriptor(
        pid: oldPid,
        executablePath: 'flutter',
        commandLine:
            'flutter run -d windows --hot --machine (cwd=${target.packageRoot})',
      );
      identity.onTerminate = (pid) => handleForPid(pid).exitWith(-1);
      final task = await runTask('client.user.killRestart', confirmed: true);
      expect(task.status, TaskStatus.succeeded, reason: task.error);
      expect(identity.terminated, [oldPid]);
      expect(app.sessions.sessionById(session.id)!.isActive, isFalse);
      final fresh = app.sessions
          .activeSessionFor('user', SessionKind.flutterDebug);
      expect(fresh, isNotNull);
      expect(fresh!.id, isNot(session.id));
      expect(task.pid, fresh.rootPid);
      expect(flutterHandles().length, 2);
    });

    test('同端锁冲突: client:user 被占时 hotReload 拒绝启动', () async {
      app.locks.acquire(['client:user'], 'other-task');
      await expectLater(
        app.tasks.start(
            operationById('client.user.hotReload')!, const OperationInput()),
        throwsA(isA<LockConflictException>()),
      );
      app.locks.releaseAll('other-task');
    });

    test('三端独立: user 会话不阻塞 dev/admin 操作', () async {
      final head = await makeGitRepo();
      await writeEnginePart(head);
      fakeFlutterMachine();
      await startDebug(ClientChannel.user);
      final devTask = await runTask('client.dev.hotReload');
      expect(devTask.status, TaskStatus.failed);
      expect(devTask.error, '该渠道没有运行中的调试会话,请先启动调试');
      final adminTask = await runTask('client.admin.hotRestart');
      expect(adminTask.status, TaskStatus.failed);
      expect(adminTask.error.contains('请先启动调试'), isTrue);
      final handle = flutterHandles().single;
      final taskFuture = runTask('client.user.hotReload');
      final id = await waitForRestartRequest(handle, fullRestart: false);
      handle.emit('[{"id":$id,"result":true}]');
      expect((await taskFuture).status, TaskStatus.succeeded);
    });
  });

  void writeVersionJson() {
    File('${repo.path}\\version.json')
        .writeAsStringSync('{"version":"3.13.3","build":17}');
  }

  void fakeUiBuild({
    bool tamperAppSo = false,
    bool emitSentinel = true,
    String? manifestVersion,
    int? manifestBuild,
  }) {
    runner.onStart = (cmd, h) async {
      if (cmd.executable != 'powershell.exe') return;
      final args = cmd.arguments;
      if (!args.any((a) => a.endsWith('build_ui.ps1'))) return;
      String arg(String name) => args[args.indexOf(name) + 1];
      final outDir = arg('-Output');
      final chName = arg('-Channel');
      final deployed = chName == 'admin'
          ? 'fengshen_card_admin.exe'
          : 'fengshen-slicer-ui.exe';
      Directory('$outDir\\ui\\data').createSync(recursive: true);
      File('$outDir\\ui\\$deployed').writeAsBytesSync([1, 2, 3]);
      File('$outDir\\ui\\data\\app.so').writeAsBytesSync([4, 5, 6]);
      File('$outDir\\ui\\flutter_windows.dll').writeAsBytesSync([7]);
      final artifacts = <Map<String, Object?>>[];
      for (final rel in ['ui/$deployed', 'ui/data/app.so', 'ui/flutter_windows.dll']) {
        final path = '$outDir\\${rel.replaceAll('/', '\\')}';
        artifacts.add({
          'path': rel,
          'sha256': await sha256OfFile(path),
          'bytes': File(path).lengthSync(),
        });
      }
      File('$outDir\\component-manifest.json').writeAsStringSync(jsonEncode({
        'schema': 1,
        'component': 'ui',
        'channel': chName,
        'version': manifestVersion ?? arg('-Version'),
        'build': manifestBuild ?? int.parse(arg('-Build')),
        'source_commit': 'a' * 40,
        'built_at_utc': DateTime.now().toUtc().toIso8601String(),
        'part_dir': 'ui',
        'artifacts': artifacts,
      }));
      if (tamperAppSo) {
        File('$outDir\\ui\\data\\app.so').writeAsBytesSync([9, 9, 9]);
      }
      h.emit(emitSentinel ? 'BUILD_UI_OK' : '看起来成功');
      h.exitWith(0);
    };
  }

  group('Release 构建', () {
    test('成功: 哨兵 + manifest 哈希核验 → 产物登记', () async {
      writeVersionJson();
      fakeUiBuild();
      final task = await runTask('client.user.releaseBuild');
      expect(task.status, TaskStatus.succeeded, reason: task.error);
      final cmd = runner.commands.single;
      expect(cmd.executable, 'powershell.exe');
      expect(cmd.arguments.contains('-Clean'), isTrue);
      expect(cmd.arguments.contains('-RequireFresh'), isTrue);
      expect(cmd.arguments.contains('3.13.3'), isTrue);
      expect(cmd.arguments.contains('17'), isTrue);
      final outIdx = cmd.arguments.indexOf('-Output');
      final output = cmd.arguments[outIdx + 1];
      expect(output.startsWith('${tmp.path}\\tasks\\'), isTrue);
      expect(task.artifacts.map((a) => a.kind),
          containsAll(['ui-runner', 'app-so', 'manifest']));
      for (final artifact in task.artifacts) {
        expect(artifact.hashVerified, isTrue);
        expect(File(artifact.path).existsSync(), isTrue);
      }
      final runnerArtifact =
          task.artifacts.firstWhere((a) => a.kind == 'ui-runner');
      expect(runnerArtifact.path.endsWith('fengshen-slicer-ui.exe'), isTrue);
    });

    test('篡改 app.so 字节 → 哈希不符失败', () async {
      writeVersionJson();
      fakeUiBuild(tamperAppSo: true);
      final task = await runTask('client.user.releaseBuild');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('哈希不符'), isTrue);
      expect(task.artifacts, isEmpty);
    });

    test('缺完成哨兵 → 结果不一致失败', () async {
      writeVersionJson();
      fakeUiBuild(emitSentinel: false);
      final task = await runTask('client.dev.releaseBuild');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('结果不一致'), isTrue);
    });

    test('manifest 版本与 version.json 不符 → 陈旧失败', () async {
      writeVersionJson();
      fakeUiBuild(manifestVersion: '0.0.1', manifestBuild: 1);
      final task = await runTask('client.user.releaseBuild');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('陈旧 Release 产物'), isTrue);
    });

    test('构建并运行: 引擎进入 ui part 并登记 Release 会话', () async {
      final head = await makeGitRepo();
      final engineHash = await writeEnginePart(head);
      writeVersionJson();
      fakeUiBuild();
      final task = await runTask('client.user.releaseBuildRun');
      expect(task.status, TaskStatus.succeeded, reason: task.error);
      final session =
          app.sessions.activeSessionFor('user', SessionKind.releaseClient);
      expect(session, isNotNull);
      expect(session!.status, SessionStatus.running);
      expect(task.pid, session.rootPid);
      expect(app.locks.holderOf(clientLockKey(ClientChannel.user)), session.id);
      final deployedDir = session.workingDirectory;
      expect(deployedDir.endsWith('\\ui'), isTrue);
      final engine = File('$deployedDir\\engine.exe');
      expect(engine.existsSync(), isTrue);
      expect(await sha256OfFile(engine.path), engineHash);
      final exeCmd = runner.commands
          .firstWhere((c) => c.executable.endsWith('fengshen-slicer-ui.exe'));
      expect(exeCmd.workingDirectory, deployedDir);
      expect(task.artifacts.map((a) => a.kind), contains('engine'));
      final log = File(task.logPath).readAsStringSync();
      expect(log.contains('降级警告'), isTrue);
      await app.sessions.stop(session.id);
      expect(app.locks.holders, isEmpty);
    });
  });

  void writeInstallerFixtures(ClientChannel ch, {bool assembled = true}) {
    writeVersionJson();
    final target = ClientTarget(ch, repo.path);
    Directory('${repo.path}\\installer\\${ch.name}_client')
        .createSync(recursive: true);
    File(target.setupIss).writeAsStringSync(
        '[Setup]\nOutputBaseFilename=挂载生成器-${target.displayName}-v{#MyAppVersion}-installer\n');
    if (assembled) {
      final dir = Directory(
          '${repo.path}\\release\\${target.releaseSubdir.replaceAll('/', '\\')}')
        ..createSync(recursive: true);
      File('${dir.path}\\payload.txt').writeAsStringSync('x');
    }
  }

  void fakeMake(ClientChannel ch,
      {int volumes = 2, bool writeExe = true, bool emitSentinel = true}) {
    final target = ClientTarget(ch, repo.path);
    runner.onStart = (cmd, h) {
      if (cmd.executable != 'powershell.exe') return;
      if (!cmd.arguments.any((a) => a.endsWith('make.ps1'))) return;
      final args = cmd.arguments;
      final outputDir = args[args.indexOf('-OutputDir') + 1];
      Directory(outputDir).createSync(recursive: true);
      final base = '挂载生成器-${target.displayName}-v3.13.3-installer';
      if (writeExe) {
        File('$outputDir\\$base.exe').writeAsBytesSync([1, 2, 3]);
      }
      for (var i = 1; i <= volumes; i++) {
        File('$outputDir\\$base-$i.bin').writeAsBytesSync([i]);
      }
      h.emit(emitSentinel ? 'BUILD_INSTALLER_OK' : '打包完成');
      h.exitWith(0);
    };
  }

  group('Inno 打包', () {
    test('装配目录不存在 → 失败并提示先装配', () async {
      writeInstallerFixtures(ClientChannel.user, assembled: false);
      final task = await runTask('client.user.installer');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('装配目录不存在或为空,请先完成正式发版/装配'), isTrue);
      expect(runner.commands, isEmpty);
    });

    test('装配目录为空 → 失败', () async {
      writeInstallerFixtures(ClientChannel.user);
      final target = ClientTarget(ClientChannel.user, repo.path);
      File('${repo.path}\\release\\${target.releaseSubdir}\\payload.txt')
          .deleteSync();
      final task = await runTask('client.user.installer');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('装配目录不存在或为空'), isTrue);
    });

    test('user 成功: 预期文件名 + 连续分卷 + 新鲜产物', () async {
      writeInstallerFixtures(ClientChannel.user);
      fakeMake(ClientChannel.user, volumes: 2);
      final task = await runTask('client.user.installer');
      expect(task.status, TaskStatus.succeeded, reason: task.error);
      final cmd = runner.commands.single;
      expect(cmd.arguments.contains('-ReleaseDir'), isTrue);
      expect(cmd.arguments.contains('-OutputDir'), isTrue);
      final outputDir =
          cmd.arguments[cmd.arguments.indexOf('-OutputDir') + 1];
      expect(
          File('$outputDir\\挂载生成器-用户版-v3.13.3-installer.exe').existsSync(),
          isTrue);
      expect(task.artifacts.map((a) => a.kind),
          ['installer', 'installer-volume', 'installer-volume']);
      for (final artifact in task.artifacts) {
        expect(artifact.hashVerified, isTrue);
        expect(artifact.sha256, isNotEmpty);
      }
    });

    test('陈旧安装包(mtime 早于任务开始) → 失败', () async {
      writeInstallerFixtures(ClientChannel.user);
      final outputDir =
          Directory('${repo.path}\\installer\\user_client\\output')
            ..createSync(recursive: true);
      final stale =
          File('${outputDir.path}\\挂载生成器-用户版-v3.13.3-installer.exe')
            ..writeAsBytesSync([1]);
      stale.setLastModifiedSync(
          DateTime.now().subtract(const Duration(days: 1)));
      fakeMake(ClientChannel.user, volumes: 0, writeExe: false);
      final task = await runTask('client.user.installer');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('陈旧'), isTrue);
    });

    test('user 缺分卷 → 失败', () async {
      writeInstallerFixtures(ClientChannel.user);
      fakeMake(ClientChannel.user, volumes: 0);
      final task = await runTask('client.user.installer');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('缺少安装包分卷'), isTrue, reason: task.error);
    });

    test('分卷不连续 → 失败', () async {
      writeInstallerFixtures(ClientChannel.dev);
      final target = ClientTarget(ClientChannel.dev, repo.path);
      runner.onStart = (cmd, h) {
        if (!cmd.arguments.any((a) => a.endsWith('make.ps1'))) return;
        final args = cmd.arguments;
        final outputDir = args[args.indexOf('-OutputDir') + 1];
        Directory(outputDir).createSync(recursive: true);
        final base = '挂载生成器-${target.displayName}-v3.13.3-installer';
        File('$outputDir\\$base.exe').writeAsBytesSync([1]);
        File('$outputDir\\$base-1.bin').writeAsBytesSync([1]);
        File('$outputDir\\$base-3.bin').writeAsBytesSync([3]);
        h.emit('BUILD_INSTALLER_OK');
        h.exitWith(0);
      };
      final task = await runTask('client.dev.installer');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('分卷不连续'), isTrue, reason: task.error);
    });

    test('admin 单 exe 无分卷 → 成功', () async {
      writeInstallerFixtures(ClientChannel.admin);
      fakeMake(ClientChannel.admin, volumes: 0);
      final task = await runTask('client.admin.installer');
      expect(task.status, TaskStatus.succeeded, reason: task.error);
      expect(task.artifacts.single.kind, 'installer');
      expect(task.artifacts.single.path.endsWith('挂载生成器-管理版-v3.13.3-installer.exe'),
          isTrue);
    });

    test('admin 意外分卷 → 失败', () async {
      writeInstallerFixtures(ClientChannel.admin);
      fakeMake(ClientChannel.admin, volumes: 1);
      final task = await runTask('client.admin.installer');
      expect(task.status, TaskStatus.failed);
      expect(task.error.contains('不应包含分卷'), isTrue, reason: task.error);
    });
  });
}