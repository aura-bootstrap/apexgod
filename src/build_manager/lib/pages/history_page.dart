import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/catalog.dart';
import '../services/log_redactor.dart';
import '../theme.dart';
import '../widgets/common.dart';

class HistoryPage extends StatefulWidget {
  final AppState app;
  const HistoryPage({super.key, required this.app});

  @override
  State<HistoryPage> createState() => _HistoryPageState();
}

class _HistoryPageState extends State<HistoryPage> {
  static final RegExp _logLinePattern =
      RegExp(r'^\[#(\d+)\]\[(out|err|sys)\]\s?(.*)$');

  TaskStatus? _statusFilter;
  String _textFilter = '';
  String? _selectedId;
  String? _logKey;
  Future<List<LogLine>>? _logFuture;

  AppState get app => widget.app;

  Future<List<LogLine>> _readLogFile(TaskRecord record) async {
    if (record.logPath.isEmpty) return const [];
    try {
      final file = File(record.logPath);
      if (!file.existsSync()) return const [];
      final lines = await file.readAsLines(encoding: utf8);
      final result = <LogLine>[];
      for (var i = 0; i < lines.length; i++) {
        final match = _logLinePattern.firstMatch(lines[i]);
        if (match != null) {
          result.add(LogLine(int.parse(match[1]!), match[2]!, match[3]!));
        } else {
          result.add(LogLine(i, 'out', lines[i]));
        }
      }
      return result;
    } catch (_) {
      return const [];
    }
  }

  bool _matches(TaskRecord record) {
    if (_statusFilter != null) {
      if (_statusFilter == TaskStatus.running) {
        if (!record.isActive) return false;
      } else if (record.status != _statusFilter) {
        return false;
      }
    }
    if (_textFilter.isNotEmpty) {
      final needle = _textFilter.toLowerCase();
      final title = operationById(record.operationId)?.title ?? '';
      final haystack =
          '${record.operationId} $title ${record.target}'.toLowerCase();
      if (!haystack.contains(needle)) return false;
    }
    return true;
  }

  Color _statusColor(TaskStatus status) {
    final t = context.tokens;
    return switch (status) {
      TaskStatus.succeeded => t.success,
      TaskStatus.failed => t.danger,
      TaskStatus.running || TaskStatus.queued => t.primaryInk,
      TaskStatus.cancelled => t.dim,
    };
  }

  Widget _masterPane() {
    final t = context.tokens;
    final records = app.tasks.history.where(_matches).toList();
    return SectionCard(
      title: '任务列表',
      expandChild: true,
      trailing: IconButton(
        tooltip: '刷新',
        iconSize: 18,
        icon: const Icon(Icons.refresh),
        onPressed: () => app.tasks.init(),
      ),
      child: Column(
        children: [
          Row(
            children: [
              DropdownButton<TaskStatus?>(
                value: _statusFilter,
                underline: const SizedBox.shrink(),
                style: TextStyle(fontSize: 12.5, color: t.ink),
                items: const [
                  DropdownMenuItem(value: null, child: Text('全部')),
                  DropdownMenuItem(
                      value: TaskStatus.succeeded, child: Text('成功')),
                  DropdownMenuItem(
                      value: TaskStatus.failed, child: Text('失败')),
                  DropdownMenuItem(
                      value: TaskStatus.cancelled, child: Text('取消')),
                  DropdownMenuItem(
                      value: TaskStatus.running, child: Text('运行中')),
                ],
                onChanged: (value) => setState(() => _statusFilter = value),
              ),
              const SizedBox(width: 10),
              Expanded(
                child: TextField(
                  decoration: const InputDecoration(
                    hintText: '按操作筛选',
                    prefixIcon: Icon(Icons.search, size: 16),
                  ),
                  style: const TextStyle(fontSize: 12.5),
                  onChanged: (value) => setState(() => _textFilter = value),
                ),
              ),
            ],
          ),
          const SizedBox(height: 10),
          Expanded(
            child: records.isEmpty
                ? Center(
                    child: Text(
                      '没有匹配的任务',
                      style: TextStyle(fontSize: 12.5, color: t.faint),
                    ),
                  )
                : ListView.builder(
                    itemCount: records.length,
                    itemBuilder: (context, index) {
                      final record = records[index];
                      final selected = record.id == _selectedId;
                      return Padding(
                        padding: const EdgeInsets.only(bottom: 4),
                        child: Material(
                          color: selected ? t.primarySoft : Colors.transparent,
                          borderRadius:
                              BorderRadius.circular(AppConst.radiusCtrl),
                          child: InkWell(
                            borderRadius:
                                BorderRadius.circular(AppConst.radiusCtrl),
                            onTap: () => setState(() => _selectedId = record.id),
                            child: Padding(
                              padding: const EdgeInsets.symmetric(
                                  horizontal: 10, vertical: 8),
                              child: Row(
                                children: [
                                  Expanded(
                                    child: Column(
                                      crossAxisAlignment:
                                          CrossAxisAlignment.start,
                                      children: [
                                        Text(
                                          operationById(record.operationId)
                                                  ?.title ??
                                              record.operationId,
                                          maxLines: 1,
                                          overflow: TextOverflow.ellipsis,
                                          style: TextStyle(
                                            fontSize: 12.5,
                                            fontWeight: FontWeight.w600,
                                            color: t.ink,
                                          ),
                                        ),
                                        const SizedBox(height: 2),
                                        Text(
                                          '${record.target} · ${formatTimestamp(record.createdAt)}',
                                          style: TextStyle(
                                              fontSize: 11, color: t.faint),
                                        ),
                                      ],
                                    ),
                                  ),
                                  Text(
                                    taskStatusLabel(record.status),
                                    style: TextStyle(
                                      fontSize: 11.5,
                                      fontWeight: FontWeight.w700,
                                      color: _statusColor(record.status),
                                    ),
                                  ),
                                ],
                              ),
                            ),
                          ),
                        ),
                      );
                    },
                  ),
          ),
        ],
      ),
    );
  }

