import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../../../highlight_diagnostics.dart';
import '../../../responsive.dart';
import '../../../theme.dart';
import '../../../widgets/page_banner.dart';
import '../../../widgets/primary_action_button.dart';
import '../../../widgets/top_toast.dart';

/// 运行监控页:统计卡 + 总进度 + 版本卡滚动窗(固定高度,内部滚动,不挤压日志区) + 深色日志控制台。
/// 头部指明当前运行的任务(含队列数);空闲时「开始生成」作用于选中的任务,
/// 引擎忙时在任务页点运行=入队,一轮结束自动逐个运行。
class RunPage extends StatefulWidget {
  final AppState state;
  const RunPage({super.key, required this.state});

  @override
  State<RunPage> createState() => _RunPageState();
}

class _RunPageState extends State<RunPage> {
  final _gridScroll = ScrollController(); // 版本卡独立滚动窗
  int _lastVersionCount = 0; // 版本数变化追踪:新版本出现自动滚到底

  AppState get st => widget.state;

  @override
  void dispose() {
    _gridScroll.dispose();
    super.dispose();
  }

  Future<void> _start() async {
    final id = st.selectedTaskId;
    final task = st.selectedTask;
    if (id <= 0) {
      _toast('请先在「任务」页创建或点击一个任务', error: true);
      return;
    }
    try {
      final status = await st.runTask(id);
      if (status == 'queued') _toast('引擎忙,任务 #$id 已加入队列');
    } on ApiException catch (e) {
      _toast(_taskError(task, e), error: true);
    }
  }

  String _taskError(TaskInfo? task, Object error) {
    if (task?.isHighlight != true) {
      return error is ApiException ? error.message : error.toString();
    }
    final snapshot = task!.highlightSnapshot;
    return highlightDiagnostic(
      error,
      execution: snapshot?.modelExecution ?? '',
      localVision: snapshot?.localVisionEnabled ?? false,
      ambiguousSnapshot: task.hasAmbiguousHighlightSnapshot,
    );
  }

