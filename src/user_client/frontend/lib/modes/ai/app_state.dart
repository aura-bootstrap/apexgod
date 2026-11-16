import 'dart:async';

import 'package:flutter/foundation.dart';

import '../../cardkey.dart';
import 'engine_client.dart';
import 'models.dart';

class LogLine {
  final String ts, text;
  final LogKind kind;
  const LogLine(this.ts, this.text, this.kind);
}

enum LogKind { plain, stage, ok, err, warn, debug }

/// 全局应用状态:配置 + 授权 + 引擎事件聚合。
class AppState extends ChangeNotifier {
  final EngineClient client;
  AppState(this.client);

  Map<String, dynamic> config = {};
  List<TextTemplateInfo> templates = const [];
  bool templatesLoading = false;
  String templatesError = '';
  final Map<String, TextTemplateDetailInfo> _templateDetails = {};
  final Map<String, Future<TextTemplateDetailInfo>> _templateDetailRequests = {};
  bool _templateRefreshInFlight = false;
  CardkeyStatus cardkey = CardkeyStatus.inactive;
  String cardkeyError = '';
  // ffmpeg 就绪状态机(引擎后台静默推进:内置 → 系统 PATH → 静默安装)
  bool ffmpegReady = false;
  String ffmpegPhase = 'checking'; // checking|downloading|ready|failed
  double ffmpegPct = 0; // downloading 进度 0~1
  String ffmpegSource = ''; // ready 时的来源(内置/系统 PATH)
  String ffmpegError = ''; // failed 时的错误细节
  String ffmpegInfo = 'FFmpeg 检查中…';
  bool ffmpegOpenCL = false; // 就绪时一次性探测的 OpenCL(GPU 色彩流水线)可用性
  bool ffmpegOpenCLChecked = false;
  // 编码能力判定 + 整机 CPU/GPU/内存实时占用。
  String encodeMode = '';
  String encodeCodec = '';
  double ffmpegCpuUsage = 0;
  double ffmpegGpuUsage = 0;
  double ffmpegMemUsage = 0;
  int ffmpegProcessCount = 0;
  bool engineConnected = false;
  bool generationStatusChecked = false;
  bool generationConnected = false;
  bool faceDetectionAvailable = false;

  String get faceDetectionStatusLabel {
    if (!generationStatusChecked) return 'OpenCV 检查中…';
    if (generationConnected && faceDetectionAvailable) return 'OpenCV 已连接';
    return 'OpenCV 未连接或不可用';
  }

  String get openCLStatusLabel {
    if (!ffmpegOpenCLChecked) {
      if (ffmpegReady || ffmpegPhase == 'checking' || ffmpegPhase == 'downloading') {
        return 'OpenCL 检查中…';
      }
      return 'OpenCL 未检测';
    }
    return ffmpegOpenCL ? 'OpenCL 可用' : 'OpenCL 不可用';
  }

  // V3 运行状态：活动任务由 run/state 的字符串 ID 数组给出。
  bool running = false;
  String stage = '';
  List<String> activeTaskIds = [];
  final List<LogLine> logs = [];
  static const maxLogs = 500;

  StreamSubscription? _sseSub;
  Timer? _ffmpegStartupReconcile;
  Timer? _resourceUsageTimer;
  Timer? _reconnectTimer;
  Timer? _configRefreshTimer;
  Timer? _generationStatusTimer;
  bool _resourceUsageInFlight = false;
  bool _configRefreshInFlight = false;
  bool _generationStatusInFlight = false;
  int _ffmpegStartupGeneration = 0;
  int _retrySec = 1;
  bool _closing = false;
  Future<void>? _shutdown;

