import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/catalog.dart';
import '../operations/client_ops.dart';
import '../operations/clients.dart';
import '../services/resource_locks.dart';
import '../services/session_controller.dart';
import '../theme.dart';
import '../widgets/common.dart';

class ClientsPage extends StatefulWidget {
  final AppState app;
  const ClientsPage({super.key, required this.app});

  @override
  State<ClientsPage> createState() => _ClientsPageState();
}

class _ClientsPageState extends State<ClientsPage> {
  AppState get app => widget.app;

  void _snack(String message) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  Future<void> _startDebug(ClientTarget target) async {
    try {
      await app.sessions.start(
        SessionSpec(
          kind: SessionKind.flutterDebug,
          target: target.channel.name,
          locks: [clientDebugLockKey(target.channel)],
          workingDirectory: target.packageRoot,
          label: '${target.displayName} Flutter 调试',
        ),
        flutterDebugStarter(app, target),
      );
    } on LockConflictException catch (e) {
      _snack('$e');
    }
  }

  String _killSummary(ClientTarget target, SessionRecord? session) {
    final buffer = StringBuffer()
      ..writeln('操作: 杀进程后重新启动')
      ..writeln('目标: ${target.displayName}(${target.channel.name})')
      ..writeln('工作区: ${target.packageRoot}')
      ..writeln('所有权核验: 进程命令行必须包含工作区路径,不匹配将拒绝终止');
    if (session == null) {
      buffer.write('当前没有运行中的调试会话,任务将提示先启动调试。');
    } else {
      buffer
        ..writeln('根 PID: ${session.rootPid ?? '未知'}')
        ..writeln(
            '可执行文件: ${session.executablePath.isEmpty ? '未知' : session.executablePath}')
        ..write('影响: 终止该调试进程树,确认退出后启动全新调试会话');
    }
    return buffer.toString();
  }

  TaskRecord? _latestTask(ClientChannel ch) {
    final prefix = 'client.${ch.name}.';
    for (final task in app.tasks.activeTasks) {
      if (task.operationId.startsWith(prefix)) return task;
    }
    for (final task in app.tasks.history) {
      if (task.operationId.startsWith(prefix)) return task;
    }
    return null;
  }

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: app,
      builder: (context, _) {
        final repo = app.settings.repoRoot;
        if (repo.isEmpty) {
          return const Center(
            child: Text('仓库根目录未设置,请先在设置中配置仓库路径',
                style: TextStyle(fontSize: 13)),
          );
        }
        final cards = [
          for (final ch in ClientChannel.values)
            _ChannelCard(app: app, channel: ch, onStartDebug: _startDebug,
                killSummary: _killSummary, latestTask: _latestTask(ch)),
        ];
        return LayoutBuilder(
          builder: (context, constraints) {
            final wide = constraints.maxWidth >= 1100;
            return SingleChildScrollView(
              padding: const EdgeInsets.all(16),
              child: wide
                  ? Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        for (var i = 0; i < cards.length; i++) ...[
                          if (i > 0) const SizedBox(width: 14),
                          Expanded(child: cards[i]),
                        ],
                      ],
                    )
                  : Column(
                      children: [
                        for (var i = 0; i < cards.length; i++) ...[
                          if (i > 0) const SizedBox(height: 14),
                          cards[i],
                        ],
                      ],
                    ),
            );
          },
        );
      },
    );
  }
}

class _ChannelCard extends StatelessWidget {
  final AppState app;
  final ClientChannel channel;
  final void Function(ClientTarget) onStartDebug;
  final String Function(ClientTarget, SessionRecord?) killSummary;
  final TaskRecord? latestTask;

  const _ChannelCard({
    required this.app,
    required this.channel,
    required this.onStartDebug,
    required this.killSummary,
    required this.latestTask,
  });

