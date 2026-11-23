import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/operations/model_center.dart';
import 'package:fengshen_build_manager/services/process_runner.dart';
import 'package:fengshen_build_manager/settings.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_identity.dart';
import 'helpers/fake_process.dart';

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

const _commit = '0123456789abcdef0123456789abcdef01234567';

/// 按 build_model_center.ps1 的真实布局生成最小 part 夹具(同步哈希)。
String writePartFixture(
  String output,
  String centerSource, {
  String channel = 'user',
  String? builtAtUtc,
  String startupTest = 'passed',
  String? centerCommit,
}) {
  final payload = '$output\\model-center\\assets\\runtime_bins\\model-center';
  Directory(payload).createSync(recursive: true);
  final files = {
    'fengshen-model-center.exe': 'fake-center-exe',
    'fengshen-shim.exe': 'fake-shim-exe',
    'delivery.json': '{"schema":1}',
  };
  final artifacts = <Map<String, Object?>>[];
  files.forEach((name, content) {
    final file = File('$payload\\$name');
    file.writeAsStringSync(content);
    final bytes = file.readAsBytesSync();
    artifacts.add({
      'path': 'model-center/assets/runtime_bins/model-center/$name',
      'sha256': sha256.convert(bytes).toString(),
      'bytes': bytes.length,
    });
  });
  File('$output\\component-manifest.json').writeAsStringSync(jsonEncode({
    'schema': 1,
    'component': 'model_center',
    'channel': channel,
    'version': '3.13.3',
    'build': 0,
    'source_commit': _commit,
    'built_at_utc': builtAtUtc ?? DateTime.now().toUtc().toIso8601String(),
    'part_dir': 'model-center',
    'artifacts': artifacts,
    'extra': {
      'center_repo': 'src/model_center',
      'center_commit': centerCommit ?? _commit,
    },
  }));
  File('$output\\official-build.log')
      .writeAsStringSync('official build transcript\n');
  final officialOut = '$centerSource\\build\\slicer-$channel-1234abcd';
  Directory(officialOut).createSync(recursive: true);
  File('$officialOut\\build-results.json').writeAsStringSync(jsonEncode([
    {'component_id': 'model-center', 'build': 'built', 'startup_test': startupTest},
    {'component_id': 'haar-consumer', 'build': 'built', 'startup_test': 'passed'},
    {'component_id': 'whisper-batch', 'build': 'pending_build'},
    {'component_id': 'whisper-stream', 'build': 'pending_build'},
    {'component_id': 'llama-runtime', 'build': 'pending_build'},
  ]));
  return officialOut;
}

