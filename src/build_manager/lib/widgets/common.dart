import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../models.dart';
import '../operations/catalog.dart';
import '../services/log_redactor.dart';
import '../services/resource_locks.dart';
import '../services/task_controller.dart';
import '../theme.dart';

String riskLabel(RiskLevel risk) => switch (risk) {
      RiskLevel.readonly => '只读',
      RiskLevel.localBuild => '本地构建',
      RiskLevel.localWrite => '本地写入',
      RiskLevel.processKill => '终止进程',
      RiskLevel.cloudWrite => '云端写入',
    };

String taskStatusLabel(TaskStatus status) => switch (status) {
      TaskStatus.queued => '排队中',
      TaskStatus.running => '运行中',
      TaskStatus.succeeded => '成功',
      TaskStatus.failed => '失败',
      TaskStatus.cancelled => '已取消',
    };

String sessionStatusLabel(SessionStatus status) => switch (status) {
      SessionStatus.starting => '启动中',
      SessionStatus.running => '运行中',
      SessionStatus.degraded => '降级',
      SessionStatus.stopping => '停止中',
      SessionStatus.stopped => '已停止',
      SessionStatus.failed => '失败',
      SessionStatus.notTakenOver => '未接管',
    };

String sessionKindLabel(SessionKind kind) => switch (kind) {
      SessionKind.flutterDebug => 'Flutter 调试',
      SessionKind.releaseClient => 'Release 客户端',
      SessionKind.localBilling => '本地服务器',
      SessionKind.modelCenter => '模型中心',
    };

String formatTimestamp(DateTime? time) {
  if (time == null) return '—';
  final t = time.toLocal();
  String two(int v) => v.toString().padLeft(2, '0');
  return '${two(t.month)}-${two(t.day)} ${two(t.hour)}:${two(t.minute)}:${two(t.second)}';
}

String formatBytes(int bytes) {
  if (bytes < 1024) return '$bytes B';
  if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
  if (bytes < 1024 * 1024 * 1024) {
    return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
  }
  return '${(bytes / (1024 * 1024 * 1024)).toStringAsFixed(2)} GB';
}

class RiskBadge extends StatelessWidget {
  final RiskLevel risk;
  const RiskBadge({super.key, required this.risk});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (ink, soft) = switch (risk) {
      RiskLevel.readonly => (t.info, t.infoSoft),
      RiskLevel.localBuild => (t.primaryInk, t.primarySoft),
      RiskLevel.localWrite => (t.warn, t.warnSoft),
      RiskLevel.processKill => (t.danger, t.dangerSoft),
      RiskLevel.cloudWrite => (t.violet, t.violetSoft),
    };
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
      decoration: BoxDecoration(
        color: soft,
        borderRadius: BorderRadius.circular(99),
      ),
      child: Text(
        riskLabel(risk),
        style: TextStyle(fontSize: 11, fontWeight: FontWeight.w700, color: ink),
      ),
    );
  }
}

