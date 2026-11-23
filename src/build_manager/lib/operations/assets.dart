import 'dart:io';

import '../app_state.dart';
import '../models.dart';
import '../services/component_manifest.dart';
import '../services/manifest_roots.dart';
import '../services/process_runner.dart';
import '../services/task_controller.dart';

/// 安装目录名 → 渠道,与 setup_assets_root.ps1 的 $channelByClient 同构。
const Map<String, String> kAssetsClientChannels = {
  'FengshenSlicerUser': 'user',
  'FengshenSlicerV3': 'user',
  'FengShenSlicerDev': 'dev',
  'FengshenSlicerInternal': 'dev',
  'FengShenSlicerAdmin': 'admin',
  'FengshenCardAdmin': 'admin',
};

/// 页面选项经设置 extras 传递给适配器(TaskContext 不携带 OperationInput.params)。
const String kAssetsNoCleanKey = 'assetsNoClean';
const String kAssetsManifestKey = 'assetsManifest';

AppSettings withAssetsOptions(
  AppSettings settings, {
  required String assetsSource,
  required String assetsRoot,
  required String manifestOverride,
  required bool noClean,
}) =>
    AppSettings.fromJson({
      ...settings
          .copyWith(assetsSource: assetsSource, assetsRoot: assetsRoot)
          .toJson(),
      kAssetsManifestKey: manifestOverride,
      kAssetsNoCleanKey: noClean ? 'true' : 'false',
    });

String assetsSetupScript(String repoRoot) =>
    '$repoRoot\\installer\\setup_assets_root.ps1';

String resolveAssetsSource(AppSettings settings) => settings.assetsSource.isNotEmpty
    ? settings.assetsSource
    : (settings.repoRoot.isEmpty ? '' : '${settings.repoRoot}\\assets');

String _assetCategoryPath(String root, String category) {
  final relative = kAssetCategoryRelativePaths[category]!;
  final windowsRelative = relative.replaceAll('/', '\\');
  return root.isEmpty ? windowsRelative : '$root\\$windowsRelative';
}

/// 清单写入位置,优先级与脚本一致:显式覆盖 > 已安装客户端配置根 >
/// FENGSHEN_DATA_DIR > user 配置根。
List<String> resolveAssetsManifestPaths(
  AppSettings settings, {
  String? manifestOverride,
  Map<String, String>? environment,
}) {
  final env = environment ?? Platform.environment;
  if (manifestOverride != null && manifestOverride.trim().isNotEmpty) {
    return [File(manifestOverride.trim()).absolute.path];
  }
  final home = env['USERPROFILE'] ?? env['HOME'] ?? '.';
  final localAppData = env['LOCALAPPDATA'] ?? '$home\\AppData\\Local';
  final paths = <String>[];
  for (final entry in kAssetsClientChannels.entries) {
    if (Directory('$localAppData\\Programs\\${entry.key}').existsSync()) {
      paths.add('$home\\.fengshen\\slicer\\${entry.value}\\assets_manifest.json');
    }
  }
  if (paths.isEmpty) {
    final dataDir = env['FENGSHEN_DATA_DIR'];
    if (dataDir != null && dataDir.isNotEmpty) {
      paths.add('$dataDir\\assets_manifest.json');
    } else {
      paths.add('$home\\.fengshen\\slicer\\user\\assets_manifest.json');
    }
  }
  return paths;
}

class AssetCategoryPreview {
  final String category;
  final String sourcePath;
  final bool exists;
  final int fileCount;
  final String targetDir;

  const AssetCategoryPreview({
    required this.category,
    required this.sourcePath,
    required this.exists,
    required this.fileCount,
    required this.targetDir,
  });
}

class AssetsPreview {
  final List<AssetCategoryPreview> rows;
  final String sourceRoot;
  final String targetRoot;
  final List<String> manifestPaths;
  final bool noClean;
  final Map<String, String> targetDirs;

  const AssetsPreview({
    required this.rows,
    required this.sourceRoot,
    required this.targetRoot,
    required this.manifestPaths,
    required this.noClean,
    required this.targetDirs,
  });

  String get manifestPath => manifestPaths.isEmpty ? '' : manifestPaths.first;

  String get cleanMode => noClean ? '保留多余与陈旧文件' : '清理重建(替换既有分类目录)';

  bool get complete => rows.every((r) => r.exists);

  static AssetsPreview previewSync(
    AppSettings settings, {
    String? manifestOverride,
    bool noClean = false,
    Map<String, String>? environment,
  }) {
    final source = resolveAssetsSource(settings);
    final root = resolveAssetsRoot(settings,
        manifestOverride: manifestOverride, environment: environment);
    final rows = <AssetCategoryPreview>[];
    final targetDirs = <String, String>{};
    for (final category in kAssetCategories) {
      final sourcePath = _assetCategoryPath(source, category);
      final targetDir = _assetCategoryPath(root, category);
      targetDirs[category] = targetDir;
      final dir = Directory(sourcePath);
      final exists = source.isNotEmpty && dir.existsSync();
      var count = 0;
      if (exists) {
        for (final entry in dir.listSync(recursive: true, followLinks: false)) {
          // 脚本枚举时跳过 '.' 前缀文件,预览计数保持同口径。
          if (entry is File &&
              !entry.uri.pathSegments.last.startsWith('.')) {
            count++;
          }
        }
      }
      rows.add(AssetCategoryPreview(
        category: category,
        sourcePath: sourcePath,
        exists: exists,
        fileCount: count,
        targetDir: targetDir,
      ));
    }
    return AssetsPreview(
      rows: rows,
      sourceRoot: source,
      targetRoot: root,
      manifestPaths: resolveAssetsManifestPaths(settings,
          manifestOverride: manifestOverride, environment: environment),
      noClean: noClean,
      targetDirs: targetDirs,
    );
  }

