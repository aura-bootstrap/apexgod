import 'package:flutter/material.dart';

import '../theme.dart';
import '../work_mode.dart';

/// 切换回调:成功返回 null,失败返回用户可见原因(进程内换根,不新建进程)。
/// 运行中任务/队列/严格刷新失败门禁在此回调内把关(需求 4.1),红字优先于依赖结论。
typedef WorkModeSwitchHandler = Future<String?> Function(WorkMode target);

/// 各模式一句话简介(对话框卡片用,需求 3.1:定位与适用场景各一条)。
const Map<WorkMode, String> _kModeIntro = {
  WorkMode.traditional: '母版拼接 · 重叠检测 · 批量切片',
  WorkMode.ai: '模板编排 · 素材生成 · 下载分发',
};

/// 右下角工作模式胶囊。
///
/// 单击弹出对话框,进程内切换工作模式(单一引擎、单一窗口不换)。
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

/// 模式切换对话框(需求 3.1/3.2/3.7~3.12 + 需求 4.1)。
///
/// 仅负责模式选择与切换;依赖检查由独立胶囊承担。
/// 运行中任务门禁在 [onSwitch] 内把关并以红字优先呈现(需求 4.1)。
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

  /// 选定一个非当前模式:清红字并对该模式依赖清单发起单趟并发检查(需求 3.2)。
  void _select(WorkMode mode) {
    if (mode == widget.currentMode || _switching) return;
    setState(() {
      _selected = mode;
      _switchError = null;
    });
  }

  /// 确认切换:委托 [onSwitch](内含运行中任务门禁,需求 4.1)。成功关框,
  /// 失败以红字优先呈现原因并保留详单。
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

/// 当前模式标「当前使用」不可选;其余点击即选定。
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
