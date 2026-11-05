import 'package:flutter/material.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../../../responsive.dart';
import '../../../theme.dart';
import '../../../widgets/page_banner.dart';
import '../widgets/task_wizard_dialog.dart';
import '../../../widgets/top_toast.dart';

/// 任务管理页:任务列表(参照原批次页卡片)+ 四步向导创建。
/// 点击任务卡片自动跳转运行页查看详情。
/// 队列:同时只运行一个任务;引擎忙时点运行=入队,一轮结束自动逐个运行;
/// 停止/暂停(运行中或排队中)的任务不随队列自动运行。
/// 列表是滑动窗口:滚动动态从 SQLite 加载,内存恒 ≤100 条,
/// 滚到底/顶自动加载更旧/更新的一页,超出即从另一端裁掉。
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

  /// 触边加载:接近底部载入更旧的一页,回到顶部且有更新任务时载入更新的一页。
  void _onScrollEdge() {
    if (!_scroll.hasClients) return;
    final p = _scroll.position;
    if (p.maxScrollExtent <= 0) {
      // 内容不足一屏:补拉到满窗为止(hasOlderTasks 耗尽后自停)
      st.loadOlderTasks();
      return;
    }
    if (p.pixels >= p.maxScrollExtent - 160) st.loadOlderTasks();
    if (p.pixels <= 60) {
      st.loadNewerTasks().then((_) {
        // 前插后内容整体上移:回顶让新载入的更新任务进入视野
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
      // 建任务前对账一次绑定关系:管理端解绑后立刻回落未激活,
      // 不让用户走完向导才在运行阶段撞授权失败。
      // 只有明确回落未激活才拦;对账本身失败(引擎/网络不可达)不拦——
      // 那种情况下绑定关系判不出来,按已激活放行,运行阶段还有授权闸门兜着。
      await st.refreshCardkey(reconcile: true);
      if (!mounted) return;
      if (st.cardkey.isInactive) {
        TopToast.show(context, '授权已失效,请在左侧授权卡片重新激活');
        return;
      }
      final r = await showTaskWizard(context, st);
      if (r == null || !mounted) return;
      try {
        final tk = await st.createTask(
          name: r.name,
          srcDir: r.srcDir,
          episodeRegex: r.episodeRegex,
          episodeFiles: r.episodeFiles,
          masterFile: r.masterFile,
          outDir: r.outDir,
          target: r.target,
          runNow: r.runNow,
        );
        if (!mounted) return;
        TopToast.show(
            context,
            !r.runNow
                ? '任务 #${tk.id} 已创建'
                : tk.status == 'queued'
                    ? '任务 #${tk.id} 已创建并加入队列(引擎忙)'
                    : '任务 #${tk.id} 已创建并开始运行');
        if (r.runNow) st.openTask(tk.id); // 立即运行 → 跳运行页看详情
      } on ApiException catch (e) {
        // 创建成功但立即运行失败(如 ffmpeg 未就绪)也会走到这:
        // 引擎侧建行在前,刷新列表把任务呈现出来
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
      final status = await st.runTask(tk.id);
      if (!mounted) return;
      TopToast.show(
          context,
          status == 'queued'
              ? '任务 #${tk.id} 已加入队列(前面任务完成后自动开跑)'
              : '任务 #${tk.id} 已开始运行');
      st.openTask(tk.id); // 跳运行页看详情
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _stop(TaskInfo tk) async {
    try {
      await st.stopTask(tk.id);
      if (!mounted) return;
      _toast(tk.status == 'queued'
          ? '任务 #${tk.id} 已暂停(移出队列)'
          : '任务 #${tk.id} 已暂停,队列将继续运行下一个');
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _delete(TaskInfo tk) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('删除任务'),
        content: Text('删除任务 #${tk.id}「${tk.name}」及其工作区?此操作不可恢复。'),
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
      _toast('任务 #${tk.id} 已删除');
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
          PageBanner(
            icon: Icons.task_alt,
            breadcrumb: '工作区',
            title: '任务',
            subtitle: Text(
                '创建任务后可随时运行(断点续跑);同时只跑一个,其余排队自动逐个运行;点击卡片跳转运行页'
                '${st.taskTotal > 0 ? ';共 ${st.taskTotal} 个任务' : ''}',
                style: TextStyle(fontSize: 12, color: t.dim)),
            // 无手动刷新键:SSE 事件(任务完成/队列变化)+ 切页对账已全覆盖自动刷新
            // 唯一主操作:弧角长方体(与卡片同族圆角 12),常规大小
            // 未激活授权码时禁用(授权闸门:引擎也会 409,前端先拦)
            trailing: Row(mainAxisSize: MainAxisSize.min, children: [
              _statsCapsule(),
              const SizedBox(width: 12),
              Tooltip(
                message: st.cardkeyError.isNotEmpty
                    ? '授权状态查询失败,请在左侧授权卡片重试'
                    : st.cardkey.isActive
                        ? ''
                        : '未激活授权码,请先在左侧授权卡片激活',
                child: FilledButton.icon(
                  onPressed: (_busy || !st.cardkey.isActive) ? null : _create,
                  icon: const Icon(Icons.add, size: 17),
                  label: const Text('创建任务'),
                  style: FilledButton.styleFrom(
                    shape: RoundedRectangleBorder(
                        borderRadius:
                            BorderRadius.circular(AppConst.radiusCard)),
                  ),
                ),
              ),
            ]),
          ),
          const SizedBox(height: 18),
          if (tasks.isEmpty)
            _emptyCard(t)
          else ...[
            // 窗口上缘:还有更新的任务(滚动到顶自动加载)
            if (st.hasNewerTasks)
              _edgeHint(t, '上方还有更新的任务,滚动到顶自动加载'),
            for (final tk in tasks) ...[
              _TaskCard(
                task: tk,
                selected: st.selectedTaskId == tk.id,
                running: st.running && st.runningTaskId == tk.id,
                latestConfigVersion: st.latestConfigVersion,
                onOpen: () => st.openTask(tk.id),
                onRun: () => _run(tk),
                onStop: () => _stop(tk),
                onDelete: () => _delete(tk),
              ),
              const SizedBox(height: 14),
            ],
            // 窗口下缘:还有更旧的任务(滚动到底自动加载);否则提示已加载全部
            if (st.hasOlderTasks)
              _edgeHint(t, '下拉加载更早的任务(内存窗口 ${AppState.taskWindowSize} 条,旧端自动裁出)')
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

  Widget _statsCapsule() {
    final t = context.tokens;
    final showTk = st.running ? st.runningTask : st.selectedTask;
    final target = showTk != null && showTk.target > 0 ? '${showTk.target}' : '—';
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 7),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(99),
      ),
      child: Row(mainAxisSize: MainAxisSize.min, children: [
        _miniStat('并发数', st.versionWorkers > 0 ? '${st.versionWorkers}' : '—'),
        Container(
            width: 1,
            height: 26,
            margin: const EdgeInsets.symmetric(horizontal: 14),
            color: t.border),
        _miniStat('目标数', target),
      ]),
    );
  }

  Widget _miniStat(String label, String value) {
    final t = context.tokens;
    return Column(mainAxisSize: MainAxisSize.min, children: [
      Text(label,
          style: TextStyle(
              fontSize: 10, fontWeight: FontWeight.w600, color: t.faint)),
      const SizedBox(height: 1),
      Text(value,
          style: TextStyle(
              fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
    ]);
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
            Icon(Icons.task_alt, size: 40, color: t.faint),
            const SizedBox(height: 14),
            Text('还没有任务',
                style: TextStyle(
                    fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(height: 6),
            Text('点右上角「创建任务」,四步向导完成项目配置',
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
  final bool running; // 本任务正在运行
  final int latestConfigVersion; // 最新配置历史版本(0=无历史)
  final VoidCallback onOpen, onRun, onStop, onDelete;
  const _TaskCard({required this.task, required this.selected,
      required this.running, required this.latestConfigVersion,
      required this.onOpen, required this.onRun,
      required this.onStop, required this.onDelete});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final tk = task;
    final queued = tk.status == 'queued';
    final (label, color, bg) = switch (tk.status) {
      'queued' => ('排队中', t.primaryInk, t.primarySoft),
      'running' => ('运行中', t.primary, t.primarySoft),
      'done' => ('已完成', t.success, t.successSoft),
      'failed' => ('失败', t.danger, t.dangerSoft),
      'stopped' => ('已暂停', t.warn, t.primarySoft),
      _ => ('待启动', t.dim, t.bg),
    };
    return Card(
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
        // 选中任务(运行页正在看的)描主色边
        side: BorderSide(
            color: selected ? t.primary : Colors.transparent,
            width: selected ? 1.5 : 1),
      ),
      child: InkWell(
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
        onTap: onOpen,
        child: Padding(
          padding: const EdgeInsets.all(18),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start,
              children: [
            Row(children: [
              Flexible(
                child: Text('#${tk.id} ${tk.name}',
                    style: TextStyle(
                        fontSize: 14, fontWeight: FontWeight.w700, color: t.ink),
                    overflow: TextOverflow.ellipsis),
              ),
              const SizedBox(width: 10),
              _badge(tk.modeLabel, t.primaryInk, t.primarySoft),
              const SizedBox(width: 6),
              _badge(label, color, bg),
              // 快照落后于现行配置:创建后配置又有保存。续跑仍按快照出片,徽章提示防误导
              if (task.paramVersion > 0 &&
                  latestConfigVersion > task.paramVersion) ...[
                const SizedBox(width: 6),
                Tooltip(
                  message: '任务按创建时的配置快照(v${task.paramVersion})出片;'
                      '当前配置已保存到 v$latestConfigVersion,续跑仍用快照,要用新配置请重建任务',
                  child: _badge(
                      '配置已更新 v${task.paramVersion}→v$latestConfigVersion',
                      t.warn, t.primarySoft),
                ),
              ],
              const Spacer(),
              Text('创建于 ${tk.createdLabel}',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ]),
            const SizedBox(height: 12),
            ClipRRect(
              borderRadius: BorderRadius.circular(99),
              child: LinearProgressIndicator(value: tk.progress, minHeight: 8),
            ),
            const SizedBox(height: 8),
            Row(children: [
              Text('出片 ${tk.done}/${tk.target}'
                  '${tk.failed > 0 ? ' · 失败 ${tk.failed}' : ''}',
                  style: TextStyle(fontSize: 12, color: t.dim)),
              const Spacer(),
              // 运行中/排队中 → 停止(暂停);已完成 → 不再提供运行入口;
              // 其余 → 运行/续跑(引擎忙则自动入队)
              if (running || queued) ...[
                OutlinedButton.icon(
                  onPressed: onStop,
                  icon: const Icon(Icons.pause, size: 16),
                  label: const Text('暂停'),
                  style: OutlinedButton.styleFrom(foregroundColor: t.warn),
                ),
                const SizedBox(width: 8),
              ] else if (tk.status != 'done') ...[
                OutlinedButton.icon(
                  onPressed: onRun,
                  icon: const Icon(Icons.play_arrow, size: 16),
                  label: Text(
                      tk.done > 0 || tk.status == 'stopped' ? '续跑' : '运行'),
                ),
                const SizedBox(width: 8),
              ],
              OutlinedButton.icon(
                onPressed: running ? null : onDelete,
                icon: const Icon(Icons.delete_outline, size: 16),
                label: const Text('删除'),
                style: OutlinedButton.styleFrom(foregroundColor: t.danger),
              ),
            ]),
            if (tk.customMaster) ...[
              const SizedBox(height: 8),
              Text('母版: ${tk.masterFile}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ] else if (tk.srcDir.isNotEmpty) ...[
              const SizedBox(height: 8),
              Text('素材: ${tk.srcDir}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ],
            if (tk.outDir.isNotEmpty) ...[
              const SizedBox(height: 2),
              Text('输出: ${tk.outDir}',
                  style: TextStyle(fontSize: 11, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ],
          ]),
        ),
      ),
    );
  }

  Widget _badge(String text, Color fg, Color bg) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
      decoration:
          BoxDecoration(color: bg, borderRadius: BorderRadius.circular(99)),
      child: Text(text,
          style:
              TextStyle(fontSize: 11, fontWeight: FontWeight.w700, color: fg)),
    );
  }
}
