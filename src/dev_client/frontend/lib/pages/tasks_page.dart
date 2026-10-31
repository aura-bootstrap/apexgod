import 'package:flutter/material.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/local_path.dart';
import '../widgets/task_wizard_dialog.dart';
import '../widgets/top_toast.dart';

/// V3 任务列表：分别呈现远端生成、本地任务状态与产物交付。
class TasksPage extends StatefulWidget {
  final AppState state;
  const TasksPage({super.key, required this.state});

  @override
  State<TasksPage> createState() => _TasksPageState();
}

class _TasksPageState extends State<TasksPage> {
  bool _busy = false;
  final _scroll = ScrollController();

  AppState get st => widget.state;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onScrollEdge);
  }

  @override
  void dispose() {
    _scroll.dispose();
    super.dispose();
  }

  void _onScrollEdge() {
    if (!_scroll.hasClients) return;
    final p = _scroll.position;
    if (p.maxScrollExtent <= 0) {
      st.loadOlderTasks();
      return;
    }
    if (p.pixels >= p.maxScrollExtent - 160) st.loadOlderTasks();
    if (p.pixels <= 60) {
      st.loadNewerTasks().then((_) {
        if (_scroll.hasClients && _scroll.position.pixels > 0) {
          _scroll.jumpTo(0);
        }
      });
    }
  }

  Future<void> _create() async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      final r = await showTaskWizard(context, st);
      if (r == null || !mounted) return;
      if (r.runNow) {
        await st.refreshCardkey(reconcile: true);
        if (!mounted) return;
        if (!st.cardkey.isActive) {
          TopToast.show(context, '真实生成需要有效的专用开发授权；可改用「仅创建」保存离线草稿', error: true);
          return;
        }
      }
      try {
        final tk = await st.createTask(r);
        if (!mounted) return;
        TopToast.show(
            context,
            r.runNow
                ? '任务 ${tk.id} 已创建并进入图片预检队列'
                : '任务 ${tk.id} 已离线创建（尚未运行）');
        if (r.runNow) st.openTask(tk.id);
      } on ApiException catch (e) {
        await st.refreshTasks();
        if (!mounted) return;
        TopToast.show(context, e.message, error: true);
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _run(TaskInfo tk) async {
    try {
      await st.refreshCardkey(reconcile: true);
      if (!st.cardkey.isActive) {
        _toast('真实生成需要有效的专用开发授权', error: true);
        return;
      }
      await st.runTask(tk.id);
      if (!mounted) return;
      TopToast.show(context, '任务 ${tk.id} 已请求运行');
      st.openTask(tk.id);
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _stop(TaskInfo tk) async {
    try {
      await st.stopTask(tk.id);
      _toast('任务 ${tk.id} 已提交取消请求');
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _download(TaskInfo tk) async {
    try {
      await st.downloadTask(tk.id);
      _toast('任务 ${tk.id} 已请求下载并交付产物');
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _delete(TaskInfo tk) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('删除任务'),
        content: Text('删除任务 ${tk.id}「${tk.name}」及本地任务记录?此操作不可恢复。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.of(c).pop(false),
              child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.of(c).pop(true),
              child: const Text('删除')),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await st.deleteTask(tk.id);
      _toast('任务 ${tk.id} 已删除');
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
    final t = context.tokens;
    final tasks = st.taskList;
    return CenteredContent(
      child: ListView(
        controller: _scroll,
        padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
        children: [
          Row(children: [
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('任务',
                    style: TextStyle(
                        fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
                const SizedBox(height: 4),
                Text('上传单张正脸截图并选择文本模板，跟踪预检、微调、生成和本地交付'
                    '${st.taskTotal > 0 ? '；共 ${st.taskTotal} 个任务' : ''}',
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
              ]),
            ),
            Tooltip(
              message: st.templates.isEmpty ? '请先在「模板管理」创建本地模板' : '草稿离线创建；运行时才连接生成服务',
              child: FilledButton.icon(
                onPressed: (_busy || st.templates.isEmpty) ? null : _create,
                icon: const Icon(Icons.add, size: 17),
                label: const Text('创建任务'),
                style: FilledButton.styleFrom(
                  shape: RoundedRectangleBorder(
                      borderRadius: BorderRadius.circular(AppConst.radiusCard)),
                ),
              ),
            ),
          ]),
          const SizedBox(height: 18),
          if (tasks.isEmpty)
            _emptyCard(t)
          else ...[
            if (st.hasNewerTasks)
              _edgeHint(t, '上方还有更新的任务,滚动到顶自动加载'),
            for (final tk in tasks) ...[
              _TaskCard(
                task: tk,
                selected: st.selectedTaskId == tk.id,
                active: st.activeTaskIds.contains(tk.id),
                recovered: st.isRecoveredTask(tk.id),
                onOpen: () => st.openTask(tk.id),
                onRun: () => _run(tk),
                onStop: () => _stop(tk),
                onDownload: () => _download(tk),
                onDelete: () => _delete(tk),
                onOpenOutput: () => openLocalPath(tk.outputDir),
              ),
              const SizedBox(height: 14),
            ],
            if (st.hasOlderTasks)
              _edgeHint(t, '下拉加载更早的任务(内存窗口 ${AppState.taskWindowSize} 条)')
            else
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 8),
                child: Center(
                  child: Text('共 ${st.taskTotal} 个任务,更早的已全部加载',
                      style: TextStyle(fontSize: 11.5, color: t.faint)),
                ),
              ),
          ],
        ],
      ),
    );
  }

  Widget _edgeHint(AppTokens t, String text) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 8),
      child: Center(
        child: Text(text, style: TextStyle(fontSize: 11.5, color: t.faint)),
      ),
    );
  }

  Widget _emptyCard(AppTokens t) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 56),
        child: Center(
          child: Column(children: [
            Icon(Icons.auto_awesome, size: 40, color: t.faint),
            const SizedBox(height: 14),
            Text('还没有任务',
                style: TextStyle(
                    fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(height: 6),
            Text('点右上角「创建任务」，选择正脸截图、文本模板和输出目录',
                style: TextStyle(fontSize: 12.5, color: t.faint)),
          ]),
        ),
      ),
    );
  }
}