  Future<void> _stop() async {
    try {
      await st.stopRun();
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  void _toast(String msg, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, msg, error: error);
  }

  /// 新版本卡出现(版本数变多)时,版本窗自动滚到底部,让最新版本入视野;
  /// 版本数减少(新一轮开始清空)只同步计数不滚动
  void _scrollGridOnNewVersion() {
    final n = st.tasks.length;
    final grew = n > _lastVersionCount;
    _lastVersionCount = n;
    if (!grew) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_gridScroll.hasClients) {
        _gridScroll.jumpTo(_gridScroll.position.maxScrollExtent);
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    _scrollGridOnNewVersion();
    final pct = st.totalProgress;
    final tk = st.selectedTask;
    final showLogs = st.logs.isNotEmpty ||
        st.running ||
        (tk != null && tk.status != 'created');
    return CenteredContent(
      child: Column(children: [
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(24, 20, 24, 16),
            children: [
              _header(context),
              const SizedBox(height: 16),
              if (tk == null)
                _emptySelection()
              else ...[
                _statRow(),
                const SizedBox(height: 16),
                _totalCard(pct),
                if (st.tasks.isNotEmpty) ...[
                  const SizedBox(height: 16),
                  _taskGrid(),
                ],
                if (showLogs) ...[
                  const SizedBox(height: 16),
                  _LogConsole(state: st),
                ],
              ],
            ],
          ),
        ),
      ]),
    );
  }

  Widget _emptySelection() {
    return Builder(builder: (context) {
      final t = context.tokens;
      return Card(
        key: const Key('run-empty-selection'),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 56),
          child: Column(children: [
            Icon(Icons.video_library_outlined, size: 40, color: t.faint),
            const SizedBox(height: 14),
            Text('选择任务后查看生成与交付详情',
                style: TextStyle(
                    fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(height: 6),
            Text('这里会显示远端状态、本地产物文件、取消/失败和重启恢复状态。',
                textAlign: TextAlign.center,
                style: TextStyle(fontSize: 12.5, color: t.faint)),
          ]),
        ),
      );
    });
  }

  Widget _header(BuildContext context) {
    final t = context.tokens;
    final tk = st.selectedTask;
    final rt = st.runningTask;
    // ffmpeg 未就绪不禁用按钮:允许点击,引擎回 409「ffmpeg 未就绪」,
    // 由 ApiException → TopToast 顶部错误提示(与任务页续跑同一通路)
    // 已完成的任务不再提供续跑入口(与任务页卡片一致)
    final canRun = !st.running && tk != null && tk.status != 'done';
    // 忙=运行中或队列非空:主按钮切到暂停态(停止即暂停,断点保留可续跑)
    final busy = st.running || st.queuedCount > 0;
    // 运行中指明当前运行的任务;空闲时显示已选任务(开始生成作用于它)
    final badgeTask = st.running ? rt : tk;
    String planLabel(TaskInfo task) {
      if (!task.isHighlight) return '目标 ${task.target} 版本';
      final actual = task.actualPlanTotal;
      return '最多 ${task.target} 版本 · 实际计划${actual == null ? '分析中' : ' $actual'}';
    }

    final Widget subtitle;
    if (st.running) {
      final name = rt != null ? '#${rt.id}「${rt.name}」' : '#${st.runningTaskId}';
      final queue =
          st.queuedCount > 0 ? ' · 队列中还有 ${st.queuedCount} 个任务' : '';
      subtitle = Row(children: [
        Icon(Icons.play_circle_filled, size: 14, color: t.primary),
        const SizedBox(width: 5),
        if (badgeTask != null) ...[
          Text(badgeTask.taskModeLabel,
              style: TextStyle(
                  fontSize: 12, fontWeight: FontWeight.w700, color: t.primaryInk)),
          const SizedBox(width: 6),
        ],
        Flexible(
          child: Text(
            '正在运行:$name · ${rt == null ? '目标 ${st.targetTotal} 版本' : planLabel(rt)}$queue',
            style: TextStyle(
                fontSize: 12, fontWeight: FontWeight.w600, color: t.primaryInk),
            overflow: TextOverflow.ellipsis,
          ),
        ),
      ]);
    } else {
      subtitle = tk == null
          ? Text(
              '尚未选择任务——到「任务」页创建或点击一个任务',
              maxLines: 1,
              style: TextStyle(fontSize: 12, color: t.dim),
              overflow: TextOverflow.ellipsis,
            )
          : Row(children: [
              Text(tk.taskModeLabel,
                  style: TextStyle(
                      fontSize: 12, fontWeight: FontWeight.w700, color: t.dim)),
              const SizedBox(width: 6),
              Flexible(
                child: Text(
                  tk.status == 'done'
                      ? '已选任务 #${tk.id}「${tk.name}」 · ${planLabel(tk)} · 已完成'
                      : '已选任务 #${tk.id}「${tk.name}」 · ${planLabel(tk)} · 断点续跑已开启',
                  style: TextStyle(fontSize: 12, color: t.dim),
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            ]);
    }
    return PageBanner(
      icon: Icons.play_circle_outline,
      breadcrumb: '工作区',
      title: '运行',
      subtitleWidget: subtitle,
      // 主按钮=开始生成/暂停同一颗的两种状态:
      // 空闲且可跑 → 开始生成/续跑;忙 → 暂停(队列非空时「暂停全部」,红色);
      // 已完成/未选任务 → 禁用。ffmpeg 未就绪不禁用:允许点击,
      // 引擎回 409 由 ApiException → TopToast 顶部报错(与任务页续跑同通路)。
      // 三端页头主操作按钮统一用 PrimaryActionButton,切换状态时大小位置不变
      trailing: PrimaryActionButton(
        onPressed: busy ? _stop : (canRun ? _start : null),
        icon: busy ? Icons.pause : Icons.play_arrow,
        label: busy
            ? (st.queuedCount > 0 ? '暂停全部' : '暂停')
            : (tk != null && tk.status == 'done'
                ? '已完成'
                : (tk != null && (tk.done > 0 || tk.status == 'stopped')
                    ? '续跑任务'
                    : '开始生成')),
        danger: busy,
      ),
    );
  }

  Widget _statRow() {
    final avg = st.avgSeconds;
    final eta = st.etaSeconds;
    return LayoutBuilder(builder: (context, c) {
      final cols = Responsive.taskColumns(c.maxWidth) == 3 ? 4 : 2;
      final w = (c.maxWidth - 14 * (cols - 1)) / cols;
      String fmtSec(double? s) {
        if (s == null) return '—';
        final m = (s / 60).floor();
        final sec = (s % 60).round();
        return m > 0 ? '$m:${sec.toString().padLeft(2, '0')}' : '${sec}s';
      }

      final active = st.runningTask ?? st.selectedTask;
      final planSuffix = active?.isHighlight == true && st.actualPlanTotal == null
          ? ' / 分析中'
          : ' / ${st.displayPlanTotal}';
      return Wrap(spacing: 14, runSpacing: 14, children: [
        _stat(w, '已出片', '${st.doneCount}', planSuffix, highlight: true),
        _stat(w, '失败', '${st.failCount}', ''),
        _stat(w, '平均单版本耗时', fmtSec(avg), avg != null && avg >= 60 ? ' min' : ''),
        _stat(w, '预计剩余', eta != null ? '${(eta / 60).ceil()}' : '—', ' min'),
      ]);
    });
  }

  Widget _stat(double w, String k, String v, String suffix,
      {bool highlight = false}) {
    return Builder(builder: (context) {
      final t = context.tokens;
      return SizedBox(
        width: w,
        child: Card(
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 15),
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(k,
                  style: TextStyle(
                      fontSize: 11.5,
                      fontWeight: FontWeight.w600,
                      color: t.faint)),
              const SizedBox(height: 4),
              RichText(
                text: TextSpan(children: [
                  TextSpan(
                    text: v,
                    style: TextStyle(
                        fontSize: 26,
                        fontWeight: FontWeight.w700,
                        color: highlight ? t.success : t.ink),
                  ),
                  TextSpan(
                    text: suffix,
                    style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w600,
                        color: t.faint),
                  ),
                ]),
              ),
            ]),
          ),
        ),
      );
    });
  }

  Widget _totalCard(double pct) {
    return Builder(builder: (context) {
      final t = context.tokens;
      // 无度量相位(母带校验/母带扫描):滚动进度条 + 隐藏百分比,
      // 避免条停在上一阶段末端百分比处像卡死
      final pseudo = st.totalPseudo;
      return Card(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Text('总进度',
                  style: TextStyle(
                      fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
              const SizedBox(width: 12),
              if (st.stage.isNotEmpty)
                Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
                  decoration: BoxDecoration(
                    color: t.primarySoft,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text('当前阶段:${st.stage}',
                      style: TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w600,
                          color: t.primaryInk)),
                ),
              const Spacer(),
              if (!pseudo)
                Text('${(pct * 100).toStringAsFixed(1)}%',
                    style: TextStyle(
                        fontSize: 22,
                        fontWeight: FontWeight.w700,
                        color: t.primaryInk)),
            ]),
            const SizedBox(height: 12),
            ClipRRect(
              borderRadius: BorderRadius.circular(99),
              child: LinearProgressIndicator(
                value: pseudo ? null : pct,
                minHeight: 12,
                valueColor: AlwaysStoppedAnimation(t.primary),
              ),
            ),
            const SizedBox(height: 10),
            Row(children: [
              Text(
                  st.running
                      ? '运行中'
                      : (st.doneCount > 0 ? '上次出片 ${st.doneCount} 个' : '未开始'),
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
              const Spacer(),
              Text(
                  st.displayPlanTotal > 0 || st.actualPlanTotal != null
                      ? '出片 ${st.doneCount} / ${st.displayPlanTotal}'
                      : ((st.runningTask ?? st.selectedTask)?.isHighlight == true
                          ? '出片 ${st.doneCount} / 分析中'
                          : ''),
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ]),
          ]),
        ),
      );
    });
  }

  Widget _taskGrid() {
    final tasks = st.tasks.values.toList()
      ..sort((a, b) => a.id.compareTo(b.id));
    return Builder(builder: (context) {
      final t = context.tokens;
      // 版本卡独立的滚动窗:固定高度 + 内部滚动,
      // 版本再多也不会把下方日志控制台一直往下挤
      return Container(
        height: 300,
        decoration: BoxDecoration(
          color: t.surface,
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(AppConst.radiusCard),
        ),
        child: Column(children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
            child: Row(children: [
              Text('版本进度',
                  style: TextStyle(
                      fontSize: 13, fontWeight: FontWeight.w700, color: t.ink)),
              const SizedBox(width: 10),
              Text('${tasks.length} 个版本 · 窗内滚动',
                  style: TextStyle(fontSize: 11, color: t.faint)),
            ]),
          ),
          Expanded(
            child: Scrollbar(
              controller: _gridScroll,
              thumbVisibility: true,
              child: SingleChildScrollView(
                controller: _gridScroll,
                padding: const EdgeInsets.fromLTRB(14, 0, 14, 14),
                child: LayoutBuilder(builder: (context, c) {
                  final cols = Responsive.taskColumns(c.maxWidth);
                  final w = (c.maxWidth - 14 * (cols - 1)) / cols;
                  return Wrap(spacing: 14, runSpacing: 14, children: [
                    for (final t2 in tasks)
                      SizedBox(width: w, child: _taskCard(t2)),
                  ]);
                }),
              ),
            ),
          ),
        ]),
      );
    });
  }

  Widget _taskCard(TaskState t2) {
    return Builder(builder: (context) {
      final t = context.tokens;
      final (label, color, bg) = switch (t2.status) {
        'done' => ('✓ 完成', t.success, t.successSoft),
        'failed' => ('失败', t.danger, t.dangerSoft),
        'stopped' => ('已暂停', t.warn, t.primarySoft),
        _ => ('进行中', t.primaryInk, t.primarySoft),
      };
      // 运行中且带相位文本 = 无进度静默段(预处理中/后处理中/等槽位等):
      // 阶段名上卡,进度条转伪进度;无相位文本的处理段走真实百分比
      final phasing = t2.status == 'running' && t2.msg.isNotEmpty;
      return Card(
        child: Padding(
          padding: const EdgeInsets.all(16),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Text('版本 ${t2.id}',
                  style: TextStyle(
                      fontSize: 13, fontWeight: FontWeight.w700, color: t.ink)),
              const Spacer(),
              Container(
                padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
                decoration: BoxDecoration(
                    color: bg, borderRadius: BorderRadius.circular(99)),
                child: Text(label,
                    style: TextStyle(
                        fontSize: 11, fontWeight: FontWeight.w700, color: color)),
              ),
            ]),
            const SizedBox(height: 11),
            ClipRRect(
              borderRadius: BorderRadius.circular(99),
              child: LinearProgressIndicator(
                value: phasing ? null : t2.pct,
                minHeight: 6,
                valueColor: AlwaysStoppedAnimation(
                    t2.status == 'done' ? t.success : t.primary),
              ),
            ),
            const SizedBox(height: 8),
            Row(children: [
              Expanded(
                child: Text(
                    t2.status == 'running' && t2.msg.isEmpty
                        ? '处理中…'
                        : t2.msg,
                    style: TextStyle(fontSize: 11, color: t.faint),
                    overflow: TextOverflow.ellipsis),
              ),
              if (!phasing)
                Text('${(t2.pct * 100).round()}%',
                    style: TextStyle(
                        fontSize: 11,
                        fontWeight: FontWeight.w700,
                        color: t.dim)),
            ]),
          ]),
        ),
      );
    });
  }

}

