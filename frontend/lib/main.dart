import 'dart:io';

import 'package:flutter/material.dart';

import 'app_shell.dart';
import 'app_state.dart';
import 'engine_client.dart';
import 'models.dart';
import 'pages/config_page.dart';
import 'pages/run_page.dart';
import 'theme.dart';

void main() {
  runApp(const FengshenApp());
}

class FengshenApp extends StatelessWidget {
  const FengshenApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: '峰神引擎 · 切片生成器',
      debugShowCheckedModeBanner: false,
      theme: buildAppTheme(),
      home: const Root(),
    );
  }
}

class Root extends StatefulWidget {
  const Root({super.key});

  @override
  State<Root> createState() => _RootState();
}

class _RootState extends State<Root> {
  late final EngineClient client;
  late final AppState state;
  String nav = 'project';
  String? bootError;
  bool booting = true;

  @override
  void initState() {
    super.initState();
    client = EngineClient();
    state = AppState(client);
    _boot();
  }

  Future<void> _boot() async {
    setState(() {
      booting = true;
      bootError = null;
    });
    try {
      // 引擎 exe 与 Flutter exe 同目录(发布包结构)
      final engineExe =
          '${File(Platform.resolvedExecutable).parent.path}\\fengshen-engine.exe';
      await client.start(engineExe);
      await state.init();
    } catch (e) {
      bootError = '$e';
    }
    if (mounted) setState(() => booting = false);
  }

  @override
  void dispose() {
    client.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    if (booting) {
      return const Scaffold(
        body: Center(child: CircularProgressIndicator()),
      );
    }
    if (bootError != null) {
      return Scaffold(
        body: Center(
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            const Icon(Icons.error_outline, size: 44, color: AppTokens.danger),
            const SizedBox(height: 14),
            const Text('引擎启动失败',
                style: TextStyle(fontSize: 17, fontWeight: FontWeight.w700)),
            const SizedBox(height: 8),
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 60),
              child: Text(bootError!,
                  textAlign: TextAlign.center,
                  style: const TextStyle(fontSize: 12.5, color: AppTokens.dim)),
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
        final page = nav == 'run'
            ? RunPage(state: state)
            : ConfigPageView(
                key: ValueKey(nav),
                state: state,
                page: configPages.firstWhere((p) => p.navId == nav),
              );
        return AppShell(
          state: state,
          currentNav: nav,
          onNav: (id) => setState(() => nav = id),
          child: page,
        );
      },
    );
  }
}
