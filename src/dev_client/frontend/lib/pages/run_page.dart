import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/v3_status.dart';

class RunPage extends StatelessWidget {
  final AppState state;
  const RunPage({super.key, required this.state});

  @override
  Widget build(BuildContext context) {
    final job = state.selectedJob;
    final t = context.tokens;
    if (job == null) {
      return Center(
        child: Card(
          child: Padding(
            padding: const EdgeInsets.all(32),
            child: Text('请先在 fake 任务页创建或选择一个 V3 任务', style: TextStyle(color: t.dim)),
          ),
        ),
      );
    }
    return CenteredContent(
      child: ListView(
        padding: const EdgeInsets.all(24),
        children: [
          Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('运行与本地交付', style: TextStyle(fontSize: 22, fontWeight: FontWeight.w700, color: t.ink)),
                const SizedBox(height: 4),
                Text('${job.name} · ${job.id}', overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.dim)),
              ]),
            ),
            JobStatusChip(job.status),
            const SizedBox(width: 8),
            IconButton(
              tooltip: '刷新运行状态',
              onPressed: () => state.refreshTasks().catchError((_) {}),
              icon: const Icon(Icons.refresh),
            ),
            if (job.status == 'queued')
              FilledButton.icon(
                key: const Key('run_selected_job'),
                onPressed: () async {
                  try {
                    await state.runJob(job.id);
                  } catch (_) {}
                },
                icon: const Icon(Icons.play_arrow, size: 17),
                label: const Text('提交任务'),
              ),
            if (job.isActive) ...[
              const SizedBox(width: 8),
              OutlinedButton.icon(
                key: const Key('cancel_selected_job'),
                onPressed: () async {
                  try {
                    await state.cancelJob(job.id);
                  } catch (_) {}
                },
                icon: const Icon(Icons.cancel_outlined, size: 17),
                label: const Text('请求取消'),
              ),
            ],
          ]),
          const SizedBox(height: 16),
          Card(
            child: Padding(
              padding: const EdgeInsets.all(20),
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text('当前阶段', style: TextStyle(fontSize: 11.5, color: t.faint)),
                const SizedBox(height: 5),
                Text(job.stage, style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.primaryInk)),
                const SizedBox(height: 12),
                if (job.isActive) const LinearProgressIndicator(minHeight: 5),
                if (job.status == 'needs_review')
                  Text('提交结果未知或进程重启：不会自动重新 Submit，请核对后新建任务。',
                      style: TextStyle(fontSize: 12, color: t.danger)),
                JobErrorView(title: '任务 LastError（共享 NormalizeError）', error: job.lastError),
              ]),
            ),
          ),
          const SizedBox(height: 16),
          _detailsCard(context, job),
          const SizedBox(height: 16),
          _cancelCard(context, job),
          const SizedBox(height: 16),
          _materialsCard(context, job),
          const SizedBox(height: 16),
          _artifactsCard(context, job),
          const SizedBox(height: 16),
          _logsCard(context, state, job),
        ],
      ),
    );
  }

  Widget _detailsCard(BuildContext context, V3Job job) {
    final fake = job.config.fake;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('不可变 V3 快照', style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 10),
          KeyValueRow('Prompt', job.prompt, selectable: true),
          KeyValueRow('Submission', '${job.submissionState} · attempts=${job.submitAttempts}'),
          KeyValueRow('Polling', '${job.pollAttempts}/${job.config.render.maxPolls} · interval=${job.config.render.pollIntervalMS}ms'),
          KeyValueRow('fake ProviderRef', job.providerRef.isEmpty ? '尚未接受' : job.providerRef, selectable: true),
          KeyValueRow('场景', '${fake.submitMode} / ${fake.artifactKind} / pending=${fake.pendingPolls}'),
          KeyValueRow('错误注入', 'submit=${fake.submitError} · status=${fake.statusError} · final=${fake.finalError}'),
          KeyValueRow('输出', '${job.config.generation.width}×${job.config.generation.height} @ ${job.config.generation.fps}fps'),
        ]),
      ),
    );
  }

  Widget _cancelCard(BuildContext context, V3Job job) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('取消结果（与任务终态分开）', style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 10),
          KeyValueRow('本地已请求', job.cancelRequested ? '是' : '否'),
          KeyValueRow('fake 行为快照', job.config.fake.cancelMode),
          KeyValueRow('实际上游结果', cancelOutcomeLabel(job.cancelOutcome)),
          if (job.cancelOutcome == 'unsupported' || job.cancelOutcome == 'error' || job.cancelOutcome == 'not_cancelled')
            Text('未伪造取消成功；任务会继续有界轮询并可能成功交付。',
                style: TextStyle(fontSize: 12, color: context.tokens.warn)),
          JobErrorView(title: '独立 CancelError', error: job.cancelError),
        ]),
      ),
    );
  }

  Widget _materialsCard(BuildContext context, V3Job job) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('本地材料 (${job.materials.length})', style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 6),
          Text('路径只交给本地 argv renderer；duration_ms 是提交提示，SlicePlan 校验使用真实 ffprobe 时长。',
              style: TextStyle(fontSize: 11.5, color: context.tokens.dim)),
          const SizedBox(height: 8),
          if (job.materials.isEmpty)
            Text('video 场景无需材料', style: TextStyle(fontSize: 12, color: context.tokens.faint))
          else
            for (final material in job.materials) ...[
              KeyValueRow('${material.id} · ${material.name}', material.path, selectable: true),
              KeyValueRow('声明大小/时长提示', '${material.size} bytes · ${material.durationMS}ms'),
            ],
        ]),
      ),
    );
  }

  Widget _artifactsCard(BuildContext context, V3Job job) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('Artifact 与本地交付 (${job.artifacts.length})',
              style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 6),
          Text('video 校验后直接交付；slice_plan 严格解析、白名单/材料/真实时长验证后由共享 renderer 生成 mp4。',
              style: TextStyle(fontSize: 11.5, color: context.tokens.dim)),
          const SizedBox(height: 10),
          if (job.artifacts.isEmpty)
            Text('任务成功交付前不会显示未校验 Artifact。',
                style: TextStyle(fontSize: 12, color: context.tokens.faint))
          else
            for (final artifact in job.artifacts)
              Container(
                key: Key('artifact_${artifact.id}'),
                margin: const EdgeInsets.only(top: 10),
                padding: const EdgeInsets.all(14),
                decoration: BoxDecoration(
                  color: context.tokens.successSoft,
                  border: Border.all(color: context.tokens.success),
                  borderRadius: BorderRadius.circular(9),
                ),
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text('${artifact.kind} · schema v${artifact.schemaVersion}',
                      style: TextStyle(fontSize: 13, fontWeight: FontWeight.w700, color: context.tokens.success)),
                  const SizedBox(height: 8),
                  KeyValueRow('源 Artifact', '${artifact.size} bytes\n${artifact.sha256}', selectable: true),
                  KeyValueRow('受控源路径', artifact.sourcePath, selectable: true),
                  KeyValueRow('本地交付路径', artifact.deliveryPath, selectable: true),
                  KeyValueRow('交付大小', '${artifact.deliverySize} bytes'),
                  KeyValueRow('交付 SHA-256', artifact.deliverySHA256, selectable: true),
                ]),
              ),
        ]),
      ),
    );
  }

  Widget _logsCard(BuildContext context, AppState state, V3Job job) {
    final logs = state.logs.where((event) => event.jobId.isEmpty || event.jobId == job.id).toList();
    return Container(
      decoration: BoxDecoration(color: context.tokens.consoleBg, borderRadius: BorderRadius.circular(12)),
      padding: const EdgeInsets.all(16),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          const Icon(Icons.terminal, size: 17, color: Color(0xFF9AA6BC)),
          const SizedBox(width: 8),
          const Text('V3 本地事件日志', style: TextStyle(fontSize: 12.5, fontWeight: FontWeight.w700, color: Color(0xFFC6D0E2))),
          const Spacer(),
          IconButton(
            tooltip: '复制日志',
            onPressed: logs.isEmpty ? null : () async {
              await Clipboard.setData(ClipboardData(
                text: logs.map((event) => '[${event.time.toLocal()}] ${event.message}').join('\n'),
              ));
              if (context.mounted) {
                ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('已复制 V3 事件日志')));
              }
            },
            icon: const Icon(Icons.copy_all, size: 16, color: Color(0xFF9AA6BC)),
          ),
        ]),
        const SizedBox(height: 8),
        if (logs.isEmpty)
          const Text('Submit、Status、取消与交付事件会显示在这里。',
              style: TextStyle(fontSize: 11.5, color: Color(0xFF9AA6BC)))
        else
          for (final event in logs.take(40))
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 3),
              child: SelectableText('[${event.time.toLocal()}] ${event.message}',
                  style: TextStyle(
                    fontFamily: AppConst.fontMono,
                    fontSize: 11,
                    color: event.level == 'error' ? const Color(0xFFF87171) : const Color(0xFFC6D0E2),
                  )),
            ),
      ]),
    );
  }
}
