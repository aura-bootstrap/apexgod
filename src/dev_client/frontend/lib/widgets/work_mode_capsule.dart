import 'package:flutter/material.dart';

import '../theme.dart';
import '../work_mode.dart';

/// 切换回调:成功返回 null,失败返回用户可见原因(进程内换根,不新建进程)。
/// Phase 3 会在此回调内串接依赖检查(引擎侧真跑),失败原因透传给用户。
typedef WorkModeSwitchHandler = Future<String?> Function(WorkMode target);

/// 各模式一句话简介(对话框卡片用)。
const Map<WorkMode, String> _kModeIntro = {
  WorkMode.traditional: '母版拼接 · 重叠检测 · 批量切片',
  WorkMode.ai: '模板编排 · 素材生成 · 下载分发',
};

/// 右下角工作模式胶囊(需求 2:展示「传统模式/AI模式」,不再展示「产品版本 V2/V3」)。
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
  var switching = false;
  String? error;
  showDialog<void>(
    context: context,
    barrierDismissible: false,
    builder: (dialogContext) => StatefulBuilder(
      builder: (context, setDialogState) {
        final t = context.tokens;
        Future<void> select(WorkMode target) async {
          if (switching || target == currentMode) return;
          setDialogState(() {
            switching = true;
            error = null;
          });
          final failure = await onSwitch(target);
          if (!dialogContext.mounted) return;
          if (failure == null) {
            Navigator.pop(dialogContext);
            return;
          }
          setDialogState(() {
            switching = false;
            error = failure;
          });
        }

        return AlertDialog(
          key: const Key('work-mode-dialog'),
          title: const Text('切换工作模式'),
          content: SizedBox(
            width: 460,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Row(
                  children: [
                    for (final mode in WorkMode.values) ...[
                      if (mode != WorkMode.values.first) const SizedBox(width: 12),
                      Expanded(
                        child: SizedBox(
                          height: 140,
                          child: Material(
                            color: currentMode == mode ? t.primarySoft : t.surface,
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(12),
                              side: BorderSide(
                                color: currentMode == mode ? t.primary : t.border,
                                width: currentMode == mode ? 1.5 : 1,
                              ),
                            ),
                            child: InkWell(
                              key: Key('work-mode-${mode.wire}'),
                              borderRadius: BorderRadius.circular(12),
                              onTap: switching ? null : () => select(mode),
                              child: Padding(
                                padding: const EdgeInsets.all(16),
                                child: Column(
                                  crossAxisAlignment: CrossAxisAlignment.start,
                                  children: [
                                    Row(
                                      mainAxisAlignment:
                                          MainAxisAlignment.spaceBetween,
                                      children: [
                                        Text(
                                          mode.label,
                                          style: TextStyle(
                                            fontSize: 18,
                                            fontWeight: FontWeight.w800,
                                            color: currentMode == mode
                                                ? t.primaryInk
                                                : t.ink,
                                          ),
                                        ),
                                        Icon(
                                          currentMode == mode
                                              ? Icons.check_circle
                                              : Icons.circle_outlined,
                                          size: 20,
                                          color: currentMode == mode ? t.primary : t.faint,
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
                                    Text(
                                      currentMode == mode
                                          ? '当前使用'
                                          : switching
                                              ? '正在切换…'
                                              : '点击切换',
                                      style: TextStyle(fontSize: 12, color: t.dim),
                                    ),
                                  ],
                                ),
                              ),
                            ),
                          ),
                        ),
                      ),
                    ],
                  ],
                ),
                if (error != null) ...[
                  const SizedBox(height: 14),
                  Align(
                    alignment: Alignment.centerLeft,
                    child: Text(
                      error!,
                      key: const Key('work-mode-error'),
                      style: TextStyle(fontSize: 12, color: t.danger),
                    ),
                  ),
                ],
              ],
            ),
          ),
          actions: [
            TextButton(
              key: const Key('work-mode-dialog-close'),
              onPressed: switching ? null : () => Navigator.pop(dialogContext),
              child: const Text('关闭'),
            ),
          ],
        );
      },
    ),
  );
}
