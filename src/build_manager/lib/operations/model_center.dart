import 'dart:convert';
import 'dart:io';

import '../app_state.dart';
import '../models.dart';
import '../services/component_manifest.dart';
import '../services/manifest_roots.dart';
import '../services/process_runner.dart';
import '../services/session_controller.dart';
import '../services/task_controller.dart';
import '../settings.dart';

/// 渠道固定端口,沿用现有 user/dev 规则。
const Map<String, int> kModelCenterPorts = {'user': 18121, 'dev': 18122};

int modelCenterPort(String channel) {
  final port = kModelCenterPorts[channel];
  if (port == null) {
    throw ArgumentError('model-center 仅支持 user/dev 渠道: $channel');
  }
  return port;
}

String modelCenterStateDir(String channel,
    {Map<String, String>? environment}) {
  final env = environment ?? Platform.environment;
  final home = env['USERPROFILE'] ?? env['HOME'] ?? '.';
  return '$home\\.fengshen\\slicer\\$channel';
}

String modelCenterBuildScript(String repoRoot) =>
    '$repoRoot\\installer\\components\\build_model_center.ps1';

String modelCenterOfficialBuildRoot(String repoRoot) =>
    '${modelCenterSource(repoRoot)}\\build';

/// 任务输出根(即 -Output):component-manifest.json 落在这一层,
/// part 目录 model-center/ 是其子目录(与 build_model_center.ps1 布局一致)。
String modelCenterTaskOutput(String dataRoot, String taskId) =>
    '$dataRoot\\tasks\\$taskId\\model-center';

String modelCenterExePath(String partRoot) =>
    '$partRoot\\model-center\\assets\\runtime_bins\\model-center\\fengshen-model-center.exe';

String modelCenterRuntimeBins(String partRoot) =>
    '$partRoot\\model-center\\assets\\runtime_bins';

class ModelCenterPart {
  final String partRoot;
  final String manifestPath;
  final ComponentManifest manifest;
  final String exePath;
  final String runtimeBinsRoot;

  const ModelCenterPart({
    required this.partRoot,
    required this.manifestPath,
    required this.manifest,
    required this.exePath,
    required this.runtimeBinsRoot,
  });

  DateTime? get builtAt => DateTime.tryParse(manifest.builtAtUtc);
}

/// 校验 part:清单身份 + 渠道 + 逐条哈希/体积 + 中心 exe 存在。
Future<ModelCenterPart> validateModelCenterPart(
    String partRoot, String channel) async {
  final manifestPath = '$partRoot\\component-manifest.json';
  if (!File(manifestPath).existsSync()) {
    throw StateError('缺清单: $manifestPath');
  }
  final ComponentManifest manifest;
  try {
    manifest = await readComponentManifest(manifestPath);
  } on FormatException catch (e) {
    throw StateError('清单非法: ${e.message}');
  }
  if (manifest.component != 'model_center') {
    throw StateError('清单 component 不是 model_center: ${manifest.component}');
  }
  if (manifest.channel != channel) {
    throw StateError('清单渠道 ${manifest.channel} 与请求渠道 $channel 不符');
  }
  final problems = await verifyManifestArtifacts(manifest, partRoot);
  if (problems.isNotEmpty) {
    throw StateError('产物核验失败: ${problems.join('; ')}');
  }
  final exe = modelCenterExePath(partRoot);
  if (!File(exe).existsSync()) {
    throw StateError('缺中心可执行文件: $exe');
  }
  return ModelCenterPart(
    partRoot: partRoot,
    manifestPath: manifestPath,
    manifest: manifest,
    exePath: exe,
    runtimeBinsRoot: modelCenterRuntimeBins(partRoot),
  );
}