  Future<void> init() async {
    _connectEvents();
    await Future.wait([refreshGenerationStatus(), refreshCardkey(reconcile: true)]);
    if (cardkey.isActive) {
      await refreshConfig(refresh: false);
    }
    await Future.wait([refreshFFmpeg(), refreshRunState()]);
    engineConnected = true;
    await refreshTasks(toLatest: true);
    notifyListeners();
    _startFFmpegStartupReconcile();
    _startConfigUpdates();
    _generationStatusTimer = Timer.periodic(
      const Duration(seconds: 15),
      (_) => unawaited(refreshGenerationStatus()),
    );
  }

  Future<void> refreshGenerationStatus() async {
    if (_closing || _generationStatusInFlight) return;
    _generationStatusInFlight = true;
    try {
      final status = await client.generationStatus();
      generationConnected = status['connected'] == true;
      faceDetectionAvailable = status['face_detection_available'] == true;
    } catch (_) {
      generationConnected = false;
      faceDetectionAvailable = false;
    } finally {
      generationStatusChecked = true;
      _generationStatusInFlight = false;
      notifyListeners();
    }
  }

  Future<void> refreshConfig({bool refresh = true}) async {
    if (_closing || !cardkey.isActive || _configRefreshInFlight) return;
    _configRefreshInFlight = true;
    try {
      config = await client.getConfig(refresh: refresh);
      await refreshTemplates();
      notifyListeners();
    } catch (_) {
    } finally {
      _configRefreshInFlight = false;
    }
  }

  Future<void> refreshTemplates() async {
    if (_closing || _templateRefreshInFlight) return;
    final ids = templateIDsFromConfig(config);
    if (ids.isEmpty) {
      templates = const [];
      templatesError = '';
      templatesLoading = false;
      _templateDetails.clear();
      notifyListeners();
      return;
    }
    _templateRefreshInFlight = true;
    templatesLoading = true;
    templatesError = '';
    if (!listEquals(templates.map((item) => item.id).toList(), ids)) {
      templates = const [];
      _templateDetails.clear();
    }
    notifyListeners();
    try {
      final items = await client.getTemplates();
      if (items.length != ids.length) {
        throw const FormatException('模板摘要数量与配置不一致');
      }
      final byID = {for (final item in items) item.id: item};
      final ordered = <TextTemplateInfo>[];
      for (final id in ids) {
        final item = byID[id];
        if (item == null || item.version <= 0 || item.name.trim().isEmpty) {
          throw FormatException('模板摘要缺少或无效: $id');
        }
        ordered.add(item);
      }
      templates = ordered;
      _templateDetails.removeWhere((id, detail) {
        final summary = byID[id];
        return summary == null ||
            detail.version != summary.version ||
            detail.name != summary.name;
      });
    } catch (_) {
      templatesError = '模板标题加载失败，请稍后重试';
    } finally {
      templatesLoading = false;
      _templateRefreshInFlight = false;
      notifyListeners();
    }
  }

  Future<TextTemplateDetailInfo> templateDetail(String id) async {
    final cached = _templateDetails[id];
    if (cached != null) return cached;
    final pending = _templateDetailRequests[id];
    if (pending != null) return pending;
    final request = _fetchTemplateDetail(id);
    _templateDetailRequests[id] = request;
    try {
      return await request;
    } finally {
      _templateDetailRequests.remove(id);
    }
  }

  Future<TextTemplateDetailInfo> _fetchTemplateDetail(String id) async {
    TextTemplateInfo? summary;
    for (final item in templates) {
      if (item.id == id) {
        summary = item;
        break;
      }
    }
    if (summary == null) throw StateError('模板不在当前配置中');
    final detail = await client.getTemplateDetail(id);
    if (detail.id != summary.id ||
        detail.version != summary.version ||
        detail.name != summary.name) {
      throw const FormatException('模板详情与摘要不一致');
    }
    _templateDetails[id] = detail;
    return detail;
  }

  void _startConfigUpdates({bool refreshNow = true}) {
    _configRefreshTimer?.cancel();
    if (_closing || !cardkey.isActive) return;
    if (refreshNow) unawaited(refreshConfig());
    _configRefreshTimer = Timer.periodic(
      const Duration(minutes: 10),
      (_) => unawaited(refreshConfig()),
    );
  }

