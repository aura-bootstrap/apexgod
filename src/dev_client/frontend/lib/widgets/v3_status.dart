import 'package:flutter/material.dart';

import '../models.dart';
import '../theme.dart';

String jobStatusLabel(String status) => switch (status) {
  'queued' => 'queued · 待运行',
  'refining' => 'refining · 文本微调中',
  'submitting' => 'submitting · 提交中',
  'running' => 'running · 运行中',
  'cancel_requested' => 'cancel_requested · 取消请求中',
  'needs_review' => 'needs_review · 需人工核对',
  'succeeded' => 'succeeded · 已交付',
  'failed' => 'failed · 失败',
  'cancelled' => 'cancelled · 已取消',
  _ => status,
};

String jobPhaseLabel(String phase) => switch (phase) {
  'image_upload' => '图片读取',
  'portrait_validation' => '正脸校验',
  'text_refinement' => '文本微调',
  'video_generation' => '视频生成',
  'local_download' => '本地交付',
  _ => phase,
};

String cancelOutcomeLabel(String outcome) => switch (outcome) {
  '' => '尚未请求取消',
  'cancelled' => 'cancelled · fake 已确认取消',
  'unsupported' => 'unsupported · fake 不支持取消，任务继续',
  'error' => 'error · 取消请求失败，任务继续',
  'not_cancelled' => 'not_cancelled · fake 未确认取消，任务继续',
  'local_only' => 'local_only · 提交前本地取消，无 fake 远端任务',
  'provider_cancelled' => 'provider_cancelled · fake 报告已取消',
  'unknown' => 'unknown · 提交/取消结果未知，需人工核对',
  _ => outcome,
};

class JobStatusChip extends StatelessWidget {
  final String status;
  const JobStatusChip(this.status, {super.key});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (foreground, background) = switch (status) {
      'succeeded' => (t.success, t.successSoft),
      'failed' || 'needs_review' => (t.danger, t.dangerSoft),
      'cancelled' => (t.warn, t.dangerSoft),
      'queued' || 'refining' || 'submitting' || 'running' || 'cancel_requested' =>
        (t.primaryInk, t.primarySoft),
      _ => (t.dim, t.bg),
    };
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 4),
      decoration: BoxDecoration(color: background, borderRadius: BorderRadius.circular(30)),
      child: Text(jobStatusLabel(status),
          style: TextStyle(fontSize: 11, fontWeight: FontWeight.w700, color: foreground)),
    );
  }
}

class JobErrorView extends StatelessWidget {
  final String title;
  final V3Error? error;
  const JobErrorView({super.key, required this.title, required this.error});

  @override
  Widget build(BuildContext context) {
    final value = error;
    if (value == null) return const SizedBox.shrink();
    return Container(
      width: double.infinity,
      margin: const EdgeInsets.only(top: 10),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: context.tokens.dangerSoft,
        borderRadius: BorderRadius.circular(8),
      ),
      child: SelectableText('$title\n${value.code}: ${value.message}',
          style: TextStyle(fontSize: 12, color: context.tokens.danger)),
    );
  }
}

class KeyValueRow extends StatelessWidget {
  final String label;
  final String value;
  final bool selectable;
  const KeyValueRow(this.label, this.value, {super.key, this.selectable = false});

  @override
  Widget build(BuildContext context) {
    final style = TextStyle(fontSize: 12, color: context.tokens.ink);
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        SizedBox(
          width: 132,
          child: Text(label, style: TextStyle(fontSize: 11.5, color: context.tokens.dim)),
        ),
        Expanded(
          child: selectable
              ? SelectableText(value, style: style)
              : Text(value, style: style),
        ),
      ]),
    );
  }
}
