import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../app_state.dart';
import '../models.dart';
import '../operations/catalog.dart';
import '../settings.dart';
import 'manifest_roots.dart';
import 'task_controller.dart';

class ToolProbeResult {
  final bool found;
  final String location;
  final String version;

  const ToolProbeResult({
    required this.found,
    this.location = '',
    this.version = '',
  });

  static const ToolProbeResult missing = ToolProbeResult(found: false);
}

typedef ToolProbe = Future<ToolProbeResult> Function(String tool);

const List<String> kPreflightCheckIds = [
  'repoRoot',
  'powershell',
  'git',
  'go',
  'flutter',
  'python',
  'aws',
  'sam',
  'inno',
  'modelCenterSource',
  'assetsSource',
  'nativeComponentsRoot',
  'scripts',
];

const Map<String, String> _checkLabels = {
  'repoRoot': '仓库根目录',
  'powershell': 'PowerShell',
  'git': 'Git',
  'go': 'Go',
  'flutter': 'Flutter',
  'python': 'Python',
  'aws': 'AWS CLI',
  'sam': 'SAM CLI',
  'inno': 'Inno Setup',
  'modelCenterSource': 'model-center 仓内源码',
  'assetsSource': 'assets 源目录',
  'nativeComponentsRoot': '原生组件目录',
  'scripts': '关键脚本',
};

const Set<String> _optionalChecks = {
  'python',
  'aws',
  'sam',
  'inno',
  'modelCenterSource',
  'assetsSource',
  'nativeComponentsRoot',
};

const Map<String, String> _toolNames = {
  'powershell': 'powershell',
  'git': 'git',
  'go': 'go',
  'flutter': 'flutter',
  'python': 'python',
  'aws': 'aws',
  'sam': 'sam',
};

const List<String> _kScripts = [
  'installer/make_all.ps1',
  'installer/billing_server/deploy.ps1',
  'installer/components/build_engine.ps1',
  'installer/components/build_ui.ps1',
  'installer/components/build_model_center.ps1',
  'installer/setup_assets_root.ps1',
];

const List<String> _kInnoKnownPaths = [
  r'W:\QoderCN\tools\InnoSetup6\ISCC.exe',
  r'C:\Program Files (x86)\Inno Setup 6\ISCC.exe',
];

String _join(String root, String relative) =>
    '$root${Platform.pathSeparator}${relative.replaceAll('/', Platform.pathSeparator)}';

/// 默认预检:13 项检查并发执行,逐项回流;必需项缺失为失败,可选项缺失为降级。
class DefaultPreflightService implements PreflightService {
  final ToolProbe _probe;
  final String Function()? _innoPathOverride;
  final AppSettings Function()? _settingsSource;

  AppSettings? _lastSettings;
  List<CheckResult> _latest = const [];

  DefaultPreflightService({
    ToolProbe? probe,
    String Function()? innoPathOverride,
    AppSettings Function()? settingsSource,
  })  : _probe = probe ?? _defaultProbe,
        _innoPathOverride = innoPathOverride,
        _settingsSource = settingsSource;

  static final Map<String, List<String>> _requiredFor = {
    for (final id in kPreflightCheckIds)
      id: [
        for (final op in kOperationCatalog)
          if (op.requiredChecks.contains(id)) op.id,
      ],
  };

  @override
  List<CheckResult> get latest => List.unmodifiable(_latest);

  @override
  Stream<CheckResult> checkAll(AppSettings settings) {
    _lastSettings = settings;
    final bases = [
      for (final id in kPreflightCheckIds)
        CheckResult(
          id: id,
          label: _checkLabels[id] ?? id,
          optional: _optionalChecks.contains(id),
          requiredFor: _requiredFor[id] ?? const [],
        ),
    ];
    final results = <String, CheckResult>{
      for (final base in bases) base.id: base,
    };
    // 单订阅控制器在监听前缓冲事件,UI 晚订阅也不会丢失 running/完成项。
    final controller = StreamController<CheckResult>();
    for (final base in bases) {
      final running = base.copyWith(status: CheckStatus.running);
      results[base.id] = running;
      controller.add(running);
    }
    _latest = [for (final base in bases) results[base.id]!];

    Future<void> runOne(CheckResult base) async {
      CheckResult result;
      try {
        result = await _evaluate(base, settings);
      } catch (e) {
        result = base.copyWith(
          status: base.optional ? CheckStatus.degraded : CheckStatus.failed,
          detail: '检查异常: $e',
        );
      }
      results[base.id] = result;
      _latest = [for (final b in bases) results[b.id]!];
      if (!controller.isClosed) controller.add(result);
    }

    unawaited(Future.wait(bases.map(runOne)).then((_) => controller.close()));
    return controller.stream;
  }

