import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../deps_check.dart';
import '../theme.dart';
import '../work_mode.dart';

class DepsCheckCapsule extends StatelessWidget {
  final WorkMode currentMode;
  final DepsCheckHandler onCheckDeps;

  const DepsCheckCapsule({
    super.key,
    required this.currentMode,
    required this.onCheckDeps,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Material(
      key: const Key('deps-check-capsule'),
      color: t.primarySoft.withValues(alpha: .45),
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const Key('deps-check-switch'),
        onTap: () => showDepsCheckDialog(
          context,
          currentMode: currentMode,
          onCheckDeps: onCheckDeps,
        ),
        customBorder: const StadiumBorder(),
        hoverColor: t.primarySoft.withValues(alpha: .65),
        child: SizedBox(
          height: 26,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 10),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.fact_check_outlined, size: 14, color: t.primaryInk),
                const SizedBox(width: 7),
                Text(
                  '依赖检查',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w500,
                    color: t.primaryInk,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

void showDepsCheckDialog(
  BuildContext context, {
  required WorkMode currentMode,
  required DepsCheckHandler onCheckDeps,
}) {
  showDialog<void>(
    context: context,
    builder: (_) => _DepsCheckDialog(
      currentMode: currentMode,
      onCheckDeps: onCheckDeps,
    ),
  );
}

class _DepsCheckDialog extends StatefulWidget {
  final WorkMode currentMode;
  final DepsCheckHandler onCheckDeps;

  const _DepsCheckDialog({
    required this.currentMode,
    required this.onCheckDeps,
  });

  @override
  State<_DepsCheckDialog> createState() => _DepsCheckDialogState();
}

class _DepsCheckDialogState extends State<_DepsCheckDialog> {
  List<DepsRow> _rows = const [];
  bool _streaming = false;
  bool _engineDown = false;
  String? _depsError;
  StreamSubscription<DepsFrame>? _sub;

  @override
  void initState() {
    super.initState();
    _rows = initialDepsRows(widget.currentMode);
    _runCheck();
  }

  @override
  void dispose() {
    _sub?.cancel();
    super.dispose();
  }

  void _runCheck() {
    _sub?.cancel();
    _sub = null;
    setState(() {
      _rows = initialDepsRows(widget.currentMode);
      _streaming = true;
      _engineDown = false;
      _depsError = null;
    });
    _sub = widget.onCheckDeps(widget.currentMode).listen(
      (frame) {
        if (!mounted) return;
        setState(() => _applyFrame(frame));
      },
      onDone: () {
        if (!mounted) return;
        setState(() => _streaming = false);
      },
      onError: (Object error) {
        if (!mounted) return;
        setState(() {
          _depsError = '$error';
          _streaming = false;
        });
      },
      cancelOnError: true,
    );
  }

  void _applyFrame(DepsFrame frame) {
    switch (frame.kind) {
      case DepsFrameKind.result:
        final index = _rows.indexWhere((row) => row.id == frame.id);
        if (index < 0) return;
        final current = _rows[index];
        _rows = [..._rows]..[index] = DepsRow(
            frame.id,
            label: current.label,
            description: current.description,
            status: frame.status,
            detail: frame.detail,
          );
      case DepsFrameKind.done:
        _streaming = false;
      case DepsFrameKind.engineDown:
        _engineDown = true;
        _streaming = false;
      case DepsFrameKind.error:
        _depsError = frame.detail;
        _streaming = false;
    }
  }

  String get _footerNote {
    final degraded = _rows.where((row) => row.status == DepsStatus.degraded).length;
    final waiting = _rows.where((row) => row.status == DepsStatus.checking).length;
    if (_engineDown) return '引擎未连接 · 检查已中断';
    if (_depsError != null) return '检查失败 · 可重新检查';
    if (_streaming) return '正在检查 ${_rows.length} 项依赖能力…';
    if (degraded > 0) return '$degraded 项降级可用 · 不影响开始任务';
    if (waiting > 0) return '$waiting 项待完成';
    return '共 ${_rows.length} 项依赖能力 · 全部就绪';
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Dialog(
      key: const Key('deps-check-dialog'),
      backgroundColor: t.surface,
      surfaceTintColor: Colors.transparent,
      insetPadding: const EdgeInsets.symmetric(horizontal: 24, vertical: 24),
      clipBehavior: Clip.antiAlias,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(18)),
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxWidth: 672,
          maxHeight: MediaQuery.sizeOf(context).height - 48,
        ),
        child: SizedBox(
          width: 672,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              _DepsHeader(mode: widget.currentMode),
              Padding(
                padding: const EdgeInsets.fromLTRB(24, 0, 24, 14),
                child: _DepsOverview(rows: _rows, streaming: _streaming),
              ),
              Padding(
                padding: const EdgeInsets.only(right: 16),
                child: Container(
                  key: const Key('deps-list-top-border'),
                  height: 1,
                  color: t.border,
                ),
              ),
              Flexible(
                fit: FlexFit.loose,
                child: SingleChildScrollView(
                  key: const Key('deps-list'),
                  padding: const EdgeInsets.fromLTRB(24, 12, 24, 0),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      for (final row in _rows)
                        _DepsRowWidget(
                          key: ValueKey(row.id),
                          row: row,
                          depsLoading: _streaming,
                        ),
                    ],
                  ),
                ),
              ),
              _DepsNotice(engineDown: _engineDown, depsError: _depsError),
              _DepsFooter(onRecheck: _runCheck, note: _footerNote),
            ],
          ),
        ),
      ),
    );
  }
}

