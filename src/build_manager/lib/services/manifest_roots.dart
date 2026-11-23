import 'dart:convert';
import 'dart:io';

import '../models.dart';

const String _assetsManifestFileName = 'assets_manifest.json';

List<String> fengshenManifestCandidates({
  String? manifestOverride,
  Map<String, String>? environment,
}) {
  final env = environment ?? Platform.environment;
  if (manifestOverride != null && manifestOverride.trim().isNotEmpty) {
    return [File(manifestOverride.trim()).absolute.path];
  }
  final assetsOverride = env['FENGSHEN_ASSETS_MANIFEST'];
  if (assetsOverride != null && assetsOverride.trim().isNotEmpty) {
    return [File(assetsOverride.trim()).absolute.path];
  }
  final dataDir = env['FENGSHEN_DATA_DIR'];
  if (dataDir != null && dataDir.trim().isNotEmpty) {
    return ['${dataDir.trim()}\\$_assetsManifestFileName'];
  }
  final home = env['USERPROFILE'] ?? env['HOME'] ?? '.';
  return [
    for (final channel in const ['user', 'dev', 'admin'])
      '$home\\.fengshen\\slicer\\$channel\\$_assetsManifestFileName',
  ];
}

String? resolveFengshenManifestRoot({
  String? manifestOverride,
  Map<String, String>? environment,
}) {
  final paths = fengshenManifestCandidates(
      manifestOverride: manifestOverride, environment: environment);
  for (final path in paths) {
    final file = File(path);
    if (!file.existsSync()) {
      if (paths.length == 1) throw StateError('清单不存在: $path');
      continue;
    }
    try {
      final decoded = jsonDecode(file.readAsStringSync(encoding: utf8));
      final root = decoded is Map<String, Object?> ? decoded['root'] : null;
      if (decoded is! Map<String, Object?> ||
          decoded['schema'] != 1 ||
          root is! String ||
          !RegExp(r'^(?:[A-Za-z]:[\\/]|\\\\)').hasMatch(root)) {
        throw const FormatException('schema=1 且 root 必须为绝对路径');
      }
      return File(root).absolute.path;
    } catch (e) {
      throw StateError('清单解析失败: $path ($e)');
    }
  }
  return null;
}

String requireFengshenManifestRoot({
  String? manifestOverride,
  Map<String, String>? environment,
}) {
  final root = resolveFengshenManifestRoot(
      manifestOverride: manifestOverride, environment: environment);
  if (root != null) return root;
  throw StateError(
      '未找到 $_assetsManifestFileName（~/.fengshen/slicer/user→dev→admin）');
}

String resolveAssetsRoot(
  AppSettings settings, {
  String? manifestOverride,
  Map<String, String>? environment,
}) {
  if (settings.assetsRoot.trim().isNotEmpty) {
    return File(settings.assetsRoot.trim()).absolute.path;
  }
  return requireFengshenManifestRoot(
      manifestOverride: manifestOverride, environment: environment);
}

String resolveModelWeightsRoot(
  AppSettings settings, {
  String? manifestOverride,
  Map<String, String>? environment,
}) {
  final root = resolveAssetsRoot(settings,
      manifestOverride: manifestOverride, environment: environment);
  return '$root\\models';
}

String resolveNativeComponentsRoot(
  AppSettings settings, {
  Map<String, String>? environment,
}) {
  if (settings.nativeComponentsRoot.trim().isNotEmpty) {
    return File(settings.nativeComponentsRoot.trim()).absolute.path;
  }
  return '${requireFengshenManifestRoot(environment: environment)}'
      '\\runtime_bins\\model-center\\components';
}
