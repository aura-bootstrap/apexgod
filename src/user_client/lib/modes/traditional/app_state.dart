import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';

import '../../cardkey.dart';
import 'engine_client.dart';
import 'highlight_diagnostics.dart';
import 'models.dart';

/// config 最近一次变更来源:决定投影文本是否允许重写(防光标跳)。
enum EditOrigin { form, json, remote }

/// 自动保存相位:状态栏显示『自动保存中…/保存失败』,saved 不播报;版本管理页据 saved 跳变刷新历史。
enum SavePhase { idle, saving, saved, failed }

/// 任务卡状态。
class TaskState {
  final int id;
  double pct;
  double? stagePct;
  bool pseudo;
  String status; // running | done | failed | stopped
  String msg;
  String stageId;
  String stageMsg;
  int? framesDone, framesTotal;
  int? eventsDone, eventsTotal;
  int? cuesDone, cuesTotal;
  int? segmentIndex, segmentCount;
  bool? cacheHit;
  DateTime startedAt;
  DateTime? finishedAt;
  TaskState(this.id)
      : pct = 0,
        pseudo = false,
        status = 'running',
        msg = '',
        stageId = '',
        stageMsg = '',
        startedAt = DateTime.now();

  /// 紧凑展示引擎实测计数；缺字段、零总量与普通缓存未命中不制造噪声。
  String get progressDetail {
    final parts = <String>[];
    void counter(String label, int? done, int? total) {
      if (done != null && total != null && total > 0) {
        parts.add('$label $done/$total');
      }
    }
    if (segmentIndex != null &&
        segmentCount != null &&
        segmentIndex! >= 0 &&
        segmentIndex! < segmentCount! &&
        segmentCount! > 0) {
      // Go 契约的 segmentIndex 为零基，展示为一基。
      parts.add('段 ${segmentIndex! + 1}/$segmentCount');
    }
    counter('帧', framesDone, framesTotal);
    counter('事件', eventsDone, eventsTotal);
    counter('cue', cuesDone, cuesTotal);
    if (cacheHit == true) parts.add('缓存命中');
    return parts.join(' · ');
  }
}

// 运行中的版本不直接进入 100%；task_done 再按成功/失败/中断的既有终态语义处理。
double _runningTaskPct(double value) => value.clamp(0.0, 0.99).toDouble();

void _clearSubtitleStage(TaskState t) {
  t.stageId = '';
  t.stageMsg = '';
  t.stagePct = null;
  t.framesDone = null;
  t.framesTotal = null;
  t.eventsDone = null;
  t.eventsTotal = null;
  t.cuesDone = null;
  t.cuesTotal = null;
  t.segmentIndex = null;
  t.segmentCount = null;
  t.cacheHit = null;
}

void _applyStageProgress(TaskState t, EngineEvent ev) {
  if (t.status != 'running') return;
  if (ev.stageId.isNotEmpty) {
    if (t.stageId.startsWith('subtitle_') &&
        !ev.stageId.startsWith('subtitle_')) {
      _clearSubtitleStage(t);
    }
    t.stageId = ev.stageId;
    t.stageMsg = ev.msg;
  }
  t.msg = ev.msg;
  if (ev.pct < 0) {
    // 无可靠总量时只切换阶段/相位，保留最后的真实数值与计数。
    t.pseudo = true;
    return;
  }
  t.pseudo = false;
  t.pct = _runningTaskPct(ev.pct);
  if (ev.stagePct != null) {
    t.stagePct = ev.stagePct!.clamp(0.0, 1.0).toDouble();
  }
  if (ev.framesDone != null) t.framesDone = ev.framesDone;
  if (ev.framesTotal != null) t.framesTotal = ev.framesTotal;
  if (ev.eventsDone != null) t.eventsDone = ev.eventsDone;
  if (ev.eventsTotal != null) t.eventsTotal = ev.eventsTotal;
  if (ev.cuesDone != null) t.cuesDone = ev.cuesDone;
  if (ev.cuesTotal != null) t.cuesTotal = ev.cuesTotal;
  if (ev.segmentIndex != null) t.segmentIndex = ev.segmentIndex;
  if (ev.segmentCount != null) t.segmentCount = ev.segmentCount;
  if (ev.cacheHit != null) t.cacheHit = ev.cacheHit;
}

