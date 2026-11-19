import 'dart:convert';
import 'dart:io';

import 'package:archive/archive.dart' hide ZLibDecoder, ZLibEncoder;
import 'package:crypto/crypto.dart';

import '../app_state.dart';
import '../models.dart';
import '../services/component_manifest.dart';
import '../services/log_redactor.dart';
import '../services/process_runner.dart';
import '../services/repo_info.dart';
import '../services/task_controller.dart';

/// make_all.ps1 -SkipComponents 的 ValidateSet 全集(契约测试读取真实脚本防漂移)。
const List<String> kReleaseSkipComponents = [
  'ui',
  'engine',
  'resource_center',
  'dev_server',
  'model_center',
  'model_weights',
];

const String _releaseSentinel = 'V3 release group ready:';

String releaseZipName(String version, int build) =>
    'fengshen-three-client-v$version+$build.zip';

String releaseFinalDirName(String version, int build, String head) =>
    'v$version+$build-${head.substring(0, 12)}';

/// 启动选项。TaskContext 不携带 OperationInput.params,页面在启动前更新本对象,
/// 适配器在执行起点读取(repo:release 排他,同一时刻只有一个发布任务)。
class ReleaseOptions {
  bool skipComponents = false;
}

/// 可注入探针:测试用固定值替代真实 git/脚本,生产默认只读。
class ReleaseProbes {
  final Future<GitInfo> Function(String repoRoot) gitInfo;
  final Future<String?> Function(String repoRoot) latestTag;
  final Future<VersionInfo> Function(String repoRoot) version;
  final Future<bool> Function(AppState app) projectionsOk;

  const ReleaseProbes({
    required this.gitInfo,
    required this.latestTag,
    required this.version,
    required this.projectionsOk,
  });

  factory ReleaseProbes.defaults() => ReleaseProbes(
        gitInfo: readGitInfo,
        latestTag: latestV3Tag,
        version: readVersionJson,
        projectionsOk: (app) async {
          final outcome = await app.runner.run(CommandSpec.powershellScript(
            '${app.repoRoot}\\installer\\version.ps1',
            scriptArguments: ['-Check', '-Root', app.repoRoot],
            workingDirectory: app.repoRoot,
            label: '版本投影校验',
          ));
          return outcome.exitCode == 0;
        },
      );
}

class GateReport {
  final String version;
  final int build;
  final String branch;
  final String head;
  final List<String> dirtyLines;
  final String? latestTag;
  final bool versionOk;
  final bool branchOk;
  final bool cleanOk;
  final bool projectionsOk;
  final List<String> problems;

  const GateReport({
    required this.version,
    required this.build,
    required this.branch,
    required this.head,
    required this.dirtyLines,
    required this.latestTag,
    required this.versionOk,
    required this.branchOk,
    required this.cleanOk,
    required this.projectionsOk,
    required this.problems,
  });

  bool get ok => problems.isEmpty;

  String get full => '$version+$build';
}

class ReleaseGates {
  final ReleaseProbes probes;

  ReleaseGates({ReleaseProbes? probes})
      : probes = probes ?? ReleaseProbes.defaults();

