import 'dart:async';
import 'dart:io';

import '../app_state.dart';
import '../models.dart';
import '../operations/clients.dart';
import '../services/component_manifest.dart';
import '../services/flutter_run_protocol.dart';
import '../services/process_identity.dart';
import '../services/process_runner.dart';
import '../services/repo_info.dart';
import '../services/session_controller.dart';
import '../services/task_controller.dart';

String clientLockKey(ClientChannel ch) => 'client:${ch.name}';

/// 调试会话持会话级锁:热重载/热重启等短任务仍可按目录取得 `client:<ch>`,
/// 同时阻止同端重复调试会话。
String clientDebugLockKey(ClientChannel ch) => 'client:${ch.name}:debug';

class _DebugState {
  final FlutterRunProtocol protocol;
  final ManagedProcess process;
  final String sessionId;

  _DebugState({
    required this.protocol,
    required this.process,
    required this.sessionId,
  });
}

final Expando<Map<ClientChannel, _DebugState>> _debugStates =
    Expando('clientDebugStates');

Map<ClientChannel, _DebugState> _statesFor(AppState app) =>
    _debugStates[app] ??= <ClientChannel, _DebugState>{};

/// 每端一个 `flutter run -d windows --hot --machine` 长会话。
SessionStarter flutterDebugStarter(
  AppState app,
  ClientTarget target, {
  Duration readyTimeout = const Duration(seconds: 120),
}) {
  return (ctx) async {
    final states = _statesFor(app);
    final head = await gitHead(target.repoRoot);
    await app.enginePreparer.prepare(
      target: target,
      head: head,
      targetDir: target.debugDir,
      owner: ctx.sessionId,
      log: ctx.log,
    );
    final sessionsDir =
        Directory('${ctx.dataRoot}${Platform.pathSeparator}sessions');
    await sessionsDir.create(recursive: true);
    final pidFile =
        '${sessionsDir.path}${Platform.pathSeparator}${ctx.sessionId}.pid';
    final protocol = FlutterRunProtocol();
    final process = await ctx.startProcess(CommandSpec(
      executable: 'flutter',
      arguments: [
        'run',
        '-d',
        'windows',
        '--hot',
        '--machine',
        '--pid-file',
        pidFile,
      ],
      workingDirectory: target.packageRoot,
      label: '${target.displayName} Flutter 调试',
    ));
    final state = _DebugState(
      protocol: protocol,
      process: process,
      sessionId: ctx.sessionId,
    );
    states[target.channel] = state;
    protocol.onLog = ctx.log;
    final sub = process.lines.listen((line) => protocol.feed(line.text));
    unawaited(process.exitCode.whenComplete(() async {
      await sub.cancel();
      protocol.close();
      if (identical(states[target.channel], state)) {
        states.remove(target.channel);
      }
    }));

    final String appId;
    try {
      appId = await Future.any<String>([
        protocol.appIdReady,
        process.exitCode.then((code) =>
            throw StateError('Flutter 调试进程提前退出(退出码 $code),未获得 appId')),
      ]).timeout(readyTimeout);
    } catch (e) {
      await process.cancel();
      rethrow;
    }
    return SessionLaunch(
      process: process,
      appId: appId,
      pidFile: pidFile,
      gracefulStop: () async {
        protocol.sendStop(process.stdin);
        // 给 app.stop 留出自退出窗口;控制器 10s 超时后走强杀。
        await process.exitCode
            .timeout(const Duration(seconds: 8), onTimeout: () => -1);
      },
      readyCheck: () async => protocol.ready,
    );
  };
}

/// Release 会话:直接启动 part 内部署名 UI exe,引擎必须已就位于同目录。
SessionStarter releaseClientStarter(ClientTarget target, String deployedDir) {
  return (ctx) async {
    final exe = '$deployedDir${Platform.pathSeparator}${target.deployedUiName}';
    if (!File(exe).existsSync()) {
      throw StateError('缺少 Release 可执行文件: $exe');
    }
    final process = await ctx.startProcess(CommandSpec(
      executable: exe,
      workingDirectory: deployedDir,
      label: '${target.displayName} Release',
    ));
    return SessionLaunch(process: process);
  };
}

