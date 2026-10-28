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
        key: const Key('run-page-scroll'),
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
                label: const Text('运行任务'),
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
                Text('当前阶段 · ${jobPhaseLabel(job.phase)}',
                    style: TextStyle(fontSize: 11.5, color: t.faint)),
                const SizedBox(height: 5),
                Text(job.stage, style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.primaryInk)),
                const SizedBox(height: 12),
                if (job.isActive && job.status != 'queued') const LinearProgressIndicator(minHeight: 5),
                if (job.status == 'needs_review')
                  Text('提交结果未知或进程重启：不会自动重新 Submit，请核对后新建任务。',
                      style: TextStyle(fontSize: 12, color: t.danger)),
                if (job.offlineFake)
                  Padding(
                    padding: const EdgeInsets.only(top: 8),
                    child: Text('offline_fake=true · 仅演示本地状态机，不计真实 Provider 链验收',
                        style: TextStyle(fontSize: 12, color: t.warn)),
                  ),
                JobErrorView(title: '任务 LastError（共享 NormalizeError）', error: job.lastError),
              ]),
            ),
          ),
          const SizedBox(height: 16),
          _phasesCard(context, job),
          const SizedBox(height: 16),
          _detailsCard(context, job),
          const SizedBox(height: 16),
          _refinementCard(context, job),
          const SizedBox(height: 16),
          _cancelCard(context, job),
          const SizedBox(height: 16),
          _artifactsCard(context, job),
          const SizedBox(height: 16),
          _logsCard(context, state, job),
        ],
      ),
    );
  }

  Widget _phasesCard(BuildContext context, V3Job job) {
    const phases = [
      'image_upload',
      'portrait_validation',
      'text_refinement',
      'video_generation',
      'local_download',
    ];
    final current = phases.indexOf(job.phase);
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('离线五阶段', style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 12),
          Wrap(spacing: 8, runSpacing: 8, children: [
            for (var index = 0; index < phases.length; index++)
              Container(
                padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
                decoration: BoxDecoration(
                  color: index == current ? context.tokens.primarySoft : context.tokens.bg,
                  border: Border.all(color: index == current ? context.tokens.primary : context.tokens.border),
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Row(mainAxisSize: MainAxisSize.min, children: [
                  Icon(
                    job.status == 'succeeded' || index < current
                        ? Icons.check_circle_outline
                        : index == current ? Icons.play_circle_outline : Icons.circle_outlined,
                    size: 15,
                    color: index <= current || job.status == 'succeeded'
                        ? context.tokens.primaryInk : context.tokens.faint,
                  ),
                  const SizedBox(width: 6),
                  Text(jobPhaseLabel(phases[index]),
                      style: TextStyle(fontSize: 11.5, color: context.tokens.ink)),
                ]),
              ),
          ]),
        ]),
      ),
    );
  }

  Widget _detailsCard(BuildContext context, V3Job job) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('不可变截图与模板快照',
              style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 10),
          KeyValueRow('本地截图', job.imagePath, selectable: true),
          KeyValueRow('ImageRef', '${job.input.image.imageId}\n${job.input.image.sha256}', selectable: true),
          KeyValueRow('模板', '${job.template.name} · ${job.template.id} · v${job.template.version}'),
          KeyValueRow('画面需求', job.template.visualRequirement, selectable: true),
          KeyValueRow('原始运镜', job.template.cameraRequirement, selectable: true),
          KeyValueRow('原始台词', job.template.dialogueText, selectable: true),
          KeyValueRow('输出', '${job.input.resolution} · ${job.input.ratio} · ${job.input.durationSeconds} 秒 · video'),
          KeyValueRow('Submission', '${job.submissionState} · attempts=${job.submitAttempts}'),
          KeyValueRow('Polling', '${job.pollAttempts}/${job.config.render.maxPolls} · interval=${job.config.render.pollIntervalMS}ms'),
          KeyValueRow('fake ProviderRef', job.providerRef.isEmpty ? '尚未接受' : job.providerRef, selectable: true),
          KeyValueRow('场景', '${job.config.fake.submitMode} / pending=${job.config.fake.pendingPolls}'),
          KeyValueRow('图片/微调注入', 'image=${job.config.fake.imageError} · refine=${job.config.fake.refineError}'),
          KeyValueRow('视频错误注入', 'submit=${job.config.fake.submitError} · status=${job.config.fake.statusError} · final=${job.config.fake.finalError}'),
        ]),
      ),
    );
  }

  Widget _refinementCard(BuildContext context, V3Job job) {
    final refinement = job.refinement;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('fake 文本微调与最终三段指令',
              style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 6),
          Text('只改写画面需求与人物台词；运镜需求从原始模板保留。此处为离线 fake，不调用 DeepSeek。',
              style: TextStyle(fontSize: 11.5, color: context.tokens.dim)),
          const SizedBox(height: 10),
          if (refinement == null)
            Text('尚未产生微调结果；校验或微调失败时不会创建 fake 视频任务。',
                style: TextStyle(fontSize: 12, color: context.tokens.faint))
          else ...[
            KeyValueRow('模型标识', refinement.model),
            KeyValueRow('微调画面', refinement.refinedVisual, selectable: true),
            KeyValueRow('微调台词', refinement.refinedDialogue, selectable: true),
            KeyValueRow('保留运镜', refinement.finalPrompt.cameraRequirement, selectable: true),
            const SizedBox(height: 8),
            Container(
              width: double.infinity,
              padding: const EdgeInsets.all(12),
              decoration: BoxDecoration(
                color: context.tokens.bg,
                border: Border.all(color: context.tokens.border),
                borderRadius: BorderRadius.circular(8),
              ),
              child: SelectableText(refinement.finalPrompt.text,
                  style: TextStyle(fontSize: 12, height: 1.5, color: context.tokens.ink)),
            ),
          ],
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

  Widget _artifactsCard(BuildContext context, V3Job job) {
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('video Artifact 与本地交付 (${job.artifacts.length})',
              style: TextStyle(fontSize: 14, fontWeight: FontWeight.w700, color: context.tokens.ink)),
          const SizedBox(height: 6),
          Text('仅接受 video/schema v1；限量读取、大小与 SHA-256 校验后原子写入本地，不进入 SlicePlan 或 V2 渲染。',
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
          const Text('图片校验、文本微调、Submit、Status、取消与交付事件会显示在这里。',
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
