import 'dart:io';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'engine_bootstrap.dart';
import 'deps_check.dart';
import 'error_widget_capture.dart';
import 'modes/ai/ai_root.dart';
import 'modes/traditional/traditional_root.dart';
import 'settings.dart';
import 'theme.dart';
import 'work_mode.dart';

/// 合并单程序的对外版本号(引擎 -app-version 上报;授权服务端据此路由配置版本线)。
const kMergedAppVersion = '3.5.0';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  installErrorWidgetCapture();
  await windowManager.ensureInitialized();
  await windowManager.waitUntilReadyToShow(
    const WindowOptions(
      size: Size(1180, 760),
      minimumSize: Size(900, 600),
      titleBarStyle: TitleBarStyle.hidden,
      windowButtonVisibility: false,
    ),
    () async {
      await windowManager.show();
      await windowManager.focus();
    },
  );
  final themeMode = await UiSettings.loadThemeMode();
  final themeColor = await UiSettings.loadThemeColor();
  final workMode = await UiSettings.loadWorkMode();
  runApp(FengshenApp(
    initialThemeMode: themeMode,
    initialThemeColor: themeColor,
    initialWorkMode: workMode,
  ));
}

class FengshenApp extends StatefulWidget {
  final ThemeMode initialThemeMode;
  final ThemeColor initialThemeColor;
  final WorkMode initialWorkMode;
  const FengshenApp({
    super.key,
    required this.initialThemeMode,
    this.initialThemeColor = ThemeColor.purple,
    required this.initialWorkMode,
  });

  @override
  State<FengshenApp> createState() => _FengshenAppState();
}

class _FengshenAppState extends State<FengshenApp> {
  late ThemeMode _themeMode;
  late ThemeColor _themeColor;

  @override
  void initState() {
    super.initState();
    _themeMode = widget.initialThemeMode;
    _themeColor = widget.initialThemeColor;
  }

  void _cycleTheme() {
    final next = _themeMode == ThemeMode.dark ? ThemeMode.light : ThemeMode.dark;
    setState(() => _themeMode = next);
    UiSettings.saveThemeMode(next);
  }

  void _changeThemeColor(ThemeColor color) {
    if (_themeColor == color) return;
    setState(() => _themeColor = color);
    UiSettings.saveThemeColor(color);
  }

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: '峰神引擎 · 切片生成器(用户版)',
      debugShowCheckedModeBanner: false,
      theme: buildAppTheme(_themeColor),
      darkTheme: buildAppDarkTheme(_themeColor),
      themeMode: _themeMode,
      home: MergedRoot(
        initialWorkMode: widget.initialWorkMode,
        themeMode: _themeMode,
        themeColor: _themeColor,
        onCycleTheme: _cycleTheme,
        onThemeColorChanged: _changeThemeColor,
      ),
    );
  }
}

/// 合并根:单一引擎进程 + 单一窗口 + 进程内换根视图。
///
/// - 持有唯一的 [EngineBootstrap](引擎只拉起一次,PORT/TOKEN 握手一次);
/// - 持有窗口生命周期(WindowListener):关窗时先优雅拆卸当前根再杀引擎;
/// - [currentMode] 决定渲染 [TraditionalRoot] 还是 [AiRoot];换模式 = setState 换根,
///   不新建进程、不重载、不重建窗口(需求 1.1/1.2)。
class MergedRoot extends StatefulWidget {
  final WorkMode initialWorkMode;
  final ThemeMode themeMode;
  final ThemeColor themeColor;
  final VoidCallback? onCycleTheme;
  final ValueChanged<ThemeColor>? onThemeColorChanged;
  const MergedRoot({
    super.key,
    required this.initialWorkMode,
    this.themeMode = ThemeMode.light,
    this.themeColor = ThemeColor.purple,
    this.onCycleTheme,
    this.onThemeColorChanged,
  });

  @override
  State<MergedRoot> createState() => _MergedRootState();
}

class _MergedRootState extends State<MergedRoot> with WindowListener {
  final EngineBootstrap bootstrap = EngineBootstrap();
  late WorkMode currentMode;
  bool booting = true;
  String? bootError;
  bool closing = false;
  // 当前活动根注册的优雅拆卸回调(换根时由新根覆盖;关窗时调用)。
  Future<void> Function()? _activeTeardown;

