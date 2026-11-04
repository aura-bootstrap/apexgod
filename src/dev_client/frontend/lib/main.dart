import 'dart:io';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_shell.dart';
import 'app_state.dart';
import 'engine_client.dart';
import 'error_widget_capture.dart';
import 'pages/generation_page.dart';
import 'pages/run_page.dart';
import 'pages/tasks_page.dart';
import 'pages/templates_page.dart';
import 'pages/versions_page.dart';
import 'product_version_switch.dart';
import 'settings.dart';
import 'theme.dart';
import 'widgets/top_toast.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  installErrorWidgetCapture();
  await windowManager.ensureInitialized();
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
      themeMode: ThemeMode.light,
      home: const Root(),
    );
  }
}

class Root extends StatefulWidget {
  final EngineClient? engineClient;
  final bool startSidecar;
  final bool enablePolling;
  const Root({
    super.key,
    this.engineClient,
    this.startSidecar = true,
    this.enablePolling = true,
  });

  @override
  State<Root> createState() => _RootState();
}

class _RootState extends State<Root> with WindowListener {
  late final EngineClient client;
  late final AppState state;
  String nav = 'tasks';
  String? bootError;
  bool booting = true;
  bool closing = false;

  @override
  void initState() {
    super.initState();
    if (widget.startSidecar) {
      windowManager.addListener(this);
      windowManager.setPreventClose(true);
    }
    client = widget.engineClient ?? EngineClient();
    state = AppState(client, enablePolling: widget.enablePolling);
    state.onOpenTask = (_) {
      if (mounted) setState(() => nav = 'run');
    };
    state.onErrorToast = (message) {
      if (mounted) TopToast.show(context, message, error: true);
    };
    _boot();
  }

  Future<void> _boot() async {
    setState(() {
      booting = true;
      bootError = null;
    });
    try {
      if (widget.startSidecar) {
        final executable = File(Platform.resolvedExecutable);
        final engineExe = '${executable.parent.path}${Platform.pathSeparator}fengshen-engine.exe';
        await client.start(engineExe, appVersion: kAppVersion);
      }
      await state.init();
    } catch (error) {
      bootError = '$error';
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
    if (!widget.startSidecar || closing) return;
    closing = true;
    try {
      final subscriptionsClosed = state.close();
      await client.dispose();
      await subscriptionsClosed;
      state.dispose();
    } finally {
      await windowManager.setPreventClose(false);
      await windowManager.close();
    }
  }

  @override
  void dispose() {
    if (widget.startSidecar) windowManager.removeListener(this);
    if (!closing) {
      state.dispose();
      client.dispose();
    }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (booting) {
      return const Scaffold(body: Center(child: CircularProgressIndicator()));
    }
    if (bootError != null) {
      return Scaffold(
        body: Center(
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            Icon(Icons.error_outline, size: 44, color: t.danger),
            const SizedBox(height: 14),
            Text('V3 sidecar 启动失败', style: TextStyle(fontSize: 17, fontWeight: FontWeight.w700, color: t.ink)),
            Padding(
              padding: const EdgeInsets.all(20),
              child: Text(bootError!, textAlign: TextAlign.center, style: TextStyle(fontSize: 12.5, color: t.dim)),
            ),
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
          'templates' => TemplatesPage(state: state),
          'generation' => GenerationPage(state: state),
          'versions' => VersionsPage(state: state),
          _ => TasksPage(state: state),
        };
        return AppShell(
          state: state,
          currentNav: nav,
          onNav: (id) {
            setState(() => nav = id);
            if (id == 'tasks' || id == 'run') {
              state.refreshTasks().catchError((_) {});
            }
            if (id == 'templates' || id == 'generation' || id == 'versions') {
              state.refreshTemplates().catchError((_) {});
            }
          },
          onSwitchProductVersion: _switchProductVersion,
          child: page,
        );
      },
    );
  }
}
