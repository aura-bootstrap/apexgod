import 'dart:io';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_shell.dart';
import 'app_state.dart';
import 'cardkey.dart';
import 'engine_client.dart';
import 'error_widget_capture.dart';
import 'pages/run_page.dart';
import 'pages/tasks_page.dart';
import 'product_version_switch.dart';
import 'settings.dart';
import 'theme.dart';
import 'widgets/ffmpeg_help_dialog.dart';
import 'widgets/top_toast.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  installErrorWidgetCapture();
  await windowManager.ensureInitialized();
  // 隐藏原生标题栏(主题融合由 AppShell 的自定义标题栏接管)
  await windowManager.setTitleBarStyle(
    TitleBarStyle.hidden,
    windowButtonVisibility: false,
  );
  await windowManager.setPreventClose(true);
  final mode = await UiSettings.loadThemeMode();
  runApp(FengshenApp(initialMode: mode));
}

class FengshenApp extends StatelessWidget {
  final ThemeMode initialMode;
  const FengshenApp({super.key, required this.initialMode});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: '峰神引擎 · 切片生成器(用户版)',
      debugShowCheckedModeBanner: false,
      theme: buildAppTheme(),
      themeMode: ThemeMode.light, // 永久浅色(用户指定;暗色 token 保留备用)
      home: Root(themeMode: initialMode, onCycleTheme: () {}),
    );
  }
}

class Root extends StatefulWidget {
  final ThemeMode themeMode;
  final VoidCallback onCycleTheme;
  const Root({super.key, required this.themeMode, required this.onCycleTheme});

  @override
  State<Root> createState() => _RootState();
}

class _RootState extends State<Root> with WindowListener {
  late final EngineClient client;
  late final AppState state;
  String nav = 'tasks';
  String? bootError;
  bool booting = true;
  bool _closing = false;
  String bootStep = '';
  // ffmpeg 引导框:仅在相位「进入 failed」时弹一次;框开着不重复弹
  String _lastFFPhase = '';
  bool _ffHelpOpen = false;

  @override
  void initState() {
    super.initState();
    windowManager.addListener(this);
    client = EngineClient();
    state = AppState(client);
    // 任务页点卡片/立即运行 → 跳到运行页看详情
    state.onOpenTask = (_) => setState(() => nav = 'run');
    // 运行级失败(授权过期/参数下发失败)→ Toast 中文自救提示(需求 12.3)
    state.onErrorToast = (msg) {
      if (mounted) TopToast.show(context, cardkeyHint(msg), error: true);
    };
    state.addListener(_onFFmpegPhase);
    _boot();
  }

  /// ffmpeg 状态机进入 failed(自动安装最终不成功)→ 屏幕中央弹引导框。
  /// 框内「已安装」重新检查后仍未就绪:框不消失(由框自身监听维持);
  /// 用户关掉框后从状态条徽标再重试,再次 failed 会重新弹。
  void _onFFmpegPhase() {
    final ph = state.ffmpegPhase;
    final enteredFailed = ph == 'failed' && _lastFFPhase != 'failed';
    _lastFFPhase = ph;
    if (!enteredFailed || _ffHelpOpen || !mounted) return;
    _ffHelpOpen = true;
    showFFmpegHelpDialog(context, state)
        .whenComplete(() => _ffHelpOpen = false);
  }

  Future<void> _boot() async {
    setState(() {
      booting = true;
      bootError = null;
      bootStep = '正在启动引擎…';
    });
    try {
      // 引擎 exe 与 Flutter exe 同目录(发布包结构)
      final engineExe =
          '${File(Platform.resolvedExecutable).parent.path}\\fengshen-engine.exe';
      await client.start(engineExe, appVersion: kAppVersion);
      // ffmpeg 检查/安装由引擎后台静默推进(状态条呈现),启动不再阻塞
      await state.init();
    } catch (e) {
      bootError = '$e';
    }
    if (mounted) setState(() => booting = false);
  }

  Future<String?> _switchProductVersion(String targetVersion) {
    return switchProductVersion(
      currentVersion: 'v3',
      targetVersion: targetVersion,
      refreshRunState: state.refreshRunState,
      hasActiveTasks: () =>
          state.running || state.activeTaskIds.isNotEmpty || state.queuedCount > 0,
      launchTarget: () async {
        final executable = File(Platform.resolvedExecutable);
        final target = File(
          '${executable.parent.path}${Platform.pathSeparator}v2${Platform.pathSeparator}fengshen-slicer-ui.exe',
        );
        var targetPath = target.path;
        if (!await target.exists()) {
          final sibling = debugV2ExecutableFor(executable.path);
          if (sibling == null) {
            throw StateError('未找到 V2 程序，请重新安装完整客户端。');
          }
          targetPath = sibling;
        }
        await Process.start(
          targetPath,
          const [],
          workingDirectory: File(targetPath).parent.path,
          mode: ProcessStartMode.detached,
        );
      },
      closeCurrent: onWindowClose,
    );
  }

  @override
  Future<void> onWindowClose() async {
    if (_closing) return;
    _closing = true;
    final activityStopped = state.shutdown();
    // 空闲 SSE 的取消可能永不完成，先终止引擎并做有界等待。
    await client.dispose();
    await activityStopped;
    await windowManager.setPreventClose(false);
    await windowManager.close();
  }

  @override
  void dispose() {
    windowManager.removeListener(this);
    state.removeListener(_onFFmpegPhase);
    state.dispose();
    client.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (booting) {
      return Scaffold(
        body: Center(
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            const CircularProgressIndicator(),
            const SizedBox(height: 16),
            Text(bootStep, style: TextStyle(fontSize: 12.5, color: t.dim)),
          ]),
        ),
      );
    }
    if (bootError != null) {
      return Scaffold(
        body: Center(
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            Icon(Icons.error_outline, size: 44, color: t.danger),
            const SizedBox(height: 14),
            Text('引擎启动失败',
                style: TextStyle(
                    fontSize: 17, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(height: 8),
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 60),
              child: Text(bootError!,
                  textAlign: TextAlign.center,
                  style: TextStyle(fontSize: 12.5, color: t.dim)),
            ),
            const SizedBox(height: 18),
            FilledButton(onPressed: _boot, child: const Text('重试')),
          ]),
        ),
      );
    }
    return AnimatedBuilder(
      animation: state,
      builder: (context, _) {
        final page = switch (nav) {
          'run' => RunPage(state: state),
          _ => TasksPage(state: state),
        };
        return AppShell(
          state: state,
          currentNav: nav,
          // 切页兜底同步:任务/运行页进度除 SSE 实时刷新外,切入时再对一次账
          onNav: (id) {
            setState(() => nav = id);
            if (id == 'tasks' || id == 'run') {
              state.refreshTasks();
              state.refreshRunState();
            }
          },
          themeMode: widget.themeMode,
          onCycleTheme: widget.onCycleTheme,
          onSwitchProductVersion: _switchProductVersion,
          child: page,
        );
      },
    );
  }
}
