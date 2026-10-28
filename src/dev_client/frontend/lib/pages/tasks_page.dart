import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/task_wizard_dialog.dart';
import '../widgets/v3_status.dart';

class TasksPage extends StatelessWidget {
  final AppState state;
  const TasksPage({super.key, required this.state});

  Future<void> _create(BuildContext context) async {
    final job = await showTaskWizard(context, state);
    if (job != null) state.openJob(job);
  }

  Future<void> _delete(BuildContext context, V3Job job) async {
    final confirmed = await showDialog<bool>(context: context, builder: (dialogContext) => AlertDialog(
      title: const Text('删除 V3 任务与本地产物'),
      content: Text('将删除 ${job.name} 的任务记录及其独立 V3 artifacts；不会触碰输入截图或 V2 数据。'),
      actions: [
        TextButton(onPressed: () => Navigator.of(dialogContext).pop(false), child: const Text('取消')),
        FilledButton(onPressed: () => Navigator.of(dialogContext).pop(true), child: const Text('删除')),
      ],
    ));
    if (confirmed != true) return;
    try {
      await state.deleteJob(job.id);
    } catch (_) {}
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return CenteredContent(
      child: ListView(
        padding: const EdgeInsets.all(24),
        children: [
          Row(children: [
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('V3 fake 任务', style: TextStyle(fontSize: 22, fontWeight: FontWeight.w700, color: t.ink)),
                const SizedBox(height: 4),
                Text('单张正脸截图 · 本地模板 · fake 文本微调 · 单 Provider 视频任务 · 本地 video 交付',
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
              ]),
            ),
            IconButton(
              tooltip: '刷新任务',
              onPressed: () => state.refreshTasks().catchError((_) {}),
              icon: const Icon(Icons.refresh),
            ),
            const SizedBox(width: 8),
            FilledButton.icon(
              key: const Key('open_task_wizard'),
              onPressed: () => _create(context),
              icon: const Icon(Icons.add, size: 18),
              label: const Text('创建正脸视频任务'),
            ),
          ]),
          const SizedBox(height: 18),
          if (state.jobs.isEmpty)
            Card(
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 58, horizontal: 24),
                child: Column(children: [
                  Icon(Icons.science_outlined, size: 42, color: t.faint),
                  const SizedBox(height: 14),
                  Text('还没有 V3 实验', style: TextStyle(fontSize: 16, fontWeight: FontWeight.w700, color: t.ink)),
                  const SizedBox(height: 6),
                  Text('选择一张 PNG/JPEG 截图和文本模板，演示五阶段成功、校验失败、微调失败、视频失败与取消。',
                      textAlign: TextAlign.center, style: TextStyle(fontSize: 12.5, color: t.dim)),
                ]),
              ),
            )
          else
            for (final job in state.jobs) ...[
              _V3TaskCard(
                job: job,
                selected: state.selectedJobId == job.id,
                onOpen: () => state.openJob(job),
                onRun: () async {
                  try {
                    await state.runJob(job.id);
                  } catch (_) {}
                },
                onCancel: () async {
                  try {
                    await state.cancelJob(job.id);
                  } catch (_) {}
                },
                onDelete: () => _delete(context, job),
              ),
              const SizedBox(height: 12),
            ],
        ],
      ),
    );
  }
}

class _V3TaskCard extends StatelessWidget {
  final V3Job job;
  final bool selected;
  final VoidCallback onOpen;
  final VoidCallback onRun;
  final VoidCallback onCancel;
  final VoidCallback onDelete;

  const _V3TaskCard({
    required this.job,
    required this.selected,
    required this.onOpen,
    required this.onRun,
    required this.onCancel,
    required this.onDelete,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(12),
        side: BorderSide(color: selected ? t.primary : t.border, width: selected ? 1.5 : 1),
      ),
      child: InkWell(
        key: Key('task_${job.id}'),
        onTap: onOpen,
        borderRadius: BorderRadius.circular(12),
        child: Padding(
          padding: const EdgeInsets.all(18),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Expanded(
                child: Text(job.name,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
              ),
              const SizedBox(width: 8),
              JobStatusChip(job.status),
            ]),
            const SizedBox(height: 5),
            Text(job.id, style: TextStyle(fontSize: 10.5, color: t.faint)),
            const SizedBox(height: 10),
            Text('${job.template.name} · ${job.template.visualRequirement}',
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12.5, color: t.dim)),
            const SizedBox(height: 10),
            Wrap(spacing: 6, runSpacing: 6, children: [
              _Badge('${job.config.fake.submitMode} / video'),
              _Badge('模板 ${job.template.id} · v${job.template.version}'),
              _Badge('Submit ${job.submitAttempts} · Poll ${job.pollAttempts}'),
              if (job.cancelOutcome.isNotEmpty) _Badge('Cancel ${job.cancelOutcome}'),
            ]),
            const SizedBox(height: 10),
            Text(job.stage, style: TextStyle(fontSize: 12, color: t.primaryInk)),
            if (job.cancelRequested || job.cancelOutcome.isNotEmpty) ...[
              const SizedBox(height: 5),
              Text(cancelOutcomeLabel(job.cancelOutcome), style: TextStyle(fontSize: 11.5, color: t.warn)),
            ],
            JobErrorView(title: '任务错误', error: job.lastError),
            JobErrorView(title: '取消错误（独立结果）', error: job.cancelError),
            const SizedBox(height: 12),
            Row(children: [
              Text('${job.artifacts.length} 个 video Artifact',
                  style: TextStyle(fontSize: 11.5, color: t.faint)),
              const Spacer(),
              if (job.status == 'queued')
                OutlinedButton.icon(
                  key: Key('run_${job.id}'),
                  onPressed: onRun,
                  icon: const Icon(Icons.play_arrow, size: 16),
                  label: const Text('运行'),
                ),
              if (job.isActive) ...[
                const SizedBox(width: 8),
                OutlinedButton.icon(
                  key: Key('cancel_${job.id}'),
                  onPressed: onCancel,
                  icon: const Icon(Icons.cancel_outlined, size: 16),
                  label: const Text('请求取消'),
                ),
              ],
              if (!job.isActive) ...[
                const SizedBox(width: 8),
                IconButton(
                  tooltip: '删除任务与本地产物',
                  onPressed: onDelete,
                  icon: Icon(Icons.delete_outline, color: t.danger),
                ),
              ],
            ]),
          ]),
        ),
      ),
    );
  }
}

class _Badge extends StatelessWidget {
  final String text;
  const _Badge(this.text);

  @override
  Widget build(BuildContext context) => Container(
    padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
    decoration: BoxDecoration(color: context.tokens.bg, borderRadius: BorderRadius.circular(5)),
    child: Text(text, style: TextStyle(fontSize: 10.5, color: context.tokens.dim)),
  );
}
