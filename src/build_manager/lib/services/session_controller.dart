import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';

import '../models.dart';
import 'log_redactor.dart';
import 'process_runner.dart';
import 'resource_locks.dart';
import 'stores.dart';

class SessionSpec {
  final SessionKind kind;
  final String target;
  final List<String> locks;
  final String workingDirectory;
  final String label;

  const SessionSpec({
    required this.kind,
    required this.target,
    this.locks = const [],
    this.workingDirectory = '',
    this.label = '',
  });
}

class SessionContext {
  final String sessionId;
  final AppSettings settings;
  final ProcessRunner runner;
  final LogSink sink;
  final String dataRoot;

  SessionContext({
    required this.sessionId,
    required this.settings,
    required this.runner,
    required this.sink,
    required this.dataRoot,
  });

  void log(String message) {
    sink.add(LogLine(-1, 'sys', message));
  }

  Future<ManagedProcess> startProcess(CommandSpec command) async {
    log('执行: ${command.display} (cwd=${command.workingDirectory})');
    final managed = await runner.start(command);
    final sub = managed.lines.listen(sink.add);
    unawaited(managed.exitCode.whenComplete(() => sub.cancel()));
    return managed;
  }
}

class SessionLaunch {
  final ManagedProcess process;
  final String baseUrl;
  final String stateDir;
  final String appId;
  final String pidFile;

  /// 优雅停止(如 flutter app.stop);超时后控制器走强杀。
  final Future<void> Function()? gracefulStop;

  /// 就绪判定;null 表示进程启动即视为就绪。
  final Future<bool> Function()? readyCheck;

  const SessionLaunch({
    required this.process,
    this.baseUrl = '',
    this.stateDir = '',
    this.appId = '',
    this.pidFile = '',
    this.gracefulStop,
    this.readyCheck,
  });
}

typedef SessionStarter = Future<SessionLaunch> Function(SessionContext ctx);

class _LiveSession {
  SessionRecord record;
  final SessionSpec spec;
  final SessionStarter starter;
  final LogSink sink;
  SessionLaunch? launch;
  Timer? readyTimer;
  bool finalized = false;
  int readyAttempts = 0;

  _LiveSession(this.record, this.spec, this.starter, this.sink);
}

class SessionController extends ChangeNotifier {
  final ProcessRunner runner;
  final ResourceLockManager locks;
  final SessionRepository repository;
  final AppSettings Function() settings;
  final String dataRoot;
  final Duration readyTimeout;
  final Duration readyPollInterval;

  final Map<String, _LiveSession> _live = {};
  List<SessionRecord> _history = [];

  SessionController({
    required this.runner,
    required this.locks,
    required this.repository,
    required this.settings,
    required this.dataRoot,
    this.readyTimeout = const Duration(seconds: 120),
    this.readyPollInterval = const Duration(milliseconds: 500),
  });

  List<SessionRecord> get history => List.unmodifiable(_history);

  List<SessionRecord> get activeSessions => _live.values
      .map((s) => s.record)
      .where((r) => r.isActive)
      .toList();

  SessionRecord? sessionById(String id) {
    final live = _live[id];
    if (live != null) return live.record;
    for (final record in _history) {
      if (record.id == id) return record;
    }
    return null;
  }

  SessionRecord? activeSessionFor(String target, SessionKind kind) {
    for (final session in _live.values) {
      final r = session.record;
      if (r.isActive && r.target == target && r.kind == kind) return r;
    }
    return null;
  }

  /// 会话实时日志流(进程启动后可用);页面据此渲染 LogViewer。
  Stream<LogLine>? linesOf(String sessionId) =>
      _live[sessionId]?.launch?.process.lines;

  /// 重启只恢复历史;旧 PID 不自动接管。
  Future<void> init() async {
    final loaded = await repository.loadAll();
    _history = [];
    for (final record in loaded) {
      if (record.isActive) {
        final orphan = record.copyWith(
          status: SessionStatus.notTakenOver,
          stoppedAt: DateTime.now().toUtc(),
          error: '应用重启,未接管旧进程',
        );
        _history.add(orphan);
        try {
          await repository.append(orphan);
        } catch (_) {}
      } else {
        _history.add(record);
      }
    }
    notifyListeners();
  }

  Future<SessionRecord> start(SessionSpec spec, SessionStarter starter) async {
    final id = newId('sess');
    locks.acquire(spec.locks, id);
    final logPath =
        '$dataRoot${Platform.pathSeparator}logs${Platform.pathSeparator}$id.log';
    final record = SessionRecord(
      id: id,
      kind: spec.kind,
      target: spec.target,
      logPath: logPath,
      startedAt: DateTime.now().toUtc(),
      workingDirectory: spec.workingDirectory,
    );
    final sink = FileLogSink(logPath);
    final live = _LiveSession(record, spec, starter, sink);
    _live[id] = live;
    await _persist(live);
    notifyListeners();
    unawaited(_launch(live));
    return record;
  }