  void _startFFmpegStartupReconcile() {
    _ffmpegStartupReconcile?.cancel();
    final generation = ++_ffmpegStartupGeneration;
    _scheduleFFmpegStartupReconcile(generation, 0);
  }

  void _scheduleFFmpegStartupReconcile(int generation, int attempts) {
    if (generation != _ffmpegStartupGeneration ||
        ffmpegPhase == 'ready' ||
        ffmpegPhase == 'failed' ||
        attempts >= 60) {
      return;
    }
    _ffmpegStartupReconcile = Timer(const Duration(milliseconds: 500), () async {
      if (generation != _ffmpegStartupGeneration ||
          ffmpegPhase == 'ready' ||
          ffmpegPhase == 'failed') {
        return;
      }
      await refreshFFmpeg();
      _scheduleFFmpegStartupReconcile(generation, attempts + 1);
    });
  }

  // ---- 任务 ----

  /// 任务列表滑动窗口(id 倒序):滚动动态从 SQLite 加载,内存恒 ≤ [taskWindowSize] 条,
  /// 不管往下滚(载入更旧)还是往上滚(载入更新),超出即从另一端裁掉。
  List<TaskInfo> taskList = [];
  static const taskWindowSize = 100;
  static const _taskPageStep = 50; // 触边一次加载的条数

  /// 库内任务总数 + 窗口上下方向是否还有任务(边缘指示器用)。
  int taskTotal = 0;
  bool hasNewerTasks = false, hasOlderTasks = false;
  bool _loadingOlder = false, _loadingNewer = false;

  /// 运行页当前查看的字符串 job ID；空字符串表示未选择。
  String selectedTaskId = '';

  /// run/state 当前报告的首个活动任务；空字符串表示没有可展示的活动 ID。
  String runningTaskId = '';

  /// 窗口外的选中/运行任务快照。
  TaskInfo? _selectedTaskCache, _runningTaskCache;

  /// 启动后首次持久化任务快照中的活动/未知创建任务，用于明确展示重启恢复。
  final Set<String> recoveredTaskIds = {};
  bool _recoverySnapshotPending = true;

  bool isRecoveredTask(String id) => recoveredTaskIds.contains(id);

  /// 点任务卡片后的跳转回调(由 Root 注入:切到运行页)。
  void Function(String id)? onOpenTask;

  /// 任务级失败的 Toast 通道。
  void Function(String msg)? onErrorToast;

  /// 拉取任务窗口。刷新锚点和双向翻页只使用 sequence，不把 job ID 当游标。
  Future<void> refreshTasks({bool toLatest = false}) async {
    try {
      final w = await client.tasks(
          beforeSequence: (toLatest || taskList.isEmpty)
              ? 0
              : taskList.first.sequence + 1,
          limit: taskWindowSize);
      if (_recoverySnapshotPending) {
        for (final task in w.tasks) {
          if (task.runRequested && (task.active || task.createUnknown)) {
            recoveredTaskIds.add(task.id);
          }
        }
        _recoverySnapshotPending = false;
      }
      taskList = w.tasks;
      taskTotal = w.total;
      hasNewerTasks = w.hasNewer;
      hasOlderTasks = w.hasOlder;
      _fillCachesFromWindow();
      notifyListeners();
    } catch (_) {}
  }

  /// 往下滚:载入更旧的一页追加到尾部;超出窗口从顶端(更新的)裁掉。
  Future<void> loadOlderTasks() async {
    if (_loadingOlder || !hasOlderTasks || taskList.isEmpty) return;
    _loadingOlder = true;
    try {
      final w = await client.tasks(
          beforeSequence: taskList.last.sequence, limit: _taskPageStep);
      taskTotal = w.total;
      hasOlderTasks = w.hasOlder;
      if (w.tasks.isNotEmpty) {
        taskList = [...taskList, ...w.tasks];
        if (taskList.length > taskWindowSize) {
          // 顶端被裁 → 上方一定有更新任务
          taskList = taskList.sublist(taskList.length - taskWindowSize);
          hasNewerTasks = true;
        }
      }
      notifyListeners();
    } catch (_) {
    } finally {
      _loadingOlder = false;
    }
  }