/// 一次性风险确认:只有明确点击确认按钮才返回 true;不记住任何确认。
Future<bool> showRiskConfirmation(
  BuildContext context, {
  required String title,
  required String summary,
  required RiskLevel risk,
  String confirmLabel = '确认执行',
}) async {
  final result = await showDialog<bool>(
    context: context,
    builder: (dialogContext) => AlertDialog(
      title: Row(
        children: [
          Expanded(
            child: Text(
              title,
              style: const TextStyle(fontSize: 16, fontWeight: FontWeight.w700),
            ),
          ),
          const SizedBox(width: 10),
          RiskBadge(risk: risk),
        ],
      ),
      content: SizedBox(
        width: 480,
        child: SingleChildScrollView(
          child: SelectableText(
            summary,
            style: const TextStyle(fontSize: 13, height: 1.6),
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(dialogContext, false),
          child: const Text('取消'),
        ),
        FilledButton(
          onPressed: () => Navigator.pop(dialogContext, true),
          child: Text(confirmLabel),
        ),
      ],
    ),
  );
  return result ?? false;
}

/// 流式日志查看器:等宽字体、自动滚动(上滑暂停)、复制全部、上限 20000 行。
class LogViewer extends StatefulWidget {
  final Stream<LogLine>? stream;
  final List<LogLine> initialLines;
  final double height;

  const LogViewer({
    super.key,
    this.stream,
    this.initialLines = const [],
    this.height = 320,
  });

  @override
  State<LogViewer> createState() => _LogViewerState();
}

class _LogViewerState extends State<LogViewer> {
  static const int _maxLines = 20000;

  final List<LogLine> _lines = [];
  final ScrollController _scroll = ScrollController();
  StreamSubscription<LogLine>? _sub;
  bool _autoScroll = true;

  @override
  void initState() {
    super.initState();
    _lines.addAll(widget.initialLines);
    _trim();
    _subscribe(widget.stream);
  }

  @override
  void didUpdateWidget(LogViewer oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!identical(oldWidget.stream, widget.stream)) {
      _sub?.cancel();
      _sub = null;
      _subscribe(widget.stream);
    }
  }

  void _subscribe(Stream<LogLine>? stream) {
    if (stream == null) return;
    _sub = stream.listen(_onLine);
  }

  void _onLine(LogLine line) {
    if (!mounted) return;
    setState(() {
      _lines.add(line);
      _trim();
    });
    if (_autoScroll) {
      WidgetsBinding.instance.addPostFrameCallback((_) => _jumpToBottom());
    }
  }

  void _trim() {
    if (_lines.length > _maxLines) {
      _lines.removeRange(0, _lines.length - _maxLines);
    }
  }

  void _jumpToBottom() {
    if (!mounted || !_scroll.hasClients) return;
    _scroll.jumpTo(_scroll.position.maxScrollExtent);
  }

  bool _onScrollNotification(ScrollNotification notification) {
    if (notification is ScrollUpdateNotification &&
        notification.dragDetails != null) {
      final atBottom = notification.metrics.pixels >=
          notification.metrics.maxScrollExtent - 8;
      if (atBottom != _autoScroll) {
        setState(() => _autoScroll = atBottom);
      }
    }
    return false;
  }

  Future<void> _copyAll() async {
    final text = _lines.map((l) => l.display).join('\n');
    await Clipboard.setData(ClipboardData(text: text));
    if (!mounted) return;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(content: Text('已复制 ${_lines.length} 行日志')),
    );
  }

  @override
  void dispose() {
    _sub?.cancel();
    _scroll.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      height: widget.height,
      decoration: BoxDecoration(
        color: t.consoleBg,
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      ),
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
            child: Row(
              children: [
                Text(
                  '${_lines.length} 行',
                  style: const TextStyle(
                    fontSize: 11,
                    color: Color(0xFF8B96A8),
                    fontFamily: AppConst.fontMono,
                  ),
                ),
                const Spacer(),
                IconButton(
                  tooltip: _autoScroll ? '暂停自动滚动' : '恢复自动滚动',
                  visualDensity: VisualDensity.compact,
                  iconSize: 16,
                  color: const Color(0xFF8B96A8),
                  icon: Icon(
                    _autoScroll
                        ? Icons.vertical_align_bottom
                        : Icons.vertical_align_center,
                  ),
                  onPressed: () {
                    setState(() => _autoScroll = !_autoScroll);
                    if (_autoScroll) _jumpToBottom();
                  },
                ),
                IconButton(
                  tooltip: '复制日志',
                  visualDensity: VisualDensity.compact,
                  iconSize: 16,
                  color: const Color(0xFF8B96A8),
                  icon: const Icon(Icons.copy),
                  onPressed: _copyAll,
                ),
              ],
            ),
          ),
          Expanded(
            child: _lines.isEmpty
                ? const Center(
                    child: Text(
                      '暂无日志',
                      style: TextStyle(
                        fontSize: 12,
                        color: Color(0xFF8B96A8),
                      ),
                    ),
                  )
                : NotificationListener<ScrollNotification>(
                    onNotification: _onScrollNotification,
                    child: Scrollbar(
                      controller: _scroll,
                      child: ListView.builder(
                        controller: _scroll,
                        padding: const EdgeInsets.fromLTRB(12, 0, 12, 10),
                        itemCount: _lines.length,
                        itemBuilder: (context, index) {
                          final line = _lines[index];
                          return Text(
                            line.display,
                            style: TextStyle(
                              fontFamily: AppConst.fontMono,
                              fontSize: 12,
                              height: 1.4,
                              color: line.stream == 'err'
                                  ? const Color(0xFFF28B82)
                                  : const Color(0xFFD6DEEB),
                            ),
                          );
                        },
                      ),
                    ),
                  ),
          ),
        ],
      ),
    );
  }
}

/// 通用操作按钮:锁占用或未注册适配器时禁用;高风险操作逐次确认。
class OperationButton extends StatelessWidget {
  final AppState app;
  final OperationSpec spec;
  final Map<String, String> params;
  final String? label;
  final String Function()? summaryBuilder;
  final void Function(TaskRecord)? onStarted;

  const OperationButton({
    super.key,
    required this.app,
    required this.spec,
    this.params = const {},
    this.label,
    this.summaryBuilder,
    this.onStarted,
  });