class _DepsHeader extends StatelessWidget {
  final WorkMode mode;
  const _DepsHeader({required this.mode});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return SizedBox(
      key: const Key('deps-check-header'),
      width: double.infinity,
      height: 72,
      child: Stack(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(24, 24, 64, 16),
            child: Text(
              '${mode.label}依赖检查',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: (Theme.of(context).dialogTheme.titleTextStyle ??
                      Theme.of(context).textTheme.headlineSmall)
                  ?.copyWith(color: t.ink),
            ),
          ),
          Positioned(
            top: 8,
            right: 8,
            child: IconButton(
              key: const Key('deps-check-dialog-x'),
              onPressed: () => Navigator.pop(context),
              icon: const Icon(Icons.close, size: 19),
              color: t.faint,
              splashRadius: 16,
            ),
          ),
        ],
      ),
    );
  }
}

class _DepsOverview extends StatelessWidget {
  final List<DepsRow> rows;
  final bool streaming;
  const _DepsOverview({required this.rows, required this.streaming});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final passed = rows.where((row) => row.status == DepsStatus.pass).length;
    final degraded = rows.where((row) => row.status == DepsStatus.degraded).length;
    final failed = rows.where((row) => row.status == DepsStatus.fail).length;
    final waiting = rows.where((row) => row.status == DepsStatus.checking).length;
    final idle = Color.lerp(t.surface, t.faint, .40)!;
    final title = streaming
        ? '正在检查依赖环境'
        : waiting == 0
            ? '依赖检查已完成'
            : '检查已暂停';
    final subtitle = streaming ? '正在逐项检测，结果实时更新' : '无需等待，可先查看各项用途';
    final degradedNames = rows
        .where((row) => row.status == DepsStatus.degraded)
        .map((row) => row.label)
        .join(' · ');
    final failedNames = rows
        .where((row) => row.status == DepsStatus.fail)
        .map((row) => row.label)
        .join(' · ');
    return Row(
      key: const Key('deps-overview'),
      children: [
        SizedBox(
          width: 132,
          height: 132,
          child: Stack(
            alignment: Alignment.center,
            children: [
              Positioned.fill(
                child: CustomPaint(
                  key: const Key('deps-overview-ring'),
                  painter: _DepsRingPainter(
                    total: rows.length,
                    passed: passed,
                    degraded: degraded,
                    failed: failed,
                    passColor: t.success,
                    warnColor: t.warn,
                    failColor: t.danger,
                    idleColor: idle,
                  ),
                ),
              ),
              Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(
                    '${rows.length}',
                    key: const Key('deps-overview-total'),
                    style: TextStyle(
                      fontSize: 28,
                      height: 1,
                      fontWeight: FontWeight.w700,
                      letterSpacing: -.6,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text('项依赖', style: TextStyle(fontSize: 10, color: t.faint)),
                ],
              ),
            ],
          ),
        ),
        const SizedBox(width: 22),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                title,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 14.5,
                  fontWeight: FontWeight.w700,
                  color: t.ink,
                ),
              ),
              const SizedBox(height: 4),
              Text(
                subtitle,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11, color: t.faint),
              ),
              const SizedBox(height: 12),
              _DepsLegendRow(
                key: const Key('deps-legend-pass'),
                dot: t.success,
                count: passed,
                label: '通过',
                note: '核心能力就绪',
              ),
              const SizedBox(height: 7),
              _DepsLegendRow(
                key: const Key('deps-legend-degraded'),
                dot: t.warn,
                count: degraded,
                label: '降级可用',
                note: degradedNames.isEmpty ? '无降级项' : degradedNames,
              ),
              const SizedBox(height: 7),
              _DepsLegendRow(
                key: const Key('deps-legend-waiting'),
                dot: idle,
                count: waiting,
                label: '待完成',
                note: waiting == 0 ? '无阻塞项' : '等待检查结果',
              ),
              if (failed > 0) ...[
                const SizedBox(height: 7),
                _DepsLegendRow(
                  key: const Key('deps-legend-fail'),
                  dot: t.danger,
                  count: failed,
                  label: '缺失',
                  note: failedNames,
                ),
              ],
            ],
          ),
        ),
      ],
    );
  }
}