/// 扫描 `<dataRoot>/tasks/*/model-center`,返回通过核验的 part,新→旧。
Future<List<ModelCenterPart>> listModelCenterParts(
    String dataRoot, String channel) async {
  final tasksDir = Directory('$dataRoot\\tasks');
  if (!tasksDir.existsSync()) return [];
  final parts = <ModelCenterPart>[];
  for (final entry in tasksDir.listSync()) {
    if (entry is! Directory) continue;
    final output = '${entry.path}\\model-center';
    if (!File('$output\\component-manifest.json').existsSync()) continue;
    try {
      parts.add(await validateModelCenterPart(output, channel));
    } catch (_) {
      // 损坏/篡改/异渠道的 part 不进入可选列表。
    }
  }
  parts.sort((a, b) {
    final ta = a.builtAt;
    final tb = b.builtAt;
    if (ta != null && tb != null) return tb.compareTo(ta);
    return b.manifest.builtAtUtc.compareTo(a.manifest.builtAtUtc);
  });
  return parts;
}

void registerModelCenterAdapters(AppState app) {
  for (final channel in kModelCenterChannels) {
    app.tasks.registerAdapter(
      'modelCenter.$channel.build',
      (ctx) => _build(ctx, channel),
    );
  }
}

String? _findOfficialOut(
    ProcessOutcome outcome, String repoRoot, String channel) {
  final buildRoot = modelCenterOfficialBuildRoot(repoRoot);
  final normalizedRoot = Directory(buildRoot).absolute.path.toLowerCase();
  for (final line in outcome.lines) {
    final m = RegExp(r'Running official center build: .* -> (.+)')
        .firstMatch(line.text.trim());
    if (m == null) continue;
    final officialOut = Directory(m.group(1)!.trim()).absolute.path;
    if (officialOut.toLowerCase().startsWith('$normalizedRoot\\')) {
      return officialOut;
    }
  }
  // 日志缺行或指向仓外时按脚本命名规则回扫主仓内官方输出目录。
  final buildDir = Directory(buildRoot);
  if (!buildDir.existsSync()) return null;
  String? best;
  DateTime? bestTime;
  for (final entry in buildDir.listSync()) {
    if (entry is! Directory) continue;
    final name = entry.uri.pathSegments.where((s) => s.isNotEmpty).last;
    if (!name.startsWith('slicer-$channel-')) continue;
    if (!File('${entry.path}\\build-results.json').existsSync()) continue;
    final modified = entry.statSync().modified;
    if (bestTime == null || modified.isAfter(bestTime)) {
      best = entry.path;
      bestTime = modified;
    }
  }
  return best;
}

List<String> _officialResultsProblems(String jsonText) {
  final Object? decoded;
  try {
    decoded = jsonDecode(jsonText);
  } catch (e) {
    return ['官方 build-results.json 解析失败: $e'];
  }
  final entries = (decoded is List ? decoded : [decoded])
      .whereType<Map<String, Object?>>()
      .toList();
  Map<String, Object?>? entryOf(String id) {
    final matches =
        entries.where((m) => m['component_id'] == id).toList();
    return matches.length == 1 ? matches.first : null;
  }

  final problems = <String>[];
  for (final id in const ['model-center', 'haar-consumer']) {
    final e = entryOf(id);
    if (e == null || e['build'] != 'built' || e['startup_test'] != 'passed') {
      problems.add('官方结果 $id 不是 built/passed');
    }
  }
  for (final id in const ['whisper-batch', 'whisper-stream', 'llama-runtime']) {
    final e = entryOf(id);
    if (e == null || e['build'] != 'pending_build') {
      problems.add('官方结果 $id 应为 pending_build(native 由 lock 承载)');
    }
  }
  return problems;
}

String _withScriptFailure(List<String> reasons, String output) {
  final base = reasons.join('; ');
  final file = File('$output\\build-failure.json');
  if (!file.existsSync()) return base;
  try {
    final decoded = jsonDecode(file.readAsStringSync());
    if (decoded is Map<String, Object?> && decoded['reason'] is String) {
      return '$base; 脚本失败原因: ${decoded['reason']}';
    }
  } catch (_) {
    // 失败证据损坏时保留组合判定原因。
  }
  return base;
}

