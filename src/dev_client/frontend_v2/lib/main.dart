import 'dart:io';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_shell.dart';
import 'app_state.dart';
import 'engine_client.dart';
import 'error_widget_capture.dart';
import 'models.dart';
import 'pages/config_page.dart';
import 'pages/run_page.dart';
import 'pages/tasks_page.dart';
import 'pages/versions_page.dart';
import 'product_version_switcher.dart';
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
  final mode = await UiSettings.loadThemeMode();
  runApp(FengshenApp(initialMode: mode));
}

class FengshenApp extends StatelessWidget {
  final ThemeMode initialMode;
  const FengshenApp({super.key, required this.initialMode});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: '峰神引擎 · 切片生成器(开发版)',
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
  final ProductVersionSwitcher Function(AppState state)? versionSwitcherFactory;
  const Root({
    super.key,
    required this.themeMode,
    required this.onCycleTheme,
    this.versionSwitcherFactory,
  });

  @override
  State<Root> createState() => _RootState();
}

class _RootState extends State<Root> {
  late final EngineClient client;
  late final AppState state;
  late final ProductVersionSwitcher versionSwitcher;
  String nav = 'tasks';
  String? bootError;
  bool booting = true;
  String bootStep = '';
  // ffmpeg 引导框:仅在相位「进入 failed」时弹一次;框开着不重复弹
  String _lastFFPhase = '';
  bool _ffHelpOpen = false;

  @override
  void initState() {
    super.initState();
    client = EngineClient();
    state = AppState(client);
    versionSwitcher =
        widget.versionSwitcherFactory?.call(state) ??
        ProductVersionSwitcher(
          refreshRunState: () => state.refreshRunState(propagateError: true),
          hasActiveWork: () =>
              state.running ||
              state.activeTaskIds.isNotEmpty ||
              state.queuedCount > 0,
          closeApplication: windowManager.close,
        );
    // 任务页点卡片/立即运行 → 跳到运行页看详情
    state.onOpenTask = (_) => setState(() => nav = 'run');
    // 运行级失败 → Toast 提示
    state.onErrorToast = (msg) {
      if (mounted) TopToast.show(context, msg, error: true);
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
    showFFmpegHelpDialog(
      context,
      state,
    ).whenComplete(() => _ffHelpOpen = false);
  }

  Future<void> _boot() async {
    setState(() {
      booting = true;
      bootError = null;
      bootStep = '正在启动引擎…';
    });
    try {
      // V2 UI 位于发布根 v2/，V2 引擎固定在发布根目录。
      final engineExe = releaseRootExecutable(
        Platform.resolvedExecutable,
        'fengshen-engine-v2.exe',
      );
      await client.start(engineExe);
      // ffmpeg 检查/安装由引擎后台静默推进(状态条呈现),启动不再阻塞
      await state.init();
    } catch (e) {
      bootError = '$e';
    }
    if (mounted) setState(() => booting = false);
  }

  @override
  void dispose() {
    state.removeListener(_onFFmpegPhase);
    client.dispose();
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
              Text(bootStep, style: TextStyle(fontSize: 12.5, color: t.dim)),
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
              Text(
                '引擎启动失败',
                style: TextStyle(
                  fontSize: 17,
                  fontWeight: FontWeight.w700,
                  color: t.ink,
                ),
              ),
              const SizedBox(height: 8),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 60),
                child: Text(
                  bootError!,
                  textAlign: TextAlign.center,
                  style: TextStyle(fontSize: 12.5, color: t.dim),
                ),
              ),
              const SizedBox(height: 18),
              FilledButton(onPressed: _boot, child: const Text('重试')),
            ],
          ),
        ),
      );
    }
    return AnimatedBuilder(
      animation: state,
      builder: (context, _) {
        final page = switch (nav) {
          'run' => RunPage(state: state),
          'tasks' => TasksPage(state: state),
          'versions' => VersionsPage(
            key: const ValueKey('versions'),
            state: state,
          ),
          _ => ConfigPageView(
            key: const ValueKey('config-workspace'),
            state: state,
            page: configPages.firstWhere((p) => p.navId == nav),
            onNavigate: (id) => setState(() => nav = id),
          ),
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
          onVersionSwitch: versionSwitcher.switchTo,
          child: page,
        );
      },
    );
  }
}
