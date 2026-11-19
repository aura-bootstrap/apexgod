import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import 'app_shell.dart';
import 'theme.dart';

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
  runApp(const BuildManagerApp());
}

/// 免登录入口:启动直接进入构建管理主壳(需求 1.1)。
class BuildManagerApp extends StatelessWidget {
  const BuildManagerApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: kAppDisplayName,
      debugShowCheckedModeBanner: false,
      locale: const Locale('zh', 'CN'),
      theme: buildAppTheme(),
      themeMode: ThemeMode.light,
      home: const _Home(),
    );
  }
}

class _Home extends StatefulWidget {
  const _Home();

  @override
  State<_Home> createState() => _HomeState();
}

class _HomeState extends State<_Home> {
  String _nav = kNavItems.first.id;

  @override
  Widget build(BuildContext context) {
    final item = kNavItems.firstWhere((e) => e.id == _nav);
    return AppShell(
      currentNav: _nav,
      onNav: (id) => setState(() => _nav = id),
      child: _SectionView(item: item),
    );
  }
}

/// 内容区占位:具体管理页面在后续任务接入,此处仅呈现当前入口。
class _SectionView extends StatelessWidget {
  final NavItem item;
  const _SectionView({required this.item});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(item.icon, size: 40, color: t.faint),
          const SizedBox(height: 12),
          Text(
            item.label,
            style: TextStyle(
              fontSize: 16,
              fontWeight: FontWeight.w700,
              color: t.ink,
            ),
          ),
        ],
      ),
    );
  }
}