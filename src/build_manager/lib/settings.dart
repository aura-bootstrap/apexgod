import 'dart:convert';
import 'dart:io';

import 'models.dart';

abstract interface class SettingsStore {
  Future<AppSettings> load();
  Future<void> save(AppSettings value);
}

/// 数据根解析:`FENGSHEN_BUILD_MANAGER_DATA_DIR` 优先,
/// 默认 `%USERPROFILE%\.fengshen\slicer\build_manager`。
String resolveDataRoot({Map<String, String>? environment}) {
  final env = environment ?? Platform.environment;
  final override = env['FENGSHEN_BUILD_MANAGER_DATA_DIR'];
  if (override != null && override.trim().isNotEmpty) return override.trim();
  final home = env['USERPROFILE'] ?? env['HOME'] ?? '.';
  return '$home\\.fengshen\\slicer\\build_manager';
}

/// 仓库根必须包含的标记。
const List<String> kRepoMarkers = [
  'installer',
  'src/user_client',
  'src/dev_client',
  'src/admin_client',
  'src/billing_server',
];

bool looksLikeRepoRoot(String path) {
  for (final marker in kRepoMarkers) {
    if (!Directory('$path${Platform.pathSeparator}$marker').existsSync()) {
      return false;
    }
  }
  return true;
}

/// 模型中心源码固定位于主仓内,不再接受独立仓库路径设置。
String modelCenterSource(String repoRoot) => repoRoot.isEmpty
    ? ''
    : '$repoRoot${Platform.pathSeparator}src${Platform.pathSeparator}model_center';

/// 从 [start] 逐级向上寻找仓库根;找不到返回 null。
String? detectRepoRoot(String start) {
  var dir = Directory(start).absolute;
  while (true) {
    if (looksLikeRepoRoot(dir.path)) return dir.path;
    final parent = dir.parent;
    if (parent.path == dir.path) return null;
    dir = parent;
  }
}

class SettingsLoadResult {
  final AppSettings settings;
  final String? warning;
  final String? corruptBackupPath;

  const SettingsLoadResult(this.settings, {this.warning, this.corruptBackupPath});
}

class FileSettingsStore implements SettingsStore {
  final String dataRoot;
  AppSettings? _last;
  String? _lastWarning;

  FileSettingsStore(this.dataRoot);

  String get settingsPath =>
      '$dataRoot${Platform.pathSeparator}settings.json';

  String? get lastWarning => _lastWarning;

  AppSettings defaults() {
    final candidates = <String>[
      Directory.current.path,
      File(Platform.resolvedExecutable).parent.path,
    ];
    String? repo;
    for (final start in candidates) {
      repo = detectRepoRoot(start);
      if (repo != null) break;
    }
    return AppSettings(
      repoRoot: repo ?? '',
      assetsSource:
          repo == null ? '' : '$repo${Platform.pathSeparator}assets',
    );
  }

  Future<SettingsLoadResult> loadWithDiagnostics() async {
    final file = File(settingsPath);
    if (!file.existsSync()) {
      final value = defaults();
      _last = value;
      _lastWarning = null;
      return SettingsLoadResult(value);
    }
    try {
      final text = await file.readAsString(encoding: utf8);
      final decoded = jsonDecode(text);
      if (decoded is! Map<String, Object?>) {
        throw const FormatException('settings 顶层不是 JSON object');
      }
      final value = AppSettings.fromJson(decoded);
      _last = value;
      _lastWarning = null;
      return SettingsLoadResult(value);
    } catch (e) {
      final backup =
          '$settingsPath.corrupt.${DateTime.now().millisecondsSinceEpoch}';
      String? backupPath;
      try {
        await file.copy(backup);
        backupPath = backup;
      } catch (_) {
        // 备份失败不阻止回落默认值。
      }
      final value = defaults();
      _last = value;
      _lastWarning = '设置文件损坏,已回落默认值($e)';
      return SettingsLoadResult(value,
          warning: _lastWarning, corruptBackupPath: backupPath);
    }
  }

  @override
  Future<AppSettings> load() async => (await loadWithDiagnostics()).settings;

  @override
  Future<void> save(AppSettings value) async {
    final dir = Directory(dataRoot);
    if (!dir.existsSync()) await dir.create(recursive: true);
    final tmp = File('$settingsPath.tmp');
    await tmp.writeAsString(
      const JsonEncoder.withIndent('  ').convert(value.toJson()),
      encoding: utf8,
      flush: true,
    );
    final target = File(settingsPath);
    if (target.existsSync()) await target.delete();
    await tmp.rename(settingsPath);
    _last = value;
  }

  AppSettings? get cached => _last;
}