  Widget _detailRow(String label, String value, {Color? valueColor}) {
    final t = context.tokens;
    return Padding(
      padding: const EdgeInsets.only(bottom: 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: 90,
            child: Text(label,
                style: TextStyle(fontSize: 12, color: t.dim)),
          ),
          Expanded(
            child: Text(
              value,
              style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w600,
                color: valueColor ?? t.ink,
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _logSection(TaskRecord record) {
    final live = app.tasks.linesOf(record.id);
    if (live != null) {
      return LogViewer(
        key: ValueKey('live-${record.id}'),
        stream: live,
        height: 260,
      );
    }
    final key = '${record.id}:${record.status.name}';
    if (_logKey != key) {
      _logKey = key;
      _logFuture = _readLogFile(record);
    }
    return FutureBuilder<List<LogLine>>(
      future: _logFuture,
      builder: (context, snapshot) {
        if (snapshot.connectionState != ConnectionState.done) {
          return const SizedBox(
            height: 260,
            child: Center(child: Text('日志加载中…')),
          );
        }
        return LogViewer(
          key: ValueKey('file-$key'),
          initialLines: snapshot.data ?? const [],
          height: 260,
        );
      },
    );
  }

  Widget _detailPane() {
    final t = context.tokens;
    final record =
        _selectedId == null ? null : app.tasks.taskById(_selectedId!);
    if (record == null) {
      return SectionCard(
        title: '任务详情',
        child: Text(
          '选择左侧任务查看详情、日志与产物。',
          style: TextStyle(fontSize: 12.5, color: t.faint),
        ),
      );
    }
    return SectionCard(
      title: '任务详情',
      expandChild: true,
      trailing: RiskBadge(risk: record.risk),
      child: SingleChildScrollView(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            _detailRow('操作', record.operationId),
            _detailRow('目标', record.target),
            _detailRow('状态', taskStatusLabel(record.status),
                valueColor: _statusColor(record.status)),
            _detailRow('创建时间', formatTimestamp(record.createdAt)),
            _detailRow('开始时间', formatTimestamp(record.startedAt)),
            _detailRow('结束时间', formatTimestamp(record.finishedAt)),
            _detailRow('退出码', record.exitCode?.toString() ?? '—'),
            _detailRow('PID', record.pid?.toString() ?? '—'),
            _detailRow('HEAD', record.head.isEmpty ? '—' : record.head),
            _detailRow(
                '环境', record.environmentName.isEmpty ? '—' : record.environmentName),
            _detailRow('工作目录',
                record.workingDirectory.isEmpty ? '—' : record.workingDirectory),
            _detailRow(
                '参数', record.arguments.isEmpty ? '—' : record.arguments.join(' ')),
            if (record.error.isNotEmpty)
              _detailRow('错误', record.error, valueColor: t.danger),
            const SizedBox(height: 10),
            _logSection(record),
            const SizedBox(height: 12),
            Text(
              '产物',
              style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w700,
                color: t.ink,
              ),
            ),
            const SizedBox(height: 6),
            if (record.artifacts.isEmpty)
              Text('无产物记录',
                  style: TextStyle(fontSize: 12, color: t.faint))
            else
              for (final artifact in record.artifacts)
                ArtifactTile(artifact: artifact),
          ],
        ),
      ),
    );
  }

  Widget _sessionsCard() {
    final t = context.tokens;
    final sessions = app.sessions.history.take(15).toList();
    return SectionCard(
      title: '会话记录',
      child: sessions.isEmpty
          ? Text('暂无会话记录', style: TextStyle(fontSize: 12.5, color: t.faint))
          : Column(
              children: [
                for (final session in sessions)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 6),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            '${sessionKindLabel(session.kind)} · ${session.target}',
                            style: TextStyle(fontSize: 12.5, color: t.ink),
                          ),
                        ),
                        if (session.status == SessionStatus.notTakenOver)
                          Container(
                            margin: const EdgeInsets.only(right: 8),
                            padding: const EdgeInsets.symmetric(
                                horizontal: 8, vertical: 2),
                            decoration: BoxDecoration(
                              color: t.warnSoft,
                              borderRadius: BorderRadius.circular(99),
                            ),
                            child: Text(
                              '未接管',
                              style: TextStyle(
                                fontSize: 11,
                                fontWeight: FontWeight.w700,
                                color: t.warn,
                              ),
                            ),
                          ),
                        Text(
                          sessionStatusLabel(session.status),
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: FontWeight.w600,
                            color: session.status == SessionStatus.failed
                                ? t.danger
                                : t.dim,
                          ),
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
                        const SizedBox(width: 10),
                        Text(
                          formatTimestamp(session.startedAt),
                          style: TextStyle(fontSize: 11.5, color: t.faint),
                        ),
                      ],
                    ),
                  ),
              ],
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
          SizedBox(
            height: 560,
            child: LayoutBuilder(
              builder: (context, constraints) {
                final wide = constraints.maxWidth >= 760;
                if (wide) {
                  return Row(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      SizedBox(width: 340, child: _masterPane()),
                      const SizedBox(width: 12),
                      Expanded(child: _detailPane()),
                    ],
                  );
                }
                return Column(
                  children: [
                    SizedBox(height: 240, child: _masterPane()),
                    const SizedBox(height: 12),
                    Expanded(child: _detailPane()),
                  ],
                );
              },
            ),
          ),
          const SizedBox(height: 12),
          _sessionsCard(),
        ],
      ),
    );
  }
}