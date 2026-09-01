import 'package:flutter/material.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';

/// 批次查询页:全部批次的执行状态 + 续跑/清理/快照查看。
class BatchPage extends StatefulWidget {
  final AppState state;
  const BatchPage({super.key, required this.state});

  @override
  State<BatchPage> createState() => _BatchPageState();
}

class _BatchPageState extends State<BatchPage> {
  AppState get st => widget.state;

  Future<void> _resume(BatchInfo b) async {
    try {
      await st.startBatch(mode: 'resume', batchId: b.id);
      _toast('批次 #${b.id} 已开始续跑');
    } on ApiException catch (e) {
      _toast(e.message, error: true);
    }
  }

  Future<void> _delete(BatchInfo b) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('清理批次'),
        content: Text('删除批次 #${b.id}「${b.projectName}」及其工作区?此操作不可恢复。'),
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
      await st.client.deleteBatch(b.id);
      await st.refreshBatches();
      _toast('批次 #${b.id} 已清理');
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
    final batches = st.batches;
    return CenteredContent(
      child: ListView(
        padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
        children: [
          Row(children: [
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                Text('批次查询',
                    style: TextStyle(
                        fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
                const SizedBox(height: 4),
                Text('每次开始生成建立一个批次,参数快照+项目+输出目录绑定',
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
              ]),
            ),
            OutlinedButton.icon(
              onPressed: st.refreshBatches,
              icon: const Icon(Icons.refresh, size: 16),
              label: const Text('刷新'),
            ),
          ]),
          const SizedBox(height: 18),
          if (batches.isEmpty)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 60),
              child: Center(
                child: Text('还没有批次记录,去「运行」页点开始生成',
                    style: TextStyle(fontSize: 13, color: t.faint)),
              ),
            )
          else
            for (final b in batches) ...[
              _BatchCard(batch: b, running: st.running && st.currentBatchId == b.id,
                  onResume: () => _resume(b), onDelete: () => _delete(b)),
              const SizedBox(height: 14),
            ],
        ],
      ),
    );
  }
}

class _BatchCard extends StatelessWidget {
  final BatchInfo batch;
  final bool running;
  final VoidCallback onResume, onDelete;
  const _BatchCard({required this.batch, required this.running,
      required this.onResume, required this.onDelete});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final b = batch;
    final (label, color, bg) = switch (b.status) {
      'running' => ('运行中', t.primary, t.primarySoft),
      'done' => ('已完成', t.success, t.successSoft),
      'failed' => ('失败', t.danger, t.dangerSoft),
      'stopped' => ('已停止', t.warn, t.primarySoft),
      _ => ('待启动', t.dim, t.bg),
    };
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            Text('#${b.id} ${b.projectName}',
                style: TextStyle(
                    fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(width: 10),
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
              decoration: BoxDecoration(
                  color: bg, borderRadius: BorderRadius.circular(99)),
              child: Text(label,
                  style: TextStyle(
                      fontSize: 11, fontWeight: FontWeight.w700, color: color)),
            ),
            const Spacer(),
            Text('创建于 ${b.createdLabel}',
                style: TextStyle(fontSize: 11.5, color: t.faint)),
          ]),
          const SizedBox(height: 12),
          ClipRRect(
            borderRadius: BorderRadius.circular(99),
            child: LinearProgressIndicator(value: b.progress, minHeight: 8),
          ),
          const SizedBox(height: 8),
          Row(children: [
            Text('出片 ${b.done}/${b.target}'
                '${b.failed > 0 ? ' · 失败 ${b.failed}' : ''}',
                style: TextStyle(fontSize: 12, color: t.dim)),
            const Spacer(),
            OutlinedButton.icon(
              onPressed: running ? null : onResume,
              icon: const Icon(Icons.play_arrow, size: 16),
              label: const Text('续跑'),
            ),
            const SizedBox(width: 8),
            OutlinedButton.icon(
              onPressed: running ? null : onDelete,
              icon: const Icon(Icons.delete_outline, size: 16),
              label: const Text('清理'),
              style: OutlinedButton.styleFrom(foregroundColor: t.danger),
            ),
          ]),
          if (b.outDir.isNotEmpty) ...[
            const SizedBox(height: 8),
            Text('输出: ${b.outDir}',
                style: TextStyle(fontSize: 11, color: t.faint),
                overflow: TextOverflow.ellipsis),
          ],
        ]),
      ),
    );
  }
}