  @override
  Future<void> requireFor(OperationSpec spec) async {
    if (spec.requiredChecks.isEmpty) return;
    if (_latest.isEmpty) {
      final settings =
          _settingsSource?.call() ?? _lastSettings ?? const AppSettings();
      await checkAll(settings).drain<void>();
    }
    final byId = {for (final r in _latest) r.id: r};
    final bad = <String>[
      for (final id in spec.requiredChecks)
        if (byId[id]?.status != CheckStatus.ok) id,
    ];
    if (bad.isNotEmpty) throw PreflightFailure(bad);
  }

  Future<CheckResult> _evaluate(CheckResult base, AppSettings settings) async {
    switch (base.id) {
      case 'repoRoot':
        final root = settings.repoRoot;
        if (root.isNotEmpty && looksLikeRepoRoot(root)) {
          return base.copyWith(
            status: CheckStatus.ok,
            detail: '仓库标记齐全',
            location: root,
          );
        }
        return base.copyWith(
          status: CheckStatus.failed,
          detail: root.isEmpty
              ? '仓库根目录未设置'
              : '缺少仓库标记目录(installer、src/user_client、src/dev_client、src/admin_client、src/billing_server)',
          location: root,
        );
      case 'scripts':
        if (settings.repoRoot.isEmpty) {
          return base.copyWith(
            status: CheckStatus.failed,
            detail: '仓库根目录未设置,无法核对脚本',
          );
        }
        final missing = [
          for (final rel in _kScripts)
            if (!File(_join(settings.repoRoot, rel)).existsSync()) rel,
        ];
        if (missing.isEmpty) {
          return base.copyWith(
            status: CheckStatus.ok,
            detail: '${_kScripts.length} 个关键脚本齐全',
            location: settings.repoRoot,
          );
        }
        return base.copyWith(
          status: CheckStatus.failed,
          detail: '缺少脚本: ${missing.join(', ')}',
          location: settings.repoRoot,
        );
      case 'modelCenterSource':
        return _checkModelCenterSource(base, settings.repoRoot);
      case 'assetsSource':
        return _checkAssetsSource(base, settings.assetsSource);
      case 'nativeComponentsRoot':
        return _checkNativeComponents(
            base, resolveNativeComponentsRoot(settings), settings.repoRoot);
      case 'inno':
        return _checkInno(base);
      default:
        final tool = _toolNames[base.id]!;
        final probed = await _probe(tool);
        if (probed.found) {
          return base.copyWith(
            status: CheckStatus.ok,
            detail: probed.version.isEmpty ? '已找到' : probed.version,
            location: probed.location,
          );
        }
        return base.copyWith(
          status: base.optional ? CheckStatus.degraded : CheckStatus.failed,
          detail: '未在 PATH 中找到 $tool',
        );
    }
  }

