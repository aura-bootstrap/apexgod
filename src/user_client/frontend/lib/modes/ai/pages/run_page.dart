import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../../../responsive.dart';
import '../../../theme.dart';
import '../../../widgets/page_banner.dart';
import '../../../widgets/secondary_action_button.dart';
import '../widgets/ffmpeg_help_dialog.dart';
import '../../../widgets/top_toast.dart';

/// V3 运行与交付页：远端生成状态、本地综合状态和 Artifact 交付分开展示。
class RunPage extends StatefulWidget {
  final AppState state;
  const RunPage({super.key, required this.state});

  @override
  State<RunPage> createState() => _RunPageState();
}

class _RunPageState extends State<RunPage> {
  AppState get st => widget.state;

  Future<void> _start() async {
    final id = st.selectedTaskId;
    if (id.isEmpty) {
      _toast('请先在「任务」页创建或点击一个任务', error: true);
      return;
    }
    try {
      await st.runTask(id);
      _toast('任务 $id 已请求运行');
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _cancel() async {
    final id = st.selectedTaskId;
    if (id.isEmpty) return;
    try {
      await st.stopTask(id);
      _toast('任务 $id 已提交取消请求');
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _download() async {
    final id = st.selectedTaskId;
    if (id.isEmpty) return;
    try {
      await st.downloadTask(id);
      _toast('任务 $id 已请求下载并交付产物');
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  void _toast(String msg, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, msg, error: error);
  }

  @override
  Widget build(BuildContext context) {
    final tk = st.selectedTask;
    final showLogs = st.logs.isNotEmpty || (tk != null && !tk.canRun);
    return CenteredContent(
      child: Column(children: [
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(24, 20, 24, 16),
            children: [
              _header(context, tk),
              const SizedBox(height: 16),
              if (tk == null)
                _emptySelection()
              else ...[
                _statusCard(tk),
                const SizedBox(height: 16),
                _inputCard(tk),
                const SizedBox(height: 16),
                _artifactsCard(tk),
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

  Widget _header(BuildContext context, TaskInfo? tk) {
    final t = context.tokens;
    final active = tk != null && st.activeTaskIds.contains(tk.id);
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      PageBanner(
        icon: Icons.play_circle_outline,
        breadcrumb: '工作区',
        title: '运行',
        subtitle: tk == null
            ? '尚未选择任务——到「任务」页创建或点击一个任务'
            : '${tk.name} · ${tk.id}${st.activeTaskIds.length > 1 ? ' · ${st.activeTaskIds.length} 个活动任务' : ''}',
        trailing: active
            ? Container(
                padding:
                    const EdgeInsets.symmetric(horizontal: 11, vertical: 6),
                decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: PageBanner.softBorder(t)),
                    borderRadius: BorderRadius.circular(99)),
                child: Text('引擎活动中',
                    style: TextStyle(
                        fontSize: 11.5,
                        fontWeight: FontWeight.w700,
                        color: t.primaryInk)),
              )
            : null,
      ),
      if (tk != null) ...[
        const SizedBox(height: 12),
        Wrap(spacing: 8, runSpacing: 8, children: [
          if (tk.canRun)
            FilledButton.icon(
              onPressed: _start,
              icon: const Icon(Icons.play_arrow, size: 17),
              label: const Text('运行任务'),
            ),
          if (tk.canCancel)
            FilledButton.icon(
              onPressed: _cancel,
              icon: const Icon(Icons.cancel_outlined, size: 17),
              label: const Text('取消任务'),
              style: FilledButton.styleFrom(
                  backgroundColor: t.danger, foregroundColor: Colors.white),
            ),
          if (tk.canDownload)
            SecondaryActionButton(
              onPressed: _download,
              icon: Icons.download,
              label: '下载产物',
            ),
          if (tk.outputDir.isNotEmpty)
            SecondaryActionButton(
              onPressed: () => openLocalPath(tk.outputDir),
              icon: Icons.folder_open,
              label: '打开输出目录',
            ),
        ]),
      ],
    ]);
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

  Widget _statusCard(TaskInfo tk) {
    return Builder(builder: (context) {
      final t = context.tokens;
      final recovered = st.isRecoveredTask(tk.id);
      final needsReview = tk.needsReview || tk.remoteStatus == 'needs_review';
      return Card(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text('任务状态',
                style: TextStyle(
                    fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(height: 12),
            Wrap(spacing: 7, runSpacing: 7, children: [
              _badge('本地：${tk.statusLabel}', t.primaryInk, t.primarySoft),
              _badge('远端：${tk.remoteStatusLabel}', t.primaryInk, t.primarySoft),
              if (recovered) _badge('重启恢复', t.warn, t.primarySoft),
              if (tk.allArtifactsDelivered)
                _badge('全部文件已交付', t.success, t.successSoft),
            ]),
            const SizedBox(height: 16),
            _stageProgress(tk, t),
            const SizedBox(height: 12),
            Text('远端生成完成不代表本地已完成；只有所有 Artifact 交付后，本地任务才会完成。',
                style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.45)),
            const SizedBox(height: 12),
            ClipRRect(
              borderRadius: BorderRadius.circular(99),
              child: LinearProgressIndicator(
                value: tk.active && tk.runRequested && tk.artifacts.isEmpty
                    ? null
                    : tk.deliveryProgress,
                minHeight: 10,
                valueColor: AlwaysStoppedAnimation(t.primary),
              ),
            ),
            const SizedBox(height: 8),
            Text(
                tk.artifacts.isEmpty
                    ? '本地产物：等待远端产物元数据'
                    : '本地产物交付：${tk.deliveredCount}/${tk.artifacts.length}',
                style: TextStyle(fontSize: 12, color: t.dim)),
            if (tk.remoteStatus == 'succeeded' && tk.status != 'succeeded') ...[
              const SizedBox(height: 8),
              Text(
                  tk.awaitingDownload
                      ? '远端已生成，等待手动下载；重启不会自动下载。'
                      : '远端已生成，本地下载/交付仍在进行。',
                  style: TextStyle(fontSize: 12, color: t.primaryInk)),
            ],
            if (recovered) ...[
              const SizedBox(height: 10),
              _notice(t, '重启恢复：此任务来自启动时的持久化活动快照，引擎正在按原任务身份接续处理。',
                  t.primaryInk),
            ],
            if (needsReview) ...[
              const SizedBox(height: 10),
              _notice(
                  t,
                  tk.createUnknown
                      ? '创建结果未知，需要按幂等记录核查；不会盲目重复创建。'
                      : '需要人工核查：自动重试已停止，不会自动重新提交。',
                  t.warn),
            ],
            if (tk.lastError?.label.isNotEmpty == true) ...[
              const SizedBox(height: 10),
              Text(tk.lastError!.label,
                  style: TextStyle(fontSize: 12, color: t.danger, height: 1.45)),
            ],
            const SizedBox(height: 10),
            Text('创建：${formatTaskTime(tk.createdAt, seconds: true)} · 更新：${formatTaskTime(tk.updatedAt, seconds: true)}',
                style: TextStyle(fontSize: 11, color: t.faint)),
          ]),
        ),
      );
    });
  }

  Widget _stageProgress(TaskInfo tk, AppTokens t) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Text('当前阶段：${tk.stageLabel}',
          key: const ValueKey('task-current-stage'),
          style: TextStyle(fontSize: 12.5, fontWeight: FontWeight.w700, color: t.ink)),
      const SizedBox(height: 9),
      Wrap(spacing: 6, runSpacing: 7, children: [
        for (var i = 0; i < taskStageLabels.length; i++)
          Container(
            key: ValueKey('task-stage-$i'),
            padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 6),
            decoration: BoxDecoration(
              color: i < tk.stageIndex || tk.status == 'succeeded'
                  ? t.successSoft
                  : i == tk.stageIndex
                      ? t.primarySoft
                      : t.bg,
              border: Border.all(color: i == tk.stageIndex ? t.primary : t.border),
              borderRadius: BorderRadius.circular(7),
            ),
            child: Text('${i + 1}. ${taskStageLabels[i]}',
                style: TextStyle(
                    fontSize: 11.5,
                    color: i < tk.stageIndex || tk.status == 'succeeded'
                        ? t.success
                        : i == tk.stageIndex
                            ? t.primaryInk
                            : t.faint)),
          ),
      ]),
    ]);
  }

  Widget _inputCard(TaskInfo tk) {
    return Builder(builder: (context) {
      final t = context.tokens;
      return Card(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text('截图与模板',
                style: TextStyle(
                    fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(height: 12),
            Text('正脸截图：${tk.imageStateLabel}',
                style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.5)),
            if (tk.input.image.imageId.isNotEmpty) ...[
              const SizedBox(height: 5),
              Text('图片 ID：${tk.input.image.imageId}',
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ],
            const SizedBox(height: 10),
            Text(
                tk.input.templateId.isEmpty
                    ? '旧版任务：仅保留安全的远端恢复与本地产物交付'
                    : '文本模板：${tk.input.templateId} · v${tk.input.templateVersion}',
                style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.5)),
            const SizedBox(height: 10),
            Wrap(spacing: 8, runSpacing: 7, children: [
              _badge('分辨率 ${tk.input.resolution.toUpperCase()}', t.dim, t.bg),
              _badge('比例 ${tk.input.ratio}', t.dim, t.bg),
              _badge('时长 ${tk.input.durationSeconds} 秒', t.dim, t.bg),
            ]),
            if (tk.outputDir.isNotEmpty) ...[
              const SizedBox(height: 10),
              Text('输出目录：${tk.outputDir}',
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ],
          ]),
        ),
      );
    });
  }

  Widget _artifactsCard(TaskInfo tk) {
    return Builder(builder: (context) {
      final t = context.tokens;
      return Card(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Text('产物文件',
                  style: TextStyle(
                      fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
              const Spacer(),
              Text('${tk.deliveredCount}/${tk.artifacts.length} 已交付',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ]),
            const SizedBox(height: 12),
            if (tk.artifacts.isEmpty)
              Text('暂无可交付产物。远端就绪后会在这里显示下载和交付状态。',
                  style: TextStyle(fontSize: 12, color: t.faint))
            else
              for (final artifact in tk.artifacts) ...[
                _artifactTile(artifact),
                if (artifact != tk.artifacts.last) const SizedBox(height: 10),
              ],
          ]),
        ),
      );
    });
  }

  Widget _artifactTile(ArtifactInfo artifact) {
    return Builder(builder: (context) {
      final t = context.tokens;
      final color = artifact.delivered
          ? t.success
          : artifact.state == 'failed'
              ? t.danger
              : t.primaryInk;
      return Container(
        width: double.infinity,
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: t.bg,
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(9),
        ),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            Icon(artifact.kind == 'video' ? Icons.movie_outlined : Icons.description_outlined,
                size: 18, color: color),
            const SizedBox(width: 8),
            Expanded(
              child: Text('${artifact.kindLabel} · ${artifact.id}',
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                      fontSize: 12.5, fontWeight: FontWeight.w700, color: t.ink)),
            ),
            const SizedBox(width: 8),
            _badge(artifact.stateLabel, color,
                artifact.delivered ? t.successSoft : t.primarySoft),
          ]),
          if (artifact.deliveryPath.isNotEmpty) ...[
            const SizedBox(height: 8),
            Text(artifact.deliveryPath,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11.5, color: t.dim)),
          ],
          if (artifact.deliverySize > 0) ...[
            const SizedBox(height: 4),
            Text('已交付大小：${_fileSize(artifact.deliverySize)}',
                style: TextStyle(fontSize: 11, color: t.faint)),
          ],
          if (artifact.error.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(artifact.error,
                maxLines: 3,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11.5, color: t.danger)),
          ],
          if (artifact.canOpen) ...[
            const SizedBox(height: 8),
            SecondaryActionButton(
              onPressed: () => openLocalPath(artifact.deliveryPath),
              icon: Icons.open_in_new,
              label: '打开已交付文件',
            ),
          ],
        ]),
      );
    });
  }

  String _fileSize(int bytes) {
    if (bytes >= 1024 * 1024) {
      return '${(bytes / 1024 / 1024).toStringAsFixed(1)} MB';
    }
    if (bytes >= 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
    return '$bytes B';
  }

  Widget _notice(AppTokens t, String text, Color color) {
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
      decoration: BoxDecoration(
          color: t.primarySoft, borderRadius: BorderRadius.circular(8)),
      child: Text(text, style: TextStyle(fontSize: 11.5, color: color, height: 1.4)),
    );
  }

  Widget _badge(String text, Color fg, Color bg) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
      decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(99)),
      child: Text(text,
          style: TextStyle(fontSize: 11, fontWeight: FontWeight.w700, color: fg)),
    );
  }

}

/// 日志控制台:内嵌与放大窗共用,跟随/暂停/复制同一套逻辑。
/// 放大窗是独立 dialog 路由(不在页面的 ListenableBuilder 下),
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
            border: Border(bottom: BorderSide(color: Color(0x14FFFFFF))),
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
                style: const TextStyle(fontSize: 11, color: Color(0xFF5C6A85))),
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
          child: Text('任务状态变化和引擎日志会显示在这里',
              style: TextStyle(fontSize: 12, color: Color(0xFF5C6A85))),
        ),
      );
    }
    return ListView(
      controller: _scroll,
      shrinkWrap: !zoomed,
      // 全量布局:懒布局的估算高度会让跟随跳底/回底判定失准
      cacheExtent: 1000000,
      padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 14),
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
