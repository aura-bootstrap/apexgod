import 'dart:convert';
import 'dart:io';

import '../models.dart';

/// tasks.jsonl 追加式历史:每次状态迁移追加一行,读取时按 id 折叠取最新。
class TaskRepository {
  final String dataRoot;

  TaskRepository(this.dataRoot);

  String get path => '$dataRoot${Platform.pathSeparator}tasks.jsonl';

  Future<void> append(TaskRecord record) async {
    final file = File(path);
    await file.parent.create(recursive: true);
    await file.writeAsString(
      '${jsonEncode(record.toJson())}\n',
      mode: FileMode.append,
      encoding: utf8,
      flush: true,
    );
  }

  Future<List<TaskRecord>> loadAll() async {
    final file = File(path);
    if (!file.existsSync()) return [];
    final latest = <String, TaskRecord>{};
    for (final line in await file.readAsLines(encoding: utf8)) {
      if (line.trim().isEmpty) continue;
      try {
        final decoded = jsonDecode(line);
        if (decoded is Map<String, Object?>) {
          final record = TaskRecord.fromJson(decoded);
          latest[record.id] = record;
        }
      } catch (_) {
        // 损坏行跳过,不影响其余历史。
      }
    }
    final list = latest.values.toList()
      ..sort((a, b) => b.createdAt.compareTo(a.createdAt));
    return list;
  }
}

class SessionRepository {
  final String dataRoot;

  SessionRepository(this.dataRoot);

  String get path => '$dataRoot${Platform.pathSeparator}sessions.jsonl';

  Future<void> append(SessionRecord record) async {
    final file = File(path);
    await file.parent.create(recursive: true);
    await file.writeAsString(
      '${jsonEncode(record.toJson())}\n',
      mode: FileMode.append,
      encoding: utf8,
      flush: true,
    );
  }

  Future<List<SessionRecord>> loadAll() async {
    final file = File(path);
    if (!file.existsSync()) return [];
    final latest = <String, SessionRecord>{};
    for (final line in await file.readAsLines(encoding: utf8)) {
      if (line.trim().isEmpty) continue;
      try {
        final decoded = jsonDecode(line);
        if (decoded is Map<String, Object?>) {
          final record = SessionRecord.fromJson(decoded);
          latest[record.id] = record;
        }
      } catch (_) {}
    }
    final list = latest.values.toList()
      ..sort((a, b) => b.startedAt.compareTo(a.startedAt));
    return list;
  }
}

String newId(String prefix) {
  final now = DateTime.now().toUtc();
  final stamp = now.millisecondsSinceEpoch.toRadixString(36);
  final rand = now.microsecondsSinceEpoch % 0xFFFF;
  return '$prefix-$stamp-${rand.toRadixString(16).padLeft(4, '0')}';
}