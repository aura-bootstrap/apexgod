import 'dart:convert';
import 'dart:io';

import 'package:archive/archive.dart';
import 'package:crypto/crypto.dart';
import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/operations/release.dart';
import 'package:fengshen_build_manager/services/component_manifest.dart';
import 'package:fengshen_build_manager/services/repo_info.dart';
import 'package:fengshen_build_manager/services/resource_locks.dart';
import 'package:fengshen_build_manager/settings.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_process.dart';

const String kHead = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
const String kHead2 = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';
const String kVersion = '3.99.0';
const int kBuild = 1;

class _ProbeState {
  String head = kHead;
  String branch = 'r3';
  List<String> status = [];
  String? tag = 'v3.13.3';
  String version = kVersion;
  int build = kBuild;
  bool projections = true;
}

ReleaseProbes _probesFor(_ProbeState s) => ReleaseProbes(
      gitInfo: (_) async => GitInfo(
        head: s.head,
        branch: s.branch,
        dirty: s.status.isNotEmpty,
        statusLines: s.status,
      ),
      latestTag: (_) async => s.tag,
      version: (_) async =>
          VersionInfo(version: s.version, build: s.build, raw: ''),
      projectionsOk: (_) async => s.projections,
    );

/// 假 make_all 的最终产物夹具:三端安装包 + user/dev 分卷 + manifest + 合集 ZIP。
Future<String> _writeFixture(
  String repo,
  String head, {
  bool tamperInstaller = false,
  bool wrongCommit = false,
  bool missingVolume = false,
}) async {
  final commit = wrongCommit ? kHead2 : head;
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
      if (ch != 'admin' && !(missingVolume && ch == 'user')) '$base-1.bin',
    ];
    final artifacts = <Map<String, Object?>>[];
    for (final name in names) {
      final bytes = utf8.encode('fake $ch artifact $name');
      final entryPath = 'output/$ch/$name';
      entries[entryPath] = bytes;
      artifacts.add({
        'path': entryPath,
        'size_bytes': bytes.length,
        'sha256': sha256.convert(bytes).toString(),
      });
    }
    channels.add({
      'channel': ch,
      'source_commit': commit,
      'components': const [],
      'artifacts': artifacts,
    });
  }
  final manifest = <String, Object?>{
    'version': kVersion,
    'build': kBuild,
    'source_commit': commit,
    'channels': channels,
  };
  final manifestText = jsonEncode(manifest);
  archive.addFile(ArchiveFile.string('manifest.json', manifestText));
  for (final entry in entries.entries) {
    var bytes = entry.value;
    if (tamperInstaller && entry.key == 'output/user/fengshen-user-v$kVersion-installer.exe') {
      bytes = [...bytes, 0];
    }
    archive.addFile(ArchiveFile.bytes(entry.key, bytes));
  }
  File('$dir\\${releaseZipName(kVersion, kBuild)}')
      .writeAsBytesSync(ZipEncoder().encode(archive));
  File('$dir\\manifest.json').writeAsStringSync(manifestText);
  return dir;
}

void _wireMakeAll(
  FakeProcessRunner runner,
  String repo,
  _ProbeState state, {
  bool tamperInstaller = false,
  bool wrongCommit = false,
  bool missingVolume = false,
  bool omitSentinel = false,
  int exitCode = 0,
  bool holdOpen = false,
  void Function()? afterWrite,
}) {
  final makeAll = '$repo\\installer\\make_all.ps1';
  runner.onStart = (cmd, h) async {
    if (cmd.arguments.contains(makeAll)) {
      final dir = await _writeFixture(
        repo,
        state.head,
        tamperInstaller: tamperInstaller,
        wrongCommit: wrongCommit,
        missingVolume: missingVolume,
      );
      afterWrite?.call();
      h.emit('Component parts: C:\\Temp\\fsv3p-${kHead.substring(0, 12)}');
      h.emit('== user: ui, engine, resource_center, model_center, model_weights');
      h.emit('BUILD_UI_OK');
      h.emit('BUILD_ENGINE_OK');
      h.emit('ASSEMBLE_CHANNEL_OK');
      h.emit('BUILD_INSTALLER_OK');
      h.emit('== dev: ui, engine, resource_center, model_center, model_weights, dev_server');
      h.emit('BUILD_DEV_SERVER_OK');
      h.emit('== admin: ui, engine');
      h.emit('Version projections OK: v$kVersion+$kBuild');
      if (!omitSentinel) h.emit('V3 release group ready: $dir');
      if (!holdOpen) h.exitWith(exitCode);
    } else if (cmd.arguments.any((a) => a.endsWith('version.ps1'))) {
      h.emit('Version projections OK: v$kVersion+$kBuild');
      h.exitWith(0);
    } else {
      h.exitWith(0);
    }
  };
}

