import 'dart:convert';
import 'dart:io';

class ProcessDescriptor {
  final int pid;
  final int parentPid;
  final DateTime? creationTime;
  final String executablePath;
  final String commandLine;

  const ProcessDescriptor({
    required this.pid,
    this.parentPid = 0,
    this.creationTime,
    this.executablePath = '',
    this.commandLine = '',
  });

  /// 同一性判定:PID 相同且创建时间一致(防 PID 复用);
  /// 若提供了可执行路径,还要求路径一致。
  bool matches(ProcessDescriptor other, {bool checkPath = true}) {
    if (pid != other.pid) return false;
    if (creationTime != null &&
        other.creationTime != null &&
        creationTime!.millisecondsSinceEpoch !=
            other.creationTime!.millisecondsSinceEpoch) {
      return false;
    }
    if (checkPath &&
        executablePath.isNotEmpty &&
        other.executablePath.isNotEmpty &&
        executablePath.toLowerCase() != other.executablePath.toLowerCase()) {
      return false;
    }
    return true;
  }
}

class OwnershipLoss implements Exception {
  final String reason;
  OwnershipLoss(this.reason);
  @override
  String toString() => '进程所有权失效: $reason';
}

abstract interface class ProcessIdentity {
  Future<ProcessDescriptor?> inspect(int pid);
  Future<void> terminateOwnedTree(ProcessDescriptor expected);
  Future<int?> portOwner(int port);
}

DateTime? _parseWmiDate(String? raw) {
  // CIM DateTime 格式: 20261119123456.123456+480
  if (raw == null || raw.length < 14) return null;
  final y = int.tryParse(raw.substring(0, 4));
  final mo = int.tryParse(raw.substring(4, 6));
  final d = int.tryParse(raw.substring(6, 8));
  final h = int.tryParse(raw.substring(8, 10));
  final mi = int.tryParse(raw.substring(10, 12));
  final s = int.tryParse(raw.substring(12, 14));
  if (y == null || mo == null || d == null) return null;
  var dt = DateTime(y, mo, d, h ?? 0, mi ?? 0, s ?? 0);
  final tzIdx = raw.indexOf(RegExp(r'[+-]'), 14);
  if (tzIdx > 0) {
    final offsetMin = int.tryParse(raw.substring(tzIdx + 1));
    if (offsetMin != null) {
      final sign = raw[tzIdx] == '-' ? -1 : 1;
      dt = dt.subtract(Duration(minutes: sign * offsetMin));
    }
  }
  return dt.toUtc();
}

/// Windows 实现:通过 CIM 查询进程身份,taskkill /T 终止拥有的进程树。
class WindowsProcessIdentity implements ProcessIdentity {
  final Duration queryTimeout;

  WindowsProcessIdentity({this.queryTimeout = const Duration(seconds: 20)});

  Future<String> _powershell(String script) async {
    final result = await Process.run(
      'powershell.exe',
      ['-NoProfile', '-NonInteractive', '-Command', script],
      runInShell: false,
    ).timeout(queryTimeout);
    if (result.exitCode != 0) {
      throw StateError('PowerShell 查询失败(${result.exitCode}): ${result.stderr}');
    }
    return (result.stdout as String).trim();
  }

  @override
  Future<ProcessDescriptor?> inspect(int pid) async {
    final script =
        'Get-CimInstance Win32_Process -Filter "ProcessId=$pid" '
        '| Select-Object ProcessId,ParentProcessId,CreationDate,ExecutablePath,CommandLine '
        '| ConvertTo-Json -Compress';
    final out = await _powershell(script);
    if (out.isEmpty) return null;
    final decoded = jsonDecode(out);
    if (decoded is! Map<String, Object?>) return null;
    final creation = decoded['CreationDate'];
    return ProcessDescriptor(
      pid: pid,
      parentPid: (decoded['ParentProcessId'] as num?)?.toInt() ?? 0,
      creationTime: creation is String
          ? _parseWmiDate(creation)
          : creation is Map<String, Object?>
              ? _parseWmiDate(creation['DateTime'] as String?)
              : null,
      executablePath: (decoded['ExecutablePath'] as String?) ?? '',
      commandLine: (decoded['CommandLine'] as String?) ?? '',
    );
  }

  @override
  Future<void> terminateOwnedTree(ProcessDescriptor expected) async {
    final current = await inspect(expected.pid);
    if (current == null) {
      throw OwnershipLoss('进程 ${expected.pid} 已退出');
    }
    if (!current.matches(expected)) {
      throw OwnershipLoss('进程 ${expected.pid} 身份已变化(PID 可能被复用)');
    }
    final result = await Process.run(
      'taskkill.exe',
      ['/T', '/F', '/PID', '${expected.pid}'],
      runInShell: false,
    ).timeout(queryTimeout);
    if (result.exitCode != 0) {
      final after = await inspect(expected.pid);
      if (after != null) {
        throw StateError('taskkill 失败(${result.exitCode}): ${result.stderr}');
      }
    }
  }

  @override
  Future<int?> portOwner(int port) async {
    final script =
        'Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue '
        '| Select-Object -First 1 -ExpandProperty OwningProcess';
    try {
      final out = await _powershell(script);
      return int.tryParse(out);
    } catch (_) {
      return null;
    }
  }
}