  /// 往上滚:载入更新的一页前插;超出窗口从尾部(更旧的)裁掉。
  /// 返回是否真前插:调用方仅在前插时才回顶,空操作不得拽动滚动位置。
  Future<bool> loadNewerTasks() async {
    if (_loadingNewer || !hasNewerTasks || taskList.isEmpty) return false;
    _loadingNewer = true;
    var prepended = false;
    try {
      final w = await client.tasks(
          afterSequence: taskList.first.sequence, limit: _taskPageStep);
      taskTotal = w.total;
      hasNewerTasks = w.hasNewer;
      if (w.tasks.isNotEmpty) {
        prepended = true;
        taskList = [...w.tasks, ...taskList];
        if (taskList.length > taskWindowSize) {
          taskList = taskList.sublist(0, taskWindowSize);
          hasOlderTasks = true;
        }
      }
      notifyListeners();
      return prepended;
    } catch (_) {
      return false;
    } finally {
      _loadingNewer = false;
    }
  }

  void _fillCachesFromWindow() {
    for (final t in taskList) {
      if (t.id == selectedTaskId) _selectedTaskCache = t;
      if (t.id == runningTaskId) _runningTaskCache = t;
    }
  }

  /// 当前选中的任务(窗口内直取;被窗口裁掉时用快照)。
  TaskInfo? get selectedTask {
    for (final t in taskList) {
      if (t.id == selectedTaskId) return t;
    }
    return _selectedTaskCache?.id == selectedTaskId ? _selectedTaskCache : null;
  }

  /// 引擎正在运行的任务(窗口内直取;被窗口裁掉时用快照)。
  TaskInfo? get runningTask {
    for (final t in taskList) {
      if (t.id == runningTaskId) return t;
    }
    return _runningTaskCache?.id == runningTaskId ? _runningTaskCache : null;
  }

  String get stageLabel => runningTask?.stageLabel ?? (stage.isEmpty ? '' : '任务处理中');

  /// 选中任务并跳转运行页(任务卡片点击)。
  void openTask(String id) {
    if (id.isEmpty) return;
    selectedTaskId = id;
    var found = false;
    for (final t in taskList) {
      if (t.id == id) {
        _selectedTaskCache = t;
        found = true;
      }
    }
    if (!found) {
      client.taskDetail(id).then((t) {
        if (selectedTaskId == id) _selectedTaskCache = t;
        notifyListeners();
      }).catchError((_) {});
    }
    notifyListeners();
    onOpenTask?.call(id);
  }

  /// 队列中等待自动调度的任务数(来自 /api/run/state 的 queued 字段——
  /// 排队任务可能落在滚动窗口外,不能从 taskList 派生;EvQueue 事件伴随 refreshRunState 刷新)。
  int queuedCount = 0;

  /// 创建单张正脸截图与文本模板草稿。
  Future<TaskInfo> createTask(PortraitVideoDraft draft) async {
    final tk = await client.createTask(draft);
    selectedTaskId = tk.id;
    _selectedTaskCache = tk;
    await refreshTasks(toLatest: true);
    if (draft.runNow) await refreshRunState();
    notifyListeners();
    return tk;
  }

  /// 请求运行 queued 草稿任务；返回真实 V3 状态，不伪造 started 状态。
  Future<String> runTask(String id) async {
    final status = await client.runTask(id);
    selectedTaskId = id;
    await Future.wait([refreshTasks(), refreshRunState()]);
    notifyListeners();
    return status;
  }

  Future<void> stopTask(String id) async {
    final task = await client.stopTask(id);
    _mergeTaskSnapshot(task, logTransitions: false);
    await Future.wait([refreshTasks(), refreshRunState()]);
    notifyListeners();
  }

