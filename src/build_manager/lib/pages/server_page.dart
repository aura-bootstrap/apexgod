import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/billing.dart';
import '../operations/catalog.dart';
import '../services/log_redactor.dart';
import '../services/resource_locks.dart';
import '../services/session_controller.dart';
import '../theme.dart';
import '../widgets/common.dart';

class ServerPage extends StatefulWidget {
  final AppState app;
  const ServerPage({super.key, required this.app});

  @override
  State<ServerPage> createState() => _ServerPageState();
}

class _ServerPageState extends State<ServerPage> {
  late final TextEditingController _address;

  @override
  void initState() {
    super.initState();
    _address = TextEditingController(
        text: widget.app.settings.localBilling.address);
  }

  @override
  void dispose() {
    _address.dispose();
    super.dispose();
  }

  AppState get app => widget.app;

  Future<void> _saveAddress() async {
    final value = _address.text.trim();
    if (parseAddress(value) == null) {
      _snack('监听地址无效: $value');
      return;
    }
    final old = app.settings.localBilling;
    await app.updateSettings(app.settings.copyWith(
      localBilling: LocalBillingSettings(
        address: value,
        ddbEndpoint: old.ddbEndpoint,
        ddbTable: old.ddbTable,
        extras: old.extras,
      ),
    ));
    _snack('已保存监听地址');
  }

  void _snack(String message) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  SessionSpec _localSessionSpec() {
    final address = app.settings.localBilling.address;
    return SessionSpec(
      kind: SessionKind.localBilling,
      target: 'local',
      locks: ['server:local:$address'],
      workingDirectory: '${app.repoRoot}\\src\\billing_server',
      label: '本地计费服务 $address',
    );
  }

  Future<void> _startSession() async {
    try {
      await app.sessions.start(_localSessionSpec(), localBillingStarter(app));
    } on LockConflictException catch (e) {
      _snack('$e');
    }
  }

  Future<void> _stopSession(String id) async {
    await app.sessions.stop(id);
  }

  Future<void> _restartSession(String id) async {
    try {
      await app.sessions.restart(id);
    } on LockConflictException catch (e) {
      _snack('$e');
    }
  }

  Map<String, String> get _localParams => {
        'address': app.settings.localBilling.address,
        'env': 'test',
      };

  Map<String, String> get _prodParams => {
        'function': app.settings.aws.function,
        'env': 'prod',
        if (app.gitInfo != null) 'head': app.gitInfo!.head,
      };

  String _localInitSummary() {
    final lb = app.settings.localBilling;
    return [
      '环境: test',
      '目标地址: ${lb.address}',
      '数据目标: ${lb.ddbEndpoint} / 表 ${lb.ddbTable}',
      '变更: 建 redimo 单表(幂等) + 授权码索引回填 --apply',
    ].join('\n');
  }

  SessionRecord? _latestLocalSession() {
    for (final record in app.sessions.history) {
      if (record.kind == SessionKind.localBilling) return record;
    }
    return null;
  }