  String _defaultSummary() {
    final buffer = StringBuffer()
      ..writeln('操作: ${spec.title}')
      ..writeln('目标: ${spec.target}')
      ..writeln('风险等级: ${riskLabel(spec.risk)}');
    if (params.isEmpty) {
      buffer.write('参数: 无');
    } else {
      buffer.write('参数:\n');
      buffer.write(
        params.entries.map((e) => '  ${e.key} = ${e.value}').join('\n'),
      );
    }
    return buffer.toString();
  }

  Future<void> _start(BuildContext context) async {
    if (spec.requiresConfirmation) {
      final confirmed = await showRiskConfirmation(
        context,
        title: spec.title,
        summary: summaryBuilder?.call() ?? _defaultSummary(),
        risk: spec.risk,
      );
      if (!confirmed || !context.mounted) return;
    }
    try {
      final record = await app.tasks.start(
        spec,
        OperationInput(params: params, confirmed: true),
      );
      onStarted?.call(record);
    } on LockConflictException catch (e) {
      if (context.mounted) _showError(context, '$e');
    } on PreflightFailure catch (e) {
      if (context.mounted) _showError(context, '$e');
    } on StateError catch (e) {
      if (context.mounted) _showError(context, e.message);
    }
  }

  void _showError(BuildContext context, String message) {
    if (!context.mounted) return;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(content: Text(message)),
    );
  }

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: app,
      builder: (context, _) {
        final lockKeys = spec.locksFor(params);
        String? holder;
        for (final key in lockKeys) {
          final h = app.locks.holderOf(key);
          if (h != null) {
            holder = h;
            break;
          }
        }
        final hasAdapter = app.tasks.hasAdapter(spec.id);
        final enabled = holder == null && hasAdapter;
        final button = FilledButton(
          onPressed: enabled ? () => _start(context) : null,
          child: Text(label ?? spec.title),
        );
        if (enabled) return button;
        return Tooltip(
          message: holder != null ? '资源正被 $holder 占用' : '执行逻辑未注册',
          child: button,
        );
      },
    );
  }
}

/// 产物入口:展示类型/路径/大小/短哈希与核验徽章;点击在资源管理器中定位。
class ArtifactTile extends StatelessWidget {
  final ArtifactRef artifact;
  const ArtifactTile({super.key, required this.artifact});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final shortSha = artifact.sha256.length > 12
        ? artifact.sha256.substring(0, 12)
        : artifact.sha256;
    return InkWell(
      borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
      onTap: () {
        // explorer 的 /select 必须与路径合并为单个参数,不经 shell。
        unawaited(
          Process.run(
            'explorer.exe',
            ['/select,${artifact.path}'],
            runInShell: false,
          ).catchError((_) => ProcessResult(0, 0, '', '')),
        );
      },
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
        child: Row(
          children: [
            Icon(Icons.inventory_2_outlined, size: 18, color: t.dim),
            const SizedBox(width: 10),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    artifact.kind,
                    style: TextStyle(
                      fontSize: 12.5,
                      fontWeight: FontWeight.w700,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(height: 2),
                  Text(
                    artifact.path,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11.5, color: t.dim),
                  ),
                ],
              ),
            ),
            const SizedBox(width: 10),
            Text(
              formatBytes(artifact.bytes),
              style: TextStyle(fontSize: 11.5, color: t.dim),
            ),
            if (shortSha.isNotEmpty) ...[
              const SizedBox(width: 10),
              Text(
                shortSha,
                style: TextStyle(
                  fontSize: 11,
                  fontFamily: AppConst.fontMono,
                  color: t.faint,
                ),
              ),
            ],
            const SizedBox(width: 10),
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
              decoration: BoxDecoration(
                color: artifact.hashVerified ? t.successSoft : t.warnSoft,
                borderRadius: BorderRadius.circular(99),
              ),
              child: Text(
                artifact.hashVerified ? '哈希已核验' : '未核验',
                style: TextStyle(
                  fontSize: 11,
                  fontWeight: FontWeight.w700,
                  color: artifact.hashVerified ? t.success : t.warn,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class SectionCard extends StatelessWidget {
  final String title;
  final Widget? trailing;
  final Widget child;

  /// 外部高度有界时让 child 占满剩余高度(内部可用 Expanded/滚动区)。
  final bool expandChild;

  const SectionCard({
    super.key,
    required this.title,
    this.trailing,
    required this.child,
    this.expandChild = false,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Expanded(
                  child: Text(
                    title,
                    style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w700,
                      color: t.ink,
                    ),
                  ),
                ),
                if (trailing != null) trailing!,
              ],
            ),
            const SizedBox(height: 12),
            if (expandChild) Expanded(child: child) else child,
          ],
        ),
      ),
    );
  }
}