  Future<GateReport> evaluate(AppState app) async {
    final repo = app.repoRoot;
    if (repo.isEmpty) {
      return const GateReport(
        version: '',
        build: 0,
        branch: '',
        head: '',
        dirtyLines: [],
        latestTag: null,
        versionOk: false,
        branchOk: false,
        cleanOk: false,
        projectionsOk: false,
        problems: ['仓库根目录未设置'],
      );
    }
    final problems = <String>[];
    VersionInfo? version;
    GitInfo? git;
    String? tag;
    try {
      version = await probes.version(repo);
    } catch (e) {
      problems.add('读取 version.json 失败: $e');
    }
    try {
      git = await probes.gitInfo(repo);
    } catch (e) {
      problems.add('读取 Git 信息失败: $e');
    }
    try {
      tag = await probes.latestTag(repo);
    } catch (e) {
      problems.add('读取正式 tag 失败: $e');
    }
    var projectionsOk = false;
    try {
      projectionsOk = await probes.projectionsOk(app);
    } catch (e) {
      problems.add('版本投影校验执行失败: $e');
    }
    if (!projectionsOk &&
        !problems.any((p) => p.startsWith('版本投影校验执行失败'))) {
      problems.add('版本投影校验未通过(version.ps1 -Check)');
    }
    final head = git?.head ?? '';
    final branch = git?.branch ?? '';
    final dirty = git?.statusLines ?? const <String>[];
    final branchOk = branch == 'r3';
    if (!branchOk) {
      problems.add('正式发布要求分支 r3,当前: ${branch.isEmpty ? '(未知)' : branch}');
    }
    final cleanOk = git != null && dirty.isEmpty;
    if (!cleanOk) {
      problems.add(git == null
          ? '工作区状态未知'
          : '工作区不干净(含未跟踪文件): ${dirty.length} 项变更');
    }
    var versionOk = false;
    if (version != null) {
      if (!RegExp(r'^3\.\d+\.\d+$').hasMatch(version.version)) {
        problems.add('版本必须是 3.x.y 真值: ${version.version}');
      } else if (!version.isNewerThanTag(tag)) {
        problems.add(
            '版本 ${version.version} 未高于最新正式 tag ${tag ?? '(无)'}(禁止同版本重复发布)');
      } else {
        versionOk = true;
      }
    }
    if (head.isNotEmpty && !isHexCommit(head)) {
      problems.add('HEAD 非法(须为 40 位 hex): $head');
    }
    return GateReport(
      version: version?.version ?? '',
      build: version?.build ?? 0,
      branch: branch,
      head: head,
      dirtyLines: dirty,
      latestTag: tag,
      versionOk: versionOk,
      branchOk: branchOk,
      cleanOk: cleanOk,
      projectionsOk: projectionsOk,
      problems: problems,
    );
  }
}

void registerReleaseAdapters(
  AppState app, {
  ReleaseOptions? options,
  ReleaseGates? gates,
}) {
  final opts = options ?? ReleaseOptions();
  final gate = gates ?? ReleaseGates();
  app.tasks.registerAdapter(
    'release.formal',
    (ctx) => _runFormalRelease(app, ctx, opts, gate),
  );
}

/// Windows PowerShell 5.1 的 -File 把 "ui,engine" 绑定为单个字面字符串,
/// 无法通过 make_all.ps1 的 [string[]]+ValidateSet 校验(已实测)。
/// 固定内容的转发脚本把逐个字面 argv 以真实数组转交给权威脚本,
/// 路径与组件名始终作为独立参数传递,不拼接任何可注入命令文本。
const String _skipLaunchScript = r'''
$ErrorActionPreference = 'Stop'
$target = [string]$args[0]
$skip = @($args | Select-Object -Skip 1)
if ($skip.Count -gt 0) { & $target -SkipComponents $skip } else { & $target }
exit 0
''';

