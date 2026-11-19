import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_shell.dart';
import 'app_state.dart';
import 'operations/assets.dart';
import 'operations/billing.dart';
import 'operations/catalog.dart';
import 'operations/client_ops.dart';
import 'operations/model_center.dart';
import 'operations/release.dart';
import 'pages/assets_page.dart';
import 'pages/clients_page.dart';
import 'pages/history_page.dart';
import 'pages/model_center_page.dart';
import 'pages/overview_page.dart';
import 'pages/release_page.dart';
import 'pages/server_page.dart';
import 'services/preflight.dart';
import 'settings.dart';
import 'theme.dart';
import 'widgets/common.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  await windowManager.ensureInitialized();
  await windowManager.setTitle(kAppDisplayName);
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
  late final AppState app;
  app = AppState(
    dataRoot: resolveDataRoot(),
    preflight: DefaultPreflightService(settingsSource: () => app.settings),
  );
  registerBillingAdapters(app);
  registerClientOperations(app);
  registerModelCenterAdapters(app);
  registerAssetsAdapters(app);
  registerReleaseAdapters(app);
  await app.init();
  runApp(BuildManagerApp(app: app));
}

/// 免登录入口:启动直接进入构建管理主壳(需求 1.1)。
class BuildManagerApp extends StatelessWidget {
  final AppState app;
  const BuildManagerApp({super.key, required this.app});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: kAppDisplayName,
      debugShowCheckedModeBanner: false,
      locale: const Locale('zh', 'CN'),
      theme: buildAppTheme(),
      themeMode: ThemeMode.light,
      home: _Home(app: app),
    );
  }
}

class _Home extends StatefulWidget {
  final AppState app;
  const _Home({required this.app});

  @override
  State<_Home> createState() => _HomeState();
}

class _HomeState extends State<_Home> with WindowListener {
  int _navIndex = 0;
  bool _closing = false;

  late final List<Widget> _pages = [
    OverviewPage(app: widget.app),
    ServerPage(app: widget.app),
    ClientsPage(app: widget.app),
    ModelCenterPage(app: widget.app),
    AssetsPage(app: widget.app),
    ReleasePage(app: widget.app),
    HistoryPage(app: widget.app),
  ];

  @override
  void initState() {
    super.initState();
    windowManager.addListener(this);
    windowManager.setPreventClose(true);
  }

  @override
  void dispose() {
    windowManager.removeListener(this);
    super.dispose();
  }

  @override
  void onWindowClose() async {
    if (_closing) return;
    final app = widget.app;
    final tasks = app.tasks.activeTasks;
    final sessions = app.sessions.activeSessions;
    if (tasks.isEmpty && sessions.isEmpty) {
      await windowManager.destroy();
      return;
    }
    _closing = true;
    final choice = await showDialog<String>(
      context: context,
      builder: (dialogContext) => AlertDialog(
        title: const Text(
          '仍有运行中的任务或会话',
          style: TextStyle(fontSize: 16, fontWeight: FontWeight.w700),
        ),
        content: SizedBox(
          width: 480,
          child: SingleChildScrollView(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                const Text(
                  '关闭前请选择处理方式;保留的会话进程不会自动终止,下次启动将标记为未接管。',
                  style: TextStyle(fontSize: 12.5, height: 1.5),
                ),
                const SizedBox(height: 10),
                for (final task in tasks)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 4),
                    child: Text(
                      '任务: ${operationById(task.operationId)?.title ?? task.operationId} · ${task.target}',
                      style: const TextStyle(fontSize: 12.5),
                    ),
                  ),
                for (final session in sessions)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 4),
                    child: Text(
                      '会话: ${sessionKindLabel(session.kind)} · ${session.target} · PID ${session.rootPid ?? '—'}',
                      style: const TextStyle(fontSize: 12.5),
                    ),
                  ),
              ],
            ),
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialogContext),
            child: const Text('返回'),
          ),
          TextButton(
            onPressed: () => Navigator.pop(dialogContext, 'keep'),
            child: const Text('保留会话退出'),
          ),
          TextButton(
            onPressed: () => Navigator.pop(dialogContext, 'stopSessions'),
            child: const Text('停止会话并退出'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(dialogContext, 'cancelTasks'),
            child: const Text('取消任务并退出'),
          ),
        ],
      ),
    );
    _closing = false;
    if (!mounted) return;
    switch (choice) {
      case 'cancelTasks':
        await app.tasks.cancelAll();
        await windowManager.destroy();
      case 'stopSessions':
        await app.tasks.cancelAll();
        await app.sessions.stopAll(force: true);
        await windowManager.destroy();
      case 'keep':
        await windowManager.destroy();
      default:
        return;
    }
  }

  @override
  Widget build(BuildContext context) {
    return AppShell(
      app: widget.app,
      navIndex: _navIndex,
      onNav: (index) => setState(() => _navIndex = index),
      child: _pages[_navIndex],
    );
  }
}