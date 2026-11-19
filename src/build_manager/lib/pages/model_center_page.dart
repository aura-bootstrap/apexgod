import 'dart:async';

import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/catalog.dart';
import '../operations/model_center.dart';
import '../theme.dart';
import '../widgets/common.dart';

class ModelCenterPage extends StatefulWidget {
  final AppState app;

  const ModelCenterPage({super.key, required this.app});

  @override
  State<ModelCenterPage> createState() => _ModelCenterPageState();
}

class _ModelCenterPageState extends State<ModelCenterPage> {
  String _channel = 'user';
  final Map<String, List<ModelCenterPart>> _parts = {};
  final Map<String, String?> _selected = {};
  bool _loadingParts = false;
  bool _wasBuilding = false;
  Timer? _poll;

  AppState get app => widget.app;

  @override
  void initState() {
    super.initState();
    app.addListener(_onApp);
    _loadParts();
    _syncPoll();
  }

  @override
  void dispose() {
    app.removeListener(_onApp);
    _poll?.cancel();
    super.dispose();
  }

  void _onApp() {
    if (!mounted) return;
    final building = app.tasks.activeTasks.any((t) =>
        t.operationId.startsWith('modelCenter.') &&
        t.operationId.endsWith('.build'));
    if (_wasBuilding && !building) _loadParts();
    _wasBuilding = building;
    _syncPoll();
    setState(() {});
  }

  void _syncPoll() {
    final active = app.sessions.activeSessions
        .where((s) => s.kind == SessionKind.modelCenter)
        .toList();
    if (active.isEmpty) {
      _poll?.cancel();
      _poll = null;
      return;
    }
    _poll ??= Timer.periodic(const Duration(seconds: 5), (_) {
      for (final session in app.sessions.activeSessions
          .where((s) => s.kind == SessionKind.modelCenter)) {
        unawaited(pollModelCenterHealth(app, session.id));
      }
    });
  }

  Future<void> _loadParts() async {
    final channel = _channel;
    if (_loadingParts) return;
    _loadingParts = true;
    try {
      final parts = await listModelCenterParts(app.dataRoot, channel);
      if (!mounted || channel != _channel) return;
      setState(() {
        _parts[channel] = parts;
        final current = _selected[channel];
        if (current == null ||
            !parts.any((p) => p.partRoot == current)) {
          _selected[channel] = parts.isEmpty ? null : parts.first.partRoot;
        }
      });
    } finally {
      _loadingParts = false;
    }
  }

  ModelCenterPart? get _selectedPart {
    final root = _selected[_channel];
    if (root == null) return null;
    for (final part in _parts[_channel] ?? const <ModelCenterPart>[]) {
      if (part.partRoot == root) return part;
    }
    return null;
  }

  SessionRecord? get _session =>
      app.sessions.activeSessionFor(_channel, SessionKind.modelCenter);

