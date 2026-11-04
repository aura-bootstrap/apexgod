import 'package:flutter/material.dart';

import 'app_shell.dart';
import 'app_state.dart';
import 'engine_client.dart';
import 'models.dart';
import 'pages/config_page.dart';
import 'pages/run_page.dart';
import 'pages/tasks_page.dart';
import 'pages/versions_page.dart';
import '../../cardkey.dart';
import '../../deps_check.dart';
import '../../engine_bootstrap.dart';
import '../../theme.dart';
import 'widgets/ffmpeg_help_dialog.dart';
import '../../widgets/top_toast.dart';
import '../../work_mode.dart';

/// 传统模式(原 V2 切片链)根视图。
///
/// 单一引擎由上层 `MergedRoot` 的 [EngineBootstrap] 拉起一次;本根仅 attach 复用
/// 同一 loopback 连接与令牌,不自己拉进程、不接管窗口生命周期(均由 MergedRoot 统一)。
/// 切换工作模式时:本根先对「离开模式」做在跑/排队门禁(需求 4.1),通过后交给
/// [onSwitchWorkMode] 做引擎进程内换模式 + 换根 + 落盘。
class TraditionalRoot extends StatefulWidget {
  final EngineBootstrap? bootstrap;
  final Future<String?> Function(WorkMode target)? onSwitchWorkMode;
  final DepsCheckHandler? onCheckDeps;
  final ThemeMode themeMode;
  final ThemeColor themeColor;
  final VoidCallback? onCycleTheme;
  final ValueChanged<ThemeColor>? onThemeColorChanged;
  final void Function(Future<void> Function() teardown)? onRegisterTeardown;
  final EngineClient? engineClient;

  const TraditionalRoot({
    super.key,
    this.bootstrap,
    this.onSwitchWorkMode,
    this.onCheckDeps,
    this.themeMode = ThemeMode.light,
    this.themeColor = ThemeColor.purple,
    this.onCycleTheme,
    this.onThemeColorChanged,
    this.onRegisterTeardown,
    this.engineClient,
  });

  @override
  State<TraditionalRoot> createState() => _TraditionalRootState();
}

class _TraditionalRootState extends State<TraditionalRoot> {
  late final EngineClient client;
  late final AppState state;
  String nav = 'tasks';
  String? bootError;
  bool booting = true;
  bool _tornDown = false;
  // ffmpeg 引导框:仅在相位「进入 failed」时弹一次;框开着不重复弹
  String _lastFFPhase = '';
  bool _ffHelpOpen = false;

  @override
  void initState() {
    super.initState();
    client = widget.engineClient ??
        (EngineClient()
          ..attach(widget.bootstrap!.baseUrl, widget.bootstrap!.token));
    state = AppState(client);
    // 任务页点卡片/立即运行 → 跳到运行页看详情
    state.onOpenTask = (_) {
      if (mounted) setState(() => nav = 'run');
    };
    // 运行级失败(授权过期/参数下发失败)→ Toast 中文自救提示(需求 12.3)
    state.onErrorToast = (msg) {
      if (mounted) TopToast.show(context, cardkeyHint(msg), error: true);
    };
    state.addListener(_onFFmpegPhase);
    widget.onRegisterTeardown?.call(_teardown);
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
    });
    try {
      // ffmpeg 检查/安装由引擎后台静默推进(状态条呈现),启动不再阻塞
      await state.init();
    } catch (e) {
      bootError = '$e';
    }
    if (mounted) setState(() => booting = false);
  }

  /// 离开传统模式前的门禁:确认运行状态、无在跑/排队任务,再委托上层换模式。
  Future<String?> _handleSwitch(WorkMode target) async {
    if (target == WorkMode.traditional) return null;
    try {
      await state.refreshRunState(propagateError: true);
    } catch (_) {
      return '无法确认任务状态，请恢复引擎连接后重试。';
    }
    if (state.running || state.queuedCount > 0) {
      return '当前有运行中或排队的任务，请先停止或等待完成后再切换。';
    }
    final handler = widget.onSwitchWorkMode;
    if (handler == null) return null;
    return handler(target);
  }

  /// 窗口关闭时的优雅拆卸(先关 SSE 再杀引擎,避免重连风暴);与 dispose 互斥一次。
  Future<void> _teardown() async {
    if (_tornDown) return;
    _tornDown = true;
    state.removeListener(_onFFmpegPhase);
    state.dispose(); // 取消 SSE 订阅与各定时器
    await client.dispose();
  }

  @override
  void dispose() {
    if (!_tornDown) {
      _tornDown = true;
      state.removeListener(_onFFmpegPhase);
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
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(Icons.error_outline, size: 44, color: t.danger),
              const SizedBox(height: 14),
              Text(
                '引擎连接失败',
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
            // 兜底:nav 落在界面未开启(侧栏不可见)的配置页时,回到色带页
            page: configPages.firstWhere(
              (p) => p.navId == nav,
              orElse: () =>
                  configPages.firstWhere((p) => p.navId == 'overlay'),
            ),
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
          onCycleTheme: widget.onCycleTheme ?? () {},
          workMode: WorkMode.traditional,
          onSwitchWorkMode: _handleSwitch,
          onCheckDeps: widget.onCheckDeps,
          themeColor: widget.themeColor,
          onThemeColorChanged: widget.onThemeColorChanged,
          child: page,
        );
      },
    );
  }
}
