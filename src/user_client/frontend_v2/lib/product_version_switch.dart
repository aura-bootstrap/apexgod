import 'dart:io';

import 'package:flutter/foundation.dart';

import 'app_state.dart';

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

/// V2 独立 UI 位于发布根目录的 v2/ 子目录。
String releaseRootForV2Executable(String executablePath) =>
    File(executablePath).parent.parent.path;

String v2EngineExecutableFor(String executablePath) =>
    '${releaseRootForV2Executable(executablePath)}\\fengshen-engine-v2.exe';

String v3ExecutableForV2(String executablePath) =>
    '${releaseRootForV2Executable(executablePath)}\\fengshen-slicer-ui.exe';

class V3LaunchRequest {
  final String executablePath;
  final String workingDirectory;
  final ProcessStartMode mode;

  const V3LaunchRequest({
    required this.executablePath,
    required this.workingDirectory,
    this.mode = ProcessStartMode.detached,
  });
}

typedef V3Launcher = Future<void> Function(V3LaunchRequest request);
typedef CloseApplication = Future<void> Function();

class ProductVersionSwitchException implements Exception {
  final String message;
  const ProductVersionSwitchException(this.message);

  @override
  String toString() => message;
}

/// 产品版本切换编排。进程启动与关窗均可注入，widget test 不会拉起真实进程。
class ProductVersionSwitcher {
  final AppState state;
  final String currentExecutable;
  final V3Launcher launchV3;
  final CloseApplication closeApplication;

  ProductVersionSwitcher({
    required this.state,
    required this.closeApplication,
    String? currentExecutable,
    V3Launcher? launchV3,
  }) : currentExecutable = currentExecutable ?? Platform.resolvedExecutable,
       launchV3 = launchV3 ?? _launchV3Detached;

  /// 选择当前 V2 是无操作；选择 V3 必须先刷新运行状态再决定能否切换。
  Future<void> select(String version) async {
    if (version == 'v2') return;
    if (version != 'v3') {
      throw const ProductVersionSwitchException('未知产品版本');
    }

    try {
      await state.refreshRunState(propagateError: true);
    } catch (_) {
      throw const ProductVersionSwitchException(
        '无法确认任务状态，请恢复引擎连接后重试；已保留当前 V2',
      );
    }
    if (state.running || state.queuedCount > 0) {
      throw const ProductVersionSwitchException(
        '当前有运行中或排队任务，请等待任务完成或停止任务后再切换到 V3',
      );
    }

    var target = v3ExecutableForV2(currentExecutable);
    if (!File(target).existsSync()) {
      final sibling = debugV3ExecutableFor(currentExecutable);
      if (sibling == null) {
        throw const ProductVersionSwitchException(
          '未找到 V3 程序 fengshen-slicer-ui.exe，已保留当前 V2',
        );
      }
      target = sibling;
    }

    try {
      await launchV3(
        V3LaunchRequest(
          executablePath: target,
          workingDirectory: File(target).parent.path,
        ),
      );
    } catch (_) {
      throw const ProductVersionSwitchException('V3 启动失败，请检查程序是否可用；已保留当前 V2');
    }

    // 只有 V3 已成功拉起才走原有关窗 teardown，失败时 V2 引擎和 UI 均保留。
    await closeApplication();
  }

  static Future<void> _launchV3Detached(V3LaunchRequest request) async {
    await Process.start(
      request.executablePath,
      const [],
      workingDirectory: request.workingDirectory,
      mode: request.mode,
    );
  }
}
