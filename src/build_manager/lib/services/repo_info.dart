import 'dart:convert';
import 'dart:io';

class GitInfo {
  final String head;
  final String branch;
  final bool dirty;
  final List<String> statusLines;

  const GitInfo({
    required this.head,
    required this.branch,
    required this.dirty,
    this.statusLines = const [],
  });
}

Future<String> _git(String repoRoot, List<String> args) async {
  final result = await Process.run('git', ['-C', repoRoot, ...args],
      runInShell: false);
  if (result.exitCode != 0) {
    throw StateError('git ${args.join(' ')} 失败(${result.exitCode}): '
        '${result.stderr}');
  }
  return (result.stdout as String).trim();
}

Future<String> gitHead(String repoRoot) => _git(repoRoot, ['rev-parse', 'HEAD']);

Future<String> gitBranch(String repoRoot) =>
    _git(repoRoot, ['branch', '--show-current']);

Future<GitInfo> readGitInfo(String repoRoot) async {
  final head = await gitHead(repoRoot);
  final branch = await gitBranch(repoRoot);
  final status = await _git(
      repoRoot, ['status', '--porcelain=v1', '--untracked-files=normal']);
  final lines = status
      .split('\n')
      .map((l) => l.trimRight())
      .where((l) => l.isNotEmpty)
      .toList();
  return GitInfo(
      head: head, branch: branch, dirty: lines.isNotEmpty, statusLines: lines);
}

/// 最新正式 v3.x.y tag(按版本号排序,非提交时间)。
Future<String?> latestV3Tag(String repoRoot) async {
  final out = await _git(repoRoot, ['tag', '--list', 'v3.*']);
  final tags = out
      .split('\n')
      .map((t) => t.trim())
      .where((t) => RegExp(r'^v3\.\d+\.\d+$').hasMatch(t))
      .toList();
  if (tags.isEmpty) return null;
  int compare(String a, String b) {
    final pa = a.substring(1).split('.').map(int.parse).toList();
    final pb = b.substring(1).split('.').map(int.parse).toList();
    for (var i = 0; i < 3; i++) {
      if (pa[i] != pb[i]) return pa[i].compareTo(pb[i]);
    }
    return 0;
  }

  tags.sort(compare);
  return tags.last;
}

class VersionInfo {
  final String version;
  final int build;
  final String raw;

  const VersionInfo({
    required this.version,
    required this.build,
    required this.raw,
  });

  /// version.json 真值源:{"version":"3.13.3","build":17} 或含 +build 字符串。
  factory VersionInfo.fromJsonText(String text) {
    final decoded = jsonDecode(text);
    if (decoded is! Map<String, Object?>) {
      throw const FormatException('version.json 顶层不是 object');
    }
    var version = decoded['version'] is String ? decoded['version'] as String : '';
    var build = decoded['build'] is int ? decoded['build'] as int : 0;
    if (version.contains('+')) {
      final parts = version.split('+');
      version = parts[0];
      build = int.tryParse(parts[1]) ?? build;
    }
    if (!RegExp(r'^\d+\.\d+\.\d+$').hasMatch(version)) {
      throw FormatException('version.json 版本非法: $version');
    }
    return VersionInfo(version: version, build: build, raw: text);
  }

  String get full => '$version+$build';

  /// 与最新 tag 比较是否递增。
  bool isNewerThanTag(String? tag) {
    if (tag == null) return true;
    final tagVersion = tag.substring(1);
    final a = version.split('.').map(int.parse).toList();
    final b = tagVersion.split('.').map(int.parse).toList();
    for (var i = 0; i < 3; i++) {
      if (a[i] != b[i]) return a[i] > b[i];
    }
    return false;
  }
}

Future<VersionInfo> readVersionJson(String repoRoot) async {
  final file = File('$repoRoot\\version.json');
  if (!file.existsSync()) {
    throw StateError('缺少 version.json: ${file.path}');
  }
  return VersionInfo.fromJsonText(await file.readAsString(encoding: utf8));
}