Future<TaskResult> _runFormalRelease(
  AppState app,
  TaskContext ctx,
  ReleaseOptions options,
  ReleaseGates gates,
) async {
  final repo = ctx.settings.repoRoot;
  ctx.stage('门禁复核');
  final report = await gates.evaluate(app);
  if (!report.ok) {
    return TaskResult.failure('发布门禁未通过: ${report.problems.join('; ')}');
  }
  ctx.checkCancelled();
  final head = report.head;
  final startedAt = DateTime.now().toUtc();
  final makeAllPath = '$repo\\installer\\make_all.ps1';
  final skip = options.skipComponents;
  CommandSpec command;
  if (skip) {
    final wrapper =
        File('${ctx.dataRoot}${Platform.pathSeparator}make_all_skip_launch.ps1');
    await wrapper.parent.create(recursive: true);
    await wrapper.writeAsString(_skipLaunchScript, flush: true);
    command = CommandSpec.powershellScript(
      wrapper.path,
      scriptArguments: [makeAllPath, ...kReleaseSkipComponents],
      workingDirectory: repo,
      label: '正式 V3 发布(SkipComponents)',
    );
  } else {
    command = CommandSpec.powershellScript(
      makeAllPath,
      workingDirectory: repo,
      label: '正式 V3 发布',
    );
  }
  ctx.stage('启动 make_all');
  final managed = await ctx.startProcess(command);
  final lines = <LogLine>[];
  final sub = managed.lines.listen((line) {
    lines.add(line);
    final stage = _stageForLine(line.text);
    if (stage != null) ctx.stage(stage);
  });
  final code = await managed.exitCode;
  await sub.cancel();
  ctx.checkCancelled();
  final outcome = ProcessOutcome(
    exitCode: code,
    cancelled: managed.cancelRequested,
    lines: lines,
  );
  final verdict = judgeOutcome(outcome, sentinel: _releaseSentinel);
  final partsRoot =
      '${Platform.environment['TEMP'] ?? '%TEMP%'}\\fsv3p-${head.substring(0, 12)}';
  final partsHint = '组件 parts 缓存保留于 $partsRoot'
      '(按 HEAD 键控,同 HEAD 重跑可复用;装配会拒绝 source_commit 不符的 part)。'
      '临时装配目录已由脚本清理,失败不会留下半成品 ZIP。';
  if (!verdict.success) {
    return TaskResult.failure(
      '${verdict.reasons.join('; ')}。$partsHint',
      exitCode: code,
    );
  }
  ctx.stage('独立复核产物');
  final verified =
      await _verifyRelease(repo, report, head, startedAt, gates.probes);
  if (verified.problems.isNotEmpty) {
    return TaskResult.failure(
      '产物独立复核未通过: ${verified.problems.join('; ')}。$partsHint',
      exitCode: code,
    );
  }
  return TaskResult(
    success: true,
    artifacts: verified.artifacts,
    remoteEffect: RemoteEffect.none,
    exitCode: code,
    pid: managed.pid,
    workingDirectory: repo,
    arguments: command.arguments,
  );
}

class _Verification {
  final List<String> problems;
  final List<ArtifactRef> artifacts;

  const _Verification(this.problems, this.artifacts);
}