  TaskRecord? _latestProdTask() {
    for (final task in app.tasks.activeTasks) {
      if (task.operationId.startsWith('server.prod.')) return task;
    }
    for (final task in app.tasks.history) {
      if (task.operationId.startsWith('server.prod.')) return task;
    }
    return null;
  }

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: app,
      builder: (context, _) {
        final t = context.tokens;
        return ListView(
          padding: const EdgeInsets.all(16),
          children: [
            _localSection(t),
            const SizedBox(height: 16),
            _prodSection(t),
          ],
        );
      },
    );
  }

  Widget _localSection(AppTokens t) {
    final lb = app.settings.localBilling;
    final active =
        app.sessions.activeSessionFor('local', SessionKind.localBilling);
    final session = active ?? _latestLocalSession();
    final busy = active != null && active.status == SessionStatus.stopping;
    return SectionCard(
      title: '本地测试沙盒',
      trailing: _EnvBadge(label: '本地', ink: t.success, soft: t.successSoft),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            'test 运行环境 · 数据目标: ${lb.ddbEndpoint} / 表 ${lb.ddbTable}',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          const SizedBox(height: 10),
          Row(
            children: [
              SizedBox(
                width: 260,
                child: TextField(
                  controller: _address,
                  decoration: const InputDecoration(
                    labelText: '监听地址 (host:port)',
                  ),
                ),
              ),
              const SizedBox(width: 8),
              OutlinedButton(
                onPressed: _saveAddress,
                child: const Text('保存地址'),
              ),
            ],
          ),
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              OperationButton(
                app: app,
                spec: operationById('server.local.selfTest')!,
                params: _localParams,
                label: '编译自检',
              ),
              OperationButton(
                app: app,
                spec: operationById('server.local.init')!,
                params: _localParams,
                label: '初始化数据',
                summaryBuilder: _localInitSummary,
              ),
              OperationButton(
                app: app,
                spec: operationById('server.local.health')!,
                params: _localParams,
                label: '健康检查',
              ),
            ],
          ),
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              FilledButton(
                onPressed: active == null ? _startSession : null,
                child: const Text('启动'),
              ),
              OutlinedButton(
                onPressed:
                    active != null && !busy ? () => _stopSession(active.id) : null,
                child: const Text('停止'),
              ),
              OutlinedButton(
                onPressed: active != null && !busy
                    ? () => _restartSession(active.id)
                    : null,
                child: const Text('重启'),
              ),
            ],
          ),
          if (session != null) ...[
            const SizedBox(height: 12),
            _sessionStatus(t, session),
          ],
        ],
      ),
    );
  }

  Widget _sessionStatus(AppTokens t, SessionRecord session) {
    final live = app.sessions.linesOf(session.id);
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Text(
                '会话状态: ${_sessionStatusLabel(session.status)}',
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w700,
                  color: session.status == SessionStatus.failed
                      ? t.danger
                      : session.status == SessionStatus.running
                          ? t.success
                          : t.ink,
                ),
              ),
              const SizedBox(width: 12),
              if (session.rootPid != null)
                Text('PID: ${session.rootPid}',
                    style: TextStyle(fontSize: 12, color: t.dim)),
              const SizedBox(width: 12),
              if (session.baseUrl.isNotEmpty)
                Expanded(
                  child: Text(
                    session.baseUrl,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: t.dim),
                  ),
                ),
            ],
          ),
          if (session.error.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(session.error,
                style: TextStyle(fontSize: 12, color: t.danger)),
          ],
          const SizedBox(height: 8),
          if (live != null)
            LogViewer(stream: live, height: 240)
          else
            _LogTailViewer(path: session.logPath),
        ],
      ),
    );
  }

  Widget _prodSection(AppTokens t) {
    final aws = app.settings.aws;
    final deployFirst = operationById('server.prod.deployFirst')!;
    final task = _latestProdTask();
    return SectionCard(
      title: '生产云端',
      trailing: _EnvBadge(label: '生产', ink: t.danger, soft: t.warnSoft),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            'prod 运行环境 · Region ${aws.region} · Profile ${aws.profile}',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          const SizedBox(height: 4),
          Text(
            'Stack ${aws.stack} · Function ${aws.function}',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              OperationButton(
                app: app,
                spec: operationById('server.prod.buildOnly')!,
                params: _prodParams,
                label: 'BuildOnly',
                summaryBuilder: () => prodDeploySummary(
                    app, operationById('server.prod.buildOnly')!),
              ),
              OperationButton(
                app: app,
                spec: operationById('server.prod.previewFirst')!,
                params: _prodParams,
                label: '预览变更集',
                summaryBuilder: () => prodDeploySummary(
                    app, operationById('server.prod.previewFirst')!),
              ),
              OperationButton(
                app: app,
                spec: operationById('server.prod.update')!,
                params: _prodParams,
                label: '日常更新',
                summaryBuilder: () => prodDeploySummary(
                    app, operationById('server.prod.update')!),
              ),
            ],
          ),
          const SizedBox(height: 8),
          // 高风险首次部署默认折叠(需求 5.8),展开后才出现执行按钮。
          ExpansionTile(
            title: const Text('首次部署(高风险)',
                style: TextStyle(fontSize: 13, fontWeight: FontWeight.w600)),
            subtitle: Text('默认折叠;展开并确认影响范围后才会执行',
                style: TextStyle(fontSize: 12, color: t.faint)),
            initiallyExpanded: !deployFirst.collapseByDefault,
            tilePadding: EdgeInsets.zero,
            childrenPadding: const EdgeInsets.only(bottom: 8),
            children: [
              Align(
                alignment: Alignment.centerLeft,
                child: OperationButton(
                  app: app,
                  spec: deployFirst,
                  params: _prodParams,
                  label: '执行首次部署',
                  summaryBuilder: () => prodDeploySummary(app, deployFirst),
                ),
              ),
            ],
          ),
          if (task != null) ...[
            const SizedBox(height: 12),
            _prodTaskCard(t, task),
          ],
        ],
      ),
    );
  }

  Widget _prodTaskCard(AppTokens t, TaskRecord task) {
    final live = app.tasks.linesOf(task.id);
    final spec = operationById(task.operationId);
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  '最近线上任务: ${spec?.title ?? task.operationId}',
                  style: const TextStyle(
                      fontSize: 13, fontWeight: FontWeight.w700),
                ),
              ),
              RiskBadge(risk: task.risk),
              const SizedBox(width: 8),
              Text(
                _taskStatusLabel(task.status),
                style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w700,
                  color: task.status == TaskStatus.succeeded
                      ? t.success
                      : task.status == TaskStatus.failed
                          ? t.danger
                          : t.dim,
                ),
              ),
            ],
          ),
          const SizedBox(height: 6),
          Text(
            '云端影响: ${_remoteEffectLabel(task.remoteEffect)}'
            '${task.exitCode != null ? ' · 退出码 ${task.exitCode}' : ''}'
            '${task.finishedAt != null ? ' · 结束 ${task.finishedAt!.toLocal()}' : ''}',
            style: TextStyle(fontSize: 12, color: t.dim),
          ),
          if (task.error.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(task.error,
                style: TextStyle(fontSize: 12, color: t.danger)),
          ],
          const SizedBox(height: 8),
          if (live != null)
            LogViewer(stream: live, height: 240)
          else
            _LogTailViewer(path: task.logPath),
        ],
      ),
    );
  }
}

