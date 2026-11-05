import 'dart:async';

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
                child: _DepsRunStrip(rows: _rows, streaming: _streaming),
              ),
              Flexible(
                fit: FlexFit.loose,
                child: SingleChildScrollView(
                  key: const Key('deps-list'),
                  padding: const EdgeInsets.symmetric(horizontal: 24),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      for (final row in _rows)
                        _DepsRowWidget(key: ValueKey(row.id), row: row),
                    ],
                  ),
                ),
              ),
              _DepsNotice(engineDown: _engineDown, depsError: _depsError),
              _DepsFooter(onRecheck: _runCheck),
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
      height: 82,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(24, 20, 18, 16),
        child: Row(
          children: [
            Container(
              width: 38,
              height: 38,
              decoration: BoxDecoration(
                color: t.primarySoft,
                borderRadius: BorderRadius.circular(12),
              ),
              child: Icon(Icons.verified_user_outlined, size: 21, color: t.primaryInk),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                mainAxisAlignment: MainAxisAlignment.center,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    '${mode.label}依赖检查',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 18,
                      height: 25 / 18,
                      fontWeight: FontWeight.w700,
                      color: t.ink,
                    ),
                  ),
                  const SizedBox(height: 3),
                  Text(
                    '${initialDepsRows(mode).length} 项检查并发执行，结果在原位置更新',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 11.5, height: 17 / 11.5, color: t.dim),
                  ),
                ],
              ),
            ),
            IconButton(
              key: const Key('deps-check-dialog-x'),
              onPressed: () => Navigator.pop(context),
              icon: const Icon(Icons.close, size: 19),
              color: t.faint,
              splashRadius: 16,
            ),
          ],
        ),
      ),
    );
  }
}