/// runner 中出现的 git 命令必须全部只读;禁止任何分发/上传类可执行文件。
void _expectNoGitWrites(FakeProcessRunner runner, String repo) {
  bool readOnly(List<String> args) {
    if (args.isEmpty) return false;
    switch (args.first) {
      case 'rev-parse':
      case 'status':
        return true;
      case 'tag':
        return args.contains('--list') || args.contains('-l');
      case 'branch':
        return args.contains('--show-current') ||
            args.contains('--list') ||
            args.contains('-a');
      default:
        return false;
    }
  }

  for (final cmd in runner.commands) {
    final exe = cmd.executable.toLowerCase();
    expect(exe.contains('aws'), isFalse, reason: '禁止分发/上传: ${cmd.display}');
    if (exe == 'git' || exe.endsWith('\\git.exe') || exe.endsWith('/git.exe')) {
      var args = cmd.arguments;
      if (args.length >= 2 && args[0] == '-C') {
        args = args.sublist(2);
      }
      expect(readOnly(args), isTrue, reason: 'git 写命令被禁止: ${cmd.display}');
    }
    for (final arg in cmd.arguments) {
      expect(arg, isNot('push'));
      expect(arg, isNot('commit'));
      expect(arg, isNot('checkout'));
      expect(arg, isNot('reset'));
    }
  }
}