void _applyLegacyTaskProgress(TaskState t, EngineEvent ev) {
  if (t.status != 'running') return;
  final leavingSubtitle = t.stageId.startsWith('subtitle_') &&
      !ev.stageId.startsWith('subtitle_');
  if (leavingSubtitle) _clearSubtitleStage(t);
  if (ev.pct >= 0 && !leavingSubtitle) {
    t.pct = _runningTaskPct(ev.pct);
    // 旧 task_progress 以非空消息表示相位；新 stage_progress 不走此推断。
    t.pseudo = ev.msg.isNotEmpty;
  } else {
    t.pseudo = true;
  }
  t.msg = ev.msg;
  if (ev.stageId.isNotEmpty) {
    t.stageId = ev.stageId;
    t.stageMsg = ev.msg;
  }
}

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

  /// 高光数值项初始值来源:服务端最新下发视图;本地不存初始值,仅显式覆盖恒胜。
  /// 快速模式是例外:本地未设置时默认关闭,用户手动开启后才覆盖为 true。
  HighlightConfig? highlightServer;
  // 配置存储状态机:表单页/版本管理页唯一数据源,
  // 编辑 → 防抖 1s → PUT /api/config 自动落盘(并产生一条本地版本);
  // 校验失败(422)→ failed 不落盘。
  EditOrigin lastOrigin = EditOrigin.remote;
  String jsonError = '';
  SavePhase savePhase = SavePhase.idle;
  String saveError = '';
  // 连续相同保存失败只推一次 TopToast,防防抖重试期间重复弹窗;保存成功即复位。
  String _lastSaveToast = '';
  Timer? _cfgDebounce;
  bool _cfgInFlight = false;
  bool _cfgPending = false;
  CardkeyStatus cardkey = CardkeyStatus.inactive;
  String cardkeyError = '';
  // ffmpeg 就绪状态机(引擎后台静默推进:内置 → 系统 PATH → 静默安装)
  bool ffmpegReady = false;
  String ffmpegPhase = 'checking'; // checking|downloading|ready|failed
  double ffmpegPct = 0; // downloading 进度 0~1
  String ffmpegSource = ''; // ready 时的来源(内置/系统 PATH)
  String ffmpegError = ''; // failed 时的错误细节
  String ffmpegInfo = 'ffmpeg 检查中…';
  bool ffmpegOpenCL = false; // 就绪时一次性探测的 OpenCL(GPU 色彩流水线)可用性
  // 编码能力判定 + 整机 CPU/GPU/内存实时占用。
  String encodeMode = '';
  String encodeCodec = '';
  double ffmpegCpuUsage = 0;
  double ffmpegGpuUsage = 0;
  double ffmpegMemUsage = 0;
  int ffmpegProcessCount = 0;
  bool engineConnected = false;

  // 引擎 fonts/ 目录字体列表缓存(色带页字体下拉;一次会话扫描一次)
  List<String>? fontsCache;

  Future<List<String>> loadFonts() async =>
      fontsCache ??= await client.fonts();

  // 运行状态
  bool running = false;
  String stage = '';
  double stagePct = 0;
  String stageId = '';
  double? overallPct;
  int doneCount = 0;
  int failCount = 0;
  int targetTotal = 0;
  int versionWorkers = 0;

  final Map<int, TaskState> tasks = {};
  final List<LogLine> logs = [];
  static const maxLogs = 500;

  StreamSubscription? _sseSub;
  Timer? _ffmpegStartupReconcile;
  Timer? _resourceUsageTimer;
  bool _resourceUsageInFlight = false;
  int _ffmpegStartupGeneration = 0;
  int _retrySec = 1;

  Future<void> init() async {
    _connectEvents();
    config = (jsonDecode(jsonEncode(await client.getConfig())) as Map)
        .cast<String, dynamic>();
    final normalizationError = normalizeCurrentSubtitleMode(config);
    if (normalizationError != null) throw FormatException(normalizationError);
    lastOrigin = EditOrigin.remote;
    await Future.wait([
      refreshCardkey(reconcile: true),
      refreshFFmpeg(),
      refreshRunState(),
      refreshHighlightServer(),
    ]);
    engineConnected = true;
    refreshTasks();
    notifyListeners();
    _startFFmpegStartupReconcile();
  }

  Future<void> refreshHighlightServer() async {
    try {
      highlightServer = await client.highlightServerConfig();
      notifyListeners();
    } catch (_) {
      // 服务端不可达:保留旧视图,缺项由控件边界兜底。
    }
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

  /// 运行页当前查看的任务 id(0=未选择)。
  int selectedTaskId = 0;

  /// 引擎正在运行的任务 id(来自 /api/run/state,0=空闲)。
  int runningTaskId = 0;

  /// 窗口外的选中/运行中任务快照(窗口滑动裁掉后,运行页头部仍能显示名字/目标)。
  TaskInfo? _selectedTaskCache, _runningTaskCache;

  /// 点任务卡片后的跳转回调(由 Root 注入:切到运行页)。
  void Function(int id)? onOpenTask;

  /// 运行级失败(授权过期/参数下发失败等,引擎 EvError)的 Toast 通道:
  /// main.dart 接 TopToast,消息先经 cardkeyHint 转中文自救提示。
  void Function(String msg)? onErrorToast;

  /// 拉取任务窗口。toLatest=true 锚定最新(创建任务后);
  /// 否则锚定当前窗口顶 id 原位刷新(滚动位置不动,新任务由 hasNewerTasks 指示)。
  Future<void> refreshTasks({bool toLatest = false}) async {
    try {
      final w = await client.tasks(
          beforeId: (toLatest || taskList.isEmpty) ? 0 : taskList.first.id + 1,
          limit: taskWindowSize);
      taskList = w.tasks;
      taskTotal = w.total;
      hasNewerTasks = w.hasNewer;
      hasOlderTasks = w.hasOlder;
      // 选中任务被删后回落
      if (selectedTaskId > 0 &&
          !taskList.any((t) => t.id == selectedTaskId) &&
          _selectedTaskCache?.id != selectedTaskId) {
        selectedTaskId = 0;
      }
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
          beforeId: taskList.last.id, limit: _taskPageStep);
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
          afterId: taskList.first.id, limit: _taskPageStep);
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

  /// 选中任务并跳转运行页(任务卡片点击)。
  void openTask(int id) {
    selectedTaskId = id;
    var found = false;
    for (final t in taskList) {
      if (t.id == id) {
        _selectedTaskCache = t;
        found = true;
      }
    }
    if (!found) {
      // 窗口外(理论上卡片点击必在窗口内;防御):拉详情补快照
      client.taskDetail(id).then((t) {
        _selectedTaskCache = t;
        notifyListeners();
      }).catchError((_) {});
    }
    notifyListeners();
    onOpenTask?.call(id);
  }

  /// 队列中等待自动调度的任务数(来自 /api/run/state 的 queued 字段——
  /// 排队任务可能落在滚动窗口外,不能从 taskList 派生;EvQueue 事件伴随 refreshRunState 刷新)。
  int queuedCount = 0;

  /// 创建任务;runNow=true 时创建即运行(引擎忙则自动入队)并选中。
  /// target>0 时覆盖生成目标数快照(0=沿用全局配置)。
  /// 返回创建出的任务(status 为 running/queued/created)。
  Future<TaskInfo> createTask({
    String taskMode = 'standard',
    String name = '',
    required String srcDir,
    String episodeRegex = '',
    List<String> episodeFiles = const [],
    String masterFile = '',
    String outDir = '',
    int target = 0,
    bool runNow = false,
    String modelExecution = '',
    int? exportDurationSec,
    HighlightExportPolicyRef? exportPolicyRef,
  }) async {
    validateHighlightCreateRoute(taskMode, modelExecution, exportDurationSec, exportPolicyRef);
    // 新建与复制新建共用当前策略门禁；续跑不读取或改写冻结快照。
    if (taskMode == 'highlight' && modelExecution == 'center') {
      final current = await client.highlightExportPolicy();
      if (!current.policyRef.matches(exportPolicyRef!)) {
        throw HighlightExportPolicyChangedException(
            '高光导出策略已更新，请确认新范围后再次创建', current);
      }
      if (exportDurationSec != null && !current.policy.contains(exportDurationSec)) {
        throw const ApiException(422, '本次时长不在当前策略范围内',
            'highlight_export_duration_invalid');
      }
    }
    final tk = await client.createTask(
      taskMode: taskMode,
      name: name,
      srcDir: srcDir,
      episodeRegex: episodeRegex,
      episodeFiles: episodeFiles,
      masterFile: masterFile,
      outDir: outDir,
      target: target,
      runNow: runNow,
      modelExecution: modelExecution,
      exportDurationSec: exportDurationSec,
      exportPolicyRef: exportPolicyRef,
    );
    if (runNow && tk.status == 'running') {
      _resetRunView(taskId: tk.id, target: tk.target);
      await refreshRunState();
    } else if (tk.status == 'queued') {
      refreshRunState(); // 入队:同步队列计数(头部「队列中还有 N 个」)
    }
    await refreshTasks(toLatest: true); // 新任务必在最新窗口顶部
    selectedTaskId = tk.id;
    _selectedTaskCache = tk;
    notifyListeners();
    return tk;
  }

  /// 运行(续跑)任务;引擎忙时由引擎入队,一轮结束自动调度。
  /// 返回 'started' | 'queued'。
  Future<String> runTask(int id) async {
    final status = await client.runTask(id);
    var target = 0;
    TaskInfo? hit;
    for (final t in taskList) {
      if (t.id == id) {
        target = t.target;
        hit = t;
      }
    }
    if (status == 'started') {
      _resetRunView(taskId: id, target: target);
      _runningTaskCache = hit;
      if (hit == null) {
        // 窗口外启动(理论罕见):拉详情补目标数与快照
        client.taskDetail(id).then((t) {
          if (runningTaskId == id) {
            targetTotal = t.target;
            _runningTaskCache = t;
            notifyListeners();
          }
        }).catchError((_) {});
      }
      await refreshRunState();
    } else {
      // 入队:选中它,运行页可见队列位置;计数器仍属于在跑的任务,不清
      selectedTaskId = id;
      _selectedTaskCache = hit ?? _selectedTaskCache;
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
    stageId = '';
    overallPct = null;
    targetTotal = target;
    running = true;
    runningTaskId = taskId;
    selectedTaskId = taskId;
    _syncResourceUsagePolling();
  }

  Future<void> deleteTask(int id) async {
    await client.deleteTask(id);
    if (selectedTaskId == id) {
      selectedTaskId = 0;
      _selectedTaskCache = null;
    }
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
    await refreshHighlightServer();
    notifyListeners();
  }

  /// 清除本地激活(不换绑;换绑须管理端解绑)。
  Future<void> deactivateCard() async {
    cardkey = await client.cardkeyDeactivate();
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
      _applyResourceUsage(j);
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

  Future<void> refreshRunState({bool propagateError = false}) async {
    try {
      final j = await client.runState();
      running = j['running'] as bool? ?? false;
      _syncResourceUsagePolling();
      doneCount = (j['done'] as num?)?.toInt() ?? 0;
      targetTotal = (j['total'] as num?)?.toInt() ?? 0;
      versionWorkers = (j['version_workers'] as num?)?.toInt() ?? 0;
      stage = j['stage'] as String? ?? '';
      runningTaskId = (j['task_id'] as num?)?.toInt() ?? 0;
      queuedCount = (j['queued'] as num?)?.toInt() ?? 0;
      // 引擎在跑而界面未选中/正看着别的任务时,跟随运行中的任务
      // (队列自动推进时运行页随之切到新任务)
      if (running && runningTaskId > 0 && selectedTaskId != runningTaskId) {
        var target = 0;
        for (final t in taskList) {
          if (t.id == runningTaskId) target = t.target;
        }
        _resetRunView(taskId: runningTaskId, target: target);
      }
      // 运行中任务的窗口外快照(名字/目标供运行页头部显示)
      if (runningTaskId > 0 &&
          !taskList.any((t) => t.id == runningTaskId) &&
          _runningTaskCache?.id != runningTaskId) {
        client.taskDetail(runningTaskId).then((t) {
          if (runningTaskId == t.id) {
            _runningTaskCache = t;
            notifyListeners();
          }
        }).catchError((_) {});
      }
      notifyListeners();
    } catch (_) {
      if (propagateError) rethrow;
    }
  }

  /// 表单控件改动:单键写回 + 防抖 1s 自动保存。
  void editConfig(String key, Object? value) {
    setPath(config, key, value);
    lastOrigin = EditOrigin.form;
    jsonError = '';
    _touchConfig();
  }

  /// 表单一次提交多键(高光分区与管理版同构):合并写入后只触发一次防抖保存。
  void editManyConfig(Map<String, Object?> values) {
    for (final entry in values.entries) {
      setPath(config, entry.key, entry.value);
    }
    lastOrigin = EditOrigin.form;
    jsonError = '';
    _touchConfig();
  }

  /// 版本管理回滚:只合并可见域与六个本地下放叶,其它本地键原样保留。
  /// 合法才写回,非法输入仅置 jsonError。
  void setConfigJson(String text) {
    try {
      final v = jsonDecode(text);
      if (v is! Map) {
        jsonError = 'JSON 顶层不是 object,未写回';
        onErrorToast?.call(jsonError);
        notifyListeners();
        return;
      }
      final next = normalizeVisibleConfig(v.cast<String, dynamic>(), current: true);
      final schemaError = validateVisibleConfig(next);
      if (schemaError != null) {
        jsonError = '$schemaError,未写回';
        onErrorToast?.call(jsonError);
        notifyListeners();
        return;
      }
      config = {...config}..addAll({
          for (final e in next.entries)
            if (visibleConfigTopKeys.contains(e.key)) e.key: e.value,
        });
      lastOrigin = EditOrigin.json;
      jsonError = '';
      _touchConfig();
    } on VisibleConfigException catch (e) {
      jsonError = '${e.message},未写回';
      onErrorToast?.call(jsonError);
      notifyListeners();
    } catch (_) {
      jsonError = 'JSON 语法错误,未写回';
      onErrorToast?.call(jsonError);
      notifyListeners();
    }
  }

  /// 粘贴新建版本:顶层只替换可见配置域,master 仅保留六个本地下放叶。
  Future<void> mergeConfigAndSave(Map<String, dynamic> m) async {
    final Map<String, dynamic> next;
    try {
      next = normalizeVisibleConfig(m, current: true);
    } on VisibleConfigException catch (e) {
      jsonError = e.message;
      _failSave(e.message);
      notifyListeners();
      return;
    }
    final schemaError = validateVisibleConfig(next);
    if (schemaError != null) {
      jsonError = schemaError;
      _failSave(schemaError);
      notifyListeners();
      return;
    }
    config = {
      for (final e in config.entries)
        if (!visibleConfigTopKeys.contains(e.key))
          e.key: e.value,
    }..addAll(next);
    lastOrigin = EditOrigin.json;
    jsonError = '';
    _cfgDebounce?.cancel();
    _cfgPending = false;
    await _saveConfig();
  }

  /// 版本管理页投影文本(四空格缩进;仅可见配置域,master 只含六叶)。
  String get configPrettyJson {
    final normalized = normalizeVisibleConfig(config, current: true);
    return const JsonEncoder.withIndent('    ').convert({
      for (final e in normalized.entries)
        if (visibleConfigTopKeys.contains(e.key)) e.key: e.value,
    });
  }

  void _touchConfig() {
    notifyListeners();
    _cfgDebounce?.cancel();
    _cfgDebounce = Timer(const Duration(seconds: 1), () {
      // ignore: discarded_futures
      _saveConfig();
    });
  }

  Future<void> _saveConfig() async {
    if (_cfgInFlight) {
      _cfgPending = true; // 不叠发:在途时只记一笔,结束后补一发
      return;
    }
    _cfgInFlight = true;
    savePhase = SavePhase.saving;
    saveError = '';
    notifyListeners();
    try {
      // 发送前在副本上把 master 限定为六个本地下放叶;
      // 回读结果仅在期间无新编辑(仍等于快照)时应用,防覆盖在途编辑。
      final outgoing = normalizeVisibleConfig(config, current: true);
      final sent = jsonEncode(outgoing);
      await client.putConfig(outgoing);
      savePhase = SavePhase.saved;
      _lastSaveToast = '';
      await _refreshAfterSave(sent);
    } on ConfigValidationException catch (e) {
      // 校验失败:引擎未落盘,状态栏展示相位,完整问题串经 TopToast 推送
      _failSave(e.issues.map((i) => '${i.field} ${i.msg}').join('; '));
    } catch (e) {
      _failSave(e is ApiException ? e.message : e.toString());
    } finally {
      _cfgInFlight = false;
      if (_cfgPending) {
        _cfgPending = false;
        _cfgDebounce?.cancel();
        _cfgDebounce = Timer(const Duration(seconds: 1), () {
          // ignore: discarded_futures
          _saveConfig();
        });
      }
      notifyListeners();
    }
  }

  void _failSave(String msg) {
    savePhase = SavePhase.failed;
    saveError = msg;
    if (msg != _lastSaveToast) {
      _lastSaveToast = msg;
      onErrorToast?.call(msg);
    }
  }

  /// 保存成功后回读引擎落盘的完整配置(缺项已按默认补全),让表单/投影立即呈现完整配置;
  /// 回读失败静默(下次加载可见)。
  Future<void> _refreshAfterSave(String sent) async {
    try {
      final fresh = (jsonDecode(jsonEncode(await client.getConfig())) as Map)
          .cast<String, dynamic>();
      if (jsonEncode(normalizeVisibleConfig(config, current: true)) != sent) {
        return; // 期间有新编辑:不覆盖
      }
      final normalizationError = normalizeCurrentSubtitleMode(fresh);
      if (normalizationError != null) {
        _failSave(normalizationError);
        return;
      }
      config = fresh;
      lastOrigin = EditOrigin.remote;
      jsonError = '';
    } catch (_) {
      // 静默:保存已成功,补全值下次加载/编辑时体现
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

  /// 测试口:直接注入一条引擎事件(绕开 SSE 连接)。
  @visibleForTesting
  void handleEvent(EngineEvent ev) => _onEvent(ev);

  TaskInfo? _eventTask(int taskId) {
    for (final task in taskList) {
      if (task.id == taskId) return task;
    }
    if (runningTask?.id == taskId) return runningTask;
    if (selectedTask?.id == taskId) return selectedTask;
    // error/log 的 taskId 可能是版本 ID；当前高光/字幕任务仍是可靠的脱敏边界。
    return runningTask ?? selectedTask;
  }

  String _eventError(EngineEvent ev) {
    final task = _eventTask(ev.taskId);
    if (task?.subtitle.enabled == true) {
      final subtitleMessage = subtitleDiagnostic(ev.msg);
      if (subtitleMessage != null) return subtitleMessage;
    }
    if (task?.highlight != true) return ev.msg;
    final snapshot = task!.highlightExecution;
    return highlightDiagnostic(
      ev.msg,
      ambiguousSnapshot: snapshot?.isAmbiguous ?? false,
    );
  }

  void _onEvent(EngineEvent ev) {
    _retrySec = 1;
    if (!engineConnected) engineConnected = true;
    if (ev.stageId.isNotEmpty && ev.overallPct != null) {
      stageId = ev.stageId;
      final next = ev.overallPct!.clamp(0.0, 1.0).toDouble();
      if (overallPct == null || next > overallPct!) overallPct = next;
    }
    switch (ev.type) {
      case 'log':
        _appendLog(ev.ts, ev.level == 'error' || ev.level == 'warn' ? _eventError(ev) : ev.msg, switch (ev.level) {
          'debug' => LogKind.debug,
          'warn' => LogKind.warn,
          'error' => LogKind.err,
          _ => LogKind.plain,
        });
      case 'stage':
        stage = ev.msg;
        stagePct = 0;
        _appendLog(ev.ts, '== ${ev.msg} ==', LogKind.stage);
        // 阶段切换是运行开始的最早信号:运行若非本端发起
        // (外部 API 调用/引擎重启后遗留),补对运行状态与任务跟随
        // (先拉任务列表,runningTask 才能解析出名字/目标)
        if (!running) refreshTasks().then((_) => refreshRunState());
        // 出片阶段引擎上报实际生效并发(version_workers),及时刷新「并发数」徽章
        if (running) refreshRunState();
      case 'stage_progress':
        // 全局总进度沿用高光 overallPct/既有 stagePct；版本卡按版本序号独立归约。
        stagePct = ev.pct;
        if (ev.taskId > 0) {
          // 重连可能错过 task_start：首条真实版本进度可恢复卡片，后续不得重置墙钟。
          final t = tasks.putIfAbsent(ev.taskId, () => TaskState(ev.taskId));
          _applyStageProgress(t, ev);
        }
      case 'task_start':
        tasks[ev.taskId] = TaskState(ev.taskId);
      case 'task_progress':
        final t = tasks[ev.taskId];
        if (t != null) _applyLegacyTaskProgress(t, ev);
      case 'task_done':
        final t = tasks[ev.taskId];
        final interrupted = ev.msg == '中断';
        final failed = !interrupted && ev.msg != '成功';
        final message = failed ? _eventError(ev) : ev.msg;
        if (t != null) {
          t.msg = message;
          t.finishedAt = DateTime.now();
          t.pseudo = false;
          // 中断=暂停掐断的在制版本:不算成功也不算失败,
          // 进度保留在断点处,版本卡显示「已暂停」,续跑重跑
          if (!interrupted) t.pct = 1;
          if (!interrupted && !failed && t.stagePct != null) t.stagePct = 1;
          t.status = interrupted ? 'stopped' : (failed ? 'failed' : 'done');
          if (failed) {
            failCount++;
          } else if (!interrupted) {
            doneCount++;
          }
        }
        _appendLog(ev.ts, '版本 ${ev.taskId}: $message',
            ev.msg == '成功'
                ? LogKind.ok
                : (interrupted ? LogKind.plain : LogKind.err));
        // 版本完成计数已落库:刷新任务窗口,任务页卡片进度条实时跟随
        // (引擎 SSE 广播先于 AddCounts 执行,稍延迟避开读写竞态)
        Future.delayed(const Duration(milliseconds: 150), refreshTasks);
      case 'queue':
        // 队列变化(任何端的入队/出队/调度):刷新任务窗口与队列计数
        // (queuedCount 来自 run/state,不随 taskList 窗口滑动失真)
        refreshTasks();
        refreshRunState();
      case 'ffmpeg':
        // ffmpeg 状态机迁移(检查/安装进度/就绪/失败):刷新状态条与向导门禁
        refreshFFmpeg();
      case 'error':
        running = false;
        final message = _eventError(ev);
        _appendLog(ev.ts, '错误: $message', LogKind.err);
        _afterRunEnd();
        // 高光/字幕仅弹固定分类诊断；普通任务保留原有授权提示通路。
        onErrorToast?.call(message);
      case 'all_done':
        running = false;
        _appendLog(ev.ts, '==== ${ev.msg} ====', LogKind.ok);
        _afterRunEnd();
      case 'partial_done':
        running = false;
        _appendLog(ev.ts, '==== ${ev.msg} ====', LogKind.warn);
        _afterRunEnd();
    }
    notifyListeners();
  }

  /// 一轮结束:刷新任务列表;稍后再对一次运行状态——
  /// 队列非空时引擎会立即自动开跑下一个,运行页跟随切换。
  void _afterRunEnd() {
    _syncResourceUsagePolling();
    refreshTasks().then((_) => Future.delayed(
        const Duration(milliseconds: 300), refreshRunState));
    // 引擎槽位释放与首次刷新存在竞态:稍后再对账一次,空闲时并发数归位
    Future.delayed(const Duration(milliseconds: 1500), () {
      if (!running) refreshRunState();
    });
  }

  void _appendLog(String ts, String text, LogKind kind) {
    logs.add(LogLine(ts, text, kind));
    if (logs.length > maxLogs) {
      logs.removeRange(0, logs.length - maxLogs);
    }
  }

  /// 引擎只保存活动任务的运行态;空闲重连时用选中的持久化任务恢复展示。
  TaskInfo? get persistedIdleTask =>
      !running && runningTaskId == 0 ? selectedTask : null;
  int get displayDoneCount => persistedIdleTask?.done ?? doneCount;
  int get displayFailCount => persistedIdleTask?.failed ?? failCount;
  int get displayTargetTotal => persistedIdleTask?.displayTotal ?? targetTotal;

  /// 总进度:出片阶段按完成数,其余阶段按 stagePct;stagePct<0 为无度量相位(数值按 0 处理)。
  double get totalProgress {
    final persisted = persistedIdleTask;
    if (persisted != null) return persisted.progress;
    final overall = overallPct;
    if (overall != null) return overall;
    if (!running && doneCount == 0) return stagePct < 0 ? 0 : stagePct;
    if (targetTotal > 0 && stage == '出片') return doneCount / targetTotal;
    return stagePct < 0 ? 0 : stagePct;
  }

  /// 总进度伪进度相位:运行中的无度量阶段(母带校验/母带扫描等),
  /// 进度条转滚动效果、隐藏百分比,直到下个阶段事件或正常 stage_progress 归位。
  bool get totalPseudo =>
      overallPct == null && running && stage != '出片' && stagePct < 0;

  /// 平均单版本耗时(秒)。
  double? get avgSeconds {
    final finished =
        tasks.values.where((t) => t.finishedAt != null).toList();
    if (finished.isEmpty) return null;
    final sum = finished.fold<double>(
        0, (s, t) => s + t.finishedAt!.difference(t.startedAt).inSeconds);
    return sum / finished.length;
  }

  /// 预计剩余(秒):平均单版本耗时是单版本墙钟时长,须按实际生效并发折算。
  double? get etaSeconds {
    final avg = avgSeconds;
    if (avg == null || targetTotal == 0) return null;
    final remaining = targetTotal - doneCount - failCount;
    if (remaining <= 0) return 0;
    final par = versionWorkers > 0 ? versionWorkers : 1;
    return remaining * avg / par;
  }

  @override
  void dispose() {
    _ffmpegStartupGeneration++;
    _ffmpegStartupReconcile?.cancel();
    _resourceUsageTimer?.cancel();
    _sseSub?.cancel();
    _cfgDebounce?.cancel();
    super.dispose();
  }
}
