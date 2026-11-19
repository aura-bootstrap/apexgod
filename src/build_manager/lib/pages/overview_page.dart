import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/catalog.dart';
import '../theme.dart';
import '../widgets/common.dart';
import '../widgets/settings_dialog.dart';

class OverviewPage extends StatefulWidget {
  final AppState app;
  const OverviewPage({super.key, required this.app});

  @override
  State<OverviewPage> createState() => _OverviewPageState();
}

class _OverviewPageState extends State<OverviewPage> {
  Stream<CheckResult>? _checkStream;

  AppState get app => widget.app;

  void _runPreflight() {
    setState(() {
      _checkStream = app.preflight.checkAll(app.settings);
    });
  }

  Widget _infoRow(String label, String value, {Color? valueColor}) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.only(bottom: 6),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: 110,
            child: Text(
              label,
              style: TextStyle(fontSize: 12.5, color: t.dim),
            ),
          ),
          Expanded(
            child: Text(
              value,
              style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w600,
                color: valueColor ?? t.ink,
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _repoCard() {
    final t = context.tokens;
    final git = app.gitInfo;
    final version = app.versionInfo;
    final head = git?.head ?? '';
    return SectionCard(
      title: '仓库信息',
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          OutlinedButton.icon(
            onPressed: () => app.refreshRepoInfo(),
            icon: const Icon(Icons.refresh, size: 16),
            label: const Text('刷新仓库信息'),
          ),
          const SizedBox(width: 8),
          FilledButton.icon(
            onPressed: () => showSettingsDialog(context, app),
            icon: const Icon(Icons.settings_outlined, size: 16),
            label: const Text('设置'),
          ),
        ],
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          _infoRow('仓库根目录', app.settings.repoRoot.isEmpty ? '未设置' : app.settings.repoRoot),
          _infoRow('分支', git?.branch ?? '—'),
          _infoRow('HEAD', head.isEmpty ? '—' : head.substring(0, head.length < 8 ? head.length : 8)),
          _infoRow('版本 + build', version?.full ?? '—'),
          _infoRow('最新正式 tag', app.latestTag ?? '—'),
          _infoRow(
            '工作区状态',
            git == null
                ? '—'
                : (git.dirty ? '${git.statusLines.length} 个文件有变更' : '干净'),
            valueColor: git != null && git.dirty ? t.warn : null,
          ),
          if (app.repoInfoError != null)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(
                app.repoInfoError!,
                style: TextStyle(fontSize: 12, color: t.danger),
              ),
            ),
        ],
      ),
    );
  }

  Widget _sessionsCard() {
    final t = context.tokens;
    final sessions = app.sessions.activeSessions;
    return SectionCard(
      title: '运行中的会话',
      child: sessions.isEmpty
          ? Text('当前没有运行中的会话', style: TextStyle(fontSize: 12.5, color: t.faint))
          : Column(
              children: [
                for (final session in sessions)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 6),
                    child: Row(
                      children: [
                        Icon(Icons.play_circle_outline, size: 16, color: t.success),
                        const SizedBox(width: 8),
                        Expanded(
                          child: Text(
                            '${sessionKindLabel(session.kind)} · ${session.target}',
                            style: TextStyle(fontSize: 12.5, color: t.ink),
                          ),
                        ),
                        Text(
                          sessionStatusLabel(session.status),
                          style: TextStyle(fontSize: 12, color: t.dim),
                        ),
                        const SizedBox(width: 10),
                        Text(
                          'PID ${session.rootPid ?? '—'}',
                          style: TextStyle(
                            fontSize: 11.5,
                            fontFamily: AppConst.fontMono,
                            color: t.faint,
                          ),
                        ),
                      ],
                    ),
                  ),
              ],
            ),
    );
  }

  Widget _failedTasksCard() {
    final t = context.tokens;
    final failed = app.tasks.history
        .where((r) => r.status == TaskStatus.failed)
        .take(5)
        .toList();
    return SectionCard(
      title: '最近失败任务',
      child: failed.isEmpty
          ? Text('最近没有失败任务', style: TextStyle(fontSize: 12.5, color: t.faint))
          : Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                for (final record in failed)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 8),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Icon(Icons.error_outline, size: 16, color: t.danger),
                        const SizedBox(width: 8),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                '${operationById(record.operationId)?.title ?? record.operationId} · ${record.target}',
                                style: TextStyle(
                                  fontSize: 12.5,
                                  fontWeight: FontWeight.w600,
                                  color: t.ink,
                                ),
                              ),
                              if (record.error.isNotEmpty)
                                Text(
                                  record.error,
                                  maxLines: 2,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(fontSize: 11.5, color: t.dim),
                                ),
                            ],
                          ),
                        ),
                        Text(
                          formatTimestamp(record.finishedAt),
                          style: TextStyle(fontSize: 11.5, color: t.faint),
                        ),
                      ],
                    ),
                  ),
              ],
            ),
    );
  }

  Widget _statusIcon(CheckResult result) {
    final t = context.tokens;
    final child = switch (result.status) {
      CheckStatus.pending => Icon(
          Icons.radio_button_unchecked,
          size: 18,
          color: t.faint,
          key: ValueKey('pending-${result.id}'),
        ),
      CheckStatus.running => SizedBox(
          width: 16,
          height: 16,
          child: CircularProgressIndicator(
            strokeWidth: 2,
            color: t.primary,
            key: ValueKey('running-${result.id}'),
          ),
        ),
      CheckStatus.ok => Icon(
          Icons.check_circle,
          size: 18,
          color: t.success,
          key: ValueKey('ok-${result.id}'),
        ),
      CheckStatus.degraded => Icon(
          Icons.warning_amber,
          size: 18,
          color: t.warn,
          key: ValueKey('degraded-${result.id}'),
        ),
      CheckStatus.failed => Icon(
          Icons.cancel,
          size: 18,
          color: t.danger,
          key: ValueKey('failed-${result.id}'),
        ),
    };
    return AnimatedSwitcher(
      duration: const Duration(milliseconds: 220),
      child: child,
    );
  }

  String _statusText(CheckResult result) => switch (result.status) {
        CheckStatus.pending => '等待',
        CheckStatus.running => '检查中',
        CheckStatus.ok => '通过',
        CheckStatus.degraded => '降级',
        CheckStatus.failed => '失败',
      };

  Widget _preflightCard() {
    final t = context.tokens;
    return SectionCard(
      title: '环境预检',
      trailing: FilledButton.icon(
        onPressed: _runPreflight,
        icon: const Icon(Icons.fact_check_outlined, size: 16),
        label: const Text('运行预检'),
      ),
      child: StreamBuilder<CheckResult>(
        stream: _checkStream,
        builder: (context, snapshot) {
          final results = app.preflight.latest;
          if (results.isEmpty) {
            return Text(
              '点击"运行预检"并发检查本机构建环境;可选能力缺失仅降级,不影响其余操作。',
              style: TextStyle(fontSize: 12.5, color: t.faint),
            );
          }
          return Column(
            children: [
              for (final result in results)
                Padding(
                  padding: const EdgeInsets.only(bottom: 8),
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      _statusIcon(result),
                      const SizedBox(width: 10),
                      SizedBox(
                        width: 150,
                        child: Text(
                          result.label,
                          style: TextStyle(
                            fontSize: 12.5,
                            fontWeight: FontWeight.w600,
                            color: t.ink,
                          ),
                        ),
                      ),
                      SizedBox(
                        width: 52,
                        child: Text(
                          _statusText(result),
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: FontWeight.w700,
                            color: switch (result.status) {
                              CheckStatus.ok => t.success,
                              CheckStatus.degraded => t.warn,
                              CheckStatus.failed => t.danger,
                              _ => t.dim,
                            },
                          ),
                        ),
                      ),
                      Expanded(
                        child: Text(
                          [
                            if (result.detail.isNotEmpty) result.detail,
                            if (result.location.isNotEmpty) result.location,
                          ].join(' · '),
                          style: TextStyle(fontSize: 11.5, color: t.faint),
                        ),
                      ),
                    ],
                  ),
                ),
            ],
          );
        },
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: app,
      builder: (context, _) => ListView(
        padding: const EdgeInsets.all(16),
        children: [
          _repoCard(),
          const SizedBox(height: 12),
          _sessionsCard(),
          const SizedBox(height: 12),
          _failedTasksCard(),
          const SizedBox(height: 12),
          _preflightCard(),
        ],
      ),
    );
  }
}