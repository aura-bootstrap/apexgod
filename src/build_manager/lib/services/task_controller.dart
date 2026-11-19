import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';

import '../models.dart';
import '../operations/catalog.dart';
import 'log_redactor.dart';
import 'process_runner.dart';
import 'resource_locks.dart';
import 'stores.dart';

class PreflightFailure implements Exception {
  final List<String> missingChecks;

  PreflightFailure(this.missingChecks);

  @override
  String toString() => '必需预检未通过: ${missingChecks.join(', ')}';
}

abstract interface class PreflightGate {
  Future<void> requireFor(OperationSpec spec);
}

class AllowAllPreflight implements PreflightGate {
  @override
  Future<void> requireFor(OperationSpec spec) async {}
}

class TaskCancelledException implements Exception {
  @override
  String toString() => '任务已取消';
}

class CancellationToken {
  bool _cancelled = false;
  final List<ManagedProcess> _owned = [];
  final List<void Function()> _listeners = [];

  bool get isCancelled => _cancelled;

  void register(ManagedProcess process) {
    if (_cancelled) {
      unawaited(process.cancel());
      return;
    }
    _owned.add(process);
  }

  void onCancel(void Function() listener) {
    if (_cancelled) {
      listener();
    } else {
      _listeners.add(listener);
    }
  }

  Future<void> cancel() async {
    if (_cancelled) return;
    _cancelled = true;
    for (final listener in _listeners) {
      listener();
    }
    for (final process in _owned) {
      try {
        await process.cancel();
      } catch (_) {
        // 单个进程终止失败不阻止其余取消。
      }
    }
  }
}

class TaskResult {
  final bool success;
  final String error;
  final List<ArtifactRef> artifacts;
  final RemoteEffect remoteEffect;
  final int? exitCode;
  final int? pid;
  final String workingDirectory;
  final List<String> arguments;

  const TaskResult({
    required this.success,
    this.error = '',
    this.artifacts = const [],
    this.remoteEffect = RemoteEffect.none,
    this.exitCode,
    this.pid,
    this.workingDirectory = '',
    this.arguments = const [],
  });

  factory TaskResult.failure(String error,
          {RemoteEffect remoteEffect = RemoteEffect.none,
          int? exitCode,
          List<ArtifactRef> artifacts = const []}) =>
      TaskResult(
        success: false,
        error: error,
        remoteEffect: remoteEffect,
        exitCode: exitCode,
        artifacts: artifacts,
      );
}

class TaskContext {
  final TaskRecord record;
  final AppSettings settings;
  final ProcessRunner runner;
  final LogSink sink;
  final CancellationToken token;
  final String dataRoot;
  final void Function(String stage) onStage;

  TaskContext({
    required this.record,
    required this.settings,
    required this.runner,
    required this.sink,
    required this.token,
    required this.dataRoot,
    void Function(String stage)? onStage,
  }) : onStage = onStage ?? ((_) {});

  String get taskId => record.id;

  void log(String message) {
    sink.add(LogLine(-1, 'sys', message));
  }

  void stage(String name) {
    log('阶段: $name');
    onStage(name);
  }

  void checkCancelled() {
    if (token.isCancelled) throw TaskCancelledException();
  }

  /// 启动受管进程并把日志接入任务 Sink;进程归取消令牌所有。
  Future<ManagedProcess> startProcess(CommandSpec command) async {
    checkCancelled();
    log('执行: ${command.display} (cwd=${command.workingDirectory})');
    final managed = await runner.start(command);
    token.register(managed);
    final sub = managed.lines.listen(sink.add);
    unawaited(managed.exitCode.whenComplete(() => sub.cancel()));
    return managed;
  }

  /// 运行到结束;取消时抛 [TaskCancelledException]。
  Future<ProcessOutcome> run(CommandSpec command) async {
    final managed = await startProcess(command);
    final lines = <LogLine>[];
    final sub = managed.lines.listen(lines.add);
    final code = await managed.exitCode;
    await sub.cancel();
    checkCancelled();
    return ProcessOutcome(
      exitCode: code,
      cancelled: managed.cancelRequested,
      lines: lines,
    );
  }
}

typedef OperationAdapter = Future<TaskResult> Function(TaskContext ctx);

class _RunningTask {
  final TaskRecord record;
  final CancellationToken token;
  final LogSink sink;
  final StreamController<LogLine> live;
  String stage;

  _RunningTask(this.record, this.token, this.sink, this.live, this.stage);
}

class _TeeSink implements LogSink {
  final LogSink _file;
  final StreamController<LogLine> _live;

  _TeeSink(this._file, this._live);

  @override
  void add(LogLine line) {
    _file.add(line);
    if (!_live.isClosed) _live.add(line);
  }

  @override
  bool get storageDegraded => _file.storageDegraded;

  @override
  String? get filePath => _file.filePath;

  @override
  Future<void> close() async {
    await _file.close();
    if (!_live.isClosed) await _live.close();
  }
}