void main() {
  final repoRoot = detectRepoRoot(Directory.current.path);

  group('源码契约(读取真实脚本防漂移)', () {
    test('build_model_center.ps1 参数名/哨兵/输出布局', () {
      expect(repoRoot, isNotNull, reason: '测试必须能定位仓库根');
      final script =
          File('$repoRoot\\installer\\components\\build_model_center.ps1')
              .readAsStringSync();
      expect(script.contains('[string]\$Channel'), isTrue);
      expect(script.contains("ValidateSet('user', 'dev')"), isTrue);
      expect(script.contains('[string]\$Output'), isTrue);
      expect(script.contains('[string]\$CenterRepo'), isFalse);
      expect(script.contains('[string]\$CenterCommit'), isFalse);
      expect(script.contains('[string]\$NativeComponentsRoot'), isTrue);
      expect(script.contains("Join-Path \$repo 'src\\model_center'"), isTrue);
      expect(script.contains('Get-ComponentSourceCommit -Root \$repo'), isTrue);
      expect(script.contains("center_repo = 'src/model_center'"), isTrue);
      expect(script.contains('center_commit = \$sourceCommit'), isTrue);
      expect(script.contains('BUILD_MODEL_CENTER_OK'), isTrue);
      expect(script.contains("Join-Path \$outputRoot 'model-center'"), isTrue);
      expect(script.contains("'assets\\runtime_bins\\model-center'"), isTrue);
      expect(script.contains("'fengshen-model-center.exe'"), isTrue);
      expect(script.contains("'official-build.log'"), isTrue);
      expect(script.contains("'build-results.json'"), isTrue);
      expect(script.contains("-PartDir 'model-center'"), isTrue);
      expect(script.contains('Join-Path \$NativeComponentsRoot \$id'), isTrue);
      expect(
          script.contains(
              'Join-Path (Join-Path \$NativeComponentsRoot \$id) \$version'),
          isFalse);
      expect(script.contains('Running official center build:'), isTrue);
    });
  });

  group('构建适配器', () {
    late Directory tmp;
    late FakeProcessRunner runner;
    late FakeIdentity identity;
    late AppState app;
    late String centerSource;

    setUp(() async {
      tmp = Directory.systemTemp.createTempSync('bm_mc_');
      File('${tmp.path}\\settings.json')
          .writeAsStringSync(jsonEncode({'repoRoot': ''}));
      runner = FakeProcessRunner();
      identity = FakeIdentity();
      app = AppState(
          dataRoot: tmp.path, runner: runner, identity: identity);
      await app.init();
      registerModelCenterAdapters(app);
      final repoRoot = '${tmp.path}\\repo';
      centerSource = '$repoRoot\\src\\model_center';
      Directory(centerSource).createSync(recursive: true);
      app.settings = AppSettings(
        repoRoot: repoRoot,
        nativeComponentsRoot: '${tmp.path}\\native',
      );
    });

    tearDown(() async {
      await app.tasks.cancelAll();
      await app.sessions.stopAll();
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    Future<TaskRecord> runBuild(String channel) async {
      final record = await app.tasks.start(
        operationById('modelCenter.$channel.build')!,
        OperationInput(params: {'channel': channel}),
      );
      await waitUntil(() {
        final r = app.tasks.taskById(record.id);
        return r != null && !r.isActive;
      });
      return app.tasks.taskById(record.id)!;
    }

    void fakeBuildSuccess({bool sentinel = true, bool fixture = true}) {
      runner.onStart = (cmd, h) {
        final output = argAfter(cmd, '-Output');
        if (fixture) {
          final officialOut = writePartFixture(output, centerSource);
          h.emit('Running official center build: $centerSource\\external\\model-center\\build.ps1 -> $officialOut');
        }
        if (sentinel) h.emit('BUILD_MODEL_CENTER_OK');
        h.exitWith(0);
      };
    }

    test('仅注册 user/dev 构建适配器,无 admin', () {
      expect(app.tasks.hasAdapter('modelCenter.user.build'), isTrue);
      expect(app.tasks.hasAdapter('modelCenter.dev.build'), isTrue);
      expect(app.tasks.hasAdapter('modelCenter.admin.build'), isFalse);
      expect(operationById('modelCenter.admin.build'), isNull);
    });

    test('命令构造:固定 PowerShell 前缀与显式脚本参数', () async {
      fakeBuildSuccess();
      final record = await runBuild('user');
      expect(record.status, TaskStatus.succeeded, reason: record.error);
      final cmd = runner.commands.single;
      expect(cmd.executable, 'powershell.exe');
      expect(cmd.arguments.sublist(0, 4),
          ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File']);
      expect(cmd.arguments[4],
          '${app.settings.repoRoot}\\installer\\components\\build_model_center.ps1');
      expect(argAfter(cmd, '-Channel'), 'user');
      expect(cmd.arguments, isNot(contains('-CenterRepo')));
      expect(cmd.arguments, isNot(contains('-CenterCommit')));
      expect(argAfter(cmd, '-NativeComponentsRoot'),
          app.settings.nativeComponentsRoot);
      expect(argAfter(cmd, '-Output'),
          modelCenterTaskOutput(app.dataRoot, record.id));
      expect(cmd.workingDirectory, app.settings.repoRoot);
      final log = File(record.logPath).readAsStringSync();
      expect(log, contains('主仓 HEAD / center_commit: $_commit'));
    });

    test('dev 渠道适配器传入 -Channel dev,缺日志行时回扫仓内官方输出', () async {
      runner.onStart = (cmd, h) {
        final output = argAfter(cmd, '-Output');
        writePartFixture(output, centerSource, channel: 'dev');
        h.emit('BUILD_MODEL_CENTER_OK');
        h.exitWith(0);
      };
      final record = await runBuild('dev');
      expect(record.status, TaskStatus.succeeded, reason: record.error);
      expect(argAfter(runner.commands.single, '-Channel'), 'dev');
    });

    test('官方日志指向仓外时忽略并回扫主仓 build', () async {
      runner.onStart = (cmd, h) {
        final output = argAfter(cmd, '-Output');
        writePartFixture(output, centerSource);
        h.emit('Running official center build: x -> ${tmp.path}\\external-out');
        h.emit('BUILD_MODEL_CENTER_OK');
        h.exitWith(0);
      };
      final record = await runBuild('user');
      expect(record.status, TaskStatus.succeeded, reason: record.error);
      expect(
        record.artifacts.singleWhere((a) => a.kind == 'official-results').path,
        startsWith(modelCenterOfficialBuildRoot(app.settings.repoRoot)),
      );
    });

    test('退出码 0 但缺哨兵 → 失败', () async {
      fakeBuildSuccess(sentinel: false);
      final record = await runBuild('user');
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('哨兵'));
    });

    test('有哨兵但缺清单/官方结果/官方日志 → 失败', () async {
      runner.onStart = (cmd, h) {
        h.emit('Running official center build: x -> $centerSource\\build\\slicer-user-none');
        h.emit('BUILD_MODEL_CENTER_OK');
        h.exitWith(0);
      };
      final record = await runBuild('user');
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('缺清单'));
      expect(record.error, contains('build-results.json'));
      expect(record.error, contains('official-build.log'));
    });

    test('完整夹具 → 成功,产物哈希逐项核验', () async {
      fakeBuildSuccess();
      final record = await runBuild('user');
      expect(record.status, TaskStatus.succeeded, reason: record.error);
      final kinds = record.artifacts.map((a) => a.kind).toSet();
      expect(
          kinds,
          containsAll(
              ['manifest', 'exe', 'shim', 'delivery', 'official-results', 'official-log']));
      for (final artifact in record.artifacts) {
        expect(artifact.hashVerified, isTrue);
        expect(File(artifact.path).existsSync(), isTrue);
        expect(artifact.sha256,
            sha256.convert(File(artifact.path).readAsBytesSync()).toString());
      }
    });

    test('篡改产物哈希 → 失败(哈希不符)', () async {
      runner.onStart = (cmd, h) {
        final output = argAfter(cmd, '-Output');
        final officialOut = writePartFixture(output, centerSource);
        File('$output\\model-center\\assets\\runtime_bins\\model-center\\fengshen-model-center.exe')
            .writeAsStringSync('tampered', mode: FileMode.append);
        h.emit('Running official center build: x -> $officialOut');
        h.emit('BUILD_MODEL_CENTER_OK');
        h.exitWith(0);
      };
      final record = await runBuild('user');
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('哈希不符'));
    });

    test('官方启动测试未通过 → 失败', () async {
      runner.onStart = (cmd, h) {
        final output = argAfter(cmd, '-Output');
        final officialOut =
            writePartFixture(output, centerSource, startupTest: 'failed');
        h.emit('Running official center build: x -> $officialOut');
        h.emit('BUILD_MODEL_CENTER_OK');
        h.exitWith(0);
      };
      final record = await runBuild('user');
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('官方结果不一致'));
    });

    test('center_commit 与主仓 HEAD 不符 → 失败', () async {
      runner.onStart = (cmd, h) {
        final output = argAfter(cmd, '-Output');
        final officialOut = writePartFixture(output, centerSource,
            centerCommit: 'f' * 40);
        h.emit('Running official center build: x -> $officialOut');
        h.emit('BUILD_MODEL_CENTER_OK');
        h.exitWith(0);
      };
      final record = await runBuild('user');
      expect(record.status, TaskStatus.failed);
      expect(record.error, contains('必须等于主仓 HEAD'));
    });

    test('旧独立仓库与 commit 设置被忽略且不影响构建', () async {
      app.settings = AppSettings.fromJson({
        ...app.settings.toJson(),
        'centerRepo': '',
        'centerCommit': 'not-a-commit',
      });
      fakeBuildSuccess();
      final record = await runBuild('user');
      expect(record.status, TaskStatus.succeeded, reason: record.error);
      expect(app.settings.extras, isNot(contains('centerRepo')));
      expect(app.settings.extras, isNot(contains('centerCommit')));
      expect(runner.commands, hasLength(1));
    });
  });

  group('part 校验与列表', () {
    late Directory tmp;
    late String centerSource;

    setUp(() {
      tmp = Directory.systemTemp.createTempSync('bm_mc_parts_');
      centerSource = '${tmp.path}\\center';
    });

    tearDown(() {
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    test('listModelCenterParts 过滤损坏/异渠道并按时间新→旧', () async {
      writePartFixture('${tmp.path}\\tasks\\t-old\\model-center', centerSource,
          builtAtUtc: '2026-01-01T00:00:00.000Z');
      writePartFixture('${tmp.path}\\tasks\\t-new\\model-center', centerSource,
          builtAtUtc: '2026-02-01T00:00:00.000Z');
      writePartFixture('${tmp.path}\\tasks\\t-dev\\model-center', centerSource,
          channel: 'dev');
      final bad = '${tmp.path}\\tasks\\t-bad\\model-center';
      writePartFixture(bad, centerSource);
      File('$bad\\model-center\\assets\\runtime_bins\\model-center\\fengshen-shim.exe')
          .writeAsStringSync('tampered', mode: FileMode.append);

      final parts = await listModelCenterParts(tmp.path, 'user');
      expect(parts.length, 2);
      expect(parts.first.partRoot, '${tmp.path}\\tasks\\t-new\\model-center');
      expect(parts.last.partRoot, '${tmp.path}\\tasks\\t-old\\model-center');
    });

    test('validateModelCenterPart 拒绝异渠道与缺失 exe', () async {
      final devPart = '${tmp.path}\\p-dev';
      writePartFixture(devPart, centerSource, channel: 'dev');
      await expectLater(validateModelCenterPart(devPart, 'user'),
          throwsA(isA<StateError>()));

      final noExe = '${tmp.path}\\p-noexe';
      writePartFixture(noExe, centerSource);
      File('$noExe\\model-center\\assets\\runtime_bins\\model-center\\fengshen-model-center.exe')
          .deleteSync();
      await expectLater(validateModelCenterPart(noExe, 'user'),
          throwsA(isA<StateError>()));
    });
  });

  group('运行会话', () {
    late Directory tmp;
    late FakeProcessRunner runner;
    late FakeIdentity identity;
    late AppState app;
    late String partRoot;
    HttpServer? server;

    setUp(() async {
      tmp = Directory.systemTemp.createTempSync('bm_mc_run_');
      File('${tmp.path}\\settings.json')
          .writeAsStringSync(jsonEncode({'repoRoot': ''}));
      runner = FakeProcessRunner();
      identity = FakeIdentity();
      app = AppState(
          dataRoot: tmp.path, runner: runner, identity: identity);
      await app.init();
      registerModelCenterAdapters(app);
      partRoot = '${tmp.path}\\part-a';
      writePartFixture(partRoot, '${tmp.path}\\center');
    });

    tearDown(() async {
      await app.tasks.cancelAll();
      await app.sessions.stopAll();
      await server?.close(force: true);
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    Future<HttpServer> startStateServer(String storageError) async {
      final s = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      s.listen((req) async {
        if (req.uri.path == '/api/state') {
          req.response.statusCode = 200;
          req.response.headers.contentType = ContentType.json;
          req.response.write(jsonEncode({'storage_error': storageError}));
        } else {
          req.response.statusCode = 404;
        }
        await req.response.close();
      });
      server = s;
      return s;
    }

    Future<SessionRecord> startSession(int port) =>
        startModelCenterSession(app, 'user',
            partRoot: partRoot, portOverride: port);

    Future<SessionRecord> runningSession(int port) async {
      final record = await startSession(port);
      await waitUntil(
          () => app.sessions.sessionById(record.id)?.rootPid != null);
      identity.portOwnerValue = app.sessions.sessionById(record.id)!.rootPid;
      await waitUntil(() =>
          app.sessions.sessionById(record.id)?.status ==
          SessionStatus.running);
      return app.sessions.sessionById(record.id)!;
    }

    test('端口被占用 → 拒绝启动,不启动进程也不接管', () async {
      identity.portOwnerValue = 4242;
      final record = await startSession(18999);
      await waitUntil(() =>
          app.sessions.sessionById(record.id)?.status ==
          SessionStatus.failed);
      final failed = app.sessions.sessionById(record.id)!;
      expect(failed.error, contains('端口 18999 已被 PID 4242 占用,不接管'));
      expect(runner.commands, isEmpty);
    });

    test('就绪:PID 持有端口且 /api/state 有效 → running,启动参数符合设计',
        () async {
      final s = await startStateServer('');
      final session = await runningSession(s.port);
      expect(session.baseUrl, 'http://127.0.0.1:${s.port}');
      expect(session.stateDir, modelCenterStateDir('user'));
      final cmd = runner.commands.single;
      expect(cmd.executable, modelCenterExePath(partRoot));
      expect(cmd.workingDirectory, File(modelCenterExePath(partRoot)).parent.path);
      expect(cmd.arguments, [
        '--listen', '127.0.0.1:${s.port}',
        '--state-dir', modelCenterStateDir('user'),
        '--channel', 'user',
        '--root', modelCenterRuntimeBins(partRoot),
        '--root-kind', 'installed',
        '--install-root', modelCenterRuntimeBins(partRoot),
      ]);
    });

    test('storage_error 非空 → markDegraded(降级不是失败)', () async {
      final s = await startStateServer('disk full');
      final session = await runningSession(s.port);
      await pollModelCenterHealth(app, session.id);
      final degraded = app.sessions.sessionById(session.id)!;
      expect(degraded.status, SessionStatus.degraded);
      expect(degraded.error, contains('disk full'));
    });

    test('进程提前退出 → failed', () async {
      identity.portOwnerValue = null;
      runner.onStart = (cmd, h) => h.exitWith(1);
      final record = await startSession(18998);
      await waitUntil(() =>
          app.sessions.sessionById(record.id)?.status ==
          SessionStatus.failed);
      expect(app.sessions.sessionById(record.id)!.error,
          contains('提前退出'));
    });

    test('停止后核验端口释放', () async {
      final s = await startStateServer('');
      final session = await runningSession(s.port);
      identity.portOwnerValue = null;
      final warning = await stopModelCenterSession(app, session);
      expect(warning, isNull);
      expect(app.sessions.sessionById(session.id)!.status,
          SessionStatus.stopped);
      expect(identity.portQueries, contains(s.port));
    });

    test('停止后端口仍被占用 → 返回警告,不终止对方', () async {
      final s = await startStateServer('');
      final session = await runningSession(s.port);
      identity.portOwnerValue = 777;
      final warning = await stopModelCenterSession(app, session);
      expect(warning, contains('仍被 PID 777 占用'));
      expect(app.sessions.sessionById(session.id)!.status,
          SessionStatus.stopped);
    });

    test('重启复用原 part 与渠道锁', () async {
      final s = await startStateServer('');
      final session = await runningSession(s.port);
      identity.portOwnerValue = null;
      final fresh = await restartModelCenterSession(app, session);
      expect(fresh.id, isNot(session.id));
      expect(fresh.target, 'user');
      await waitUntil(
          () => app.sessions.sessionById(fresh.id)?.rootPid != null);
      identity.portOwnerValue = app.sessions.sessionById(fresh.id)!.rootPid;
      await waitUntil(() =>
          app.sessions.sessionById(fresh.id)?.status ==
          SessionStatus.running);
      expect(app.sessions.sessionById(session.id)!.status,
          SessionStatus.stopped);
    });
  });
}