  @override
  void initState() {
    super.initState();
    currentMode = widget.initialWorkMode;
    windowManager.addListener(this);
    windowManager.setPreventClose(true);
    _boot();
  }

  void _registerTeardown(Future<void> Function() teardown) =>
      _activeTeardown = teardown;

  Future<void> _boot() async {
    setState(() {
      booting = true;
      bootError = null;
    });
    try {
      // 引擎 exe 与 Flutter exe 同目录(发布包结构)
      final exeDir = File(Platform.resolvedExecutable).parent.path;
      final engineExe = '$exeDir${Platform.pathSeparator}fengshen-engine.exe';
      await bootstrap.start(engineExe, appVersion: kMergedAppVersion);
      // 引擎默认 AI 模式;对齐到上次的工作模式(setMode 幂等)。
      await bootstrap.setMode(widget.initialWorkMode.wire);
    } catch (e) {
      bootError = '$e';
    }
    if (mounted) setState(() => booting = false);
  }

  /// 引擎进程内换模式 + 换根 + 落盘(门禁由离开的根在调用前把关,需求 4.1)。
  Future<String?> _switchWorkMode(WorkMode target) async {
    if (target == currentMode) return null;
    try {
      await bootstrap.setMode(target.wire);
    } catch (e) {
      return '切换工作模式失败：$e';
    }
    if (mounted) setState(() => currentMode = target);
    await UiSettings.saveWorkMode(target);
    return null;
  }

  /// 依赖检查:经当前唯一引擎进程内的 /api/deps/check(SSE)按目标模式并发探测。
  /// 引擎只拉起一次,切换模式不换进程(需求 3.1/3.5)。
  Stream<DepsFrame> _checkDeps(WorkMode target) =>
      bootstrap.checkDeps(target.wire);

  @override
  Future<void> onWindowClose() async {
    if (closing) return;
    closing = true;
    try {
      await _activeTeardown?.call(); // 先关当前根 SSE/http
      await bootstrap.dispose(); // 再杀引擎
    } finally {
      await windowManager.setPreventClose(false);
      await windowManager.close();
    }
  }

  @override
  void dispose() {
    windowManager.removeListener(this);
    bootstrap.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (booting) {
      return Scaffold(
        body: Center(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              const CircularProgressIndicator(),
              const SizedBox(height: 16),
              Text('正在启动引擎…',
                  style: TextStyle(fontSize: 12.5, color: t.dim)),
            ],
          ),
        ),
      );
    }
    if (bootError != null) {
      return Scaffold(
        body: Center(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(Icons.error_outline, size: 44, color: t.danger),
              const SizedBox(height: 14),
              Text('引擎启动失败',
                  style: TextStyle(
                      fontSize: 17,
                      fontWeight: FontWeight.w700,
                      color: t.ink)),
              const SizedBox(height: 8),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 60),
                child: Text(bootError!,
                    textAlign: TextAlign.center,
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
              ),
              const SizedBox(height: 18),
              FilledButton(onPressed: _boot, child: const Text('重试')),
            ],
          ),
        ),
      );
    }
    return currentMode == WorkMode.traditional
        ? TraditionalRoot(
            key: const ValueKey('traditional-root'),
            bootstrap: bootstrap,
            onSwitchWorkMode: _switchWorkMode,
            onRegisterTeardown: _registerTeardown,
            onCheckDeps: _checkDeps,
            themeMode: widget.themeMode,
            themeColor: widget.themeColor,
            onCycleTheme: widget.onCycleTheme,
            onThemeColorChanged: widget.onThemeColorChanged,
          )
        : AiRoot(
            key: const ValueKey('ai-root'),
            bootstrap: bootstrap,
            onSwitchWorkMode: _switchWorkMode,
            onRegisterTeardown: _registerTeardown,
            onCheckDeps: _checkDeps,
            themeMode: widget.themeMode,
            themeColor: widget.themeColor,
            onCycleTheme: widget.onCycleTheme,
            onThemeColorChanged: widget.onThemeColorChanged,
          );
  }
}
