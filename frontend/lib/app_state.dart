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
  // ffmpeg 就绪状态机(引擎后台静默推进:内置 → 系统 PATH → 静默安装)
  bool ffmpegReady = false;
  String ffmpegPhase = 'checking'; // checking|downloading|ready|failed
  double ffmpegPct = 0; // downloading 进度 0~1
  String ffmpegSource = ''; // ready 时的来源(内置/系统 PATH)
  String ffmpegError = ''; // failed 时的错误细节
  String ffmpegInfo = 'ffmpeg 检查中…';
  // 编码模式(启动检查时探针判定并记录;''=未判定 gpu=硬编可用 cpu=软编)
  String encodeMode = '';
  String encodeCodec = ''; // 配置的源编码器(encodeMode=cpu 时已被回退为 libx264)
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
    refreshTasks();
    notifyListeners();
    _connectEvents();
  }

  // ---- 任务 ----

  /// 任务列表(最新在前)。
  List<TaskInfo> taskList = [];

  /// 运行页当前查看的任务 id(0=未选择)。
  int selectedTaskId = 0;

  /// 引擎正在运行的任务 id(来自 /api/run/state,0=空闲)。
  int runningTaskId = 0;

  /// 点任务卡片后的跳转回调(由 Root 注入:切到运行页)。
  void Function(int id)? onOpenTask;

  /// 拉取任务列表(任务功能不可用时返回空并降级静默)。
  Future<void> refreshTasks() async {
    try {
      taskList = await client.tasks();
      // 选中任务被删后回落
      if (selectedTaskId > 0 &&
          !taskList.any((t) => t.id == selectedTaskId)) {
        selectedTaskId = 0;
      }
      notifyListeners();
    } catch (_) {}
  }

  /// 当前选中的任务(不在列表中为 null)。
  TaskInfo? get selectedTask {
    for (final t in taskList) {
      if (t.id == selectedTaskId) return t;
    }
    return null;
  }

  /// 引擎正在运行的任务(不在列表中为 null)。
  TaskInfo? get runningTask {
    for (final t in taskList) {
      if (t.id == runningTaskId) return t;
    }
    return null;
  }

  /// 选中任务并跳转运行页(任务卡片点击)。
  void openTask(int id) {
    selectedTaskId = id;
    notifyListeners();
    onOpenTask?.call(id);
  }

  /// 队列中等待自动调度的任务数(由任务列表 queued 状态派生;
  /// 任何入队/出队/调度都伴随 refreshTasks,无需依赖 run/state 的刷新时机)
  int get queuedCount => taskList.where((t) => t.status == 'queued').length;

  /// 创建任务;runNow=true 时创建即运行(引擎忙则自动入队)并选中。
  /// target>0 时覆盖生成目标数快照(0=沿用全局配置)。
  /// 返回创建出的任务(status 为 running/queued/created)。
  Future<TaskInfo> createTask({
    String name = '',
    required String srcDir,
    String episodeRegex = '',
    List<String> episodeFiles = const [],
    String outDir = '',
    int target = 0,
    bool runNow = false,
  }) async {
    final tk = await client.createTask(
      name: name,
      srcDir: srcDir,
      episodeRegex: episodeRegex,
      episodeFiles: episodeFiles,
      outDir: outDir,
      target: target,
      runNow: runNow,
    );
    if (runNow && tk.status == 'running') {
      _resetRunView(taskId: tk.id, target: tk.target);
    } else if (tk.status == 'queued') {
      refreshRunState(); // 入队:同步队列计数(头部「队列中还有 N 个」)
    }
    await refreshTasks();
    selectedTaskId = tk.id;
    notifyListeners();
    return tk;
  }

  /// 运行(续跑)任务;引擎忙时由引擎入队,一轮结束自动调度。
  /// 返回 'started' | 'queued'。
  Future<String> runTask(int id) async {
    final status = await client.runTask(id);
    var target = 0;
    for (final t in taskList) {
      if (t.id == id) target = t.target;
    }
    if (status == 'started') {
      _resetRunView(taskId: id, target: target);
    } else {
      // 入队:选中它,运行页可见队列位置;计数器仍属于在跑的任务,不清
      selectedTaskId = id;
      refreshRunState(); // 同步队列计数(头部「队列中还有 N 个」)
    }
    await refreshTasks();
    notifyListeners();
    return status;
  }

  /// 手动暂停任务:运行中 → 停止(队列继续);排队中 → 移出队列。
  Future<void> stopTask(int id) async {
    await client.stopTask(id);
    await Future.wait([refreshTasks(), refreshRunState()]);
    notifyListeners();
  }

  /// 清版本卡/计数并绑定运行中的任务 id;target 来自任务快照(秒级展示 0/N)。
  void _resetRunView({required int taskId, int target = 0}) {
    tasks.clear();
    doneCount = 0;
    failCount = 0;
    stagePct = 0;
    targetTotal = target;
    running = true;
    runningTaskId = taskId;
    selectedTaskId = taskId;
  }

  Future<void> deleteTask(int id) async {
    await client.deleteTask(id);
    if (selectedTaskId == id) selectedTaskId = 0;
    await refreshTasks();
  }

  Future<void> refreshLicense() async {
    license = await client.license();
    notifyListeners();
  }

  Future<void> refreshFFmpeg() async {
    try {
      final j = await client.ffmpegStatus();
      ffmpegPhase = j['phase'] as String? ??
          ((j['ready'] as bool? ?? false) ? 'ready' : 'failed');
      ffmpegReady = j['ready'] as bool? ?? ffmpegPhase == 'ready';
      ffmpegPct = (j['pct'] as num?)?.toDouble() ?? 0;
      ffmpegSource = j['source'] as String? ?? '';
      ffmpegError = j['error'] as String? ?? '';
      encodeMode = j['encode_mode'] as String? ?? '';
      encodeCodec = j['encode_codec'] as String? ?? '';
      ffmpegInfo = switch (ffmpegPhase) {
        'ready' => ffmpegSource.isEmpty ? 'ffmpeg 就绪' : 'ffmpeg 就绪($ffmpegSource)',
        'checking' => 'ffmpeg 检查中…',
        'downloading' => 'ffmpeg 安装中 ${(ffmpegPct * 100).round()}%',
        _ => 'ffmpeg 未就绪',
      };
    } catch (_) {
      ffmpegReady = false;
      ffmpegInfo = 'ffmpeg 状态未知';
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
      runningTaskId = (j['task_id'] as num?)?.toInt() ?? 0;
      // 引擎在跑而界面未选中/正看着别的任务时,跟随运行中的任务
      // (队列自动推进时运行页随之切到新任务)
      if (running && runningTaskId > 0 && selectedTaskId != runningTaskId) {
        var target = 0;
        for (final t in taskList) {
          if (t.id == runningTaskId) target = t.target;
        }
        _resetRunView(taskId: runningTaskId, target: target);
      }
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

  /// 全局停止:取消当前运行 + 清空队列(排队任务全部暂停)。
  Future<void> stopRun() async {
    await client.stop();
    await Future.wait([refreshTasks(), refreshRunState()]);
    notifyListeners();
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
        // 阶段切换是运行开始的最早信号:运行若非本端发起
        // (外部 API 调用/引擎重启后遗留),补对运行状态与任务跟随
        // (先拉任务列表,runningTask 才能解析出名字/目标)
        if (!running) refreshTasks().then((_) => refreshRunState());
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
      case 'queue':
        // 队列变化(任何端的入队/出队/调度):刷新任务列表,queuedCount 随之更新
        refreshTasks();
      case 'ffmpeg':
        // ffmpeg 状态机迁移(检查/安装进度/就绪/失败):刷新状态条与向导门禁
        refreshFFmpeg();
      case 'error':
        running = false;
        _appendLog(ev.ts, '错误: ${ev.msg}', LogKind.err);
        _afterRunEnd();
      case 'all_done':
        running = false;
        _appendLog(ev.ts, '==== ${ev.msg} ====', LogKind.ok);
        _afterRunEnd();
    }
    notifyListeners();
  }

  /// 一轮结束:刷新任务列表;稍后再对一次运行状态——
  /// 队列非空时引擎会立即自动开跑下一个,运行页跟随切换。
  void _afterRunEnd() {
    refreshTasks().then((_) => Future.delayed(
        const Duration(milliseconds: 300), refreshRunState));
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