  Future<void> _launch(_LiveSession live) async {
    final ctx = SessionContext(
      sessionId: live.record.id,
      settings: settings(),
      runner: runner,
      sink: live.sink,
      dataRoot: dataRoot,
    );
    SessionLaunch launch;
    try {
      launch = await live.starter(ctx);
    } catch (e) {
      await _finalize(live, SessionStatus.failed, error: '会话启动失败: $e');
      return;
    }
    if (live.finalized) return;
    live.launch = launch;
    final desc = await launch.process.descriptor;
    live.record = live.record.copyWith(
      rootPid: launch.process.pid,
      processStartedAt: desc?.creationTime,
      executablePath: desc?.executablePath ?? '',
      baseUrl: launch.baseUrl,
      stateDir: launch.stateDir,
      appId: launch.appId,
      pidFile: launch.pidFile,
    );
    await _persist(live);
    notifyListeners();

    unawaited(launch.process.exitCode.then((code) async {
      if (live.finalized) return;
      final status = live.record.status;
      final expectedExit = status == SessionStatus.running ||
          status == SessionStatus.degraded ||
          status == SessionStatus.stopping;
      await _finalize(
        live,
        expectedExit ? SessionStatus.stopped : SessionStatus.failed,
        error: expectedExit ? '' : '进程提前退出(退出码 $code)',
      );
    }));

    if (launch.readyCheck == null) {
      live.record = live.record.copyWith(status: SessionStatus.running);
      await _persist(live);
      notifyListeners();
      return;
    }
    final maxAttempts =
        readyTimeout.inMilliseconds ~/ readyPollInterval.inMilliseconds;
    live.readyTimer = Timer.periodic(readyPollInterval, (timer) async {
      if (live.finalized) {
        timer.cancel();
        return;
      }
      live.readyAttempts++;
      bool ready = false;
      try {
        ready = await launch.readyCheck!();
      } catch (_) {
        ready = false;
      }
      if (live.finalized) {
        timer.cancel();
        return;
      }
      if (ready) {
        timer.cancel();
        live.record = live.record.copyWith(status: SessionStatus.running);
        await _persist(live);
        notifyListeners();
      } else if (live.readyAttempts >= maxAttempts) {
        timer.cancel();
        await launch.process.cancel();
        await _finalize(live, SessionStatus.failed, error: '就绪检查超时');
      }
    });
  }

  void markDegraded(String sessionId, String reason) {
    final live = _live[sessionId];
    if (live == null || live.finalized) return;
    if (live.record.status != SessionStatus.running) return;
    live.record = live.record.copyWith(
      status: SessionStatus.degraded,
      error: reason,
    );
    unawaited(_persist(live));
    notifyListeners();
  }

  Future<void> stop(String sessionId, {bool force = false}) async {
    final live = _live[sessionId];
    if (live == null || live.finalized) return;
    live.record = live.record.copyWith(status: SessionStatus.stopping);
    await _persist(live);
    notifyListeners();
    final launch = live.launch;
    if (launch != null) {
      if (!force && launch.gracefulStop != null) {
        try {
          await launch.gracefulStop!()
              .timeout(const Duration(seconds: 10));
        } catch (_) {
          // 优雅停止失败/超时,走强杀。
        }
      }
      if (!live.finalized) {
        try {
          await launch.process.cancel();
        } catch (_) {}
        try {
          await launch.process.exitCode
              .timeout(const Duration(seconds: 15));
        } catch (_) {}
      }
    }
    await _finalize(live, SessionStatus.stopped);
  }

  Future<SessionRecord> restart(String sessionId, {bool force = false}) async {
    final live = _live[sessionId];
    if (live == null) throw StateError('会话 $sessionId 不存在');
    final spec = live.spec;
    final starter = live.starter;
    await stop(sessionId, force: force);
    return start(spec, starter);
  }

  Future<void> stopAll({bool force = false}) async {
    for (final id in _live.keys.toList()) {
      await stop(id, force: force);
    }
  }

  Future<void> _finalize(
    _LiveSession live,
    SessionStatus status, {
    String error = '',
  }) async {
    if (live.finalized) return;
    live.finalized = true;
    live.readyTimer?.cancel();
    live.record = live.record.copyWith(
      status: status,
      stoppedAt: DateTime.now().toUtc(),
      error: error,
    );
    // 锁与名册同步释放,避免 stop/restart 在异步落盘间隙撞锁。
    locks.releaseAll(live.record.id);
    _live.remove(live.record.id);
    _history = [live.record, ..._history.where((r) => r.id != live.record.id)];
    notifyListeners();
    await _persist(live);
    await live.sink.close();
  }

  Future<void> _persist(_LiveSession live) async {
    try {
      await repository.append(live.record);
    } catch (_) {
      // 落盘失败保留内存状态。
    }
  }
}