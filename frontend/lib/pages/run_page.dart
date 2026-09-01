import 'package:flutter/material.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/batch_start_dialog.dart';
import '../widgets/top_toast.dart';

/// 运行监控页:统计卡 + 总进度 + 任务卡网格 + 深色日志控制台。
class RunPage extends StatefulWidget {
  final AppState state;
  const RunPage({super.key, required this.state});

  @override
  State<RunPage> createState() => _RunPageState();
}

class _RunPageState extends State<RunPage> {
  final _logScroll = ScrollController();

  AppState get st => widget.state;

  Future<void> _start() async {
    try {
      await st.saveConfig();
      // 当前项目有历史批次 → 弹「新建/续跑」对话框;无则直接新建
      String mode = 'new';
      int? batchId;
      final latest = await st.client.latestBatch();
      if (latest != null && mounted) {
        final choice = await showBatchStartDialog(context, st, latest);
        if (choice == null) return;
        mode = choice;
        if (choice == 'resume') batchId = latest.id;
      }
      await st.startBatch(mode: mode, batchId: batchId);
    } on ConfigValidationException catch (e) {
      _toast('校验失败:${e.issues.map((i) => '${i.field} ${i.msg}').join(';')}',
          error: true);
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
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

  void _scrollLogToEnd() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_logScroll.hasClients) {
        _logScroll.jumpTo(_logScroll.position.maxScrollExtent);
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    _scrollLogToEnd();
    final pct = st.totalProgress;
    return CenteredContent(
      child: Column(children: [
        Expanded(
          child: ListView(
            padding: const EdgeInsets.fromLTRB(28, 24, 28, 16),
            children: [
              _header(context),
              const SizedBox(height: 16),
              _statRow(),
              const SizedBox(height: 16),
              _totalCard(pct),
              const SizedBox(height: 16),
              if (st.tasks.isNotEmpty) ...[
                _taskGrid(),
                const SizedBox(height: 16),
              ],
              _logConsole(),
            ],
          ),
        ),
      ]),
    );
  }

  Widget _header(BuildContext context) {
    final t = context.tokens;
    final canRun = st.ffmpegReady && !st.running;
    return Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
      Expanded(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('运行',
              style: TextStyle(
                  fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
          const SizedBox(height: 4),
          Text(
            '并行 ${getPath(st.config, 'workers') ?? '-'} 任务 · 目标 ${getPath(st.config, 'versions_per_process') ?? '-'} 版本 · 断点续跑已开启',
            style: TextStyle(fontSize: 12.5, color: t.dim),
          ),
        ]),
      ),
      // 运行参数快速编辑
      for (final def in runFields) ...[
        SizedBox(
          width: 104,
          child: TextField(
            controller: TextEditingController(
                text: '${getPath(st.config, def.key) ?? ''}'),
            textAlign: TextAlign.center,
            enabled: !st.running,
            style: TextStyle(fontSize: 13, color: t.ink),
            decoration: InputDecoration(labelText: def.label),
            onChanged: (s) => st.editConfig(def.key, int.tryParse(s) ?? s),
          ),
        ),
        const SizedBox(width: 10),
      ],
      OutlinedButton.icon(
        onPressed: st.running ? _stop : null,
        icon: const Icon(Icons.stop, size: 16),
        label: const Text('停止'),
        style: OutlinedButton.styleFrom(foregroundColor: t.danger),
      ),
      const SizedBox(width: 10),
      FilledButton.icon(
        onPressed: canRun ? _start : null,
        icon: const Icon(Icons.play_arrow, size: 17),
        label: Text(st.running ? '运行中' : '开始生成'),
      ),
    ]);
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
        _stat(w, '已出片', '${st.doneCount}', ' / ${st.targetTotal}',
            highlight: true),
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
                value: pct,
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
                  st.targetTotal > 0
                      ? '出片 ${st.doneCount} / ${st.targetTotal}'
                      : '',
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
    return LayoutBuilder(builder: (context, c) {
      final cols = Responsive.taskColumns(c.maxWidth);
      final w = (c.maxWidth - 14 * (cols - 1)) / cols;
      return Wrap(spacing: 14, runSpacing: 14, children: [
        for (final t in tasks) SizedBox(width: w, child: _taskCard(t)),
      ]);
    });
  }

  Widget _taskCard(TaskState t2) {
    return Builder(builder: (context) {
      final t = context.tokens;
      final (label, color, bg) = switch (t2.status) {
        'done' => ('✓ 完成', t.success, t.successSoft),
        'failed' => ('失败', t.danger, t.dangerSoft),
        _ => ('进行中', t.primaryInk, t.primarySoft),
      };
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
                value: t2.pct,
                minHeight: 6,
                valueColor: AlwaysStoppedAnimation(
                    t2.status == 'done' ? t.success : t.primary),
              ),
            ),
            const SizedBox(height: 8),
            Row(children: [
              Expanded(
                child: Text(t2.msg,
                    style: TextStyle(fontSize: 11, color: t.faint),
                    overflow: TextOverflow.ellipsis),
              ),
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

  Widget _logConsole() {
    return Builder(builder: (context) {
      final t = context.tokens;
      return Container(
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
              Text('自动滚动 · 最近 ${AppState.maxLogs} 行',
                  style:
                      const TextStyle(fontSize: 11, color: Color(0xFF5C6A85))),
            ]),
          ),
          ConstrainedBox(
            constraints: const BoxConstraints(minHeight: 180, maxHeight: 320),
            child: st.logs.isEmpty
                ? const Padding(
                    padding: EdgeInsets.all(18),
                    child: Align(
                      alignment: Alignment.centerLeft,
                      child: Text('点击「开始生成」后此处实时输出引擎日志',
                          style: TextStyle(
                              fontSize: 12, color: Color(0xFF5C6A85))),
                    ),
                  )
                : ListView.builder(
                    controller: _logScroll,
                    shrinkWrap: true,
                    padding:
                        const EdgeInsets.symmetric(horizontal: 18, vertical: 14),
                    itemCount: st.logs.length,
                    itemBuilder: (context, i) {
                      final l = st.logs[i];
                      final color = switch (l.kind) {
                        LogKind.stage => const Color(0xFF7EA4FF),
                        LogKind.ok => const Color(0xFF4ADE80),
                        LogKind.err => const Color(0xFFF87171),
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
                            fontSize: 12,
                            height: 1.85,
                            color: color,
                            fontWeight: l.kind == LogKind.stage
                                ? FontWeight.w700
                                : FontWeight.w400),
                      );
                    },
                  ),
          ),
        ]),
      );
    });
  }

  Widget _dot(Color c) => Container(
        width: 9,
        height: 9,
        margin: const EdgeInsets.only(right: 6),
        decoration: BoxDecoration(shape: BoxShape.circle, color: c),
      );
}
