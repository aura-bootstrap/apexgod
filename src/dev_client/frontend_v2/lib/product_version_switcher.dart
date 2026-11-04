import 'dart:io';

import 'package:flutter/foundation.dart';

/// 热重载 debug 产物位于 `<repo>/src/<端>/frontend_v2/build/.../Debug/`，发布根
/// 没有 fengshen-slicer-ui.exe；仅 debug 回退到同仓 frontend 的构建产物。
String? debugV3ExecutableFor(String v2Executable) {
  if (!kDebugMode) return null;
  const needle = r'\frontend_v2\build\';
  final index = v2Executable.toLowerCase().indexOf(needle);
  if (index < 0) return null;
  final sibling = v2Executable.replaceRange(
    index,
    index + needle.length,
    r'\frontend\build\',
  );
  return File(sibling).existsSync() ? sibling : null;
}

/// V2 UI 位于发布根目录的 v2/ 子目录；引擎与 V3 UI 均位于发布根目录。
String releaseRootExecutable(String currentExecutable, String fileName) {
  final releaseRoot = File(currentExecutable).absolute.parent.parent;
  return '${releaseRoot.path}${Platform.pathSeparator}$fileName';
}

typedef VersionProcessLauncher =
    Future<void> Function(String executablePath, String workingDirectory);

/// 产品版本切换流程。进程与关窗均可注入，widget test 不会触碰真实进程。
class ProductVersionSwitcher {
  final String Function() currentExecutablePath;
  final Future<void> Function() refreshRunState;
  final bool Function() hasActiveWork;
  final Future<void> Function() closeApplication;
  final Future<bool> Function(String path) fileExists;
  final VersionProcessLauncher launchProcess;

  ProductVersionSwitcher({
    required this.refreshRunState,
    required this.hasActiveWork,
    required this.closeApplication,
    String Function()? currentExecutablePath,
    Future<bool> Function(String path)? fileExists,
    VersionProcessLauncher? launchProcess,
  }) : currentExecutablePath =
           currentExecutablePath ?? (() => Platform.resolvedExecutable),
       fileExists = fileExists ?? ((path) => File(path).exists()),
       launchProcess = launchProcess ?? _launchDetached;

  /// 返回 null 表示当前版本无操作或切换成功；非 null 为可直接展示的中文错误。
  Future<String?> switchTo(String version) async {
    if (version == 'v2') return null;
    if (version != 'v3') return '不支持的产品版本：$version';

    try {
      await refreshRunState();
    } catch (e) {
      return '刷新运行状态失败，未切换到 V3：$e';
    }
    if (hasActiveWork()) {
      return '当前有运行中或排队任务，请等待任务完成或暂停后再切换到 V3。';
    }

    var target = releaseRootExecutable(
      currentExecutablePath(),
      'fengshen-slicer-ui.exe',
    );
    if (!await fileExists(target)) {
      final sibling = debugV3ExecutableFor(currentExecutablePath());
      if (sibling == null) {
        return '未找到 V3 程序：$target，已保留 V2。';
      }
      target = sibling;
    }
    try {
      await launchProcess(target, File(target).parent.absolute.path);
    } catch (e) {
      return 'V3 启动失败：$e，已保留 V2。';
    }

    // 仅在新进程启动成功后走原有关窗流程；Root.dispose 会同步 teardown V2 引擎。
    await closeApplication();
    return null;
  }

  static Future<void> _launchDetached(
    String executablePath,
    String workingDirectory,
  ) async {
    await Process.start(
      executablePath,
      const [],
      workingDirectory: workingDirectory,
      mode: ProcessStartMode.detached,
    );
  }
}