class _DepsLegendRow extends StatelessWidget {
  final Color dot;
  final int count;
  final String label;
  final String note;
  const _DepsLegendRow({
    super.key,
    required this.dot,
    required this.count,
    required this.label,
    required this.note,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Row(
      children: [
        Container(
          width: 8,
          height: 8,
          decoration: BoxDecoration(shape: BoxShape.circle, color: dot),
        ),
        const SizedBox(width: 7),
        Text(
          '$count',
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.w700,
            color: dot,
          ),
        ),
        const SizedBox(width: 6),
        Text(label, style: TextStyle(fontSize: 11.5, color: t.dim)),
        const SizedBox(width: 8),
        Expanded(
          child: Text(
            note,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            textAlign: TextAlign.right,
            style: TextStyle(fontSize: 10, color: t.faint),
          ),
        ),
      ],
    );
  }
}

class _DepsRingPainter extends CustomPainter {
  final int total;
  final int passed;
  final int degraded;
  final int failed;
  final Color passColor;
  final Color warnColor;
  final Color failColor;
  final Color idleColor;

  const _DepsRingPainter({
    required this.total,
    required this.passed,
    required this.degraded,
    required this.failed,
    required this.passColor,
    required this.warnColor,
    required this.failColor,
    required this.idleColor,
  });

  @override
  void paint(Canvas canvas, Size size) {
    const stroke = 19.0;
    final center = size.center(Offset.zero);
    final rect = Rect.fromCircle(
      center: center,
      radius: (size.shortestSide - stroke) / 2,
    );
    canvas.drawCircle(
      center,
      rect.width / 2,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = stroke
        ..color = idleColor,
    );
    if (total <= 0) return;
    var start = -math.pi / 2;
    void segment(int count, Color color) {
      if (count <= 0) return;
      final sweep = 2 * math.pi * count / total;
      canvas.drawArc(
        rect,
        start,
        sweep,
        false,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = stroke
          ..color = color,
      );
      start += sweep;
    }

    segment(passed, passColor);
    segment(degraded, warnColor);
    segment(failed, failColor);
  }

  @override
  bool shouldRepaint(_DepsRingPainter old) =>
      old.total != total ||
      old.passed != passed ||
      old.degraded != degraded ||
      old.failed != failed ||
      old.passColor != passColor ||
      old.warnColor != warnColor ||
      old.failColor != failColor ||
      old.idleColor != idleColor;
}

