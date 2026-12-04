import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart' show ScrollCacheExtent;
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
import '../widgets/ffmpeg_help_dialog.dart';

typedef RunPathOpener = Future<void> Function(String path);
typedef RunFileExists = bool Function(String path);

bool _runFileExists(String path) => File(path).existsSync();

/// 与 Go 的 RenderOutName 支持的模板变量保持一致；缺参数时宁缺毋滥。
String? renderTaskOutName(String template, TaskInfo task, int seq) {
  var out = template;
  if (out.contains('{prefix}')) {
    if (task.name.trim().isEmpty) return null;
    out = out.replaceAll('{prefix}', task.name);
  }
  out = out.replaceAll('{task}', '${task.id}');
  out = out.replaceAllMapped(
    RegExp(r'\{seq(?::0([1-9][0-9]*)d)?\}'),
    (m) {
      final width = int.tryParse(m.group(1) ?? '') ?? 0;
      return width > 0 ? seq.toString().padLeft(width, '0') : '$seq';
    },
  );
  if (out.contains('{') || out.contains('}')) return null;
  if (out.trim().isEmpty || out.contains(RegExp(r'[\x00-\x1f]'))) return null;
  return out;
}

bool _absoluteOutputPath(String path) =>
    path.startsWith('/') ||
    path.startsWith(r'\\') ||
    RegExp(r'^[A-Za-z]:[\\/]').hasMatch(path);

