import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';

Future<String> sha256OfFile(String path) async {
  final digest = await sha256.bind(File(path).openRead()).first;
  return digest.toString();
}

class ManifestArtifact {
  final String path;
  final String sha256;
  final int bytes;

  const ManifestArtifact({
    required this.path,
    required this.sha256,
    required this.bytes,
  });

  factory ManifestArtifact.fromJson(Map<String, Object?> j) {
    final path = j['path'];
    final hash = j['sha256'];
    final bytes = j['bytes'];
    if (path is! String || path.isEmpty) {
      throw const FormatException('manifest artifact 缺少 path');
    }
    if (hash is! String || !RegExp(r'^[0-9a-f]{64}$').hasMatch(hash)) {
      throw FormatException('manifest artifact $path 的 sha256 非法');
    }
    if (bytes is! int || bytes < 0) {
      throw FormatException('manifest artifact $path 的 bytes 非法');
    }
    return ManifestArtifact(path: path, sha256: hash, bytes: bytes);
  }
}

class ComponentManifest {
  final int schema;
  final String component;
  final String channel;
  final String version;
  final int build;
  final String sourceCommit;
  final String builtAtUtc;
  final String partDir;
  final List<ManifestArtifact> artifacts;
  final Map<String, Object?> extra;

  const ComponentManifest({
    required this.schema,
    required this.component,
    required this.channel,
    this.version = '',
    this.build = 0,
    this.sourceCommit = '',
    this.builtAtUtc = '',
    required this.partDir,
    required this.artifacts,
    this.extra = const {},
  });

  factory ComponentManifest.fromJson(Map<String, Object?> j) {
    if (j['schema'] != 1) {
      throw FormatException('manifest schema 非法: ${j['schema']}');
    }
    final component = j['component'];
    final channel = j['channel'];
    final partDir = j['part_dir'];
    if (component is! String || component.isEmpty) {
      throw const FormatException('manifest 缺少 component');
    }
    if (channel is! String ||
        !const ['user', 'dev', 'admin', 'shared'].contains(channel)) {
      throw FormatException('manifest channel 非法: $channel');
    }
    if (partDir is! String || partDir.isEmpty) {
      throw const FormatException('manifest 缺少 part_dir');
    }
    final artifacts = (j['artifacts'] as List?)
            ?.whereType<Map<String, Object?>>()
            .map(ManifestArtifact.fromJson)
            .toList() ??
        const [];
    final commit = j['source_commit'];
    if (commit is String &&
        commit.isNotEmpty &&
        !RegExp(r'^[0-9a-f]{40}$').hasMatch(commit)) {
      throw FormatException('manifest source_commit 非法: $commit');
    }
    return ComponentManifest(
      schema: 1,
      component: component,
      channel: channel,
      version: j['version'] is String ? j['version'] as String : '',
      build: j['build'] is int ? j['build'] as int : 0,
      sourceCommit: commit is String ? commit : '',
      builtAtUtc: j['built_at_utc'] is String ? j['built_at_utc'] as String : '',
      partDir: partDir,
      artifacts: artifacts,
      extra: j['extra'] is Map<String, Object?>
          ? j['extra'] as Map<String, Object?>
          : const {},
    );
  }

  ManifestArtifact? artifactByPath(String relative) {
    for (final a in artifacts) {
      if (a.path == relative) return a;
    }
    return null;
  }
}

Future<ComponentManifest> readComponentManifest(String path) async {
  final file = File(path);
  if (!file.existsSync()) {
    throw FormatException('缺少组件 manifest: $path');
  }
  final decoded = jsonDecode(await file.readAsString(encoding: utf8));
  if (decoded is! Map<String, Object?>) {
    throw FormatException('manifest 顶层不是 object: $path');
  }
  return ComponentManifest.fromJson(decoded);
}

/// 逐条重算 manifest 产物哈希/体积;返回问题清单(空=全部通过)。
Future<List<String>> verifyManifestArtifacts(
  ComponentManifest manifest,
  String baseRoot,
) async {
  final problems = <String>[];
  for (final artifact in manifest.artifacts) {
    final absolute = '$baseRoot\\${artifact.path.replaceAll('/', '\\')}';
    final file = File(absolute);
    if (!file.existsSync()) {
      problems.add('产物缺失: $absolute');
      continue;
    }
    final actual = await sha256OfFile(absolute);
    if (actual != artifact.sha256) {
      problems.add('哈希不符: $absolute 期望 ${artifact.sha256} 实得 $actual');
      continue;
    }
    final size = await file.length();
    if (size != artifact.bytes) {
      problems.add('体积不符: $absolute 期望 ${artifact.bytes} 实得 $size');
    }
  }
  return problems;
}