  CheckResult _checkModelCenterSource(CheckResult base, String repoRoot) {
    final source = modelCenterSource(repoRoot);
    if (source.isEmpty) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '仓库根目录未设置,无法定位 src/model_center',
      );
    }
    if (!Directory(source).existsSync()) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '仓内源码目录不存在: src/model_center',
        location: source,
      );
    }
    final buildScript = _join(source, 'external/model-center/build.ps1');
    if (!File(buildScript).existsSync()) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '缺少官方构建脚本 src/model_center/external/model-center/build.ps1',
        location: source,
      );
    }
    return base.copyWith(
      status: CheckStatus.ok,
      detail: '仓内官方构建脚本存在',
      location: source,
    );
  }

  CheckResult _checkAssetsSource(CheckResult base, String path) {
    if (path.isEmpty) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '未配置 assets 源目录',
      );
    }
    if (!Directory(path).existsSync()) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '目录不存在',
        location: path,
      );
    }
    final missing = [
      for (final category in kAssetCategories)
        if (!Directory(
                _join(path, kAssetCategoryRelativePaths[category]!))
            .existsSync())
          category,
    ];
    if (missing.isNotEmpty) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '缺少资源分类目录: ${missing.join(', ')}',
        location: path,
      );
    }
    return base.copyWith(
      status: CheckStatus.ok,
      detail: '${kAssetCategories.length} 个资源分类齐全',
      location: path,
    );
  }

  CheckResult _checkNativeComponents(
      CheckResult base, String path, String repoRoot) {
    if (path.isEmpty) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '未配置原生组件目录',
      );
    }
    if (!Directory(path).existsSync()) {
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '目录不存在',
        location: path,
      );
    }
    // 每个组件仅有 <root>/<id>，版本只存在于清单元数据中。
    final lockFile = repoRoot.isEmpty
        ? null
        : File(_join(repoRoot, 'installer/components/model_center_native_lock.json'));
    if (lockFile != null && lockFile.existsSync()) {
      try {
        final decoded = jsonDecode(lockFile.readAsStringSync(encoding: utf8));
        final components = (decoded is Map<String, Object?>
                ? decoded['components']
                : null) as List?;
        final missing = <String>[];
        for (final component in components ?? const []) {
          if (component is! Map<String, Object?>) continue;
          final id = component['id'];
          final version = component['version'];
          if (id is! String || version is! String) continue;
          if (!File(_join(path, '$id/manifest.json')).existsSync()) {
            missing.add(id);
          }
        }
        if (missing.isNotEmpty) {
          return base.copyWith(
            status: CheckStatus.degraded,
            detail: '锁定清单中的组件清单缺失: ${missing.join(', ')}',
            location: path,
          );
        }
        return base.copyWith(
          status: CheckStatus.ok,
          detail: '锁定清单组件清单齐全',
          location: path,
        );
      } catch (_) {
        // 清单损坏不拖垮检查,回落为目录存在性判定。
      }
    }
    return base.copyWith(
      status: CheckStatus.ok,
      detail: '目录存在(未核对锁定清单)',
      location: path,
    );
  }

  Future<CheckResult> _checkInno(CheckResult base) async {
    final override = _innoPathOverride?.call();
    if (override != null) {
      if (File(override).existsSync()) {
        return base.copyWith(
          status: CheckStatus.ok,
          detail: 'ISCC 存在',
          location: override,
        );
      }
      return base.copyWith(
        status: CheckStatus.degraded,
        detail: '指定的 ISCC 路径不存在',
        location: override,
      );
    }
    for (final path in _kInnoKnownPaths) {
      if (File(path).existsSync()) {
        return base.copyWith(
          status: CheckStatus.ok,
          detail: 'ISCC 存在',
          location: path,
        );
      }
    }
    final probed = await _probe('iscc');
    if (probed.found) {
      return base.copyWith(
        status: CheckStatus.ok,
        detail: 'ISCC 存在',
        location: probed.location,
      );
    }
    return base.copyWith(
      status: CheckStatus.degraded,
      detail: '未找到 ISCC.exe(安装包构建不可用)',
    );
  }
}

Future<ToolProbeResult> _defaultProbe(String tool) async {
  try {
    final result =
        await Process.run('where.exe', [tool], runInShell: false);
    if (result.exitCode != 0) return ToolProbeResult.missing;
    final lines = (result.stdout as String)
        .split('\n')
        .map((l) => l.trim())
        .where((l) => l.isNotEmpty)
        .toList();
    if (lines.isEmpty) return ToolProbeResult.missing;
    final location = lines.first;
    final version = await _queryVersion(tool);
    return ToolProbeResult(
      found: true,
      location: location,
      version: version,
    );
  } catch (_) {
    return ToolProbeResult.missing;
  }
}

const Map<String, List<String>> _versionArgs = {
  'git': ['--version'],
  'go': ['version'],
  'python': ['--version'],
  'aws': ['--version'],
  'sam': ['--version'],
};

Future<String> _queryVersion(String tool) async {
  final args = _versionArgs[tool];
  if (args == null) return '';
  try {
    // 工具名是固定常量且 .bat 入口需要 shell 解析;用户输入不经过此路径。
    final result = await Process.run(tool, args, runInShell: true)
        .timeout(const Duration(seconds: 20));
    if (result.exitCode != 0) return '';
    final out = (result.stdout as String).trim();
    final err = (result.stderr as String).trim();
    final text = out.isNotEmpty ? out : err;
    return text.split('\n').first.trim();
  } catch (_) {
    return '';
  }
}