  Future<void> downloadTask(String id) async {
    final task = await client.downloadTask(id);
    _mergeTaskSnapshot(task, logTransitions: false);
    await Future.wait([refreshTasks(), refreshRunState()]);
    notifyListeners();
  }

  Future<void> deleteTask(String id) async {
    await client.deleteTask(id);
    if (selectedTaskId == id) {
      selectedTaskId = '';
      _selectedTaskCache = null;
    }
    if (runningTaskId == id) {
      runningTaskId = '';
      _runningTaskCache = null;
    }
    recoveredTaskIds.remove(id);
    activeTaskIds = activeTaskIds.where((activeId) => activeId != id).toList();
    await refreshTasks();
  }

  /// 刷新授权状态。reconcile=true 时走对账端点:管理端解绑后本地凭据会被自愈清除,
  /// 本次即回落「未激活」并露出激活入口(status 端点是纯本地读,解绑读不出来)。
  /// 对账判不出绑定关系(离线/限频/故障)时服务端照原样回已激活,不会误踢用户。
  Future<void> refreshCardkey({bool reconcile = false}) async {
    try {
      final next = reconcile
          ? await client.cardkeyReconcile()
          : await client.cardkeyStatus();
      if (next.isActive || next.isInactive) {
        cardkey = next;
        cardkeyError = '';
      } else {
        cardkeyError = next.displayMessage;
      }
    } on ApiException catch (e) {
      cardkeyError = e.message.trim().isEmpty
          ? '授权状态查询失败,请重试'
          : e.message.trim();
    } catch (_) {
      cardkeyError = '授权状态查询失败,请重试';
    }
    notifyListeners();
  }

  /// 激活授权码;只有明确 active 才更新可信状态,失败保留旧状态。
  Future<void> activateCard(String key) async {
    final next = await client.cardkeyActivate(key);
    if (!next.isActive) {
      throw ApiException(
        200,
        next.message.trim().isNotEmpty
            ? next.message.trim()
            : '激活未完成,请重试',
        next.code,
      );
    }
    cardkey = next;
    cardkeyError = '';
    await refreshConfig();
    _startConfigUpdates(refreshNow: false);
    notifyListeners();
  }

