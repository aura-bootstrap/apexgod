import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../theme.dart';

/// 开始对话框:当前项目已有历史批次时,让用户选「新建批次」或「续跑」。
/// 返回 'new' / 'resume' / null(取消)。
Future<String?> showBatchStartDialog(
    BuildContext context, AppState state, BatchInfo latest) {
  return showDialog<String>(
    context: context,
    builder: (_) => _BatchStartDialog(latest: latest),
  );
}

class _BatchStartDialog extends StatelessWidget {
  final BatchInfo latest;
  const _BatchStartDialog({required this.latest});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text('开始生成', style: TextStyle(fontSize: 16, color: t.ink)),
      content: SizedBox(
        width: 460,
        child: Column(mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('当前项目已有批次 #${latest.id}「${latest.projectName}」',
              style: TextStyle(fontSize: 13, color: t.ink)),
          const SizedBox(height: 6),
          Text(
            '进度 ${latest.done}/${latest.target}'
            '${latest.failed > 0 ? ' · 失败 ${latest.failed}' : ''}'
            ' · ${latest.statusLabel} · 创建于 ${latest.createdLabel}',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          const SizedBox(height: 18),
          _option(context, t,
              icon: Icons.fiber_new,
              title: '新建批次',
              desc: '版本号从 1 重新开始,历史批次保留可查',
              onTap: () => Navigator.of(context).pop('new')),
          const SizedBox(height: 10),
          _option(context, t,
              icon: Icons.play_circle_outline,
              title: '续跑批次 #${latest.id}',
              desc: '接着未完成版本继续,不重做已完成',
              onTap: () => Navigator.of(context).pop('resume')),
        ]),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('取消'),
        ),
      ],
    );
  }

  Widget _option(BuildContext context, AppTokens t,
      {required IconData icon,
      required String title,
      required String desc,
      required VoidCallback onTap}) {
    return InkWell(
      borderRadius: BorderRadius.circular(10),
      onTap: onTap,
      child: Container(
        padding: const EdgeInsets.all(14),
        decoration: BoxDecoration(
          border: Border.all(color: t.border),
          borderRadius: BorderRadius.circular(10),
        ),
        child: Row(children: [
          Icon(icon, size: 20, color: t.primaryInk),
          const SizedBox(width: 12),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start,
                children: [
              Text(title,
                  style: TextStyle(
                      fontSize: 13.5,
                      fontWeight: FontWeight.w700,
                      color: t.ink)),
              const SizedBox(height: 3),
              Text(desc, style: TextStyle(fontSize: 11.5, color: t.faint)),
            ]),
          ),
          Icon(Icons.chevron_right, size: 18, color: t.faint),
        ]),
      ),
    );
  }
}
