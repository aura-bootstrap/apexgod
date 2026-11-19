import 'dart:io';

import '../operations/clients.dart';
import 'component_manifest.dart';
import 'process_runner.dart';
import 'resource_locks.dart';

class EnginePreparation {
  final String sourcePath;
  final String targetPath;
  final String sha256;
  final int bytes;
  final String manifestPath;
  final String partRoot;
  final bool reused;

  const EnginePreparation({
    required this.sourcePath,
    required this.targetPath,
    required this.sha256,
    required this.bytes,
    required this.manifestPath,
    required this.partRoot,
    required this.reused,
  });
}

class EnginePreparationException implements Exception {
  final String message;
  EnginePreparationException(this.message);
  @override
  String toString() => message;
}

class _ReusableEngine {
  final String enginePath;
  final String manifestPath;
  final String partRoot;
  final ComponentManifest manifest;

  _ReusableEngine(this.enginePath, this.manifestPath, this.partRoot, this.manifest);
}

/// 共享引擎准备:按 HEAD+SHA256 复用或构建 engine part,再复制到客户端运行目录。
/// 引擎构建持 engine:build 锁;复制与启动由调用方的客户端锁保护。
class ClientRuntimePreparer {
  final ProcessRunner runner;
  final ResourceLockManager locks;
  final String dataRoot;

  ClientRuntimePreparer({
    required this.runner,
    required this.locks,
    required this.dataRoot,
  });

  String get cacheRoot => '$dataRoot${Platform.pathSeparator}engine-cache';

  Future<_ReusableEngine?> _findReusable(String head) async {
    final root = Directory(cacheRoot);
    if (!root.existsSync()) return null;
    final candidates = <_ReusableEngine>[];
    for (final entry in root.listSync()) {
      if (entry is! Directory) continue;
      final manifestPath =
          '${entry.path}${Platform.pathSeparator}component-manifest.json';
      if (!File(manifestPath).existsSync()) continue;
      try {
        final manifest = await readComponentManifest(manifestPath);
        if (manifest.component != 'engine') continue;
        if (manifest.sourceCommit != head) continue;
        final artifact = manifest.artifactByPath('engine/engine.exe');
        if (artifact == null) continue;
        final enginePath =
            '${entry.path}${Platform.pathSeparator}engine${Platform.pathSeparator}engine.exe';
        if (!File(enginePath).existsSync()) continue;
        if (await sha256OfFile(enginePath) != artifact.sha256) continue;
        candidates.add(_ReusableEngine(enginePath, manifestPath, entry.path, manifest));
      } catch (_) {
        // 损坏的缓存 part 直接跳过,走重建。
      }
    }
    if (candidates.isEmpty) return null;
    candidates.sort((a, b) => b.manifest.builtAtUtc.compareTo(a.manifest.builtAtUtc));
    return candidates.first;
  }

  Future<_ReusableEngine> _build(
    ClientTarget target,
    String head,
    void Function(String) log,
  ) async {
    final outDir =
        '$cacheRoot${Platform.pathSeparator}build-${head.substring(0, 12)}-${DateTime.now().millisecondsSinceEpoch}';
    log('构建共享引擎: build_engine.ps1 -Channel ${target.channel.name} -Output $outDir');
    final outcome = await runner.run(CommandSpec.powershellScript(
      target.buildEngineScript,
      scriptArguments: ['-Channel', target.channel.name, '-Output', outDir],
      workingDirectory: target.repoRoot,
      label: 'build_engine.ps1',
    ));
    final verdict = judgeOutcome(outcome, sentinel: 'BUILD_ENGINE_OK');
    if (!verdict.success) {
      throw EnginePreparationException(
          '引擎构建失败: ${verdict.reasons.join('; ')}');
    }
    final manifestPath =
        '$outDir${Platform.pathSeparator}component-manifest.json';
    final manifest = await readComponentManifest(manifestPath);
    if (manifest.sourceCommit != head) {
      throw EnginePreparationException(
          '陈旧引擎 part: manifest commit ${manifest.sourceCommit} 与 HEAD $head 不符');
    }
    final problems = await verifyManifestArtifacts(manifest, outDir);
    if (problems.isNotEmpty) {
      throw EnginePreparationException(
          '引擎产物核验失败: ${problems.join('; ')}');
    }
    final enginePath =
        '$outDir${Platform.pathSeparator}engine${Platform.pathSeparator}engine.exe';
    return _ReusableEngine(enginePath, manifestPath, outDir, manifest);
  }

  /// 准备引擎到 [targetDir](Debug/Release 运行目录或 Release part)。
  Future<EnginePreparation> prepare({
    required ClientTarget target,
    required String head,
    required String targetDir,
    required String owner,
    void Function(String)? log,
  }) async {
    final say = log ?? (_) {};
    if (!RegExp(r'^[0-9a-f]{40}$').hasMatch(head)) {
      throw EnginePreparationException('HEAD 非法: $head');
    }
    var reusable = await _findReusable(head);
    var builtNow = false;
    if (reusable == null) {
      await locks.acquireWaiting(['engine:build'], owner);
      try {
        // 取得锁后复查:排队期间其他任务可能已构建完成。
        reusable = await _findReusable(head);
        if (reusable == null) {
          reusable = await _build(target, head, say);
          builtNow = true;
        }
      } finally {
        locks.release(['engine:build'], owner);
      }
    } else {
      say('复用引擎 part: ${reusable.partRoot} (commit=$head)');
    }

    final artifact = reusable.manifest.artifactByPath('engine/engine.exe')!;
    final dir = Directory(targetDir);
    if (!dir.existsSync()) await dir.create(recursive: true);
    final targetPath = '$targetDir${Platform.pathSeparator}engine.exe';
    await File(reusable.enginePath).copy(targetPath);

    final sourceHash = await sha256OfFile(reusable.enginePath);
    final targetHash = await sha256OfFile(targetPath);
    if (sourceHash != artifact.sha256 || targetHash != artifact.sha256) {
      throw EnginePreparationException(
          '引擎复制后哈希不符: 源=$sourceHash 目标=$targetHash 期望=${artifact.sha256}');
    }
    say('引擎就绪: $targetPath sha256=$targetHash');
    return EnginePreparation(
      sourcePath: reusable.enginePath,
      targetPath: targetPath,
      sha256: targetHash,
      bytes: artifact.bytes,
      manifestPath: reusable.manifestPath,
      partRoot: reusable.partRoot,
      reused: !builtNow,
    );
  }
}