class _ReleaseBuild {
  final String output;
  final String deployedDir;
  final ComponentManifest manifest;
  final List<ArtifactRef> artifacts;
  final List<String> arguments;

  _ReleaseBuild({
    required this.output,
    required this.deployedDir,
    required this.manifest,
    required this.artifacts,
    required this.arguments,
  });
}

Future<_ReleaseBuild> _releaseBuild(TaskContext ctx, ClientTarget target) async {
  final sep = Platform.pathSeparator;
  final ch = target.channel;
  final version = await readVersionJson(target.repoRoot);
  final output = '${ctx.dataRoot}${sep}tasks$sep${ctx.taskId}${sep}ui';
  ctx.stage('Release 构建');
  // build_ui.ps1 约定:-RequireFresh 只与 -Clean 同用;正式构建路径两者都传。
  final args = [
    '-Channel',
    ch.name,
    '-Output',
    output,
    '-Version',
    version.version,
    '-Build',
    '${version.build}',
    '-Clean',
    '-RequireFresh',
  ];
  final outcome = await ctx.run(CommandSpec.powershellScript(
    target.buildUiScript,
    scriptArguments: args,
    workingDirectory: target.repoRoot,
    label: 'build_ui.ps1',
  ));
  final verdict = judgeOutcome(outcome, sentinel: 'BUILD_UI_OK');
  if (!verdict.success) {
    throw StateError('Release 构建失败: ${verdict.reasons.join('; ')}');
  }
  final manifestPath = '$output${sep}component-manifest.json';
  final manifest = await readComponentManifest(manifestPath);
  if (manifest.component != 'ui' || manifest.channel != ch.name) {
    throw StateError(
        'manifest 组件/渠道不符: ${manifest.component}/${manifest.channel}');
  }
  if (manifest.version != version.version || manifest.build != version.build) {
    throw StateError('陈旧 Release 产物: manifest 版本 '
        '${manifest.version}+${manifest.build} 与 version.json ${version.full} 不符');
  }
  final problems = await verifyManifestArtifacts(manifest, output);
  if (problems.isNotEmpty) {
    throw StateError('Release 产物核验失败: ${problems.join('; ')}');
  }
  final runnerRel = 'ui/${target.deployedUiName}';
  final runner = manifest.artifactByPath(runnerRel);
  final appSo = manifest.artifactByPath('ui/data/app.so');
  if (runner == null || appSo == null) {
    throw StateError('manifest 缺少 runner 或 data/app.so 产物条目');
  }
  final manifestHash = await sha256OfFile(manifestPath);
  final artifacts = [
    ArtifactRef(
      kind: 'ui-runner',
      path: '$output${sep}ui$sep${target.deployedUiName}',
      bytes: runner.bytes,
      sha256: runner.sha256,
      manifestPath: manifestPath,
      hashVerified: true,
    ),
    ArtifactRef(
      kind: 'app-so',
      path: '$output${sep}ui${sep}data${sep}app.so',
      bytes: appSo.bytes,
      sha256: appSo.sha256,
      manifestPath: manifestPath,
      hashVerified: true,
    ),
    ArtifactRef(
      kind: 'manifest',
      path: manifestPath,
      bytes: File(manifestPath).lengthSync(),
      sha256: manifestHash,
      hashVerified: true,
    ),
  ];
  return _ReleaseBuild(
    output: output,
    deployedDir: '$output${sep}ui',
    manifest: manifest,
    artifacts: artifacts,
    arguments: args,
  );
}

/// 从 setup.iss 的 OutputBaseFilename 投影预期安装包名(与 Get-InstallerBaseName 同规则)。
Future<String> _installerBaseName(ClientTarget target, VersionInfo version) async {
  final file = File(target.setupIss);
  if (!file.existsSync()) {
    throw StateError('缺少 Inno 脚本: ${target.setupIss}');
  }
  final text = await file.readAsString();
  final matches =
      RegExp(r'^OutputBaseFilename=([^\r\n]+)', multiLine: true).allMatches(text);
  if (matches.length != 1) {
    throw StateError('setup.iss 必须恰有一个 OutputBaseFilename: ${target.setupIss}');
  }
  final base = matches.first
      .group(1)!
      .trim()
      .replaceAll('{#MyAppVersion}', version.version)
      .replaceAll('{#MyAppBuild}', '${version.build}');
  if (base.contains('{#') || !base.endsWith('v${version.version}-installer')) {
    throw StateError('安装包文件名未投影版本 v${version.version}: $base');
  }
  return base;
}