  static Future<AssetsPreview> inspect(
    AppSettings settings, {
    String? manifestOverride,
    bool noClean = false,
    Map<String, String>? environment,
  }) async =>
      previewSync(settings,
          manifestOverride: manifestOverride,
          noClean: noClean,
          environment: environment);
}

String assetsInstallSummary(AssetsPreview preview) {
  final buffer = StringBuffer()
    ..writeln('源目录: ${preview.sourceRoot}')
    ..writeln('目标根目录: ${preview.targetRoot}')
    ..writeln('模式: ${preview.cleanMode}');
  buffer.writeln(preview.noClean
      ? '保留多余与陈旧文件,不清理既有目录:'
      : '以下五个目标分类目录将被整体替换:');
  for (final row in preview.rows) {
    final state = row.exists ? '${row.fileCount} 个文件' : '源目录缺失';
    buffer.writeln('  ${row.category} → ${row.targetDir} ($state)');
  }
  buffer.writeln('清单写入位置:');
  for (final path in preview.manifestPaths) {
    buffer.writeln('  $path');
  }
  return buffer.toString();
}

bool _noCleanOf(AppSettings settings) =>
    settings.extras[kAssetsNoCleanKey] == 'true';

String? _manifestOverrideOf(AppSettings settings) {
  final value = settings.extras[kAssetsManifestKey];
  if (value is String && value.trim().isNotEmpty) return value.trim();
  return null;
}

final RegExp _countLine =
    RegExp(r'^([a-z_]+): (\d+) file\(s\)$');

void registerAssetsAdapters(AppState app) {
  app.tasks.registerAdapter('assets.preview', (ctx) async {
    final preview = await AssetsPreview.inspect(
      ctx.settings,
      manifestOverride: _manifestOverrideOf(ctx.settings),
      noClean: _noCleanOf(ctx.settings),
    );
    ctx.stage('资源影响预览');
    ctx.log(assetsInstallSummary(preview));
    for (final row in preview.rows) {
      ctx.log('分类 ${row.category}: 存在=${row.exists} '
          '文件数=${row.fileCount} 源=${row.sourcePath} 目标=${row.targetDir}');
    }
    return const TaskResult(success: true);
  });

  app.tasks.registerAdapter('assets.install', (ctx) async {
    final s = ctx.settings;
    if (s.repoRoot.isEmpty) return TaskResult.failure('仓库根目录未设置');
    final noClean = _noCleanOf(s);
    final override = _manifestOverrideOf(s);
    final preview = await AssetsPreview.inspect(s,
        manifestOverride: override, noClean: noClean);
    if (preview.sourceRoot.isEmpty) {
      return TaskResult.failure('资源源目录未设置 (Source)');
    }
    ctx.stage('资源影响预览');
    ctx.log(assetsInstallSummary(preview));
    final missingRows = preview.rows.where((r) => !r.exists).toList();
    if (missingRows.isNotEmpty) {
      return TaskResult.failure(
          '缺少资源分类: ${missingRows.map((r) => '${r.category} (${r.sourcePath})').join('; ')}');
    }
    ctx.checkCancelled();

    final command = CommandSpec.powershellScript(
      assetsSetupScript(s.repoRoot),
      scriptArguments: [
        '-Source', preview.sourceRoot,
        '-Root', preview.targetRoot,
        if (override != null) ...['-Manifest', override],
        if (noClean) '-NoClean',
      ],
      workingDirectory: s.repoRoot,
      label: 'setup_assets_root.ps1',
    );
    ctx.stage('安装资源');
    final outcome = await ctx.run(command);
    final verdict = judgeOutcome(outcome, sentinel: 'ASSETS_INSTALL_OK');

    final counts = <String, int>{};
    for (final line in outcome.lines) {
      final m = _countLine.firstMatch(line.text.trim());
      if (m != null && kAssetCategories.contains(m.group(1))) {
        counts[m.group(1)!] = int.parse(m.group(2)!);
      }
    }

    if (!verdict.success) {
      final hints = <String>[];
      for (final line in outcome.lines) {
        final m =
            RegExp(r'Missing assets category: (.+)').firstMatch(line.text);
        if (m != null) hints.add('失败分类/路径: ${m.group(1)!.trim()}');
      }
      final unfinished =
          kAssetCategories.where((c) => !counts.containsKey(c)).toList();
      if (unfinished.isNotEmpty) {
        hints.add('未完成分类: ${unfinished.join(', ')}');
      }
      return TaskResult.failure(
          [...verdict.reasons, ...hints].join('; '),
          exitCode: outcome.exitCode);
    }

    final absentCounts =
        kAssetCategories.where((c) => !counts.containsKey(c)).toList();
    if (absentCounts.isNotEmpty) {
      return TaskResult.failure('缺少分类计数输出: ${absentCounts.join(', ')}',
          exitCode: outcome.exitCode);
    }
    for (final category in kAssetCategories) {
      ctx.log('分类计数 $category=${counts[category]}');
    }

    final artifacts = <ArtifactRef>[];
    for (final path in preview.manifestPaths) {
      final file = File(path);
      if (!file.existsSync()) {
        return TaskResult.failure('清单未写入: $path',
            exitCode: outcome.exitCode);
      }
      artifacts.add(ArtifactRef(
        kind: 'assets-manifest',
        path: path,
        bytes: await file.length(),
        sha256: await sha256OfFile(path),
        hashVerified: true,
        extras: {'categoryCounts': counts},
      ));
      ctx.log('清单已写入: $path');
    }
    return TaskResult(
      success: true,
      exitCode: outcome.exitCode,
      artifacts: artifacts,
      workingDirectory: s.repoRoot,
      arguments: command.arguments,
    );
  });
}