class _DepsNotice extends StatelessWidget {
  final bool engineDown;
  final String? depsError;
  const _DepsNotice({required this.engineDown, required this.depsError});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (!engineDown && depsError == null) {
      return const SizedBox.shrink(key: Key('deps-notice'));
    }
    final message =
        engineDown ? '引擎未连接，无法检查依赖；请恢复引擎连接后重检。' : depsError!;
    return SizedBox(
      key: engineDown ? const Key('deps-engine-down') : const Key('deps-error'),
      height: 38,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(25, 8, 24, 6),
        child: Row(
          children: [
            Container(
              width: 5,
              height: 5,
              decoration: BoxDecoration(
                shape: BoxShape.circle,
                color: t.danger,
              ),
            ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                message,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 10.5, color: t.danger),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _DepsFooter extends StatelessWidget {
  final VoidCallback onRecheck;
  final String note;
  const _DepsFooter({required this.onRecheck, required this.note});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      height: 64,
      padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 12),
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(top: BorderSide(color: t.border)),
      ),
      child: Row(
        children: [
          Expanded(
            child: Text(
              note,
              key: const Key('deps-check-footer-note'),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11, color: t.faint),
            ),
          ),
          const SizedBox(width: 12),
          TextButton(
            key: const Key('deps-check-dialog-close'),
            onPressed: () => Navigator.pop(context),
            child: const Text('关闭'),
          ),
          const SizedBox(width: 8),
          SizedBox(
            height: 34,
            child: FilledButton(
              key: const Key('deps-check-recheck'),
              onPressed: onRecheck,
              style: FilledButton.styleFrom(
                padding: const EdgeInsets.symmetric(horizontal: 14),
                shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(9)),
              ),
              child: const Text('重新检查'),
            ),
          ),
        ],
      ),
    );
  }
}

class _DepsRowWidget extends StatefulWidget {
  final DepsRow row;
  final bool depsLoading;
  const _DepsRowWidget({
    super.key,
    required this.row,
    required this.depsLoading,
  });

  @override
  State<_DepsRowWidget> createState() => _DepsRowWidgetState();
}

class _DepsRowWidgetState extends State<_DepsRowWidget>
    with SingleTickerProviderStateMixin {
  late final AnimationController _check;

  @override
  void initState() {
    super.initState();
    _check = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 340),
    );
    if (widget.row.status == DepsStatus.pass) _check.value = 1.0;
  }

  @override
  void didUpdateWidget(_DepsRowWidget oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.row.status != DepsStatus.pass &&
        widget.row.status == DepsStatus.pass) {
      _check.forward(from: 0);
    }
  }

  @override
  void dispose() {
    _check.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final status = widget.row.status;
    final accent = switch (status) {
      DepsStatus.pass => t.success,
      DepsStatus.degraded => t.warn,
      DepsStatus.fail => t.danger,
      DepsStatus.checking => t.faint,
    };
    final background = switch (status) {
      DepsStatus.pass => t.surface,
      DepsStatus.degraded => Color.lerp(t.surface, t.warnSoft, .20)!,
      DepsStatus.fail => Color.lerp(t.surface, t.dangerSoft, .22)!,
      DepsStatus.checking => t.faint.withValues(alpha: .025),
    };
    final border = switch (status) {
      DepsStatus.pass => Color.lerp(t.border, t.success, .14)!,
      DepsStatus.degraded => Color.lerp(t.border, t.warn, .22)!,
      DepsStatus.fail => Color.lerp(t.border, t.danger, .26)!,
      DepsStatus.checking => t.border,
    };
    final detail = switch (status) {
      DepsStatus.checking => widget.depsLoading
          ? '正在检查，结果将在此处显示…'
          : '检查已暂停，可重新检查',
      _ when widget.row.detail.isNotEmpty => widget.row.detail,
      DepsStatus.pass => '检查通过',
      DepsStatus.degraded => '当前能力可降级使用',
      DepsStatus.fail => '检查未通过，请处理后重新检查',
    };
    return Container(
      key: Key('deps-row-${widget.row.id}'),
      height: 70,
      margin: const EdgeInsets.only(bottom: 6),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
      decoration: BoxDecoration(
        color: background,
        border: Border.all(color: border),
        borderRadius: BorderRadius.circular(11),
      ),
      child: Row(
        children: [
          Container(
            width: 36,
            height: 36,
            decoration: BoxDecoration(
              color: status == DepsStatus.checking
                  ? t.faint.withValues(alpha: .08)
                  : accent.withValues(alpha: .12),
              borderRadius: BorderRadius.circular(10),
            ),
            child: Icon(_dependencyIcon(widget.row.id), size: 19, color: accent),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              mainAxisAlignment: MainAxisAlignment.center,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(
                  height: 18,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      widget.row.label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                  ),
                ),
                SizedBox(
                  height: 16,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      widget.row.description,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11, color: t.dim),
                    ),
                  ),
                ),
                SizedBox(
                  height: 16,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      detail,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 11,
                        color: status == DepsStatus.fail
                            ? t.danger
                            : status == DepsStatus.degraded
                                ? t.warn
                                : status == DepsStatus.pass
                                    ? Color.lerp(t.dim, t.success, .35)
                                    : t.dim,
                      ),
                    ),
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 12),
          _StatusBadge(
            status: status,
            accent: accent,
            check: _check,
            depsLoading: widget.depsLoading,
          ),
        ],
      ),
    );
  }

  IconData _dependencyIcon(String id) => switch (id) {
        'ffmpeg' => Icons.play_circle_outline,
        'opencl' => Icons.memory_outlined,
        'mask' => Icons.layers_outlined,
        'sidemodel' => Icons.inventory_2_outlined,
        'voices' => Icons.graphic_eq,
        'fonts' => Icons.text_fields,
        'cardkey' || 'localauth' => Icons.vpn_key_outlined,
        'generation' => Icons.cloud_outlined,
        'facedetect' => Icons.face_outlined,
        'modelconfig' => Icons.tune,
        'engine' => Icons.dns_outlined,
        _ => Icons.fact_check_outlined,
      };
}

