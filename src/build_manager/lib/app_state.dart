import 'dart:async';

import 'package:flutter/foundation.dart';

import 'models.dart';
import 'operations/catalog.dart';
import 'services/client_runtime_preparer.dart';
import 'services/process_identity.dart';
import 'services/process_runner.dart';
import 'services/repo_info.dart';
import 'services/resource_locks.dart';
import 'services/session_controller.dart';
import 'services/stores.dart';
import 'services/task_controller.dart';
import 'settings.dart';

/// 预检服务契约。检查项 id 与 OperationSpec.requiredChecks 对应:
/// repoRoot/powershell/git/go/flutter/python/aws/sam/inno/
/// modelCenterSource/assetsSource/nativeComponentsRoot/scripts
abstract interface class PreflightService implements PreflightGate {
  /// 并发执行全部检查,逐项回流结果。
  Stream<CheckResult> checkAll(AppSettings settings);

  /// 最近一次检查结果(未完成项为 pending/running)。
  List<CheckResult> get latest;
}

class _NoPreflight implements PreflightService {
  @override
  Stream<CheckResult> checkAll(AppSettings settings) => const Stream.empty();

  @override
  List<CheckResult> get latest => const [];

  @override
  Future<void> requireFor(OperationSpec spec) async {}
}

/// 应用聚合状态。页面通过 AnimatedBuilder/ListenableBuilder 监听。
class AppState extends ChangeNotifier {
  final String dataRoot;
  final FileSettingsStore settingsStore;
  late final ResourceLockManager locks;
  late final ProcessIdentity identity;
  late final ProcessRunner runner;
  late final TaskController tasks;
  late final SessionController sessions;
  late final ClientRuntimePreparer enginePreparer;
  late final PreflightService preflight;

  AppSettings settings = const AppSettings();
  String? settingsWarning;
  GitInfo? gitInfo;
  VersionInfo? versionInfo;
  String? latestTag;
  String? repoInfoError;

  AppState({
    required this.dataRoot,
    FileSettingsStore? settingsStore,
    ProcessRunner? runner,
    ProcessIdentity? identity,
    PreflightService? preflight,
  }) : settingsStore = settingsStore ?? FileSettingsStore(dataRoot) {
    this.identity = identity ?? WindowsProcessIdentity();
    this.runner = runner ?? RealProcessRunner(identity: this.identity);
    locks = ResourceLockManager();
    tasks = TaskController(
      runner: this.runner,
      locks: locks,
      repository: TaskRepository(dataRoot),
      settings: () => settings,
      dataRoot: dataRoot,
      preflight: preflight ?? _NoPreflight(),
    );
    sessions = SessionController(
      runner: this.runner,
      locks: locks,
      repository: SessionRepository(dataRoot),
      settings: () => settings,
      dataRoot: dataRoot,
    );
    enginePreparer = ClientRuntimePreparer(
      runner: this.runner,
      locks: locks,
      dataRoot: dataRoot,
    );
    this.preflight = preflight ?? _NoPreflight();
    tasks.addListener(notifyListeners);
    sessions.addListener(notifyListeners);
  }

  String get repoRoot => settings.repoRoot;

  Future<void> init() async {
    final result = await settingsStore.loadWithDiagnostics();
    settings = result.settings;
    settingsWarning = result.warning;
    await tasks.init();
    await sessions.init();
    await refreshRepoInfo();
    notifyListeners();
  }

  Future<void> refreshRepoInfo() async {
    gitInfo = null;
    versionInfo = null;
    latestTag = null;
    repoInfoError = null;
    if (settings.repoRoot.isEmpty) {
      repoInfoError = '仓库根目录未设置';
      notifyListeners();
      return;
    }
    try {
      gitInfo = await readGitInfo(settings.repoRoot);
      versionInfo = await readVersionJson(settings.repoRoot);
      latestTag = await latestV3Tag(settings.repoRoot);
    } catch (e) {
      repoInfoError = '$e';
    }
    notifyListeners();
  }

  Future<void> updateSettings(AppSettings value) async {
    await settingsStore.save(value);
    settings = value;
    settingsWarning = null;
    notifyListeners();
    await refreshRepoInfo();
  }
}