  void _snack(String message) {
    if (!mounted) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  Future<void> _start() async {
    final part = _selectedPart;
    if (part == null) {
      _snack('请先构建并选择已校验的 model-center 产物');
      return;
    }
    try {
      await startModelCenterSession(app, _channel, partRoot: part.partRoot);
    } catch (e) {
      _snack('启动失败: $e');
    }
  }

  Future<void> _stop() async {
    final session = _session;
    if (session == null) return;
    final port = modelCenterPort(_channel);
    final ok = await showRiskConfirmation(
      context,
      title: '停止 model-center($_channel)',
      summary: '将停止本管理器启动的进程树(PID ${session.rootPid ?? '未知'}),'
          '并核验端口 $port 已释放。\n不会终止其他渠道或外部实例。',
      risk: RiskLevel.processKill,
      confirmLabel: '停止',
    );
    if (ok != true || !mounted) return;
    final warning = await stopModelCenterSession(app, session);
    if (warning != null) _snack(warning);
  }

  Future<void> _restart() async {
    final session = _session;
    if (session == null) return;
    final ok = await showRiskConfirmation(
      context,
      title: '重启 model-center($_channel)',
      summary: '将停止当前进程树(PID ${session.rootPid ?? '未知'})后重新启动,'
          '端口 ${modelCenterPort(_channel)} 未释放时拒绝重启。',
      risk: RiskLevel.processKill,
      confirmLabel: '重启',
    );
    if (ok != true || !mounted) return;
    try {
      await restartModelCenterSession(app, session);
    } catch (e) {
      _snack('重启失败: $e');
    }
  }

  String _statusText(SessionStatus status) => switch (status) {
        SessionStatus.starting => '启动中',
        SessionStatus.running => '运行中',
        SessionStatus.degraded => '降级',
        SessionStatus.stopping => '停止中',
        SessionStatus.stopped => '已停止',
        SessionStatus.failed => '失败',
        SessionStatus.notTakenOver => '未接管',
      };

  String _taskStatusText(TaskStatus status) => switch (status) {
        TaskStatus.queued => '排队中',
        TaskStatus.running => '运行中',
        TaskStatus.succeeded => '成功',
        TaskStatus.failed => '失败',
        TaskStatus.cancelled => '已取消',
      };

  TaskRecord? get _latestBuild {
    for (final record in app.tasks.history) {
      if (record.operationId == 'modelCenter.$_channel.build') return record;
    }
    return null;
  }

  Widget _kv(String key, String value) => Padding(
        padding: const EdgeInsets.symmetric(vertical: 3),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SizedBox(
              width: 96,
              child: Text(key,
                  style: TextStyle(
                      fontSize: 12, color: context.tokens.dim)),
            ),
            Expanded(
              child: SelectableText(value,
                  style: const TextStyle(fontSize: 12)),
            ),
          ],
        ),
      );

  @override
  Widget build(BuildContext context) {
    final tokens = context.tokens;
    final session = _session;
    final part = _selectedPart;
    final parts = _parts[_channel] ?? const <ModelCenterPart>[];
    final buildSpec = operationById('modelCenter.$_channel.build')!;
    final latestBuild = _latestBuild;

    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        SegmentedButton<String>(
          segments: const [
            ButtonSegment(value: 'user', label: Text('用户渠道')),
            ButtonSegment(value: 'dev', label: Text('开发渠道')),
          ],
          selected: {_channel},
          onSelectionChanged: (selection) {
            setState(() => _channel = selection.first);
            _loadParts();
          },
        ),
        const SizedBox(height: 12),
        SectionCard(
          title: '构建 model-center($_channel)',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              OperationButton(
                app: app,
                spec: buildSpec,
                params: {'channel': _channel},
                label: '构建 model-center',
              ),
              if (latestBuild != null) ...[
                const SizedBox(height: 8),
                Text(
                  '最近构建: ${_taskStatusText(latestBuild.status)}'
                  '${latestBuild.error.isEmpty ? '' : ' · ${latestBuild.error}'}',
                  style: TextStyle(
                    fontSize: 12,
                    color: latestBuild.status == TaskStatus.failed
                        ? tokens.danger
                        : tokens.dim,
                  ),
                ),
              ],
            ],
          ),
        ),
        const SizedBox(height: 12),
        SectionCard(
          title: '已校验产物',
          trailing: IconButton(
            tooltip: '刷新产物列表',
            onPressed: _loadParts,
            icon: const Icon(Icons.refresh, size: 18),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              if (parts.isEmpty)
                Text('暂无通过核验的构建产物,请先完成构建。',
                    style: TextStyle(fontSize: 12, color: tokens.dim))
              else
                DropdownButtonFormField<String>(
                  initialValue: _selected[_channel],
                  isExpanded: true,
                  decoration: const InputDecoration(labelText: '选择产物 part'),
                  items: [
                    for (final p in parts)
                      DropdownMenuItem(
                        value: p.partRoot,
                        child: Text(
                          '${p.manifest.builtAtUtc} · ${p.manifest.version} · ${p.partRoot}',
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(fontSize: 12),
                        ),
                      ),
                  ],
                  onChanged: (value) =>
                      setState(() => _selected[_channel] = value),
                ),
              if (part != null) ...[
                const SizedBox(height: 8),
                _kv('中心 exe', part.exePath),
                _kv('资产根', part.runtimeBinsRoot),
                _kv('源码 commit', part.manifest.sourceCommit),
                _kv('清单', part.manifestPath),
              ],
            ],
          ),
        ),
        const SizedBox(height: 12),
        SectionCard(
          title: '运行状态',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  FilledButton(
                    onPressed: session == null && part != null ? _start : null,
                    child: const Text('启动'),
                  ),
                  OutlinedButton(
                    onPressed: session != null ? _stop : null,
                    child: const Text('停止'),
                  ),
                  OutlinedButton(
                    onPressed: session != null ? _restart : null,
                    child: const Text('重启'),
                  ),
                ],
              ),
              const SizedBox(height: 10),
              _kv('端口', '${modelCenterPort(_channel)}'),
              _kv('状态目录', modelCenterStateDir(_channel)),
              _kv('状态', session == null ? '无会话' : _statusText(session.status)),
              if (session != null) ...[
                _kv('PID', '${session.rootPid ?? '未知'}'),
                _kv('地址', session.baseUrl),
                if (session.error.isNotEmpty) _kv('说明', session.error),
              ],
              if (session != null &&
                  session.status == SessionStatus.degraded) ...[
                const SizedBox(height: 8),
                Container(
                  width: double.infinity,
                  padding: const EdgeInsets.all(10),
                  decoration: BoxDecoration(
                    color: tokens.warnSoft,
                    borderRadius: BorderRadius.circular(8),
                  ),
                  child: Text(
                    '运行降级: ${session.error}',
                    style: TextStyle(fontSize: 12, color: tokens.warn),
                  ),
                ),
              ],
              if (session != null) ...[
                const SizedBox(height: 10),
                LogViewer(
                  stream: app.sessions.linesOf(session.id),
                  height: 260,
                ),
              ],
            ],
          ),
        ),
      ],
    );
  }
}