Future<_Verification> _verifyRelease(
  String repo,
  GateReport report,
  String head,
  DateTime startedAt,
  ReleaseProbes probes,
) async {
  final problems = <String>[];
  final artifacts = <ArtifactRef>[];
  final finalDir =
      '$repo\\release\\v3\\${releaseFinalDirName(report.version, report.build, head)}';
  final dir = Directory(finalDir);
  if (!dir.existsSync()) {
    problems.add('缺少本次新建的最终发布目录: $finalDir');
    return _Verification(problems, artifacts);
  }
  final floor = startedAt.subtract(const Duration(seconds: 2));
  if (dir.statSync().modified.toUtc().isBefore(floor)) {
    problems.add('最终目录早于本次任务,疑似陈旧产物: $finalDir');
  }
  final manifestPath = '$finalDir\\manifest.json';
  final manifestFile = File(manifestPath);
  if (!manifestFile.existsSync()) {
    problems.add('缺少 manifest.json: $manifestPath');
    return _Verification(problems, artifacts);
  }
  Map<String, Object?> manifest;
  try {
    final decoded = jsonDecode(await manifestFile.readAsString(encoding: utf8));
    if (decoded is! Map<String, Object?>) {
      throw const FormatException('顶层不是 object');
    }
    manifest = decoded;
  } catch (e) {
    problems.add('manifest.json 解析失败: $e');
    return _Verification(problems, artifacts);
  }
  bool sameCommit(Object? value) =>
      value is String && value.toLowerCase() == head.toLowerCase();
  if (manifest['version'] != report.version ||
      manifest['build'] != report.build) {
    problems.add(
        'manifest 版本漂移: 期望 ${report.full},实得 ${manifest['version']}+${manifest['build']}');
  }
  if (!sameCommit(manifest['source_commit'])) {
    problems.add('manifest source_commit 与启动 HEAD 不符: ${manifest['source_commit']}');
  }
  final channels = <String, List<Map<String, Object?>>>{};
  final rawChannels = manifest['channels'];
  if (rawChannels is! List) {
    problems.add('manifest 缺少 channels 列表');
  } else {
    for (final entry in rawChannels.whereType<Map<String, Object?>>()) {
      final channel = entry['channel'];
      if (channel is! String ||
          !const ['user', 'dev', 'admin'].contains(channel)) {
        problems.add('manifest 含非法渠道: $channel');
        continue;
      }
      if (channels.containsKey(channel)) {
        problems.add('manifest 渠道重复: $channel');
        continue;
      }
      if (!sameCommit(entry['source_commit'])) {
        problems.add('渠道 $channel 的 source_commit 与启动 HEAD 不符');
      }
      final arts = (entry['artifacts'] as List?)
              ?.whereType<Map<String, Object?>>()
              .toList() ??
          const [];
      if (arts.isEmpty) {
        problems.add('渠道 $channel 未声明任何产物');
      }
      channels[channel] = arts;
    }
    for (final required in const ['user', 'dev', 'admin']) {
      if (!channels.containsKey(required)) {
        problems.add('manifest 缺少渠道 $required 的清单(receipt)');
      }
    }
  }
  final zipPath =
      '$finalDir\\${releaseZipName(report.version, report.build)}';
  final zipFile = File(zipPath);
  if (!zipFile.existsSync()) {
    problems.add('缺少合集 ZIP: $zipPath');
    return _Verification(problems, artifacts);
  }
  final expected = <String, Map<String, Object?>>{'manifest.json': const {}};
  for (final entry in channels.entries) {
    for (final artifact in entry.value) {
      final path = artifact['path'];
      if (path is! String || path.isEmpty) {
        problems.add('渠道 ${entry.key} 存在缺少 path 的产物声明');
        continue;
      }
      final normalized = path.replaceAll('\\', '/');
      if (expected.containsKey(normalized)) {
        problems.add('manifest 产物路径重复: $normalized');
        continue;
      }
      expected[normalized] = artifact;
    }
  }
  InputFileStream? input;
  try {
    input = InputFileStream(zipPath);
    final archive = ZipDecoder().decodeStream(input);
    final entries = <String, ArchiveFile>{};
    for (final file in archive.files) {
      if (!file.isFile) continue;
      final name = file.name.replaceAll('\\', '/');
      if (entries.containsKey(name)) {
        problems.add('ZIP 条目重复: $name');
        continue;
      }
      entries[name] = file;
    }
    for (final name in expected.keys) {
      if (!entries.containsKey(name)) {
        problems.add('ZIP 缺少清单声明的条目: $name');
      }
    }
    for (final name in entries.keys) {
      if (!expected.containsKey(name)) {
        problems.add('ZIP 含清单之外的非预期条目: $name');
      }
    }
    for (final channel in channels.entries) {
      problems.addAll(_verifyInstallerSet(
          channel.key, report.version, channel.value));
    }
    for (final entry in expected.entries) {
      final file = entries[entry.key];
      if (file == null) continue;
      if (entry.key == 'manifest.json') {
        final hashed = await _hashZipEntry(file);
        final diskSha = await sha256OfFile(manifestPath);
        if (hashed.sha256 != diskSha) {
          problems.add('ZIP 内 manifest.json 与磁盘 manifest 哈希不一致');
        }
        continue;
      }
      final declared = entry.value;
      final wantSha = declared['sha256'];
      final wantBytes = declared['size_bytes'];
      if (wantSha is! String || wantBytes is! int) {
        problems.add('清单产物 ${entry.key} 缺少 sha256/size_bytes');
        continue;
      }
      if (file.size != wantBytes) {
        problems.add(
            'ZIP 条目体积不符: ${entry.key} 期望 $wantBytes 实得 ${file.size}');
      }
      final hashed = await _hashZipEntry(file);
      if (hashed.bytes != wantBytes) {
        problems.add(
            'ZIP 条目解压体积不符: ${entry.key} 期望 $wantBytes 实得 ${hashed.bytes}');
      }
      if (hashed.sha256 != wantSha.toLowerCase()) {
        problems.add(
            'ZIP 条目哈希不符: ${entry.key} 期望 $wantSha 实得 ${hashed.sha256}');
      }
    }
  } catch (e) {
    problems.add('ZIP 独立复核失败: $e');
  } finally {
    input?.closeSync();
  }
  try {
    final after = await probes.gitInfo(repo);
    if (after.head.toLowerCase() != head.toLowerCase()) {
      problems.add('发布期间 HEAD 发生变化: 期望 $head,实得 ${after.head}');
    }
    if (after.statusLines.isNotEmpty) {
      problems.add('发布后工作区不再干净: ${after.statusLines.length} 项变更');
    }
  } catch (e) {
    problems.add('发布后 Git 复核失败: $e');
  }
  if (problems.isNotEmpty) {
    return _Verification(problems, const []);
  }
  final zipSha = await sha256OfFile(zipPath);
  final manifestSha = await sha256OfFile(manifestPath);
  artifacts.add(ArtifactRef(
    kind: 'zip',
    path: zipPath,
    bytes: await zipFile.length(),
    sha256: zipSha,
    manifestPath: manifestPath,
    hashVerified: true,
  ));
  artifacts.add(ArtifactRef(kind: 'directory', path: finalDir));
  artifacts.add(ArtifactRef(
    kind: 'manifest',
    path: manifestPath,
    bytes: await manifestFile.length(),
    sha256: manifestSha,
    manifestPath: manifestPath,
    hashVerified: true,
  ));
  for (final channel in channels.entries) {
    for (final declared in channel.value) {
      final path = (declared['path'] as String).replaceAll('\\', '/');
      final name = path.split('/').last;
      artifacts.add(ArtifactRef(
        kind: name.endsWith('.exe') ? 'installer' : 'volume',
        path: zipPath,
        bytes: declared['size_bytes'] as int,
        sha256: (declared['sha256'] as String).toLowerCase(),
        manifestPath: manifestPath,
        hashVerified: true,
        extras: {
          'channel': channel.key,
          'zipEntry': path,
          'name': name,
        },
      ));
    }
  }
  return _Verification(const [], artifacts);
}