/// 日志控制台:内嵌与放大窗共用,跟随/暂停/复制同一套逻辑。
/// 放大窗是独立 dialog 路由(不在页面的 AnimatedBuilder 下),
/// 故这里自行监听 AppState 刷新。
class _LogConsole extends StatefulWidget {
  final AppState state;
  final bool zoomed;
  const _LogConsole({required this.state, this.zoomed = false});

  @override
  State<_LogConsole> createState() => _LogConsoleState();
}

class _LogConsoleState extends State<_LogConsole> {
  final _scroll = ScrollController();
  bool _follow = true;
  double _lastPixels = 0;

  AppState get st => widget.state;
  bool get zoomed => widget.zoomed;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onScroll);
    st.addListener(_onState);
  }

  @override
  void dispose() {
    st.removeListener(_onState);
    _scroll.removeListener(_onScroll);
    _scroll.dispose();
    super.dispose();
  }

  void _onState() {
    if (mounted) setState(() {});
  }

  void _scrollToEnd() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_scroll.hasClients) {
        _scroll.jumpTo(_scroll.position.maxScrollExtent);
      }
    });
  }

  /// 向上翻暂停跟随、翻回底部恢复。只认真实位移:新日志撑大
  /// maxScrollExtent 时 pixels 不变,不能据此误暂停跟随。
  void _onScroll() {
    if (!_scroll.hasClients) return;
    final pos = _scroll.position;
    if (pos.pixels == _lastPixels) return;
    _lastPixels = pos.pixels;
    final atBottom = pos.pixels >= pos.maxScrollExtent - 8;
    if (atBottom != _follow) setState(() => _follow = atBottom);
  }

  void _toggleFollow() {
    setState(() => _follow = !_follow);
    if (_follow) _scrollToEnd();
  }

  /// 一键复制控制台全部日志(纯文本,每行「[时间] 内容」,适合直接发给客服/开发)
  Future<void> _copyLogs() async {
    final logs = st.logs;
    if (logs.isEmpty) {
      TopToast.show(context, '暂无日志可复制');
      return;
    }
    await Clipboard.setData(ClipboardData(
        text: logs.map((l) => '[${l.ts}] ${l.text}').join('\n')));
    if (mounted) TopToast.show(context, '已复制 ${logs.length} 行日志');
  }

  void _openZoom() {
    showDialog<void>(
      context: context,
      builder: (_) => Dialog(
        backgroundColor: Colors.transparent,
        elevation: 0,
        insetPadding: const EdgeInsets.all(24),
        child: _LogConsole(state: st, zoomed: true),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    if (_follow) _scrollToEnd();
    final t = context.tokens;
    final screen = MediaQuery.sizeOf(context);
    final console = Container(
      key: Key(zoomed ? 'run-log-console-zoom' : 'run-log-console'),
      decoration: BoxDecoration(
        color: t.consoleBg,
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(mainAxisSize: MainAxisSize.min, children: [
        Container(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 11),
          decoration: const BoxDecoration(
            border:
                Border(bottom: BorderSide(color: Color(0x14FFFFFF))),
          ),
          child: Row(children: [
            _dot(const Color(0xFFFF5F57)),
            _dot(const Color(0xFFFEBC2E)),
            _dot(const Color(0xFF28C840)),
            const SizedBox(width: 8),
            const Text('运行日志',
                style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w600,
                    color: Color(0xFF9AA6BC))),
            const Spacer(),
            Text('最近 ${AppState.maxLogs} 行',
                style:
                    const TextStyle(fontSize: 11, color: Color(0xFF5C6A85))),
            const SizedBox(width: 8),
            _followToggle(),
            IconButton(
              onPressed: zoomed ? () => Navigator.pop(context) : _openZoom,
              icon: Icon(zoomed ? Icons.close_fullscreen : Icons.open_in_full,
                  size: 14),
              color: const Color(0xFF9AA6BC),
              tooltip: zoomed ? '退出放大' : '放大查看日志',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints(minWidth: 28, minHeight: 28),
            ),
            IconButton(
              onPressed: _copyLogs,
              icon: const Icon(Icons.copy_all, size: 14),
              color: const Color(0xFF9AA6BC),
              tooltip: '复制全部日志',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints(minWidth: 28, minHeight: 28),
            ),
          ]),
        ),
        if (zoomed)
          Expanded(child: _logBody())
        else
          ConstrainedBox(
            // 高度收窄:配合上方版本窗 300px,常见分辨率下整页不再外滚
            constraints: const BoxConstraints(minHeight: 150, maxHeight: 210),
            child: _logBody(),
          ),
      ]),
    );
    return zoomed
        ? SizedBox(
            width: screen.width - 96,
            height: screen.height - 96,
            child: console)
        : console;
  }

  Widget _logBody() {
    if (st.logs.isEmpty) {
      return const Padding(
        padding: EdgeInsets.all(18),
        child: Align(
          alignment: Alignment.centerLeft,
          child: Text('点击「开始生成」后此处实时输出引擎日志',
              style: TextStyle(fontSize: 12, color: Color(0xFF5C6A85))),
        ),
      );
    }
    return ListView(
      controller: _scroll,
      shrinkWrap: !zoomed,
      // 全量布局:懒布局的估算高度会让跟随跳底/回底判定失准
      cacheExtent: 1000000,
      padding:
          const EdgeInsets.symmetric(horizontal: 18, vertical: 14),
      children: [for (final l in st.logs) _logLine(l)],
    );
  }

  Widget _logLine(LogLine l) {
    final color = switch (l.kind) {
      LogKind.stage => const Color(0xFF7EA4FF),
      LogKind.ok => const Color(0xFF4ADE80),
      LogKind.err => const Color(0xFFF87171),
      LogKind.warn => const Color(0xFFFBBF24),
      LogKind.debug => const Color(0xFF6B7A94),
      LogKind.plain => const Color(0xFFC6D0E2),
    };
    return Text.rich(
      TextSpan(children: [
        TextSpan(
            text: '[${l.ts}] ',
            style: const TextStyle(color: Color(0xFF5C6A85))),
        TextSpan(text: l.text),
      ]),
      style: TextStyle(
          fontFamily: AppConst.fontMono,
          fontSize: zoomed ? 14 : 12,
          height: 1.85,
          color: color,
          fontWeight: l.kind == LogKind.stage
              ? FontWeight.w700
              : FontWeight.w400),
    );
  }

  Widget _followToggle() {
    final on = _follow;
    final color = on ? const Color(0xFF4ADE80) : const Color(0xFF9AA6BC);
    return Tooltip(
      message: on ? '暂停跟随,向上翻看历史日志' : '恢复跟随并滚到最新日志',
      child: InkWell(
        key: Key(zoomed ? 'run-log-follow-zoom' : 'run-log-follow'),
        onTap: _toggleFollow,
        borderRadius: BorderRadius.circular(6),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 4),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(6),
            color: on ? const Color(0x1A4ADE80) : const Color(0x0FFFFFFF),
            border: Border.all(
                color: on ? const Color(0x594ADE80) : const Color(0x29FFFFFF)),
          ),
          child: Row(mainAxisSize: MainAxisSize.min, children: [
            Icon(on ? Icons.vertical_align_bottom : Icons.vertical_align_top,
                size: 12, color: color),
            const SizedBox(width: 4),
            Text(on ? '跟随中' : '已暂停',
                style: TextStyle(
                    fontSize: 11, fontWeight: FontWeight.w600, color: color)),
          ]),
        ),
      ),
    );
  }

  Widget _dot(Color c) => Container(
        width: 9,
        height: 9,
        margin: const EdgeInsets.only(right: 6),
        decoration: BoxDecoration(shape: BoxShape.circle, color: c),
      );
}