String _joinOutputPath(String left, String right) {
  if (right.isEmpty) return left;
  if (left.isEmpty) return right;
  final normalized = right.replaceAll('\\', '/');
  final windows = RegExp(r'^[A-Za-z]:').hasMatch(left) ||
      left.startsWith(r'\\') ||
      left.contains('\\');
  final separator = windows ? r'\' : '/';
  var result = left;
  if (!result.endsWith('/') && !result.endsWith(r'\')) {
    result += separator;
  }
  return result + (windows ? normalized.replaceAll('/', r'\') : normalized);
}

String taskOutputDirectory(TaskInfo task) {
  final outDir = task.outDir.trim();
  final srcDir = task.srcDir.trim();
  if (outDir.isEmpty || _absoluteOutputPath(outDir)) return outDir;
  return _joinOutputPath(srcDir, outDir);
}

String? taskVideoPath(TaskInfo task, int seq) {
  final name = renderTaskOutName(task.outName, task, seq);
  if (name == null) return null;
  return _joinOutputPath(taskOutputDirectory(task), name);
}

String? taskSubtitleArtifactPath(String? videoPath, String suffix) {
  if (videoPath == null || videoPath.isEmpty) return null;
  final dot = videoPath.lastIndexOf('.');
  final slash = videoPath.lastIndexOf(RegExp(r'[/\\]'));
  if (dot <= slash) return null;
  return videoPath.substring(0, dot) + suffix;
}

/// 运行监控页:统计卡 + 总进度 + 版本卡滚动窗(固定高度,内部滚动,不挤压日志区) + 深色日志控制台。
/// 头部指明当前运行的任务(含队列数);空闲时「开始生成」作用于选中的任务,
/// 引擎忙时在任务页点运行=入队,一轮结束自动逐个运行。
class RunPage extends StatefulWidget {
  final AppState state;
  final RunPathOpener pathOpener;
  final RunFileExists fileExists;
  const RunPage({
    super.key,
    required this.state,
    this.pathOpener = openLocalPath,
    this.fileExists = _runFileExists,
  });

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
    final subtitleMessage =
        subtitleDiagnostic(error, subtitleTask: task?.subtitle.enabled ?? false);
    if (subtitleMessage != null) return subtitleMessage;
    if (task?.highlight != true) {
      return error is ApiException ? error.message : error.toString();
    }
    final snapshot = task!.highlightExecution;
    return highlightDiagnostic(
      error,
      ambiguousSnapshot: snapshot?.isAmbiguous ?? false,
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
                const SizedBox(height: 10),
                _subtitleCard(tk),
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
    final canRun = !st.running &&
        tk != null &&
        tk.status != 'done' &&
        !tk.partialWithOutput;
    // 忙=运行中或队列非空:主按钮切到暂停态(停止即暂停,断点保留可续跑)
    final busy = st.running || st.queuedCount > 0;
    // 运行中指明当前运行的任务;空闲时显示已选任务(开始生成作用于它)
    final Widget subtitle;
    if (st.running) {
      final name = rt != null ? '#${rt.id}「${rt.name}」' : '#${st.runningTaskId}';
      final queue =
          st.queuedCount > 0 ? ' · 队列中还有 ${st.queuedCount} 个任务' : '';
      final runningTarget = rt?.highlight == true
          ? (rt!.plannedTotal == null
              ? '最多 ${rt.target} 个高光成片'
              : '目标 ${rt.displayTotal} 个高光成片')
          : '目标 ${rt?.target ?? st.targetTotal} 版本';
      subtitle = Row(children: [
        Icon(Icons.play_circle_filled, size: 14, color: t.primary),
        const SizedBox(width: 5),
        Flexible(
          child: Text(
            '正在运行:$name · ${rt?.highlight == true ? '高光切片 · ' : ''}$runningTarget$queue',
            style: TextStyle(
                fontSize: 12, fontWeight: FontWeight.w600, color: t.primaryInk),
            overflow: TextOverflow.ellipsis,
          ),
        ),
      ]);
    } else {
      final selectedTarget = tk?.highlight == true
          ? (tk!.status == 'partial'
              ? '成片 ${tk.done}/${tk.target} 个，缺口 ${tk.target - tk.done} 条'
              : (tk.plannedTotal == null
                  ? '最多 ${tk.target} 个高光成片'
                  : '目标 ${tk.displayTotal} 个高光成片'))
          : '目标 ${tk?.target ?? 0} 版本';
      subtitle = Text(
        tk == null
            ? '尚未选择任务——到「任务」页创建或点击一个任务'
            : tk.status == 'partial'
                ? '已选任务 #${tk.id}「${tk.name}」 · ${tk.highlight ? '高光切片 · ' : ''}$selectedTarget · ${tk.zeroOutputPartial ? '失败，未产出成片' : '部分完成'}'
                : tk.status == 'done'
                    ? '已选任务 #${tk.id}「${tk.name}」 · ${tk.highlight ? '高光切片 · ' : ''}$selectedTarget · 已完成'
                    : '已选任务 #${tk.id}「${tk.name}」 · ${tk.highlight ? '高光切片 · ' : ''}$selectedTarget · 断点续跑已开启',
        maxLines: 1,
        style: TextStyle(fontSize: 12, color: t.dim),
        overflow: TextOverflow.ellipsis,
      );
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
            : (tk != null && tk.partialWithOutput
                ? '部分完成'
                : (tk != null && tk.status == 'done'
                    ? '已完成'
                    : (tk != null &&
                            (tk.done > 0 ||
                                tk.status == 'stopped' ||
                                tk.zeroOutputPartial)
                        ? '续跑任务'
                        : '开始生成'))),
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

      return Wrap(spacing: 14, runSpacing: 14, children: [
        _stat(w, '已出片', '${st.displayDoneCount}', ' / ${st.displayTargetTotal}',
            highlight: true),
        _stat(w, '失败', '${st.displayFailCount}', ''),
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
                        color: highlight ? t.accent1 : t.ink),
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
                      : (st.displayDoneCount > 0 ? '上次出片 ${st.displayDoneCount} 个' : '未开始'),
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
              const Spacer(),
              Text(
                  st.displayTargetTotal > 0
                      ? '出片 ${st.displayDoneCount} / ${st.displayTargetTotal}'
                      : '',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
            ]),
          ]),
        ),
      );
    });
  }

  Widget _subtitleCard(TaskInfo task) {
    return Builder(builder: (context) {
      final t = context.tokens;
      final snapshot = task.subtitle;
      final detail = switch (snapshot.mode) {
        'remaster' =>
          '${snapshot.conversionLabel} · 微改${snapshot.rewrite ? '开' : '关'} · '
              '字体覆盖${snapshot.overrideFont ? '开' : '关'} · ${snapshot.fontFile}',
        'remove' => '仅去除硬字幕 · 不启用文本转换、微改或字体覆盖',
        _ => '关闭 · 旧任务缺少 subtitle 时也按关闭处理',
      };
      final outputDir = taskOutputDirectory(task);
      final sequences = <int>{
        ...st.tasks.keys,
        for (var i = 1; i <= task.displayTotal; i++) i,
      }.toList()
        ..sort();
      return Card(
        key: const Key('run-subtitle-snapshot'),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Icon(Icons.subtitles_outlined, size: 17, color: t.primaryInk),
              const SizedBox(width: 8),
              Text('字幕任务快照 · ${snapshot.modeLabel}',
                  style: TextStyle(
                      fontSize: 13, fontWeight: FontWeight.w700, color: t.ink)),
            ]),
            const SizedBox(height: 5),
            Text(detail, style: TextStyle(fontSize: 12, color: t.dim)),
            const SizedBox(height: 3),
            Text('检测、其他样式、sidecar/烧录与复检参数按续跑当次本地参数库执行；逐版本字幕阶段与失败诊断见下方版本卡。',
                style: TextStyle(fontSize: 11, color: t.faint)),
            if (snapshot.enabled)
              Container(
                key: const Key('run-subtitle-delivery'),
                padding: const EdgeInsets.only(top: 10),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    if (task.partialWithOutput)
                      Text('部分完成：已交付 ${task.done}/${task.target} 个版本，其余版本失败；可打开已存在的产物。',
                          style: TextStyle(
                              fontSize: 12, height: 1.5, color: t.accent2)),
                    if (task.zeroOutputPartial)
                      Text('失败：任务未产出任何成片，不能按部分完成交付。请查看失败诊断后续跑。',
                          key: const Key('run-subtitle-zero-output'),
                          style: TextStyle(
                              fontSize: 12, height: 1.5, color: t.danger)),
                    const SizedBox(height: 8),
                    OutlinedButton.icon(
                      key: const Key('run-open-output-dir'),
                      onPressed:
                          outputDir.isEmpty ? null : () => _openPath(outputDir),
                      icon: const Icon(Icons.folder_open, size: 17),
                      label: const Text('打开输出目录'),
                    ),
                    if (sequences.isEmpty)
                      Padding(
                        padding: const EdgeInsets.only(top: 12),
                        child: Text('暂无可交付成片；文件生成后会在这里提供入口。',
                            style: TextStyle(fontSize: 12, color: t.faint)),
                      )
                    else
                      for (final seq in sequences)
                        _subtitleVersionArtifacts(task, seq),
                  ],
                ),
              ),
          ]),
        ),
      );
    });
  }

  Widget _subtitleVersionArtifacts(TaskInfo task, int seq) {
    final video = taskVideoPath(task, seq);
    final srt = taskSubtitleArtifactPath(video, '.srt');
    final ass = taskSubtitleArtifactPath(video, '.ass');
    final report = taskSubtitleArtifactPath(video, '.subtitle-report.json');
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.only(top: 12),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('版本 $seq',
            style: TextStyle(
                fontSize: 12, fontWeight: FontWeight.w700, color: t.ink)),
        const SizedBox(height: 7),
        Wrap(spacing: 8, runSpacing: 8, children: [
          _artifactButton('video', seq, '成片', Icons.movie_outlined, video),
          if (task.subtitle.remaster) ...[
            _artifactButton('srt', seq, 'SRT', Icons.subtitles_outlined, srt),
            _artifactButton('ass', seq, 'ASS', Icons.subtitles, ass),
          ],
          _artifactButton(
              'report', seq, '风险报告', Icons.fact_check_outlined, report),
        ]),
      ]),
    );
  }

  Widget _artifactButton(
      String kind, int seq, String label, IconData icon, String? path) {
    final available = path != null && path.isNotEmpty && widget.fileExists(path);
    final disabledReason = path == null
        ? '无法从任务模板确定产物路径'
        : '文件尚未生成或当前路径不存在：$path';
    return Tooltip(
      message: available ? path : disabledReason,
      child: OutlinedButton.icon(
        key: Key('run-subtitle-$kind-$seq'),
        onPressed: available ? () => _openPath(path) : null,
        icon: Icon(icon, size: 16),
        label: Text(label),
      ),
    );
  }

  Future<void> _openPath(String path) async {
    try {
      await widget.pathOpener(path);
    } catch (_) {
      _toast('无法打开本地产物，请通过“打开输出目录”查看', error: true);
    }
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
        'done' => ('✓ 完成', t.accent1, t.accent1Soft),
        'failed' => ('失败', t.danger, t.dangerSoft),
        'stopped' => ('已暂停', t.accent2, t.primarySoft),
        _ => ('进行中', t.primaryInk, t.primarySoft),
      };
      // 伪进度由事件语义显式驱动；真实 stage_progress 即使带阶段消息也显示实测百分比。
      final phasing = t2.status == 'running' && t2.pseudo;
      final stagePct = t2.stagePct;
      final showStagePct = !phasing &&
          stagePct != null &&
          (t2.status != 'running' || stagePct < 1);
      final stageLabel = t2.stageMsg.isNotEmpty ? t2.stageMsg : t2.stageId;
      final progressDetail = t2.progressDetail;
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
            if (t2.stageId.startsWith('subtitle_')) ...[
              const SizedBox(height: 8),
              Text(
                '字幕阶段：$stageLabel'
                '${showStagePct ? ' · 阶段 ${(stagePct * 100).floor()}%' : ''}',
                key: Key('run-version-subtitle-stage-${t2.id}'),
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11, color: t.primaryInk),
              ),
              if (progressDetail.isNotEmpty) ...[
                const SizedBox(height: 4),
                Text(
                  progressDetail,
                  key: Key('run-version-progress-detail-${t2.id}'),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 10.5, color: t.faint),
                ),
              ],
            ],
            const SizedBox(height: 11),
            ClipRRect(
              borderRadius: BorderRadius.circular(99),
              child: LinearProgressIndicator(
                value: phasing ? null : t2.pct,
                minHeight: 6,
                valueColor: AlwaysStoppedAnimation(
                    t2.status == 'done' ? t.accent1 : t.primary),
              ),
            ),
            const SizedBox(height: 8),
            Row(children: [
              Expanded(
                child: Text(
                    t2.status == 'failed'
                        ? '失败'
                        : (t2.status == 'running' && t2.msg.isEmpty
                            ? '处理中…'
                            : t2.msg),
                    style: TextStyle(fontSize: 11, color: t.faint),
                    maxLines: t2.status == 'failed' ? 4 : 1,
                    overflow: TextOverflow.ellipsis),
              ),
              if (!phasing)
                Text('${(t2.pct * 100).round()}%',
                    style: TextStyle(
                        fontSize: 11,
                        fontWeight: FontWeight.w700,
                        color: t.dim)),
            ]),
            if (t2.status == 'failed' && t2.msg.isNotEmpty) ...[
              const SizedBox(height: 8),
              Text('失败诊断：${t2.msg}',
                  maxLines: 5,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11, height: 1.45, color: t.danger)),
            ],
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
      scrollCacheExtent: const ScrollCacheExtent.pixels(1000000),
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
    return IconButton(
      key: Key(zoomed ? 'run-log-follow-zoom' : 'run-log-follow'),
      onPressed: _toggleFollow,
      icon: Icon(on ? Icons.vertical_align_bottom : Icons.vertical_align_top,
          size: 14),
      color: const Color(0xFF9AA6BC),
      tooltip: on ? '暂停跟随,向上翻看历史日志' : '恢复跟随并滚到最新日志',
      visualDensity: VisualDensity.compact,
      padding: EdgeInsets.zero,
      constraints: const BoxConstraints(minWidth: 28, minHeight: 28),
    );
  }

  Widget _dot(Color c) => Container(
        width: 9,
        height: 9,
        margin: const EdgeInsets.only(right: 6),
        decoration: BoxDecoration(shape: BoxShape.circle, color: c),
      );
}
