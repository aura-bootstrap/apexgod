import 'dart:async';

import 'package:flutter/foundation.dart';

import 'engine_client.dart';
import 'models.dart';

class LogLine {
  final String ts;
  final String text;
  final LogKind kind;

  const LogLine(this.ts, this.text, this.kind);
}

enum LogKind { plain, stage, ok, err, warn, debug }

class AppState extends ChangeNotifier {
  final EngineClient client;
  final bool enablePolling;

  AppState(this.client, {this.enablePolling = true});

  bool engineConnected = false;
  bool generationStatusChecked = false;
  bool generationConnected = false;
  bool faceDetectionAvailable = false;
  bool toolsStatusChecked = false;
  // ffmpeg 就绪状态机(引擎后台静默推进:内置 → 系统 PATH)
  String ffmpegPhase = 'checking'; // checking|downloading|ready|failed
  double ffmpegPct = 0; // downloading 进度 0~1
  String ffmpegSource = ''; // ready 时的来源(内置/系统 PATH)
  String ffmpegError = ''; // failed 时的错误细节
  String ffmpegInfo = 'FFmpeg 检查中…';
  bool ffmpegReady = false;
  bool ffmpegOpenCL = false;
  bool ffmpegOpenCLChecked = false;
  double ffmpegCpuUsage = 0;
  double ffmpegGpuUsage = 0;
  double ffmpegMemUsage = 0;
  int ffmpegProcessCount = 0;

  bool get ffmpegChecking =>
      ffmpegPhase == 'checking' || ffmpegPhase == 'downloading';

  String get faceDetectionStatusLabel {
    if (!generationStatusChecked) return 'OpenCV 检查中…';
    if (generationConnected && faceDetectionAvailable) return 'OpenCV 已连接';
    return 'OpenCV 未连接或不可用';
  }

  String get ffmpegStatusLabel {
    if (!toolsStatusChecked || ffmpegChecking) return 'FFmpeg 检查中…';
    return ffmpegInfo;
  }

  String get openCLStatusLabel {
    if (!ffmpegOpenCLChecked) {
      if (ffmpegChecking || ffmpegReady) return 'OpenCL 检查中…';
      return 'OpenCL 未检测';
    }
    return ffmpegOpenCL ? 'OpenCL 可用' : 'OpenCL 不可用';
  }

  List<TemplateSummary> templates = const [];
  bool templatesLoading = false;
  String templatesError = '';
  int templateTotal = 0;
  int templatePage = 1;
  int templatePageSize = 20;
  String templateQuery = '';
  String selectedTemplateId = '';
  final Map<String, TemplateDetail> _templateDetails = {};
  final Map<String, Future<TemplateDetail>> _templateDetailRequests = {};
  bool _templateRefreshInFlight = false;

  List<TaskInfo> taskList = [];
  static const taskWindowSize = 100;
  static const _taskPageStep = 50;
  int taskTotal = 0;
  bool hasNewerTasks = false;
  bool hasOlderTasks = false;
  bool _loadingOlder = false;
  bool _loadingNewer = false;
  String selectedTaskId = '';
  String runningTaskId = '';
  TaskInfo? _selectedTaskCache;
  TaskInfo? _runningTaskCache;
  final Set<String> recoveredTaskIds = {};
  bool _recoverySnapshotPending = true;

  bool running = false;
  String stage = '';
  int queuedCount = 0;
  List<String> activeTaskIds = const [];
  final List<LogLine> logs = [];
  static const maxLogs = 500;

  void Function(String id)? onOpenTask;
  void Function(String message)? onErrorToast;

  StreamSubscription<EngineEvent>? _events;
  Timer? _pollTimer;
  Timer? _generationStatusTimer;
  Timer? _ffmpegStartupReconcile;
  Timer? _resourceUsageTimer;
  Timer? _reconnectTimer;
  var _retrySeconds = 1;
  var _ffmpegStartupAttempts = 0;
  bool _generationStatusInFlight = false;
  bool _ffmpegStatusInFlight = false;
  bool _resourceUsageInFlight = false;
  var _closing = false;
  Future<void>? _closingFuture;

  bool isRecoveredTask(String id) => recoveredTaskIds.contains(id);

  Future<void> init() async {
    _connectEvents();
    await Future.wait([
      refreshGenerationStatus(),
      refreshFFmpeg(),
      refreshTemplates(),
      refreshTasks(toLatest: true),
      refreshRunState(),
    ]);
    engineConnected = true;
    notifyListeners();
    _startFFmpegStartupReconcile();
    if (enablePolling) {
      _pollTimer = Timer.periodic(const Duration(seconds: 2), (_) {
        if (_closing) return;
        unawaited(refreshRunState());
        if (running) unawaited(refreshTasks());
      });
      _generationStatusTimer = Timer.periodic(
        const Duration(seconds: 15),
        (_) => unawaited(refreshGenerationStatus()),
      );
    }
  }

