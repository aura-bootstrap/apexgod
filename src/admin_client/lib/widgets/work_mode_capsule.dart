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
            padding: const EdgeInsets.symmetric(horizontal: 10),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.repeat, size: 14, color: t.primaryInk),
                const SizedBox(width: 7),
                Text(
                  currentMode.label,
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
              Text(
                '当前为${widget.currentMode.label}，请选择要切换到的目标模式。',
                key: const Key('work-mode-current-summary'),
                style: TextStyle(fontSize: 12.5, height: 1.4, color: t.dim),
              ),
              const SizedBox(height: 14),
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
          child: Text(selected == null ? '请选择目标模式' : '切换到${selected.label}'),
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
    final footer = isCurrent
        ? '当前使用'
        : isSelected
            ? '将切换到此模式'
            : '点击选择';
    return SizedBox(
      height: 140,
      child: Material(
        key: Key('work-mode-card-${mode.wire}'),
        color: isSelected ? t.primarySoft : t.surface,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(
            color: isSelected ? t.primary : t.border,
            width: isSelected ? 1.5 : 1,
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
                        color: isSelected ? t.primaryInk : t.ink,
                      ),
                    ),
                    if (isCurrent)
                      const SizedBox(width: 20, height: 20)
                    else
                      Icon(
                        isSelected ? Icons.radio_button_checked : Icons.circle_outlined,
                        size: 20,
                        color: isSelected ? t.primary : t.faint,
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