class _DepsRunStrip extends StatelessWidget {
  final List<DepsRow> rows;
  final bool streaming;
  const _DepsRunStrip({required this.rows, required this.streaming});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final passed = rows.where((row) => row.status == DepsStatus.pass).length;
    final degraded = rows.where((row) => row.status == DepsStatus.degraded).length;
    final waiting = rows.where((row) => row.status == DepsStatus.checking).length;
    final complete = rows.length - waiting;
    final title = streaming
        ? '正在检查依赖环境'
        : waiting == 0
            ? '依赖检查已完成'
            : '检查已暂停';
    return Container(
      height: 66,
      decoration: BoxDecoration(
        gradient: LinearGradient(
          colors: [
            Color.lerp(t.surface, t.primarySoft, .24)!,
            Color.lerp(t.surface, t.primarySoft, .55)!,
          ],
        ),
        border: Border.all(color: Color.lerp(t.primarySoft, t.primary, .10)!),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Stack(
        children: [
          Positioned(
            left: 14,
            right: 14,
            top: 13,
            child: Row(
              children: [
                SizedBox(
                  width: 14,
                  height: 14,
                  child: streaming
                      ? CircularProgressIndicator(strokeWidth: 1.7, color: t.primary)
                      : null,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Text.rich(
                    TextSpan(
                      children: [
                        TextSpan(
                          text: title,
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: FontWeight.w600,
                            color: t.ink,
                          ),
                        ),
                        TextSpan(
                          text: '  无需等待，可先查看各项用途',
                          style: TextStyle(fontSize: 10.5, color: t.dim),
                        ),
                      ],
                    ),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                  ),
                ),
                const SizedBox(width: 12),
                SizedBox(
                  width: 198,
                  child: Row(
                    mainAxisAlignment: MainAxisAlignment.end,
                    children: [
                      _SummaryPill(text: '$passed 通过', color: t.success),
                      const SizedBox(width: 6),
                      _SummaryPill(text: '$degraded 降级', color: t.warn),
                      const SizedBox(width: 6),
                      _SummaryPill(text: '$waiting 待完成', color: t.faint),
                    ],
                  ),
                ),
              ],
            ),
          ),
          Positioned(
            left: 14,
            right: 14,
            bottom: 9,
            height: 3,
            child: ClipRRect(
              borderRadius: BorderRadius.circular(4),
              child: ColoredBox(
                color: t.primarySoft.withValues(alpha: .65),
                child: Align(
                  alignment: Alignment.centerLeft,
                  child: FractionallySizedBox(
                    widthFactor: rows.isEmpty ? 0 : complete / rows.length,
                    child: ColoredBox(color: t.primary, child: const SizedBox.expand()),
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _SummaryPill extends StatelessWidget {
  final String text;
  final Color color;
  const _SummaryPill({required this.text, required this.color});

  @override
  Widget build(BuildContext context) {
    return Container(
      width: 62,
      height: 20,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: context.tokens.surface.withValues(alpha: .82),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(
        text,
        style: TextStyle(fontSize: 10.5, fontWeight: FontWeight.w600, color: color),
      ),
    );
  }
}

class _DepsNotice extends StatelessWidget {
  final bool engineDown;
  final String? depsError;
  const _DepsNotice({required this.engineDown, required this.depsError});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final message = engineDown
        ? '引擎未连接，无法检查依赖；请恢复引擎连接后重检。'
        : depsError ?? '所有检查项已列出，检查过程中清单与布局保持不变';
    final hasError = engineDown || depsError != null;
    return SizedBox(
      key: engineDown
          ? const Key('deps-engine-down')
          : depsError != null
              ? const Key('deps-error')
              : const Key('deps-notice'),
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
                color: hasError ? t.danger : t.faint,
              ),
            ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                message,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 10.5, color: hasError ? t.danger : t.faint),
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
  const _DepsFooter({required this.onRecheck});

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
          Container(
            width: 6,
            height: 6,
            decoration: BoxDecoration(shape: BoxShape.circle, color: t.success),
          ),
          const SizedBox(width: 7),
          Expanded(
            child: Text(
              '全部项目同时检查，完成一项更新一项',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 10.5, color: t.faint),
            ),
          ),
          const SizedBox(width: 12),
          SizedBox(
            height: 34,
            child: OutlinedButton.icon(
              key: const Key('deps-check-recheck'),
              onPressed: onRecheck,
              icon: const Icon(Icons.refresh, size: 14),
              label: const Text('重新检查'),
              style: OutlinedButton.styleFrom(
                foregroundColor: t.dim,
                side: BorderSide(color: t.border),
                padding: const EdgeInsets.symmetric(horizontal: 14),
                textStyle: const TextStyle(fontSize: 11.5, fontWeight: FontWeight.w600),
                shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(9)),
              ),
            ),
          ),
          const SizedBox(width: 8),
          SizedBox(
            height: 34,
            child: FilledButton(
              key: const Key('deps-check-dialog-close'),
              onPressed: () => Navigator.pop(context),
              style: FilledButton.styleFrom(
                foregroundColor: t.onPrimaryAction,
                backgroundColor: t.primaryAction,
                padding: const EdgeInsets.symmetric(horizontal: 18),
                textStyle: const TextStyle(fontSize: 11.5, fontWeight: FontWeight.w600),
                shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(9)),
              ),
              child: const Text('关闭'),
            ),
          ),
        ],
      ),
    );
  }
}

class _DepsRowWidget extends StatefulWidget {
  final DepsRow row;
  const _DepsRowWidget({super.key, required this.row});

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
      DepsStatus.checking => '正在检查，结果将在此处显示…',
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
          _StatusBadge(status: status, accent: accent, check: _check),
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
  const _StatusBadge({required this.status, required this.accent, required this.check});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final tag = switch (status) {
      DepsStatus.pass => '通过',
      DepsStatus.degraded => '降级可用',
      DepsStatus.fail => '缺失',
      DepsStatus.checking => '检查中',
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
        return CircularProgressIndicator(strokeWidth: 1.6, color: accent);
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
