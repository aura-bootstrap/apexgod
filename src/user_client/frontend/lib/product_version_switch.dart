import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';

import 'theme.dart';

/// 热重载 debug 产物位于 `<repo>/src/<端>/frontend/build/.../Debug/`，发布根的
/// v2/ 兄弟目录不存在；仅 debug 回退到同仓 frontend_v2 的构建产物。
String? debugV2ExecutableFor(String v3Executable) {
  if (!kDebugMode) return null;
  const needle = r'\frontend\build\';
  final index = v3Executable.toLowerCase().indexOf(needle);
  if (index < 0) return null;
  final sibling = v3Executable.replaceRange(
    index,
    index + needle.length,
    r'\frontend_v2\build\',
  );
  return File(sibling).existsSync() ? sibling : null;
}

typedef ProductVersionSwitchHandler = Future<String?> Function(
  String targetVersion,
);

Future<String?> switchProductVersion({
  required String currentVersion,
  required String targetVersion,
  required Future<bool> Function() refreshRunState,
  required bool Function() hasActiveTasks,
  required Future<void> Function() launchTarget,
  required Future<void> Function() closeCurrent,
}) async {
  if (currentVersion == targetVersion) return null;
  final bool stateConfirmed;
  try {
    stateConfirmed = await refreshRunState();
  } catch (_) {
    return '无法确认任务状态，请恢复引擎连接后重试。';
  }
  if (!stateConfirmed) return '无法确认任务状态，请恢复引擎连接后重试。';
  if (hasActiveTasks()) {
    return '当前有运行中或排队的任务，请先停止或等待完成后再切换。';
  }
  try {
    await launchTarget();
  } catch (error) {
    return '启动 ${targetVersion.toUpperCase()} 失败：$error';
  }
  await closeCurrent();
  return null;
}

class ProductVersionCapsule extends StatelessWidget {
  final String currentVersion;
  final ProductVersionSwitchHandler onSwitch;

  const ProductVersionCapsule({
    super.key,
    required this.currentVersion,
    required this.onSwitch,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Material(
      key: const Key('status-version-capsule'),
      color: t.primarySoft.withValues(alpha: .45),
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const Key('status-version-switch'),
        onTap: () => showProductVersionDialog(
          context,
          currentVersion: currentVersion,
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
                  key: const Key('status-version-badge'),
                  padding: const EdgeInsets.symmetric(
                    horizontal: 7,
                    vertical: 4,
                  ),
                  decoration: BoxDecoration(
                    color: t.primary,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text(
                    currentVersion.toUpperCase(),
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
                  '产品版本',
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

void showProductVersionDialog(
  BuildContext context, {
  required String currentVersion,
  required ProductVersionSwitchHandler onSwitch,
}) {
  var switching = false;
  String? error;
  showDialog<void>(
    context: context,
    barrierDismissible: false,
    builder: (dialogContext) => StatefulBuilder(
      builder: (context, setDialogState) {
        final t = context.tokens;
        Future<void> select(String version) async {
          if (switching || version == currentVersion) return;
          setDialogState(() {
            switching = true;
            error = null;
          });
          final failure = await onSwitch(version);
          if (!dialogContext.mounted) return;
          setDialogState(() {
            switching = false;
            error = failure;
          });
        }

        return AlertDialog(
          key: const Key('product-version-dialog'),
          title: const Text('切换产品版本'),
          content: SizedBox(
            width: 420,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Row(
                  children: [
                    for (final version in const ['v2', 'v3']) ...[
                      if (version == 'v3') const SizedBox(width: 12),
                      Expanded(
                        child: SizedBox(
                          height: 112,
                          child: Material(
                            color: currentVersion == version
                                ? t.primarySoft
                                : t.surface,
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(12),
                              side: BorderSide(
                                color: currentVersion == version
                                    ? t.primary
                                    : t.border,
                                width: currentVersion == version ? 1.5 : 1,
                              ),
                            ),
                            child: InkWell(
                              key: Key('product-version-$version'),
                              borderRadius: BorderRadius.circular(12),
                              onTap: switching ? null : () => select(version),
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
                                          version.toUpperCase(),
                                          style: TextStyle(
                                            fontSize: 22,
                                            fontWeight: FontWeight.w800,
                                            color: currentVersion == version
                                                ? t.primaryInk
                                                : t.ink,
                                          ),
                                        ),
                                        Icon(
                                          currentVersion == version
                                              ? Icons.check_circle
                                              : Icons.circle_outlined,
                                          size: 20,
                                          color: currentVersion == version
                                              ? t.primary
                                              : t.faint,
                                        ),
                                      ],
                                    ),
                                    const SizedBox(height: 12),
                                    Text(
                                      currentVersion == version
                                          ? '当前使用'
                                          : switching
                                              ? '正在切换…'
                                              : '点击切换',
                                      style: TextStyle(
                                        fontSize: 12,
                                        color: t.dim,
                                      ),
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
                      key: const Key('product-version-error'),
                      style: TextStyle(fontSize: 12, color: t.danger),
                    ),
                  ),
                ],
              ],
            ),
          ),
          actions: [
            TextButton(
              key: const Key('product-version-dialog-close'),
              onPressed: switching ? null : () => Navigator.pop(dialogContext),
              child: const Text('关闭'),
            ),
          ],
        );
      },
    ),
  );
}