  OperationSpec _spec(String suffix) =>
      operationById('client.${channel.name}.$suffix')!;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final target = ClientTarget(channel, app.settings.repoRoot);
    final debug =
        app.sessions.activeSessionFor(channel.name, SessionKind.flutterDebug);
    final release =
        app.sessions.activeSessionFor(channel.name, SessionKind.releaseClient);
    final clientLockHeld = app.locks.holderOf(clientLockKey(channel)) != null;
    final debugLockHeld =
        app.locks.holderOf(clientDebugLockKey(channel)) != null;
    final canStartDebug =
        debug == null && !clientLockHeld && !debugLockHeld;
    final activeSessionId = debug?.id ?? release?.id;
    final task = latestTask;

    Widget sessionLine(String label, SessionRecord? record) {
      final text = record == null
          ? '$label: 未启动'
          : '$label: ${sessionStatusLabel(record.status)}'
              '${record.rootPid != null ? ' · PID ${record.rootPid}' : ''}';
      return Padding(
        padding: const EdgeInsets.only(bottom: 3),
        child: Text(
          text,
          style: TextStyle(
            fontSize: 12.5,
            color: record == null ? t.faint : t.ink,
            fontWeight: record == null ? FontWeight.w400 : FontWeight.w600,
          ),
        ),
      );
    }

    Widget hotButton(String suffix, String label) {
      if (debug != null) {
        return OperationButton(app: app, spec: _spec(suffix), label: label);
      }
      return OutlinedButton(onPressed: null, child: Text(label));
    }

    return SectionCard(
      title: target.displayName,
      trailing: Text(
        debug != null
            ? '调试中'
            : release != null
                ? 'Release 运行中'
                : '空闲',
        style: TextStyle(
          fontSize: 11.5,
          fontWeight: FontWeight.w700,
          color: debug != null || release != null ? t.success : t.faint,
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SelectableText(
            target.packageRoot,
            style: TextStyle(fontSize: 11.5, color: t.dim),
          ),
          const SizedBox(height: 8),
          sessionLine('调试会话', debug),
          sessionLine('Release 会话', release),
          if (task != null)
            Padding(
              padding: const EdgeInsets.only(bottom: 3),
              child: Text(
                '最近任务: ${operationById(task.operationId)?.title ?? task.operationId}'
                ' · ${taskStatusLabel(task.status)}'
                '${task.status == TaskStatus.failed && task.error.isNotEmpty ? ' · ${task.error}' : ''}',
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 12,
                  color: task.status == TaskStatus.failed ? t.danger : t.dim,
                ),
              ),
            ),
          const SizedBox(height: 8),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              OutlinedButton(
                onPressed: canStartDebug ? () => onStartDebug(target) : null,
                child: const Text('启动调试'),
              ),
              hotButton('hotReload', '热重载'),
              hotButton('hotRestart', '热重启'),
              OutlinedButton(
                onPressed:
                    debug != null ? () => app.sessions.stop(debug.id) : null,
                child: const Text('停止调试'),
              ),
              OperationButton(
                app: app,
                spec: _spec('killRestart'),
                label: '终止并重启',
                summaryBuilder: () => killSummary(target, debug),
              ),
              OperationButton(
                app: app,
                spec: _spec('releaseBuild'),
                label: 'Release 构建',
              ),
              OperationButton(
                app: app,
                spec: _spec('releaseBuildRun'),
                label: '构建并运行',
              ),
              OperationButton(
                app: app,
                spec: _spec('installer'),
                label: 'Inno 打包',
              ),
              if (release != null)
                OutlinedButton(
                  onPressed: () => app.sessions.stop(release.id),
                  child: const Text('停止 Release'),
                ),
            ],
          ),
          if (debug == null)
            Padding(
              padding: const EdgeInsets.only(top: 8),
              child: Text(
                '没有运行中的调试会话,请先启动调试',
                style: TextStyle(fontSize: 11.5, color: t.warn),
              ),
            ),
          const SizedBox(height: 10),
          LogViewer(
            stream: activeSessionId == null
                ? null
                : app.sessions.linesOf(activeSessionId),
            height: 180,
          ),
        ],
      ),
    );
  }
}