  /// 清除本地激活(不换绑;换绑须管理端解绑)。
  Future<void> deactivateCard() async {
    cardkey = await client.cardkeyDeactivate();
    _configRefreshTimer?.cancel();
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
      ffmpegOpenCL = j['opencl'] as bool? ?? false;
      ffmpegOpenCLChecked = j['opencl_checked'] as bool? ?? false;
      _applyResourceUsage(j);
      ffmpegInfo = switch (ffmpegPhase) {
        'ready' => ffmpegSource.isEmpty ? 'FFmpeg 已连接' : 'FFmpeg 已连接($ffmpegSource)',
        'checking' => 'FFmpeg 检查中…',
        'downloading' => 'FFmpeg 安装中 ${(ffmpegPct * 100).round()}%',
        _ => 'FFmpeg 未连接',
      };
    } catch (_) {
      ffmpegReady = false;
      ffmpegOpenCLChecked = false;
      ffmpegInfo = 'FFmpeg 状态未知';
    }
    _syncResourceUsagePolling();
    notifyListeners();
  }

  void _applyResourceUsage(Map<String, dynamic> j) {
    ffmpegCpuUsage =
        ((j['cpu_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
    ffmpegGpuUsage =
        ((j['gpu_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
    ffmpegMemUsage =
        ((j['mem_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
    ffmpegProcessCount = (j['process_count'] as num?)?.toInt() ?? 0;
  }

  // 状态栏=整机资源监控:运行中或引擎就绪即持续采样,空闲不归零。
  void _syncResourceUsagePolling() {
    if (_closing) return;
    if (running || ffmpegReady) {
      if (_resourceUsageTimer != null) return;
      _refreshResourceUsage();
      _resourceUsageTimer = Timer.periodic(
        const Duration(seconds: 1),
        (_) => _refreshResourceUsage(),
      );
      return;
    }
    _resourceUsageTimer?.cancel();
    _resourceUsageTimer = null;
    ffmpegCpuUsage = 0;
    ffmpegGpuUsage = 0;
    ffmpegMemUsage = 0;
    ffmpegProcessCount = 0;
  }

  Future<void> _refreshResourceUsage() async {
    if (_resourceUsageInFlight || !(running || ffmpegReady)) return;
    _resourceUsageInFlight = true;
    try {
      _applyResourceUsage(await client.ffmpegStatus());
      notifyListeners();
    } catch (_) {
      // 保留上一份短周期采样，下一秒继续对账。
    } finally {
      _resourceUsageInFlight = false;
    }
  }

  Future<bool> refreshRunState() async {
    try {
      final next = await client.runState();
      running = next.running;
      activeTaskIds = List<String>.unmodifiable(next.activeTaskIds);
      stage = next.stage;
      runningTaskId = next.primaryTaskId;
      queuedCount = next.queued;
      _syncResourceUsagePolling();
      if (runningTaskId.isNotEmpty && selectedTaskId.isEmpty) {
        selectedTaskId = runningTaskId;
      }
      if (runningTaskId.isNotEmpty &&
          !taskList.any((t) => t.id == runningTaskId) &&
          _runningTaskCache?.id != runningTaskId) {
        final id = runningTaskId;
        client.taskDetail(id).then((t) {
          if (runningTaskId == id) _runningTaskCache = t;
          if (selectedTaskId == id) _selectedTaskCache = t;
          notifyListeners();
        }).catchError((_) {});
      }
      notifyListeners();
      return true;
    } catch (_) {
      return false;
    }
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
    if (_closing) return;
    _sseSub?.cancel();
    _sseSub = client.events().listen(_onEvent, onError: (_) {}, onDone: _reconnect);
  }

  void _reconnect() {
    if (_closing) return;
    engineConnected = false;
    notifyListeners();
    _reconnectTimer = Timer(Duration(seconds: _retrySec), () {
      if (_closing) return;
      _retrySec = (_retrySec * 2).clamp(1, 8);
      _connectEvents();
    });
  }

  /// 测试口:直接注入一条引擎事件(绕开 SSE 连接)。
  @visibleForTesting
  void handleEvent(EngineEvent ev) => _onEvent(ev);

  /// 合并一条完整 V3 Job 快照，并只在状态跃迁时写日志，避免轮询刷爆控制台。
  TaskInfo? _mergeTaskSnapshot(TaskInfo task, {bool logTransitions = true}) {
    TaskInfo? previous;
    final index = taskList.indexWhere((t) => t.id == task.id);
    if (index >= 0) previous = taskList[index];
    previous ??= _selectedTaskCache?.id == task.id ? _selectedTaskCache : null;
    previous ??= _runningTaskCache?.id == task.id ? _runningTaskCache : null;

    if (index >= 0) {
      taskList = [...taskList]..[index] = task;
    } else if (taskList.isEmpty || task.sequence > taskList.first.sequence) {
      taskList = [task, ...taskList];
      if (taskList.length > taskWindowSize) {
        taskList = taskList.sublist(0, taskWindowSize);
        hasOlderTasks = true;
      }
      taskTotal++;
    }
    if (selectedTaskId == task.id) _selectedTaskCache = task;
    if (runningTaskId == task.id) _runningTaskCache = task;

    final active = [...activeTaskIds];
    if (!task.runRequested ||
        task.terminal ||
        (task.needsReview && !task.createUnknown)) {
      active.remove(task.id);
    } else if (task.active && !active.contains(task.id)) {
      active.add(task.id);
    }
    activeTaskIds = List<String>.unmodifiable(active);
    running = activeTaskIds.isNotEmpty;
    if (runningTaskId == task.id && !activeTaskIds.contains(task.id)) {
      runningTaskId = activeTaskIds.isEmpty ? '' : activeTaskIds.first;
    }
    _syncResourceUsagePolling();

    if (logTransitions && previous?.status != task.status) {
      final kind = switch (task.status) {
        'succeeded' => LogKind.ok,
        'failed' => LogKind.err,
        'needs_review' || 'cancel_requested' => LogKind.warn,
        _ => LogKind.stage,
      };
      _appendLog(formatTaskTime(task.updatedAt, seconds: true),
          '任务 ${task.id}: ${task.statusLabel}', kind);
    }
    if (logTransitions &&
        previous?.remoteStatus != task.remoteStatus &&
        task.remoteStatus.isNotEmpty) {
      _appendLog(formatTaskTime(task.updatedAt, seconds: true),
          '任务 ${task.id} 远端状态: ${task.remoteStatusLabel}', LogKind.plain);
    }
    if (logTransitions &&
        previous != null &&
        previous.deliveredCount != task.deliveredCount) {
      _appendLog(formatTaskTime(task.updatedAt, seconds: true),
          '任务 ${task.id} 产物交付: ${task.deliveredCount}/${task.artifacts.length}',
          task.allArtifactsDelivered ? LogKind.ok : LogKind.plain);
    }
    return previous;
  }

  void _onEvent(EngineEvent ev) {
    if (_closing) return;
    _retrySec = 1;
    if (!engineConnected) engineConnected = true;
    switch (ev.type) {
      case 'v3_job':
        final task = ev.task;
        if (task != null) {
          final previous = _mergeTaskSnapshot(task);
          final enteredFailure = task.status == 'failed' ||
              (task.needsReview && !task.createUnknown);
          if (enteredFailure && previous?.status != task.status) {
            final message = task.lastError?.label.isNotEmpty == true
                ? task.lastError!.label
                : (task.needsReview ? '任务需要人工核查，已停止自动重试' : '任务失败');
            onErrorToast?.call(message);
          }
        } else if (ev.error != null) {
          final message = ev.error!.label;
          _appendLog(ev.ts, '任务 ${ev.jobId}: $message', LogKind.err);
          if (message.isNotEmpty) onErrorToast?.call(message);
        }
      case 'log':
        _appendLog(ev.ts, ev.msg, switch (ev.level) {
          'debug' => LogKind.debug,
          'warn' => LogKind.warn,
          'error' => LogKind.err,
          _ => LogKind.plain,
        });
      case 'ffmpeg':
        refreshFFmpeg();
      case 'error':
        final message = ev.error?.label.isNotEmpty == true
            ? ev.error!.label
            : ev.msg;
        _appendLog(ev.ts, '错误: $message', LogKind.err);
        if (message.isNotEmpty) onErrorToast?.call(message);
        refreshRunState();
    }
    notifyListeners();
  }

  void _appendLog(String ts, String text, LogKind kind) {
    logs.add(LogLine(ts, text, kind));
    if (logs.length > maxLogs) {
      logs.removeRange(0, logs.length - maxLogs);
    }
  }

  Future<void> shutdown() => _shutdown ??= _cancelActivity();

  Future<void> _cancelActivity() async {
    _closing = true;
    _ffmpegStartupGeneration++;
    _ffmpegStartupReconcile?.cancel();
    _resourceUsageTimer?.cancel();
    _reconnectTimer?.cancel();
    _configRefreshTimer?.cancel();
    _generationStatusTimer?.cancel();
    client.closeEvents();
    final cancellation = _sseSub?.cancel();
    if (cancellation != null) {
      try {
        await cancellation.timeout(
          const Duration(seconds: 1),
          onTimeout: () {},
        );
      } catch (_) {}
    }
  }

  @override
  void notifyListeners() {
    if (_closing) return;
    super.notifyListeners();
  }

  @override
  void dispose() {
    unawaited(shutdown());
    super.dispose();
  }
}