class TaskController extends ChangeNotifier {
  final ProcessRunner runner;
  final ResourceLockManager locks;
  final TaskRepository repository;
  final PreflightGate preflight;
  final AppSettings Function() settings;
  final String dataRoot;

  final Map<String, OperationAdapter> _adapters = {};
  final Map<String, _RunningTask> _running = {};
  List<TaskRecord> _history = [];

  TaskController({
    required this.runner,
    required this.locks,
    required this.repository,
    required this.settings,
    required this.dataRoot,
    PreflightGate? preflight,
  }) : preflight = preflight ?? AllowAllPreflight();

  List<TaskRecord> get history => List.unmodifiable(_history);

  List<TaskRecord> get activeTasks =>
      _running.values.map((r) => r.record).toList();

  String? stageOf(String taskId) => _running[taskId]?.stage;

  /// 运行中任务的实时日志流;任务结束后为 null(改读 logPath 文件)。
  Stream<LogLine>? linesOf(String taskId) {
    final live = _running[taskId]?.live;
    if (live == null || live.isClosed) return null;
    return live.stream;
  }

  TaskRecord? taskById(String id) {
    final live = _running[id];
    if (live != null) return live.record;
    for (final record in _history) {
      if (record.id == id) return record;
    }
    return null;
  }

  void registerAdapter(String operationId, OperationAdapter adapter) {
    _adapters[operationId] = adapter;
  }

  bool hasAdapter(String operationId) => _adapters.containsKey(operationId);

  Future<void> init() async {
    _history = await repository.loadAll();
    notifyListeners();
  }

  Future<TaskRecord> start(OperationSpec spec, OperationInput input) async {
    final adapter = _adapters[spec.id];
    if (adapter == null) {
      throw StateError('操作 ${spec.id} 未注册执行逻辑');
    }
    if (spec.requiresConfirmation && !input.confirmed) {
      throw StateError('操作 ${spec.id} 需要本次明确确认');
    }
    await preflight.requireFor(spec);

    final id = newId('task');
    final lockKeys = spec.locksFor(input.params);
    locks.acquire(lockKeys, id);

    final current = settings();
    final logPath =
        '$dataRoot${Platform.pathSeparator}logs${Platform.pathSeparator}$id.log';
    var record = TaskRecord(
      id: id,
      operationId: spec.id,
      target: spec.target,
      risk: spec.risk,
      repoRoot: current.repoRoot,
      head: input.params['head'] ?? '',
      environmentName: input.params['env'] ?? '',
      createdAt: DateTime.now().toUtc(),
      logPath: logPath,
    );
    await repository.append(record);
    record = record.copyWith(
      status: TaskStatus.running,
      startedAt: DateTime.now().toUtc(),
    );
    await repository.append(record);

    final live = StreamController<LogLine>.broadcast();
    final sink = _TeeSink(FileLogSink(logPath), live);
    final token = CancellationToken();
    final running = _RunningTask(record, token, sink, live, '');
    _running[id] = running;
    notifyListeners();

    final ctx = TaskContext(
      record: record,
      settings: current,
      runner: runner,
      sink: sink,
      token: token,
      dataRoot: dataRoot,
      onStage: (stage) {
        running.stage = stage;
        notifyListeners();
      },
    );
    unawaited(_execute(id, spec, adapter, ctx, running));
    return record;
  }

  Future<void> _execute(
    String id,
    OperationSpec spec,
    OperationAdapter adapter,
    TaskContext ctx,
    _RunningTask running,
  ) async {
    TaskResult result;
    try {
      result = await adapter(ctx);
    } on TaskCancelledException {
      result = const TaskResult(success: false, error: '任务已取消');
    } catch (e) {
      result = TaskResult.failure('$e');
    }
    final cancelled = running.token.isCancelled;
    final status = cancelled
        ? TaskStatus.cancelled
        : (result.success ? TaskStatus.succeeded : TaskStatus.failed);
    final error = cancelled && result.error.isEmpty
        ? '任务已取消(不代表线上回滚)'
        : result.error;
    final finished = running.record.copyWith(
      status: status,
      finishedAt: DateTime.now().toUtc(),
      exitCode: result.exitCode,
      pid: result.pid,
      error: status == TaskStatus.succeeded ? '' : error,
      artifacts: result.artifacts,
      remoteEffect: result.remoteEffect,
      workingDirectory: result.workingDirectory,
      arguments: result.arguments,
    );
    // 先释放锁再公布完成:否则观察者看到任务已结束却仍无法取锁。
    locks.releaseAll(id);
    _running.remove(id);
    _history = [finished, ..._history.where((r) => r.id != id)];
    try {
      await repository.append(finished);
    } catch (_) {
      // 历史落盘失败不改变任务结果,内存历史仍可用。
    }
    await running.sink.close();
    notifyListeners();
  }

  Future<void> cancel(String taskId) async {
    final running = _running[taskId];
    if (running == null) return;
    await running.token.cancel();
    notifyListeners();
  }

  Future<void> cancelAll() async {
    for (final id in _running.keys.toList()) {
      await cancel(id);
    }
  }
}