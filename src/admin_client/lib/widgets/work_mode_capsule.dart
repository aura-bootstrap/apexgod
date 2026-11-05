import 'package:flutter/material.dart';

import '../theme.dart';
import '../work_mode.dart';

typedef WorkModeSwitchHandler = Future<String?> Function(WorkMode target);

const Map<WorkMode, String> _kModeIntro = {
  WorkMode.traditional: '母版拼接 · 重叠检测 · 批量切片',
  WorkMode.ai: '模板编排 · 素材生成 · 下载分发',
};

class WorkModeCapsule extends StatelessWidget {
  final WorkMode currentMode;
  final WorkModeSwitchHandler onSwitch;

  const WorkModeCapsule({
    super.key,
    required this.currentMode,
    required this.onSwitch,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Material(
      key: const Key('work-mode-capsule'),
      color: t.primarySoft.withValues(alpha: .45),
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const Key('work-mode-switch'),
        onTap: () => showWorkModeDialog(
          context,
          currentMode: currentMode,
          onSwitch: onSwitch,
        ),
        customBorder: const StadiumBorder(),
        hoverColor: t.primarySoft.withValues(alpha: .65),
        child: SizedBox(
          height: 26,
          child: Padding(
            padding: const EdgeInsets.only(left: 8, right: 7),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Container(
                  key: const Key('work-mode-badge'),
                  padding: const EdgeInsets.symmetric(
                    horizontal: 7,
                    vertical: 4,
                  ),
                  decoration: BoxDecoration(
                    color: t.primary,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text(
                    currentMode.badge,
                    style: TextStyle(
                      fontSize: 10,
                      fontFamily: AppConst.fontMono,
                      fontWeight: FontWeight.w800,
                      height: 1,
                      color: t.surface,
                    ),
                  ),
                ),
                const SizedBox(width: 7),
                Text(
                  '工作模式',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w500,
                    color: t.primaryInk,
                  ),
                ),
                const SizedBox(width: 7),
                Icon(Icons.repeat, size: 13, color: t.faint),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

void showWorkModeDialog(
  BuildContext context, {
  required WorkMode currentMode,
  required WorkModeSwitchHandler onSwitch,
}) {
  showDialog<void>(
    context: context,
    barrierDismissible: false,
    builder: (dialogContext) => _WorkModeDialog(
      currentMode: currentMode,
      onSwitch: onSwitch,
    ),
  );
}

class _WorkModeDialog extends StatefulWidget {
  final WorkMode currentMode;
  final WorkModeSwitchHandler onSwitch;

  const _WorkModeDialog({
    required this.currentMode,
    required this.onSwitch,
  });

  @override
  State<_WorkModeDialog> createState() => _WorkModeDialogState();
}

class _WorkModeDialogState extends State<_WorkModeDialog> {
  WorkMode? _selected;
  String? _switchError;
  bool _switching = false;

  bool get _confirmDisabled => _switching || _selected == null;

  void _select(WorkMode mode) {
    if (mode == widget.currentMode || _switching) return;
    setState(() {
      _selected = mode;
      _switchError = null;
    });
  }

  Future<void> _confirm() async {
    final target = _selected;
    if (target == null || _confirmDisabled) return;
    setState(() {
      _switching = true;
      _switchError = null;
    });
    final failure = await widget.onSwitch(target);
    if (!mounted) return;
    if (failure == null) {
      Navigator.pop(context);
      return;
    }
    setState(() {
      _switching = false;
      _switchError = failure;
    });
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final selected = _selected;
    return AlertDialog(
      key: const Key('work-mode-dialog'),
      title: const Text('切换工作模式'),
      content: SizedBox(
        width: 520,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  for (final mode in WorkMode.values) ...[
                    if (mode != WorkMode.values.first) const SizedBox(width: 12),
                    Expanded(
                      child: _ModeCard(
                        mode: mode,
                        isCurrent: mode == widget.currentMode,
                        isSelected: mode == selected,
                        busy: _switching,
                        onTap: () => _select(mode),
                      ),
                    ),
                  ],
                ],
              ),
              if (_switchError != null) ...[
                const SizedBox(height: 14),
                Container(
                  key: const Key('work-mode-error'),
                  padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
                  decoration: BoxDecoration(
                    color: t.dangerSoft,
                    borderRadius: BorderRadius.circular(8),
                    border: Border.all(color: t.danger.withValues(alpha: .35)),
                  ),
                  child: Row(
                    children: [
                      Icon(Icons.priority_high, size: 15, color: t.danger),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text(
                          _switchError!,
                          style: TextStyle(
                            fontSize: 12,
                            color: t.danger,
                            height: 1.35,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          key: const Key('work-mode-dialog-close'),
          onPressed: _switching ? null : () => Navigator.pop(context),
          child: const Text('关闭'),
        ),
        FilledButton(
          key: const Key('work-mode-confirm'),
          onPressed: _confirmDisabled ? null : _confirm,
          child: Text(selected == null ? '确认切换' : '切换到${selected.label}'),
        ),
      ],
    );
  }
}

class _ModeCard extends StatelessWidget {
  final WorkMode mode;
  final bool isCurrent;
  final bool isSelected;
  final bool busy;
  final VoidCallback onTap;

  const _ModeCard({
    required this.mode,
    required this.isCurrent,
    required this.isSelected,
    required this.busy,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final highlighted = isCurrent || isSelected;
    final footer = isCurrent
        ? '当前使用'
        : isSelected
            ? '已选定'
            : '点击选择';
    return SizedBox(
      height: 140,
      child: Material(
        color: isCurrent ? t.primarySoft : t.surface,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(
            color: highlighted ? t.primary : t.border,
            width: highlighted ? 1.5 : 1,
          ),
        ),
        child: InkWell(
          key: Key('work-mode-${mode.wire}'),
          borderRadius: BorderRadius.circular(12),
          onTap: (isCurrent || busy) ? null : onTap,
          child: Padding(
            padding: const EdgeInsets.all(16),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  mainAxisAlignment: MainAxisAlignment.spaceBetween,
                  children: [
                    Text(
                      mode.label,
                      style: TextStyle(
                        fontSize: 18,
                        fontWeight: FontWeight.w800,
                        color: highlighted ? t.primaryInk : t.ink,
                      ),
                    ),
                    Icon(
                      isCurrent
                          ? Icons.check_circle
                          : isSelected
                              ? Icons.radio_button_checked
                              : Icons.circle_outlined,
                      size: 20,
                      color: highlighted ? t.primary : t.faint,
                    ),
                  ],
                ),
                const SizedBox(height: 8),
                Expanded(
                  child: Text(
                    _kModeIntro[mode] ?? '',
                    style: TextStyle(fontSize: 11.5, height: 1.4, color: t.dim),
                  ),
                ),
                Text(footer, style: TextStyle(fontSize: 12, color: t.dim)),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