  Future<void> refreshFFmpeg() async {
    if (_closing || _ffmpegStatusInFlight) return;
    _ffmpegStatusInFlight = true;
    try {
      final j = await client.ffmpegStatus();
      ffmpegPhase = j['phase'] as String? ??
          ((j['ready'] as bool? ?? false) ? 'ready' : 'failed');
      ffmpegReady = j['ready'] as bool? ?? ffmpegPhase == 'ready';
      ffmpegPct = (j['pct'] as num?)?.toDouble() ?? 0;
      ffmpegSource = j['source'] as String? ?? '';
      ffmpegError = j['error'] as String? ?? '';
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
    } finally {
      toolsStatusChecked = true;
      _ffmpegStatusInFlight = false;
      _syncResourceUsagePolling();
      notifyListeners();
    }
  }

  void _applyResourceUsage(Map<String, dynamic> status) {
    ffmpegCpuUsage = ((status['cpu_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
    ffmpegGpuUsage = ((status['gpu_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
    ffmpegMemUsage = ((status['mem_usage'] as num?)?.toDouble() ?? 0).clamp(0, 100).toDouble();
    ffmpegProcessCount = (status['process_count'] as num?)?.toInt() ?? 0;
  }

  // 状态栏=整机资源监控:运行中或引擎就绪即持续采样,空闲不归零。
  void _syncResourceUsagePolling() {
    if (_closing) return;
    if (running || ffmpegReady) {
      if (_resourceUsageTimer != null) return;
      unawaited(_refreshResourceUsage());
      _resourceUsageTimer = Timer.periodic(
        const Duration(seconds: 1),
        (_) => unawaited(_refreshResourceUsage()),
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
    if (_closing || _resourceUsageInFlight || !(running || ffmpegReady)) return;
    _resourceUsageInFlight = true;
    try {
      _applyResourceUsage(await client.ffmpegStatus());
      notifyListeners();
    } catch (_) {
    } finally {
      _resourceUsageInFlight = false;
    }
  }

  void _startFFmpegStartupReconcile() {
    _ffmpegStartupReconcile?.cancel();
    _ffmpegStartupAttempts = 0;
    _scheduleFFmpegStartupReconcile();
  }

  void _scheduleFFmpegStartupReconcile() {
    if (_closing ||
        _ffmpegStartupAttempts >= 60 ||
        ffmpegPhase == 'ready' ||
        ffmpegPhase == 'failed') {
      return;
    }
    _ffmpegStartupReconcile = Timer(const Duration(milliseconds: 500), () async {
      if (_closing || ffmpegPhase == 'ready' || ffmpegPhase == 'failed') return;
      _ffmpegStartupAttempts++;
      await refreshFFmpeg();
      _scheduleFFmpegStartupReconcile();
    });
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

  Future<void> refreshTemplates({int? page, String? query, int? pageSize}) async {
    if (_closing || _templateRefreshInFlight) return;
    _templateRefreshInFlight = true;
    templatesLoading = true;
    templatesError = '';
    templatePage = page ?? templatePage;
    templateQuery = query ?? templateQuery;
    templatePageSize = pageSize ?? templatePageSize;
    notifyListeners();
    try {
      var result = await client.templates(
        query: templateQuery,
        page: templatePage,
        pageSize: templatePageSize,
      );
      if (result.templates.isEmpty && result.total > 0 && templatePage > 1) {
        templatePage = (result.total + templatePageSize - 1) ~/ templatePageSize;
        result = await client.templates(
          query: templateQuery,
          page: templatePage,
          pageSize: templatePageSize,
        );
      }
      templates = result.templates;
      templateTotal = result.total;
      templatePage = result.page;
      templatePageSize = result.pageSize;
      if (selectedTemplateId.isEmpty && templates.isNotEmpty) {
        selectedTemplateId = templates.first.id;
      }
      if (templates.isEmpty && templateTotal == 0) selectedTemplateId = '';
      for (final summary in templates) {
        final key = '${summary.id}@${summary.version}';
        final cached = _templateDetails['${summary.id}@${summary.version}'];
        if (cached != null && cached.template.name != summary.name) _templateDetails.remove(key);
      }
    } on ApiException catch (error) {
      templatesError = error.message;
    } catch (_) {
      templatesError = '本地模板读取失败，请重试';
    } finally {
      templatesLoading = false;
      _templateRefreshInFlight = false;
      notifyListeners();
    }
  }

  void selectTemplate(String id) {
    if (selectedTemplateId == id) return;
    selectedTemplateId = id;
    notifyListeners();
    if (id.isNotEmpty) unawaited(templateDetail(id).catchError((_) => _emptyDetail));
  }

  static final _emptyDetail = TemplateDetail(
    template: TextTemplateDetailInfo(id: '', version: 0, name: ''),
  );

  Future<TemplateDetail> templateDetail(String id, [int? version]) async {
    var resolvedVersion = version ?? 0;
    if (resolvedVersion <= 0) {
      for (final item in templates) {
        if (item.id == id) resolvedVersion = item.version;
      }
    }
    if (resolvedVersion <= 0) {
      final cached = _templateDetails.entries
          .where((entry) => entry.value.template.id == id)
          .map((entry) => entry.value.template.version)
          .fold<int>(0, (best, value) => value > best ? value : best);
      resolvedVersion = cached;
    }
    if (resolvedVersion <= 0) throw StateError('模板不在当前本地目录中');
    final key = '$id@$resolvedVersion';
    final cached = _templateDetails[key];
    if (cached != null) return cached;
    final pending = _templateDetailRequests[key];
    if (pending != null) return pending;
    final request = client.templateDetail(id, resolvedVersion).then((detail) {
      _templateDetails[key] = detail;
      return detail;
    });
    _templateDetailRequests[key] = request;
    try {
      return await request;
    } finally {
      _templateDetailRequests.remove(key);
    }
  }

  TemplateDetail? get selectedTemplateDetail {
    TemplateDetail? best;
    for (final detail in _templateDetails.values) {
      if (detail.template.id != selectedTemplateId) continue;
      if (best == null || detail.template.version > best.template.version) best = detail;
    }
    return best;
  }

  Future<TemplateDetail> _acceptTemplate(Future<TemplateDetail> request, {bool resetPage = false}) async {
    final detail = await request;
    _templateDetails['${detail.template.id}@${detail.template.version}'] = detail;
    selectedTemplateId = detail.template.id;
    await refreshTemplates(page: resetPage ? 1 : templatePage, query: resetPage ? '' : templateQuery);
    notifyListeners();
    return detail;
  }

  Future<TemplateDetail> createTemplate(Map<String, dynamic> input) =>
      _acceptTemplate(client.createTemplate(input), resetPage: true);

  Future<TemplateDetail> updateTemplate(String id, Map<String, dynamic> input) =>
      _acceptTemplate(client.updateTemplate(id, input));

  Future<TemplateDetail> saveGeneration(String id, GenerationConfig generation) =>
      _acceptTemplate(client.saveGeneration(id, generation));

  Future<TemplateDetail> duplicateTemplate(String id, String newId, {int? version}) =>
      _acceptTemplate(
        version == null
            ? client.duplicateTemplate(id, newId)
            : client.duplicateTemplateVersion(id, version, newId),
        resetPage: true,
      );

  Future<TemplateDetail> rollbackTemplate(String id, int version) =>
      _acceptTemplate(client.rollbackTemplate(id, version));

  Future<TemplateDetail> importTemplate(Map<String, dynamic> data) =>
      _acceptTemplate(client.importTemplate(data), resetPage: true);

  Future<TemplateDetail> pasteTemplate(Map<String, dynamic> data, String newId) =>
      _acceptTemplate(client.pasteTemplate(data, newId), resetPage: true);

  Future<void> deleteTemplate(String id) async {
    await client.deleteTemplate(id);
    _templateDetails.removeWhere((key, detail) => detail.template.id == id);
    if (selectedTemplateId == id) selectedTemplateId = '';
    await refreshTemplates();
  }

  Future<List<TemplateSummary>> templateHistory(String id) => client.templateHistory(id);
  Future<TemplateDiff> templateDiff(String id, int from, int to) => client.templateDiff(id, from, to);
  Future<Map<String, dynamic>> exportTemplate(String id, int version) => client.exportTemplate(id, version);

  Future<void> refreshTasks({bool toLatest = false}) async {
    try {
      final window = await client.tasks(
        beforeSequence: (toLatest || taskList.isEmpty) ? 0 : taskList.first.sequence + 1,
        limit: taskWindowSize,
      );
      if (_recoverySnapshotPending) {
        for (final task in window.tasks) {
          if (task.runRequested && (task.active || task.createUnknown)) recoveredTaskIds.add(task.id);
        }
        _recoverySnapshotPending = false;
      }
      taskList = window.tasks;
      taskTotal = window.total;
      hasNewerTasks = window.hasNewer;
      hasOlderTasks = window.hasOlder;
      _fillCachesFromWindow();
      notifyListeners();
    } catch (_) {}
  }

  Future<void> loadOlderTasks() async {
    if (_loadingOlder || !hasOlderTasks || taskList.isEmpty) return;
    _loadingOlder = true;
    try {
      final window = await client.tasks(beforeSequence: taskList.last.sequence, limit: _taskPageStep);
      taskTotal = window.total;
      hasOlderTasks = window.hasOlder;
      if (window.tasks.isNotEmpty) {
        taskList = [...taskList, ...window.tasks];
        if (taskList.length > taskWindowSize) {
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

  /// 返回是否真前插:调用方仅在前插时才回顶,空操作不得拽动滚动位置。
  Future<bool> loadNewerTasks() async {
    if (_loadingNewer || !hasNewerTasks || taskList.isEmpty) return false;
    _loadingNewer = true;
    var prepended = false;
    try {
      final window = await client.tasks(afterSequence: taskList.first.sequence, limit: _taskPageStep);
      taskTotal = window.total;
      hasNewerTasks = window.hasNewer;
      if (window.tasks.isNotEmpty) {
        prepended = true;
        taskList = [...window.tasks, ...taskList];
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
    for (final task in taskList) {
      if (task.id == selectedTaskId) _selectedTaskCache = task;
      if (task.id == runningTaskId) _runningTaskCache = task;
    }
  }

  TaskInfo? get selectedTask {
    for (final task in taskList) {
      if (task.id == selectedTaskId) return task;
    }
    return _selectedTaskCache?.id == selectedTaskId ? _selectedTaskCache : null;
  }

  TaskInfo? get runningTask {
    for (final task in taskList) {
      if (task.id == runningTaskId) return task;
    }
    return _runningTaskCache?.id == runningTaskId ? _runningTaskCache : null;
  }

  String get stageLabel => runningTask?.stageLabel ?? (stage.isEmpty ? '' : '任务处理中');

  void openTask(String id) {
    if (id.isEmpty) return;
    selectedTaskId = id;
    var found = false;
    for (final task in taskList) {
      if (task.id == id) {
        _selectedTaskCache = task;
        found = true;
      }
    }
    if (!found) {
      client.taskDetail(id).then((task) {
        if (selectedTaskId == id) _selectedTaskCache = task;
        notifyListeners();
      }).catchError((_) {});
    }
    notifyListeners();
    onOpenTask?.call(id);
  }

  Future<TaskInfo> createTask(PortraitVideoDraft draft) async {
    final task = await client.createTask(draft);
    selectedTaskId = task.id;
    _selectedTaskCache = task;
    _mergeTaskSnapshot(task);
    await refreshTasks(toLatest: true);
    if (draft.runNow) await refreshRunState();
    notifyListeners();
    return task;
  }

  Future<TaskInfo> runTask(String id) async {
    final task = await client.runTask(id);
    selectedTaskId = id;
    _mergeTaskSnapshot(task);
    await Future.wait([refreshTasks(), refreshRunState()]);
    notifyListeners();
    return task;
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

  Future<bool> refreshRunState() async {
    try {
      final next = await client.runState();
      running = next.running;
      activeTaskIds = List<String>.unmodifiable(next.activeTaskIds);
      stage = next.stage;
      runningTaskId = next.primaryTaskId;
      queuedCount = next.queued;
      _syncResourceUsagePolling();
      if (runningTaskId.isNotEmpty && selectedTaskId.isEmpty) selectedTaskId = runningTaskId;
      if (runningTaskId.isNotEmpty &&
          !taskList.any((task) => task.id == runningTaskId) &&
          _runningTaskCache?.id != runningTaskId) {
        final id = runningTaskId;
        client.taskDetail(id).then((task) {
          if (runningTaskId == id) _runningTaskCache = task;
          if (selectedTaskId == id) _selectedTaskCache = task;
          notifyListeners();
        }).catchError((_) {});
      }
      notifyListeners();
      return true;
    } catch (_) {
      return false;
    }
  }

  void _connectEvents() {
    if (_closing) return;
    _events?.cancel();
    _events = client.events().listen(
      _onEvent,
      onError: (_) {},
      onDone: _reconnect,
    );
  }

  void _reconnect() {
    if (_closing || _reconnectTimer?.isActive == true) return;
    engineConnected = false;
    notifyListeners();
    _reconnectTimer = Timer(Duration(seconds: _retrySeconds), () {
      if (_closing) return;
      _retrySeconds = (_retrySeconds * 2).clamp(1, 8);
      _connectEvents();
    });
  }

  @visibleForTesting
  void handleEvent(EngineEvent event) => _onEvent(event);

  void _onEvent(EngineEvent event) {
    if (_closing) return;
    _retrySeconds = 1;
    if (!engineConnected) engineConnected = true;
    switch (event.type) {
      case 'job':
        final task = event.task;
        if (task != null) {
          final previous = _mergeTaskSnapshot(task);
          final enteredFailure =
              task.status == 'failed' || (task.needsReview && !task.createUnknown);
          if (enteredFailure && previous?.status != task.status) {
            final message = task.lastError?.label.isNotEmpty == true
                ? task.lastError!.label
                : (task.needsReview ? '任务需要人工核查，已停止自动重试' : '任务失败');
            onErrorToast?.call(message);
          }
        } else if (event.error != null) {
          final message = event.error!.label;
          _appendLog(event.ts, '任务 ${event.jobId}: $message', LogKind.err);
          if (message.isNotEmpty) onErrorToast?.call(message);
        }
      case 'log':
        _appendLog(event.ts, event.msg, switch (event.level) {
          'debug' => LogKind.debug,
          'warn' => LogKind.warn,
          'error' => LogKind.err,
          _ => LogKind.plain,
        });
      case 'error':
        final message = event.error?.label.isNotEmpty == true
            ? event.error!.label
            : event.msg;
        _appendLog(event.ts, '错误: $message', LogKind.err);
        if (message.isNotEmpty) onErrorToast?.call(message);
        unawaited(refreshRunState());
      case 'ffmpeg':
        unawaited(refreshFFmpeg());
    }
    notifyListeners();
  }

  TaskInfo? _mergeTaskSnapshot(TaskInfo task, {bool logTransitions = true}) {
    TaskInfo? previous;
    final index = taskList.indexWhere((item) => item.id == task.id);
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
    if (!task.runRequested || task.terminal || (task.needsReview && !task.createUnknown)) {
      active.remove(task.id);
    } else if (task.active && !active.contains(task.id)) {
      active.add(task.id);
    }
    activeTaskIds = List<String>.unmodifiable(active);
    running = activeTaskIds.isNotEmpty;
    _syncResourceUsagePolling();
    if (runningTaskId == task.id && !activeTaskIds.contains(task.id)) {
      runningTaskId = activeTaskIds.isEmpty ? '' : activeTaskIds.first;
    }
    if (logTransitions && previous?.status != task.status) {
      final kind = switch (task.status) {
        'succeeded' => LogKind.ok,
        'failed' => LogKind.err,
        'needs_review' || 'cancel_requested' => LogKind.warn,
        _ => LogKind.stage,
      };
      _appendLog(formatTaskTime(task.updatedAt, seconds: true), '任务 ${task.id}: ${task.statusLabel}', kind);
    }
    if (logTransitions && previous?.remoteStatus != task.remoteStatus && task.remoteStatus.isNotEmpty) {
      _appendLog(
        formatTaskTime(task.updatedAt, seconds: true),
        '任务 ${task.id} 远端状态: ${task.remoteStatusLabel}',
        LogKind.plain,
      );
    }
    if (logTransitions && previous != null && previous.deliveredCount != task.deliveredCount) {
      _appendLog(
        formatTaskTime(task.updatedAt, seconds: true),
        '任务 ${task.id} 产物交付: ${task.deliveredCount}/${task.artifacts.length}',
        task.allArtifactsDelivered ? LogKind.ok : LogKind.plain,
      );
    }
    return previous;
  }

  void _appendLog(String ts, String text, LogKind kind) {
    logs.add(LogLine(ts, text, kind));
    if (logs.length > maxLogs) logs.removeRange(0, logs.length - maxLogs);
  }

  Future<void> shutdown() => _closingFuture ??= _cancelActivity();

  Future<void> _cancelActivity() async {
    _closing = true;
    _pollTimer?.cancel();
    _generationStatusTimer?.cancel();
    _ffmpegStartupReconcile?.cancel();
    _resourceUsageTimer?.cancel();
    _reconnectTimer?.cancel();
    client.closeEvents();
    // 空闲 SSE 的取消可能永不完成,先断开 http 并做有界等待。
    final cancellation = _events?.cancel();
    if (cancellation != null) {
      try {
        await cancellation.timeout(const Duration(seconds: 1), onTimeout: () {});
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