class _TaskCard extends StatelessWidget {
  final TaskInfo task;
  final bool selected;
  final bool active;
  final bool recovered;
  final VoidCallback onOpen, onRun, onStop, onDownload, onDelete, onOpenOutput;

  const _TaskCard({
    required this.task,
    required this.selected,
    required this.active,
    required this.recovered,
    required this.onOpen,
    required this.onRun,
    required this.onStop,
    required this.onDownload,
    required this.onDelete,
    required this.onOpenOutput,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final tk = task;
    final (statusColor, statusBg) = switch (tk.status) {
      'succeeded' => (t.success, t.successSoft),
      'failed' => (t.danger, t.dangerSoft),
      'needs_review' => (t.warn, t.primarySoft),
      'cancelled' => (t.dim, t.bg),
      _ => (t.primaryInk, t.primarySoft),
    };
    return Card(
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
        side: BorderSide(
            color: selected ? t.primary : Colors.transparent,
            width: selected ? 1.5 : 1),
      ),
      child: InkWell(
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
        onTap: onOpen,
        child: Padding(
          padding: const EdgeInsets.all(18),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Expanded(
                child: Text('${tk.name} · ${tk.id}',
                    style: TextStyle(
                        fontSize: 14, fontWeight: FontWeight.w700, color: t.ink),
                    overflow: TextOverflow.ellipsis),
              ),
              const SizedBox(width: 12),
              Text('创建于 ${tk.createdLabel}',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ]),
            const SizedBox(height: 10),
            Wrap(spacing: 6, runSpacing: 6, children: [
              _badge('本地：${tk.statusLabel}', statusColor, statusBg),
              _badge('远端：${tk.remoteStatusLabel}', t.primaryInk, t.primarySoft),
              _badge('阶段：${tk.stageLabel}', t.primaryInk, t.primarySoft),
              if (active) _badge('引擎活动中', t.primary, t.primarySoft),
              if (recovered) _badge('重启恢复', t.warn, t.primarySoft),
              if (tk.allArtifactsDelivered)
                _badge('文件已交付', t.success, t.successSoft),
            ]),
            const SizedBox(height: 11),
            Text(
                tk.input.templateId.isEmpty
                    ? '旧版任务输入已安全迁移'
                    : '模板：${tk.input.templateId} · v${tk.input.templateVersion}',
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12.5, color: t.dim, height: 1.45)),
            const SizedBox(height: 5),
            Text('截图：${tk.imageStateLabel}',
                style: TextStyle(fontSize: 11.5, color: t.faint)),
            const SizedBox(height: 8),
            Text('${tk.input.resolution} · ${tk.input.ratio} · ${tk.input.durationSeconds} 秒',
                style: TextStyle(fontSize: 11.5, color: t.faint)),
            const SizedBox(height: 12),
            ClipRRect(
              borderRadius: BorderRadius.circular(99),
              child: LinearProgressIndicator(
                value: tk.active && tk.runRequested && tk.artifacts.isEmpty
                    ? null
                    : tk.deliveryProgress,
                minHeight: 7,
              ),
            ),
            const SizedBox(height: 7),
            Text(
                tk.artifacts.isEmpty
                    ? '本地产物：等待远端产物元数据'
                    : '本地产物：已交付 ${tk.deliveredCount}/${tk.artifacts.length}',
                style: TextStyle(fontSize: 11.5, color: t.faint)),
            if (tk.remoteStatus == 'succeeded' && tk.status != 'succeeded') ...[
              const SizedBox(height: 6),
              Text(
                  tk.awaitingDownload
                      ? '远端已生成，等待手动下载；重启不会自动下载。'
                      : '远端生成已完成，本地仍在下载或交付文件。',
                  style: TextStyle(fontSize: 11.5, color: t.primaryInk)),
            ],
            if (tk.needsReview) ...[
              const SizedBox(height: 10),
              _notice(
                t,
                tk.createUnknown
                    ? '创建结果未知：正在依靠持久化幂等记录恢复核查，不会盲目重复创建。'
                    : '任务需要人工核查：已停止自动重试，不会自动重新提交。',
                tk.createUnknown ? t.primaryInk : t.warn,
              ),
            ],
            if (tk.lastError?.label.isNotEmpty == true) ...[
              const SizedBox(height: 8),
              Text(tk.lastError!.label,
                  maxLines: 3,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11.5, color: t.danger)),
            ],
            if (tk.outputDir.isNotEmpty) ...[
              const SizedBox(height: 7),
              Text('输出：${tk.outputDir}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ],
            const SizedBox(height: 12),
            Wrap(spacing: 8, runSpacing: 8, children: [
              if (tk.canRun)
                OutlinedButton.icon(
                  onPressed: onRun,
                  icon: const Icon(Icons.play_arrow, size: 16),
                  label: const Text('运行'),
                ),
              if (tk.canCancel)
                OutlinedButton.icon(
                  onPressed: onStop,
                  icon: const Icon(Icons.cancel_outlined, size: 16),
                  label: const Text('取消任务'),
                  style: OutlinedButton.styleFrom(foregroundColor: t.warn),
                ),
              if (tk.canDownload)
                OutlinedButton.icon(
                  onPressed: onDownload,
                  icon: const Icon(Icons.download, size: 16),
                  label: const Text('下载产物'),
                ),
              if (tk.outputDir.isNotEmpty)
                OutlinedButton.icon(
                  onPressed: onOpenOutput,
                  icon: const Icon(Icons.folder_open, size: 16),
                  label: const Text('打开输出目录'),
                ),
              OutlinedButton.icon(
                onPressed: tk.canDelete && !active ? onDelete : null,
                icon: const Icon(Icons.delete_outline, size: 16),
                label: const Text('删除'),
                style: OutlinedButton.styleFrom(foregroundColor: t.danger),
              ),
            ]),
          ]),
        ),
      ),
    );
  }

  Widget _notice(AppTokens t, String text, Color color) {
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 9),
      decoration: BoxDecoration(
          color: t.primarySoft, borderRadius: BorderRadius.circular(8)),
      child: Text(text, style: TextStyle(fontSize: 11.5, color: color)),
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