Future<TaskResult> _build(TaskContext ctx, String channel) async {
  final s = ctx.settings;
  if (s.repoRoot.isEmpty) return TaskResult.failure('仓库根目录未设置');
  final String nativeRoot;
  try {
    nativeRoot = resolveNativeComponentsRoot(s);
  } catch (e) {
    return TaskResult.failure('原生组件目录解析失败: $e');
  }
  ctx.checkCancelled();

  final output = modelCenterTaskOutput(ctx.dataRoot, ctx.taskId);
  final command = CommandSpec.powershellScript(
    modelCenterBuildScript(s.repoRoot),
    scriptArguments: [
      '-Channel', channel,
      '-NativeComponentsRoot', nativeRoot,
      '-Output', output,
    ],
    workingDirectory: s.repoRoot,
    label: 'build_model_center.ps1($channel)',
  );
  ctx.stage('构建 model-center($channel)');
  final outcome = await ctx.run(command);

  final manifestPath = '$output\\component-manifest.json';
  final officialLogPath = '$output\\official-build.log';
  final officialOut = _findOfficialOut(outcome, s.repoRoot, channel);
  final resultsPath =
      officialOut == null ? null : '$officialOut\\build-results.json';

  final missing = <String>[
    if (!File(manifestPath).existsSync())
      '缺清单 component-manifest.json ($manifestPath)',
    if (!File(officialLogPath).existsSync())
      '缺官方日志 official-build.log ($officialLogPath)',
    if (resultsPath == null || !File(resultsPath).existsSync())
      '缺官方结果 build-results.json (${resultsPath ?? '未定位官方输出目录'})',
  ];
  final verdict = judgeOutcome(outcome,
      sentinel: 'BUILD_MODEL_CENTER_OK', missingEvidence: missing);
  if (!verdict.success) {
    return TaskResult.failure(_withScriptFailure(verdict.reasons, output),
        exitCode: outcome.exitCode);
  }

  final ComponentManifest manifest;
  try {
    manifest = await readComponentManifest(manifestPath);
  } catch (e) {
    return TaskResult.failure('清单解析失败: $e', exitCode: outcome.exitCode);
  }
  if (manifest.component != 'model_center' || manifest.channel != channel) {
    return TaskResult.failure(
        '清单身份不符: component=${manifest.component} channel=${manifest.channel},'
        ' 期望 model_center/$channel',
        exitCode: outcome.exitCode);
  }
  final centerCommit = manifest.extra['center_commit'];
  if (manifest.sourceCommit.isEmpty || centerCommit != manifest.sourceCommit) {
    return TaskResult.failure(
        '组件来源不符: center_commit=$centerCommit 必须等于主仓 HEAD '
        '${manifest.sourceCommit.isEmpty ? '(缺失)' : manifest.sourceCommit}',
        exitCode: outcome.exitCode);
  }
  final problems = await verifyManifestArtifacts(manifest, output);
  if (problems.isNotEmpty) {
    return TaskResult.failure('产物核验失败(哈希不符/缺失): ${problems.join('; ')}',
        exitCode: outcome.exitCode);
  }
  final resultsProblems =
      _officialResultsProblems(await File(resultsPath!).readAsString());
  if (resultsProblems.isNotEmpty) {
    return TaskResult.failure('官方结果不一致: ${resultsProblems.join('; ')}',
        exitCode: outcome.exitCode);
  }
  final exe = modelCenterExePath(output);
  if (!File(exe).existsSync()) {
    return TaskResult.failure('缺中心可执行文件: $exe',
        exitCode: outcome.exitCode);
  }

  Future<ArtifactRef> ref(String kind, String path) async {
    final file = File(path);
    return ArtifactRef(
      kind: kind,
      path: path,
      bytes: await file.length(),
      sha256: await sha256OfFile(path),
      manifestPath: manifestPath,
      hashVerified: true,
    );
  }

  final payload = '$output\\model-center\\assets\\runtime_bins\\model-center';
  final artifacts = <ArtifactRef>[
    await ref('manifest', manifestPath),
    await ref('exe', exe),
    await ref('shim', '$payload\\fengshen-shim.exe'),
    await ref('delivery', '$payload\\delivery.json'),
    await ref('official-results', resultsPath),
    await ref('official-log', officialLogPath),
  ];
  ctx.log('part 目录: $output\\${manifest.partDir}');
  ctx.log('主仓 HEAD / center_commit: ${manifest.sourceCommit}');
  ctx.log('官方结果: $resultsPath');
  ctx.log('产物 ${artifacts.length} 项,哈希全部核验通过');
  return TaskResult(
    success: true,
    exitCode: outcome.exitCode,
    artifacts: artifacts,
    workingDirectory: s.repoRoot,
    arguments: command.arguments,
  );
}