/// 与 installer_packaging.ps1 的 Assert-InstallerArtifactNames 同构:
/// 每端恰好一个 `v<version>-installer.exe`;user/dev 必须有连续编号分卷,admin 不得有。
List<String> _verifyInstallerSet(
  String channel,
  String version,
  List<Map<String, Object?>> declared,
) {
  final problems = <String>[];
  final names = <String>[];
  for (final artifact in declared) {
    final path = artifact['path'];
    if (path is String && path.isNotEmpty) {
      names.add(path.replaceAll('\\', '/').split('/').last);
    }
  }
  final installers = names.where((n) => n.endsWith('.exe')).toList();
  if (installers.length != 1) {
    problems.add('渠道 $channel 应恰好一个安装包 exe,实得 ${installers.length}');
    return problems;
  }
  final installer = installers.single;
  if (!installer.endsWith('v$version-installer.exe')) {
    problems.add('渠道 $channel 安装包文件名未投影版本 v$version: $installer');
  }
  final base = installer.substring(0, installer.length - 4);
  final volumePattern = RegExp('^${RegExp.escape(base)}-([0-9]+)\\.bin\$');
  final volumes = <int>[];
  for (final name in names) {
    if (name == installer) continue;
    final match = volumePattern.firstMatch(name);
    if (match != null) {
      volumes.add(int.parse(match.group(1)!));
      continue;
    }
    problems.add('渠道 $channel 存在非预期产物: $name');
  }
  volumes.sort();
  final requiresVolumes = channel != 'admin';
  if (requiresVolumes && volumes.isEmpty) {
    problems.add('渠道 $channel 缺少安装包分卷(.bin)');
  }
  if (!requiresVolumes && volumes.isNotEmpty) {
    problems.add('渠道 $channel 不应包含安装包分卷');
  }
  for (var i = 0; i < volumes.length; i++) {
    if (volumes[i] != i + 1) {
      problems.add('渠道 $channel 分卷编号缺失或重复: ${volumes.join(',')}');
      break;
    }
  }
  return problems;
}

