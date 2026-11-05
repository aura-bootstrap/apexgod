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
        final updated = DepsRow(
          frame.id,
          status: frame.status,
          detail: frame.detail,
        );
        if (index >= 0) {
          _rows = [..._rows]..[index] = updated;
        } else {
          _rows = [..._rows, updated];
        }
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
    return AlertDialog(
      key: const Key('deps-check-dialog'),
      title: Text('${widget.currentMode.label}依赖检查'),
      content: SizedBox(
        width: 520,
        child: SingleChildScrollView(
          child: _DepsPanel(
            rows: _rows,
            streaming: _streaming,
            engineDown: _engineDown,
            depsError: _depsError,
            onRecheck: _runCheck,
          ),
        ),
      ),
      actions: [
        TextButton(
          key: const Key('deps-check-dialog-close'),
          onPressed: () => Navigator.pop(context),
          child: const Text('关闭'),
        ),
      ],
    );
  }
}

class _DepsPanel extends StatelessWidget {
  final List<DepsRow> rows;
  final bool streaming;
  final bool engineDown;
  final String? depsError;
  final VoidCallback onRecheck;

  const _DepsPanel({
    required this.rows,
    required this.streaming,
    required this.engineDown,
    required this.depsError,
    required this.onRecheck,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Row(
          children: [
            if (streaming)
              Padding(
                padding: const EdgeInsets.only(right: 10),
                child: SizedBox(
                  width: 13,
                  height: 13,
                  child: CircularProgressIndicator(strokeWidth: 2, color: t.primary),
                ),
              ),
            const Spacer(),
            TextButton.icon(
              key: const Key('deps-check-recheck'),
              onPressed: onRecheck,
              icon: const Icon(Icons.refresh, size: 15),
              label: const Text('重新检查'),
              style: TextButton.styleFrom(
                foregroundColor: t.primaryInk,
                padding: const EdgeInsets.symmetric(horizontal: 8),
                minimumSize: Size.zero,
                tapTargetSize: MaterialTapTargetSize.shrinkWrap,
              ),
            ),
          ],
        ),
        const SizedBox(height: 6),
        if (engineDown)
          _DepsBanner(
            key: const Key('deps-engine-down'),
            icon: Icons.cloud_off,
            color: t.danger,
            background: t.dangerSoft,
            message: '引擎未连接,无法检查依赖;请恢复引擎连接后重检。',
          )
        else if (depsError != null)
          _DepsBanner(
            key: const Key('deps-error'),
            icon: Icons.error_outline,
            color: t.danger,
            background: t.dangerSoft,
            message: depsError!,
          )
        else
          ConstrainedBox(
            constraints: const BoxConstraints(maxHeight: 260),
            child: SingleChildScrollView(
              key: const Key('deps-list'),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  for (final row in rows) _DepsRowWidget(row: row),
                ],
              ),
            ),
          ),
      ],
    );
  }
}

class _DepsBanner extends StatelessWidget {
  final IconData icon;
  final Color color;
  final Color background;
  final String message;

  const _DepsBanner({
    super.key,
    required this.icon,
    required this.color,
    required this.background,
    required this.message,
  });

  @override
  Widget build(BuildContext context) {
    return Container(
      margin: const EdgeInsets.symmetric(vertical: 6),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 10),
      decoration: BoxDecoration(
        color: background,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: color.withValues(alpha: .35)),
      ),
      child: Row(
        children: [
          Icon(icon, size: 16, color: color),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              message,
              style: TextStyle(fontSize: 12, color: color, height: 1.35),
            ),
          ),
        ],
      ),
    );
  }
}

class _DepsRowWidget extends StatefulWidget {
  final DepsRow row;
  const _DepsRowWidget({required this.row});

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
    final tag = switch (status) {
      DepsStatus.pass => '通过',
      DepsStatus.degraded => '降级可用',
      DepsStatus.fail => '缺失',
      DepsStatus.checking => '检查中',
    };
    return Container(
      key: Key('deps-row-${widget.row.id}'),
      padding: const EdgeInsets.symmetric(vertical: 7, horizontal: 4),
      decoration: BoxDecoration(
        border: Border(
          bottom: BorderSide(color: t.border.withValues(alpha: .6)),
        ),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(width: 20, height: 20, child: _statusIcon(status, accent)),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  widget.row.label,
                  style: TextStyle(
                    fontSize: 12.5,
                    fontWeight: FontWeight.w600,
                    color: t.ink,
                    height: 1.3,
                  ),
                ),
                if (widget.row.detail.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 2),
                    child: Text(
                      widget.row.detail,
                      style: TextStyle(
                        fontSize: 11,
                        height: 1.3,
                        color: status == DepsStatus.fail ? t.danger : t.dim,
                      ),
                    ),
                  ),
              ],
            ),
          ),
          const SizedBox(width: 8),
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 3),
            decoration: BoxDecoration(
              color: accent.withValues(alpha: .12),
              borderRadius: BorderRadius.circular(99),
            ),
            child: Text(
              tag,
              style: TextStyle(
                fontSize: 10.5,
                fontWeight: FontWeight.w700,
                color: accent,
                height: 1,
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _statusIcon(DepsStatus status, Color accent) {
    switch (status) {
      case DepsStatus.checking:
        return Padding(
          padding: const EdgeInsets.all(2),
          child: CircularProgressIndicator(strokeWidth: 2, color: accent),
        );
      case DepsStatus.pass:
        return ScaleTransition(
          scale: CurvedAnimation(parent: _check, curve: Curves.easeOutBack),
          child: FadeTransition(
            opacity: CurvedAnimation(
              parent: _check,
              curve: const Interval(0, .6, curve: Curves.easeOut),
            ),
            child: Icon(Icons.check_circle, size: 20, color: accent),
          ),
        );
      case DepsStatus.degraded:
        return Icon(Icons.verified_user_outlined, size: 20, color: accent);
      case DepsStatus.fail:
        return Icon(Icons.cancel, size: 20, color: accent);
    }
  }
}