class _EnvBadge extends StatelessWidget {
  final String label;
  final Color ink;
  final Color soft;
  const _EnvBadge({
    required this.label,
    required this.ink,
    required this.soft,
  });

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 3),
      decoration: BoxDecoration(
        color: soft,
        borderRadius: BorderRadius.circular(99),
      ),
      child: Text(
        label,
        style: TextStyle(fontSize: 11, fontWeight: FontWeight.w700, color: ink),
      ),
    );
  }
}

/// 任务/会话结束后的日志文件尾部回看(实时流已关闭)。
class _LogTailViewer extends StatefulWidget {
  final String path;
  const _LogTailViewer({required this.path});

  @override
  State<_LogTailViewer> createState() => _LogTailViewerState();
}

class _LogTailViewerState extends State<_LogTailViewer> {
  late final Future<List<LogLine>> _tail;

  @override
  void initState() {
    super.initState();
    _tail = _readTail(widget.path);
  }

  static final _linePattern = RegExp(r'^\[#(-?\d+)\]\[(out|err|sys)\] ?(.*)$');

  Future<List<LogLine>> _readTail(String path) async {
    if (path.isEmpty) return const [];
    try {
      final text = await File(path).readAsString(encoding: utf8);
      final lines = const LineSplitter()
          .convert(text)
          .where((l) => l.isNotEmpty)
          .toList();
      final tail = lines.length > 200
          ? lines.sublist(lines.length - 200)
          : lines;
      return [for (var i = 0; i < tail.length; i++) _parseLine(i, tail[i])];
    } catch (_) {
      return const [];
    }
  }

  LogLine _parseLine(int index, String raw) {
    final match = _linePattern.firstMatch(raw);
    if (match != null) {
      return LogLine(int.parse(match[1]!), match[2]!, match[3]!);
    }
    return LogLine(index, 'out', raw);
  }

  @override
  Widget build(BuildContext context) {
    return FutureBuilder<List<LogLine>>(
      future: _tail,
      builder: (context, snapshot) => LogViewer(
        initialLines: snapshot.data ?? const [],
        height: 240,
      ),
    );
  }
}

String _taskStatusLabel(TaskStatus status) => switch (status) {
      TaskStatus.queued => '排队中',
      TaskStatus.running => '运行中',
      TaskStatus.succeeded => '成功',
      TaskStatus.failed => '失败',
      TaskStatus.cancelled => '已取消',
    };

String _sessionStatusLabel(SessionStatus status) => switch (status) {
      SessionStatus.starting => '启动中',
      SessionStatus.running => '运行中',
      SessionStatus.degraded => '降级',
      SessionStatus.stopping => '停止中',
      SessionStatus.stopped => '已停止',
      SessionStatus.failed => '失败',
      SessionStatus.notTakenOver => '未接管',
    };

String _remoteEffectLabel(RemoteEffect effect) => switch (effect) {
      RemoteEffect.none => '未触云',
      RemoteEffect.unchanged => '云端未变更',
      RemoteEffect.changedOrUnknown => '云端已变更/状态未知',
    };