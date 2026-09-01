import 'dart:async';

import 'package:flutter/foundation.dart';

import 'engine_client.dart';
import 'models.dart';

/// 任务卡状态。
class TaskState {
  final int id;
  double pct;
  String status; // running | done | failed
  String msg;
  DateTime startedAt;
  DateTime? finishedAt;
  TaskState(this.id)
      : pct = 0,
        status = 'running',
        msg = '',
        startedAt = DateTime.now();
}

class LogLine {
  final String ts, text;
  final LogKind kind;
  const LogLine(this.ts, this.text, this.kind);
}

enum LogKind { plain, stage, ok, err }

/// 全局应用状态:配置 + 授权 + 引擎事件聚合。
class AppState extends ChangeNotifier {
  final EngineClient client;
  AppState(this.client);

  Map<String, dynamic> config = {};
  bool dirty = false;
  LicenseStatus license = LicenseStatus.trial;
  bool ffmpegReady = false;
  String ffmpegInfo = '检测中…';
  bool engineConnected = false;

  // 运行状态
  bool running = false;
  String stage = '';
  double stagePct = 0;
  int doneCount = 0;
  int failCount = 0;
  int targetTotal = 0;
  final Map<int, TaskState> tasks = {};
  final List<LogLine> logs = [];
  static const maxLogs = 500;

  StreamSubscription? _sseSub;
  int _retrySec = 1;

  Future<void> init() async {
    config = await client.getConfig();
    await Future.wait([refreshLicense(), refreshFFmpeg(), refreshRunState()]);
    engineConnected = true;
    refreshBatches();
    notifyListeners();
    _connectEvents();
  }

  // ---- 批次 ----

  List<BatchInfo> batches = [];

  /// 拉取批次列表(批次功能不可用时返回空并降级静默)。
  Future<void> refreshBatches() async {
    try {
      batches = await client.batches();
      notifyListeners();
    } catch (_) {}
  }

  Future<void> refreshLicense() async {
    license = await client.license();
    notifyListeners();
  }

  Future<void> refreshFFmpeg() async {
    try {
      final j = await client.ffmpegStatus();
      ffmpegReady = j['ready'] as bool? ?? false;
      ffmpegInfo = ffmpegReady ? 'ffmpeg 就绪' : (j['error'] as String? ?? '未就绪');
    } catch (_) {
      ffmpegReady = false;
      ffmpegInfo = '状态未知';
    }
    notifyListeners();
  }

  Future<void> refreshRunState() async {
    try {
      final j = await client.runState();
      running = j['running'] as bool? ?? false;
      doneCount = (j['done'] as num?)?.toInt() ?? 0;
      targetTotal = (j['total'] as num?)?.toInt() ?? 0;
      stage = j['stage'] as String? ?? '';
    } catch (_) {}
  }

  void editConfig(String key, Object? value) {
    setPath(config, key, value);
    dirty = true;
    notifyListeners();
  }

  Future<void> saveConfig() async {
    await client.putConfig(config);
    dirty = false;
    notifyListeners();
  }

  Future<void> reloadConfig() async {
    config = await client.getConfig();
    dirty = false;
    notifyListeners();
  }

  Future<Map<String, dynamic>> scan() => client.scan();

  Future<void> startRun() async {
    tasks.clear();
    doneCount = 0;
    failCount = 0;
    stagePct = 0;
    await client.run();
    running = true;
    notifyListeners();
  }

  /// 当前运行批次 id(0=非批次模式)。
  int currentBatchId = 0;

  /// 建批(new)或续跑(resume)并进入运行监听。
  Future<void> startBatch({String mode = 'new', int? batchId}) async {
    tasks.clear();
    doneCount = 0;
    failCount = 0;
    stagePct = 0;
    currentBatchId = await client.startBatch(mode: mode, batchId: batchId);
    running = true;
    refreshBatches();
    notifyListeners();
  }

  Future<void> stopRun() async {
    await client.stop();
  }

  Future<void> downloadFFmpeg(int build) async {
    await client.ffmpegDownload(build);
  }

  // ---- SSE 事件 ----

  void _connectEvents() {
    _sseSub?.cancel();
    _sseSub = client.events().listen(_onEvent, onError: (_) {}, onDone: _reconnect);
  }

  void _reconnect() {
    engineConnected = false;
    notifyListeners();
    Future.delayed(Duration(seconds: _retrySec), () {
      _retrySec = (_retrySec * 2).clamp(1, 8);
      _connectEvents();
    });
  }

  void _onEvent(EngineEvent ev) {
    _retrySec = 1;
    if (!engineConnected) engineConnected = true;
    switch (ev.type) {
      case 'log':
        _appendLog(ev.ts, ev.msg, LogKind.plain);
      case 'stage':
        stage = ev.msg;
        stagePct = 0;
        _appendLog(ev.ts, '== ${ev.msg} ==', LogKind.stage);
      case 'stage_progress':
        stagePct = ev.pct;
      case 'task_start':
        tasks[ev.taskId] = TaskState(ev.taskId);
      case 'task_progress':
        tasks[ev.taskId]?.pct = ev.pct;
      case 'task_done':
        final t = tasks[ev.taskId];
        if (t != null) {
          t.pct = 1;
          t.msg = ev.msg;
          t.finishedAt = DateTime.now();
          final failed = ev.msg != '成功';
          t.status = failed ? 'failed' : 'done';
          if (failed) {
            failCount++;
          } else {
            doneCount++;
          }
        }
        _appendLog(ev.ts, '版本 ${ev.taskId}: ${ev.msg}',
            ev.msg == '成功' ? LogKind.ok : LogKind.err);
      case 'error':
        running = false;
        _appendLog(ev.ts, '错误: ${ev.msg}', LogKind.err);
        refreshBatches();
      case 'all_done':
        running = false;
        _appendLog(ev.ts, '==== ${ev.msg} ====', LogKind.ok);
        refreshBatches();
    }
    notifyListeners();
  }

  void _appendLog(String ts, String text, LogKind kind) {
    logs.add(LogLine(ts, text, kind));
    if (logs.length > maxLogs) {
      logs.removeRange(0, logs.length - maxLogs);
    }
  }

  /// 总进度:出片阶段按完成数,其余阶段按 stagePct。
  double get totalProgress {
    if (!running && doneCount == 0) return stagePct;
    if (targetTotal > 0 && stage == '出片') return doneCount / targetTotal;
    return stagePct;
  }

  /// 平均单版本耗时(秒)。
  double? get avgSeconds {
    final finished =
        tasks.values.where((t) => t.finishedAt != null).toList();
    if (finished.isEmpty) return null;
    final sum = finished.fold<double>(
        0, (s, t) => s + t.finishedAt!.difference(t.startedAt).inSeconds);
    return sum / finished.length;
  }

  /// 预计剩余(秒)。
  double? get etaSeconds {
    final avg = avgSeconds;
    if (avg == null || targetTotal == 0) return null;
    final parallel = (asDouble(getPath(config, 'workers')) ?? 1).clamp(1, 64);
    final remaining = targetTotal - doneCount - failCount;
    if (remaining <= 0) return 0;
    return remaining * avg / parallel;
  }

  @override
  void dispose() {
    _sseSub?.cancel();
    super.dispose();
  }
}