/// 流式重算 ZIP 条目 SHA256:发布合集可达数 GB,逐块解压哈希,常驻内存恒定。
Future<({String sha256, int bytes})> _hashZipEntry(ArchiveFile entry) async {
  final raw = entry.rawContent;
  if (raw == null) {
    throw StateError('ZIP 条目无内容: ${entry.name}');
  }
  final method = entry.compression;
  if (method != null &&
      method != CompressionType.none &&
      method != CompressionType.deflate) {
    throw StateError('ZIP 条目使用不支持的压缩方式: ${entry.name}');
  }
  final stream = raw.getStream(decompress: false);
  Stream<List<int>> chunks() async* {
    while (!stream.isEOS) {
      final bytes = stream.readBytes(65536).toUint8List();
      if (bytes.isEmpty) break;
      yield bytes;
    }
  }

  final source = chunks();
  final decoded = method == CompressionType.deflate
      ? ZLibCodec(raw: true).decoder.bind(source)
      : source;
  final out = _DigestSink();
  final sink = sha256.startChunkedConversion(out);
  var count = 0;
  await for (final chunk in decoded) {
    sink.add(chunk);
    count += chunk.length;
  }
  sink.close();
  return (sha256: out.value!.toString(), bytes: count);
}

class _DigestSink implements Sink<Digest> {
  Digest? value;

  @override
  void add(Digest data) => value = data;

  @override
  void close() {}
}

/// make_all.ps1 已知 Write-Host 标记 → 只读阶段名;未知行仅记日志,不估算进度。
String? _stageForLine(String text) {
  if (text.contains(_releaseSentinel)) return '发布集合就绪';
  if (text.contains('Version projections OK')) return '版本投影校验通过';
  if (text.startsWith('== user:')) return '用户版:组件构建与装配';
  if (text.startsWith('== dev:')) return '开发版:组件构建与装配';
  if (text.startsWith('== admin:')) return '管理版:组件构建与装配';
  if (text.contains('Component parts:')) return '准备组件 parts 缓存';
  if (text.contains('clearing previous')) return '清理旧组件 part';
  if (text.contains('BUILD_UI_OK')) return 'UI 组件完成';
  if (text.contains('BUILD_ENGINE_OK')) return '引擎组件完成';
  if (text.contains('BUILD_RESOURCE_CENTER_OK')) return '资源中心组件完成';
  if (text.contains('BUILD_MODEL_CENTER_OK')) return '模型中心组件完成';
  if (text.contains('BUILD_MODEL_WEIGHTS_OK')) return '模型权重组件完成';
  if (text.contains('BUILD_DEV_SERVER_OK')) return '开发服务器组件完成';
  if (text.contains('ASSEMBLE_CHANNEL_OK')) return '渠道装配完成';
  if (text.contains('BUILD_INSTALLER_OK')) return '安装包构建完成';
  return null;
}