class _StatusBadge extends StatelessWidget {
  final DepsStatus status;
  final Color accent;
  final AnimationController check;
  final bool depsLoading;
  const _StatusBadge({
    required this.status,
    required this.accent,
    required this.check,
    required this.depsLoading,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final tag = switch (status) {
      DepsStatus.pass => '通过',
      DepsStatus.degraded => '降级可用',
      DepsStatus.fail => '缺失',
      DepsStatus.checking => depsLoading ? '检查中' : '待检查',
    };
    final background = switch (status) {
      DepsStatus.pass => t.successSoft,
      DepsStatus.degraded => t.warnSoft,
      DepsStatus.fail => t.dangerSoft,
      DepsStatus.checking => t.faint.withValues(alpha: .10),
    };
    return Container(
      width: 82,
      height: 25,
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(7),
      ),
      child: Row(
        mainAxisAlignment: MainAxisAlignment.center,
        children: [
          SizedBox(width: 13, height: 13, child: _statusIcon()),
          const SizedBox(width: 4),
          Text(
            tag,
            style: TextStyle(
              fontSize: 10.5,
              fontWeight: FontWeight.w700,
              color: accent,
              height: 1,
            ),
          ),
        ],
      ),
    );
  }

  Widget _statusIcon() {
    switch (status) {
      case DepsStatus.checking:
        return depsLoading
            ? CircularProgressIndicator(strokeWidth: 1.6, color: accent)
            : Icon(Icons.remove, size: 13, color: accent);
      case DepsStatus.pass:
        return ScaleTransition(
          scale: CurvedAnimation(parent: check, curve: Curves.easeOutBack),
          child: FadeTransition(
            opacity: CurvedAnimation(
              parent: check,
              curve: const Interval(0, .6, curve: Curves.easeOut),
            ),
            child: Icon(Icons.check_circle, size: 13, color: accent),
          ),
        );
      case DepsStatus.degraded:
        return Icon(Icons.verified_user_outlined, size: 13, color: accent);
      case DepsStatus.fail:
        return Icon(Icons.cancel, size: 13, color: accent);
    }
  }
}