/// GET /api/state;非 200 或非法 JSON 返回 null。
Future<Map<String, Object?>?> fetchModelCenterState(String baseUrl,
    {Duration timeout = const Duration(seconds: 3)}) async {
  final client = HttpClient()..connectionTimeout = timeout;
  try {
    final request =
        await client.getUrl(Uri.parse('$baseUrl/api/state')).timeout(timeout);
    final response = await request.close().timeout(timeout);
    if (response.statusCode != 200) return null;
    final body =
        await response.transform(utf8.decoder).join().timeout(timeout);
    final decoded = jsonDecode(body);
    return decoded is Map<String, Object?> ? decoded : null;
  } catch (_) {
    return null;
  } finally {
    client.close(force: true);
  }
}

/// 运行期健康巡检:storage_error 非空 → 降级(不是失败)。
Future<void> pollModelCenterHealth(AppState app, String sessionId) async {
  final session = app.sessions.sessionById(sessionId);
  if (session == null || !session.isActive || session.baseUrl.isEmpty) return;
  final state = await fetchModelCenterState(session.baseUrl);
  if (state == null) return;
  final error = state['storage_error'];
  if (error is String && error.isNotEmpty) {
    app.sessions.markDegraded(sessionId, '存储异常: $error');
  }
}

SessionStarter modelCenterStarter(
  AppState app,
  String channel, {
  required String partRoot,
  int? portOverride,
}) {
  final port = portOverride ?? modelCenterPort(channel);
  return (SessionContext ctx) async {
    final part = await validateModelCenterPart(partRoot, channel);
    final owner = await app.identity.portOwner(port);
    if (owner != null) {
      throw StateError('端口 $port 已被 PID $owner 占用,不接管');
    }
    final stateDir = modelCenterStateDir(channel);
    final bins = part.runtimeBinsRoot;
    final command = CommandSpec(
      executable: part.exePath,
      arguments: [
        '--listen', '127.0.0.1:$port',
        '--state-dir', stateDir,
        '--channel', channel,
        '--root', bins,
        '--root-kind', 'installed',
        '--install-root', bins,
      ],
      workingDirectory: File(part.exePath).parent.path,
      label: 'fengshen-model-center($channel)',
    );
    ctx.log('启动 model-center($channel): 端口 $port, 状态目录 $stateDir');
    final process = await ctx.startProcess(command);
    final baseUrl = 'http://127.0.0.1:$port';
    return SessionLaunch(
      process: process,
      baseUrl: baseUrl,
      stateDir: stateDir,
      readyCheck: () async {
        if (await app.identity.portOwner(port) != process.pid) return false;
        return await fetchModelCenterState(baseUrl) != null;
      },
    );
  };
}

Future<SessionRecord> startModelCenterSession(
  AppState app,
  String channel, {
  required String partRoot,
  int? portOverride,
}) {
  final spec = SessionSpec(
    kind: SessionKind.modelCenter,
    target: channel,
    locks: ['model-center:$channel'],
    workingDirectory: File(modelCenterExePath(partRoot)).parent.path,
    label: 'model-center($channel)',
  );
  return app.sessions.start(
    spec,
    modelCenterStarter(app, channel,
        partRoot: partRoot, portOverride: portOverride),
  );
}

/// 停止并核验端口释放;仍被占用时返回警告文本,不终止对方进程。
Future<String?> stopModelCenterSession(AppState app, SessionRecord session,
    {bool force = false}) async {
  await app.sessions.stop(session.id, force: force);
  final port = modelCenterPort(session.target);
  final owner = await app.identity.portOwner(port);
  if (owner != null) {
    return '停止后端口 $port 仍被 PID $owner 占用,请人工核查(不自动终止对方)';
  }
  return null;
}

Future<SessionRecord> restartModelCenterSession(
        AppState app, SessionRecord session) =>
    app.sessions.restart(session.id);