void main() {
  late Directory tmp;
  late String repo;
  late FakeProcessRunner runner;
  late AppState app;
  late _ProbeState state;
  late ReleaseOptions options;

  setUp(() async {
    tmp = Directory.systemTemp.createTempSync('bm_release_');
    repo = '${tmp.path}\\repo';
    Directory(repo).createSync(recursive: true);
    File('${tmp.path}${Platform.pathSeparator}settings.json')
        .writeAsStringSync(jsonEncode({'schema': 1, 'repoRoot': repo}));
    runner = FakeProcessRunner();
    app = AppState(dataRoot: tmp.path, runner: runner);
    await app.init();
    state = _ProbeState();
    options = ReleaseOptions();
    registerReleaseAdapters(
      app,
      options: options,
      gates: ReleaseGates(probes: _probesFor(state)),
    );
  });

  tearDown(() async {
    await app.tasks.cancelAll();
    await Future<void>.delayed(const Duration(milliseconds: 30));
    try {
      tmp.deleteSync(recursive: true);
    } catch (_) {}
  });

  final spec = operationById('release.formal')!;

  Future<TaskRecord> startAndSettle({bool skip = false}) async {
    options.skipComponents = skip;
    final record = await app.tasks.start(
      spec,
      OperationInput(
        params: {'skipComponents': skip ? 'true' : 'false', 'head': state.head},
        confirmed: true,
      ),
    );
    for (var i = 0; i < 600; i++) {
      final current = app.tasks.taskById(record.id)!;
      if (!current.isActive) {
        // 收尾(历史落盘/锁释放/日志 flush)在记录置为结束后异步完成。
        await Future<void>.delayed(const Duration(milliseconds: 50));
        return app.tasks.taskById(record.id)!;
      }
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    throw StateError('发布任务未在限时内结束');
  }

  group('门禁二次复核', () {
    test('脏工作区(含未跟踪)拒绝启动,且不发起任何命令', () async {
      state.status = ['?? untracked.txt'];
      _wireMakeAll(runner, repo, state);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('门禁'));
      expect(finished.error, contains('工作区不干净'));
      expect(runner.commands, isEmpty);
      expect(app.locks.holders, isEmpty);
    });

    test('非 r3 分支拒绝启动', () async {
      state.branch = 'main';
      _wireMakeAll(runner, repo, state);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('r3'));
      expect(runner.commands, isEmpty);
    });

    test('版本未高于最新 tag(含同版本)拒绝启动', () async {
      state.version = '3.13.3';
      _wireMakeAll(runner, repo, state);
      final same = await startAndSettle();
      expect(same.status, TaskStatus.failed);
      expect(same.error, contains('未高于最新正式 tag'));
      expect(runner.commands, isEmpty);
      state.version = '3.12.0';
      final lower = await startAndSettle();
      expect(lower.status, TaskStatus.failed);
      expect(runner.commands, isEmpty);
    });

    test('投影校验失败拒绝启动', () async {
      state.projections = false;
      _wireMakeAll(runner, repo, state);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('投影'));
      expect(runner.commands, isEmpty);
    });
  });

  group('锁排他', () {
    test('客户端锁持有时 release.formal 无法启动', () async {
      _wireMakeAll(runner, repo, state);
      app.locks.acquire(['client:user'], 'other-task');
      // 异步抛错须用 expectLater 等待;expect 不会 await 闭包的 Future。
      await expectLater(
        app.tasks.start(spec, const OperationInput(confirmed: true)),
        throwsA(isA<LockConflictException>()),
      );
      expect(runner.commands, isEmpty);
      app.locks.releaseAll('other-task');
    });

    test('发布进行中拒绝一切其他锁,结束后释放', () async {
      _wireMakeAll(runner, repo, state, holdOpen: true);
      final record = await app.tasks.start(
        spec,
        OperationInput(params: {'head': state.head}, confirmed: true),
      );
      for (var i = 0; i < 200; i++) {
        if (app.locks.holderOf(ResourceLockManager.repoReleaseKey) != null) {
          break;
        }
        await Future<void>.delayed(const Duration(milliseconds: 10));
      }
      expect(app.locks.holderOf(ResourceLockManager.repoReleaseKey), record.id);
      for (var i = 0; i < 200 && runner.handles.isEmpty; i++) {
        await Future<void>.delayed(const Duration(milliseconds: 10));
      }
      expect(
        () => app.locks.acquire(['client:user'], 'other-task'),
        throwsA(isA<LockConflictException>()),
      );
      expect(
        () => app.locks.acquire(['model-center-source'], 'other-task'),
        throwsA(isA<LockConflictException>()),
      );
      runner.handles.last.exitWith(0);
      for (var i = 0; i < 600; i++) {
        if (!app.tasks.taskById(record.id)!.isActive) break;
        await Future<void>.delayed(const Duration(milliseconds: 10));
      }
      await Future<void>.delayed(const Duration(milliseconds: 50));
      expect(app.tasks.taskById(record.id)!.status, TaskStatus.succeeded);
      expect(app.locks.holders, isEmpty);
    });
  });

  group('成功路径', () {
    test('产物哈希复核、ZIP 条目一致、阶段映射、remoteEffect none', () async {
      _wireMakeAll(runner, repo, state);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.succeeded, reason: finished.error);
      expect(finished.exitCode, 0);
      expect(finished.remoteEffect, RemoteEffect.none);
      expect(finished.workingDirectory, repo);

      final zip = finished.artifacts.where((a) => a.kind == 'zip').single;
      expect(zip.hashVerified, isTrue);
      expect(zip.path, endsWith(releaseZipName(kVersion, kBuild)));
      expect(zip.sha256, await sha256OfFile(zip.path));
      expect(zip.bytes, File(zip.path).lengthSync());

      final installers =
          finished.artifacts.where((a) => a.kind == 'installer').toList();
      expect(installers.length, 3);
      expect(
        installers.map((a) => a.extras['channel']).toSet(),
        {'user', 'dev', 'admin'},
      );
      for (final installer in installers) {
        expect(installer.hashVerified, isTrue);
        expect(installer.sha256, matches(RegExp(r'^[0-9a-f]{64}$')));
      }
      final volumes =
          finished.artifacts.where((a) => a.kind == 'volume').toList();
      expect(volumes.length, 2);
      expect(volumes.map((a) => a.extras['channel']).toSet(), {'user', 'dev'});
      expect(volumes.every((a) => a.hashVerified), isTrue);
      final manifest =
          finished.artifacts.where((a) => a.kind == 'manifest').single;
      expect(manifest.hashVerified, isTrue);
      expect(
        finished.artifacts.where((a) => a.kind == 'directory').single.path,
        '$repo\\release\\v3\\${releaseFinalDirName(kVersion, kBuild, kHead)}',
      );

      final archive =
          ZipDecoder().decodeBytes(File(zip.path).readAsBytesSync());
      final names = archive.files.where((f) => f.isFile).map((f) => f.name);
      expect(names, contains('manifest.json'));
      for (final installer in installers) {
        expect(names, contains(installer.extras['zipEntry']));
      }

      final log = File(finished.logPath).readAsStringSync();
      expect(log, contains('阶段: 用户版:组件构建与装配'));
      expect(log, contains('阶段: 开发版:组件构建与装配'));
      expect(log, contains('阶段: 管理版:组件构建与装配'));
      expect(log, contains('阶段: 安装包构建完成'));
      expect(log, contains('阶段: 发布集合就绪'));
      expect(log, contains('阶段: 独立复核产物'));
      _expectNoGitWrites(runner, repo);
    });

    test('SkipComponents 仅在勾选时传递,且以真实数组转交权威脚本', () async {
      _wireMakeAll(runner, repo, state);
      final plain = await startAndSettle();
      expect(plain.status, TaskStatus.succeeded, reason: plain.error);
      final plainCmd = runner.commands.single;
      expect(plainCmd.executable, 'powershell.exe');
      expect(
        plainCmd.arguments.sublist(0, 5),
        [
          '-NoProfile',
          '-ExecutionPolicy',
          'Bypass',
          '-File',
          '$repo\\installer\\make_all.ps1',
        ],
      );
      expect(plainCmd.arguments.length, 5);
      expect(plainCmd.arguments, isNot(contains('-SkipComponents')));

      final skipped = await startAndSettle(skip: true);
      expect(skipped.status, TaskStatus.succeeded, reason: skipped.error);
      final skipCmd = runner.commands.last;
      expect(skipCmd.arguments[4], endsWith('make_all_skip_launch.ps1'));
      expect(skipCmd.arguments[5], '$repo\\installer\\make_all.ps1');
      expect(skipCmd.arguments.sublist(6), kReleaseSkipComponents);
      final wrapper = File(skipCmd.arguments[4]).readAsStringSync();
      expect(wrapper, contains('-SkipComponents \$skip'));
      expect(wrapper, contains('& \$target'));
      _expectNoGitWrites(runner, repo);
    });
  });

  group('独立复核失败', () {
    test('安装包被篡改 → 哈希不符,失败且无成功产物', () async {
      _wireMakeAll(runner, repo, state, tamperInstaller: true);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('哈希不符'));
      expect(finished.error, contains('output/user/'));
      expect(finished.artifacts, isEmpty);
    });

    test('manifest source_commit 与启动 HEAD 不符 → 失败', () async {
      _wireMakeAll(runner, repo, state, wrongCommit: true);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('source_commit'));
      expect(finished.artifacts, isEmpty);
    });

    test('运行中 HEAD 变化 → 失败', () async {
      _wireMakeAll(runner, repo, state, afterWrite: () {
        state.head = kHead2;
      });
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('HEAD 发生变化'));
      expect(finished.artifacts, isEmpty);
    });

    test('user 渠道缺失分卷 → 失败', () async {
      _wireMakeAll(runner, repo, state, missingVolume: true);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('分卷'));
      expect(finished.artifacts, isEmpty);
    });

    test('非零退出码 → 失败并说明 parts 可复用语义', () async {
      _wireMakeAll(runner, repo, state, exitCode: 1, omitSentinel: true);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.exitCode, 1);
      expect(finished.error, contains('退出码 1'));
      expect(finished.error, contains('fsv3p-${kHead.substring(0, 12)}'));
      expect(finished.error, contains('复用'));
      expect(finished.artifacts, isEmpty);
    });

    test('退出码 0 但缺少完成哨兵 → 失败', () async {
      _wireMakeAll(runner, repo, state, omitSentinel: true);
      final finished = await startAndSettle();
      expect(finished.status, TaskStatus.failed);
      expect(finished.error, contains('哨兵'));
      expect(finished.artifacts, isEmpty);
    });
  });

  group('源码契约(读取真实脚本防漂移)', () {
    test('make_all.ps1 参数/命名/哨兵与适配器一致', () {
      final root = detectRepoRoot(Directory.current.path);
      expect(root, isNotNull, reason: '测试必须能定位仓库根');
      final makeAll =
          File('$root\\installer\\make_all.ps1').readAsStringSync();
      expect(makeAll, contains('[string[]]\$SkipComponents'));
      expect(
        makeAll,
        contains(
          "[ValidateSet('${kReleaseSkipComponents.join("', '")}')]",
        ),
      );
      expect(
        makeAll,
        contains('fengshen-three-client-v\$(\$truth.Version)+\$(\$truth.Build).zip'),
      );
      expect(makeAll, contains("Join-Path \$root 'release/v3'"));
      expect(
        makeAll,
        contains('v\$(\$truth.Version)+\$(\$truth.Build)-\$(\$head.Substring(0, 12))'),
      );
      expect(makeAll, contains('V3 release group ready:'));
      expect(makeAll, contains('manifest.json'));
      expect(releaseZipName(kVersion, kBuild),
          'fengshen-three-client-v$kVersion+$kBuild.zip');
      expect(releaseFinalDirName(kVersion, kBuild, kHead),
          'v$kVersion+$kBuild-${kHead.substring(0, 12)}');
      final version =
          File('$root\\installer\\version.ps1').readAsStringSync();
      expect(version, contains('[switch]\$Check'));
      expect(version, contains('Version projections OK'));
    });
  });
}