Future<void> _waitSessionInactive(
    AppState app, String sessionId, Duration timeout) async {
  final deadline = DateTime.now().add(timeout);
  while (DateTime.now().isBefore(deadline)) {
    final record = app.sessions.sessionById(sessionId);
    if (record == null || !record.isActive) return;
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
}

Future<SessionRecord?> _waitSessionSettled(
    AppState app, String sessionId, Duration timeout) async {
  final deadline = DateTime.now().add(timeout);
  while (DateTime.now().isBefore(deadline)) {
    final record = app.sessions.sessionById(sessionId);
    if (record != null && (record.rootPid != null || !record.isActive)) {
      return record;
    }
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
  return app.sessions.sessionById(sessionId);
}

/// 注册三客户端任务适配器。debugStart/debugStop 是会话操作,由页面直接调用
/// SessionController,不在此注册。
void registerClientOperations(
  AppState app, {
  Duration hotResponseTimeout = const Duration(seconds: 60),
  Duration debugReadyTimeout = const Duration(seconds: 120),
  Duration settleTimeout = const Duration(seconds: 20),
}) {
  final states = _statesFor(app);
  final sep = Platform.pathSeparator;

  for (final ch in ClientChannel.values) {
    Future<TaskResult> hotOperation(TaskContext ctx,
        {required bool fullRestart}) async {
      final session =
          app.sessions.activeSessionFor(ch.name, SessionKind.flutterDebug);
      final state = states[ch];
      if (session == null || state == null || state.sessionId != session.id) {
        return TaskResult.failure('该渠道没有运行中的调试会话,请先启动调试');
      }
      final id = state.protocol
          .requestRestart(state.process.stdin, fullRestart: fullRestart);
      ctx.log(fullRestart ? '发送热重启请求 #$id' : '发送热重载请求 #$id');
      try {
        await state.protocol.responseOf(id).timeout(hotResponseTimeout);
      } on TimeoutException {
        return TaskResult.failure(
            '${fullRestart ? '热重启' : '热重载'}超时: ${hotResponseTimeout.inSeconds}s 内未收到请求 $id 的响应');
      } catch (e) {
        return TaskResult.failure('$e');
      }
      final still =
          app.sessions.activeSessionFor(ch.name, SessionKind.flutterDebug);
      if (still == null || still.id != session.id) {
        return TaskResult.failure('调试会话在热更新期间退出,结果不可信');
      }
      return TaskResult(success: true, pid: session.rootPid);
    }

    app.tasks.registerAdapter('client.${ch.name}.hotReload',
        (ctx) => hotOperation(ctx, fullRestart: false));
    app.tasks.registerAdapter('client.${ch.name}.hotRestart',
        (ctx) => hotOperation(ctx, fullRestart: true));

    app.tasks.registerAdapter('client.${ch.name}.killRestart', (ctx) async {
      final target = ClientTarget(ch, ctx.settings.repoRoot);
      final session =
          app.sessions.activeSessionFor(ch.name, SessionKind.flutterDebug);
      if (session == null) {
        return TaskResult.failure('该渠道没有运行中的调试会话,请先启动调试');
      }
      final pid = session.rootPid;
      if (pid == null) {
        return TaskResult.failure('调试会话缺少根 PID,无法核验进程所有权');
      }
      final desc = await app.identity.inspect(pid);
      if (desc != null) {
        final commandLine = desc.commandLine.toLowerCase().replaceAll('/', '\\');
        final packageRoot = target.packageRoot.toLowerCase().replaceAll('/', '\\');
        if (!commandLine.contains(packageRoot)) {
          return TaskResult.failure(
              '进程身份不匹配,拒绝终止: PID $pid 的命令行不属于 ${target.packageRoot}');
        }
        ctx.log('所有权核验通过: PID $pid 命令行包含 ${target.packageRoot}');
        try {
          await app.identity.terminateOwnedTree(desc);
        } on OwnershipLoss catch (e) {
          ctx.log('$e');
        }
      } else {
        ctx.log('进程 $pid 已退出,跳过终止');
      }
      await _waitSessionInactive(app, session.id, settleTimeout);
      final lingering = app.sessions.sessionById(session.id);
      if (lingering != null && lingering.isActive) {
        await app.sessions.stop(session.id, force: true);
      }
      final fresh = await app.sessions.start(
        SessionSpec(
          kind: SessionKind.flutterDebug,
          target: ch.name,
          locks: [clientDebugLockKey(ch)],
          workingDirectory: target.packageRoot,
          label: '${target.displayName} Flutter 调试',
        ),
        flutterDebugStarter(app, target, readyTimeout: debugReadyTimeout),
      );
      final settled = await _waitSessionSettled(app, fresh.id, settleTimeout);
      if (settled == null || settled.rootPid == null) {
        return TaskResult.failure('新调试会话启动超时');
      }
      if (settled.status == SessionStatus.failed) {
        return TaskResult.failure('新调试会话启动失败: ${settled.error}');
      }
      return TaskResult(success: true, pid: settled.rootPid);
    });

    app.tasks.registerAdapter('client.${ch.name}.releaseBuild', (ctx) async {
      final target = ClientTarget(ch, ctx.settings.repoRoot);
      try {
        final built = await _releaseBuild(ctx, target);
        return TaskResult(
          success: true,
          artifacts: built.artifacts,
          exitCode: 0,
          workingDirectory: target.repoRoot,
          arguments: built.arguments,
        );
      } on TaskCancelledException {
        rethrow;
      } catch (e) {
        return TaskResult.failure('$e');
      }
    });

    app.tasks.registerAdapter('client.${ch.name}.releaseBuildRun', (ctx) async {
      final target = ClientTarget(ch, ctx.settings.repoRoot);
      try {
        final built = await _releaseBuild(ctx, target);
        ctx.stage('准备引擎');
        final head = await gitHead(target.repoRoot);
        final prep = await app.enginePreparer.prepare(
          target: target,
          head: head,
          targetDir: built.deployedDir,
          owner: ctx.taskId,
          log: ctx.log,
        );
        if (ch != ClientChannel.admin) {
          final assetsManifest = File(
              '${built.deployedDir}${sep}assets${sep}assets_manifest.json');
          if (!assetsManifest.existsSync()) {
            ctx.log('降级警告: Release part 缺少 assets 清单,资源相关功能不可用');
          }
          if (!Directory('${built.deployedDir}${sep}models').existsSync()) {
            ctx.log('降级警告: Release part 缺少模型权重,模型相关功能不可用');
          }
        }
        ctx.stage('启动 Release 会话');
        // 任务让出客户端锁,改由长会话持有,避免构建结束后客户端失去互斥保护。
        app.locks.release([clientLockKey(ch)], ctx.taskId);
        final session = await app.sessions.start(
          SessionSpec(
            kind: SessionKind.releaseClient,
            target: ch.name,
            locks: [clientLockKey(ch)],
            workingDirectory: built.deployedDir,
            label: '${target.displayName} Release',
          ),
          releaseClientStarter(target, built.deployedDir),
        );
        final settled = await _waitSessionSettled(app, session.id, settleTimeout);
        if (settled == null ||
            settled.rootPid == null ||
            settled.status == SessionStatus.failed) {
          return TaskResult.failure(
            'Release 会话启动失败: ${settled?.error ?? '超时'}',
            artifacts: built.artifacts,
          );
        }
        return TaskResult(
          success: true,
          pid: settled.rootPid,
          exitCode: 0,
          workingDirectory: built.deployedDir,
          artifacts: [
            ...built.artifacts,
            ArtifactRef(
              kind: 'engine',
              path: prep.targetPath,
              bytes: prep.bytes,
              sha256: prep.sha256,
              manifestPath: prep.manifestPath,
              hashVerified: true,
            ),
          ],
        );
      } on TaskCancelledException {
        rethrow;
      } catch (e) {
        return TaskResult.failure('$e');
      }
    });

    app.tasks.registerAdapter('client.${ch.name}.installer', (ctx) async {
      final target = ClientTarget(ch, ctx.settings.repoRoot);
      final repo = target.repoRoot;
      final assembled =
          '$repo${sep}release$sep${target.releaseSubdir.replaceAll('/', sep)}';
      final assembledDir = Directory(assembled);
      if (!assembledDir.existsSync() ||
          assembledDir.listSync(recursive: true).whereType<File>().isEmpty) {
        return TaskResult.failure('装配目录不存在或为空,请先完成正式发版/装配: $assembled');
      }
      final VersionInfo version;
      final String baseName;
      try {
        version = await readVersionJson(repo);
        baseName = await _installerBaseName(target, version);
      } catch (e) {
        return TaskResult.failure('$e');
      }
      final outputDir = '$repo${sep}installer$sep${ch.name}_client${sep}output';
      ctx.stage('Inno 打包');
      final args = ['-ReleaseDir', assembled, '-OutputDir', outputDir];
      // 新鲜度基准取进程启动前一刻;Windows 下 Dart 的文件 mtime 截断到整秒,
      // 比较必须同粒度,否则刚写出的产物会被误判为陈旧。
      final processStartSec =
          DateTime.now().toUtc().millisecondsSinceEpoch ~/ 1000;
      final outcome = await ctx.run(CommandSpec.powershellScript(
        target.makeScript,
        scriptArguments: args,
        workingDirectory: repo,
        label: 'make.ps1',
      ));
      final verdict = judgeOutcome(outcome, sentinel: 'BUILD_INSTALLER_OK');
      if (!verdict.success) {
        return TaskResult.failure(
          'Inno 打包失败: ${verdict.reasons.join('; ')}',
          exitCode: outcome.exitCode,
        );
      }
      final installerPath = '$outputDir$sep$baseName.exe';
      final installer = File(installerPath);
      if (!installer.existsSync()) {
        return TaskResult.failure('缺少预期安装包: $installerPath');
      }
      final mtimeSec =
          installer.lastModifiedSync().toUtc().millisecondsSinceEpoch ~/ 1000;
      if (mtimeSec < processStartSec) {
        return TaskResult.failure(
            '安装包产物陈旧: $installerPath 修改时间早于任务开始,疑似旧产物');
      }
      final volumePattern =
          RegExp('^${RegExp.escape(baseName)}-([0-9]+)\\.bin\$');
      final volumes = <int, File>{};
      for (final entry in Directory(outputDir).listSync()) {
        if (entry is! File) continue;
        final name = entry.uri.pathSegments.last;
        final match = volumePattern.firstMatch(name);
        if (match != null) volumes[int.parse(match.group(1)!)] = entry;
      }
      if (target.requiresVolumes && volumes.isEmpty) {
        return TaskResult.failure('缺少安装包分卷: 预期 $baseName-1.bin 起的连续分卷');
      }
      if (!target.requiresVolumes && volumes.isNotEmpty) {
        return TaskResult.failure('管理版安装包不应包含分卷');
      }
      for (var i = 1; i <= volumes.length; i++) {
        if (!volumes.containsKey(i)) {
          return TaskResult.failure('安装包分卷不连续: 缺少 $baseName-$i.bin');
        }
      }
      final artifacts = <ArtifactRef>[
        ArtifactRef(
          kind: 'installer',
          path: installerPath,
          bytes: installer.lengthSync(),
          sha256: await sha256OfFile(installerPath),
          hashVerified: true,
        ),
      ];
      for (var i = 1; i <= volumes.length; i++) {
        final volume = volumes[i]!;
        artifacts.add(ArtifactRef(
          kind: 'installer-volume',
          path: volume.path,
          bytes: volume.lengthSync(),
          sha256: await sha256OfFile(volume.path),
          hashVerified: true,
        ));
      }
      return TaskResult(
        success: true,
        artifacts: artifacts,
        exitCode: 0,
        workingDirectory: repo,
        arguments: args,
      );
    });
  }
}