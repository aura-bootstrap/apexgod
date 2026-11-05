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
  late WorkMode _selected;
  String? _switchError;
  bool _switching = false;

  @override
  void initState() {
    super.initState();
    _selected = widget.currentMode == WorkMode.ai
        ? WorkMode.traditional
        : WorkMode.ai;
  }

  bool get _confirmDisabled =>
      _switching || _selected == widget.currentMode;

  void _select(WorkMode mode) {
    if (_switching) return;
    setState(() {
      _selected = mode;
      _switchError = null;
    });
  }

  /// 确认切换:委托 [onSwitch](内含运行中任务门禁,需求 4.1)。成功关框,
  /// 失败以红字优先呈现原因并保留详单。
  Future<void> _confirm() async {
    final target = _selected;
    if (_confirmDisabled) return;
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
      title: SizedBox(
        width: 640,
        child: Stack(
          children: [
            const Padding(
              padding: EdgeInsets.only(right: 40),
              child: _DialogTitle(),
            ),
            Positioned(
              top: -16,
              right: -16,
              child: IconButton(
                key: const Key('work-mode-dialog-dismiss'),
                onPressed: _switching ? null : () => Navigator.pop(context),
                icon: const Icon(Icons.close, size: 19),
                color: t.faint,
                splashRadius: 16,
              ),
            ),
          ],
        ),
      ),
      content: SizedBox(
        width: 640,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Text(
                '选择本次要使用的创作流程，目标模式会以绿色标出。',
                style: TextStyle(fontSize: 12.5, height: 1.5, color: t.dim),
              ),
              const SizedBox(height: 20),
              Row(
                key: const Key('work-mode-current-summary'),
                children: [
                  Expanded(
                    child: Text(
                      '请选择目标模式',
                      style: TextStyle(fontSize: 12, color: t.dim),
                    ),
                  ),
                  Container(
                    padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
                    decoration: BoxDecoration(
                      color: Color.lerp(t.surface, t.ink, .035),
                      border: Border.all(color: t.border),
                      borderRadius: BorderRadius.circular(999),
                    ),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Text(
                          '当前模式',
                          style: TextStyle(fontSize: 11, color: t.dim),
                        ),
                        const SizedBox(width: 7),
                        Text(
                          widget.currentMode.label,
                          style: TextStyle(
                            fontSize: 11.5,
                            fontWeight: FontWeight.w700,
                            color: t.ink,
                          ),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 14),
              Row(
                children: [
                  for (final mode in WorkMode.values) ...[
                    if (mode != WorkMode.values.first) const SizedBox(width: 16),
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
              const SizedBox(height: 18),
              Container(
                key: const Key('work-mode-transition'),
                padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
                decoration: BoxDecoration(
                  color: Color.lerp(t.surface, t.ink, .035),
                  borderRadius: BorderRadius.circular(12),
                ),
                child: Wrap(
                  alignment: WrapAlignment.center,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  spacing: 10,
                  runSpacing: 6,
                  children: [
                    Text('确认路径', style: TextStyle(fontSize: 12.5, color: t.dim)),
                    Text(
                      widget.currentMode.label,
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w700,
                        color: t.ink,
                      ),
                    ),
                    Icon(Icons.arrow_forward, size: 16, color: t.primary),
                    Text(
                      selected.label,
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w700,
                        color: t.primaryInk,
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(height: 10),
              Text(
                '选择当前模式时，无需重复切换。',
                style: TextStyle(fontSize: 11.5, height: 1.4, color: t.dim),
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
          style: FilledButton.styleFrom(
            disabledBackgroundColor: t.primaryAction,
            disabledForegroundColor: t.onPrimaryAction,
          ),
          onPressed: _confirmDisabled ? null : _confirm,
          child: Text('切换到${selected.label}'),
        ),
      ],
    );
  }
}

class _DialogTitle extends StatelessWidget {
  const _DialogTitle();

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.tune, size: 15, color: t.primary),
            const SizedBox(width: 6),
            Text(
              '工作区设置',
              style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w700,
                color: t.primary,
              ),
            ),
          ],
        ),
        const SizedBox(height: 10),
        const Text('切换工作模式'),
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
    final highlighted = isSelected;
    return SizedBox(
      height: 176,
      child: Material(
        key: Key('work-mode-card-${mode.wire}'),
        color: highlighted
            ? Color.lerp(t.surface, t.primarySoft, .42)
            : t.surface,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(16),
          side: BorderSide(
            color: highlighted ? t.primary : t.border,
            width: highlighted ? 1.4 : 1,
          ),
        ),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          key: Key('work-mode-${mode.wire}'),
          onTap: busy ? null : onTap,
          child: Padding(
            padding: const EdgeInsets.all(18),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Container(
                      width: 44,
                      height: 44,
                      decoration: BoxDecoration(
                        color: highlighted
                            ? t.primarySoft
                            : Color.lerp(t.surface, t.ink, .045),
                        borderRadius: BorderRadius.circular(13),
                      ),
                      child: Icon(
                        mode == WorkMode.traditional
                            ? Icons.content_cut
                            : Icons.auto_awesome,
                        size: 22,
                        color: highlighted ? t.primaryInk : t.dim,
                      ),
                    ),
                    const Spacer(),
                    if (isCurrent || isSelected)
                      Container(
                        key: Key('work-mode-status-${mode.wire}'),
                        padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 3),
                        decoration: BoxDecoration(
                          color: highlighted
                              ? t.primarySoft
                              : Color.lerp(t.surface, t.ink, .055),
                          borderRadius: BorderRadius.circular(999),
                        ),
                        child: Text(
                          isCurrent ? '当前' : '目标',
                          style: TextStyle(
                            fontSize: 10.5,
                            fontWeight: FontWeight.w700,
                            color: highlighted ? t.primaryInk : t.dim,
                          ),
                        ),
                      ),
                  ],
                ),
                const SizedBox(height: 20),
                Text(
                  mode.label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 18,
                    fontWeight: FontWeight.w800,
                    color: t.ink,
                  ),
                ),
                const SizedBox(height: 7),
                Text(
                  _kModeIntro[mode] ?? '',
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 11.5, height: 1.45, color: t.dim),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
