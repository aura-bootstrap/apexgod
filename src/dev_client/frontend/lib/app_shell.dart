import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:window_manager/window_manager.dart';

import '../app_state.dart';
import '../models.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';

class NavItem {
  final String id;
  final String label;
  final IconData icon;
  const NavItem(this.id, this.label, this.icon);
}

/// 应用版本号(侧栏与状态栏共用;发版时与 installer/setup.iss 的 MyAppVersion 同步)。
const kAppVersion = '2.11.0';

/// 开发版标识(标题栏/侧栏,与用户版/管理版区分)。
const kAppEdition = '开发版';

/// 工作区:任务/运行。
const navWorkspace = [
  NavItem('tasks', '任务', Icons.task_alt),
  NavItem('run', '运行', Icons.play_circle_outline),
];

/// 配置:其余参数页 + JSON 编辑(config-zone-dual-view FR-7)。
const navConfig = [
  NavItem('concat', '拼接与重叠', Icons.link),
  NavItem('clip', '裁剪', Icons.content_cut),
  NavItem('dedup', '去重参数', Icons.tune),
  NavItem('texts', '颜色与文案', Icons.palette_outlined),
  NavItem('encode', '编码', Icons.memory),
  NavItem('json', '文本配置', Icons.data_object),
];

/// 主框架:自定义标题栏 + 左侧导航(品牌头 + 7 项)+ 内容区 + 底部状态栏。
/// 内部版:无授权卡片/激活徽标,全部参数面板可调。
class AppShell extends StatelessWidget {
  final AppState state;
  final String currentNav;
  final ValueChanged<String> onNav;
  final Widget child;
  final ThemeMode themeMode;
  final VoidCallback onCycleTheme;
  const AppShell({super.key, required this.state, required this.currentNav,
      required this.onNav, required this.child,
      required this.themeMode, required this.onCycleTheme});

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      body: Column(children: [
        _TitleBar(state: state, themeMode: themeMode, onCycleTheme: onCycleTheme),
        Expanded(
          child: Row(children: [
            _Sidebar(state: state, current: currentNav, onNav: onNav),
            Expanded(child: child),
          ]),
        ),
        _StatusBar(state: state),
      ]),
    );
  }
}

/// 自定义标题栏:融合主题色,品牌 + 内部版徽标 + 窗口按钮,可拖拽/双击最大化。
class _TitleBar extends StatelessWidget {
  final AppState state;
  final ThemeMode themeMode;
  final VoidCallback onCycleTheme;
  const _TitleBar({required this.state, required this.themeMode,
      required this.onCycleTheme});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      height: 44,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(bottom: BorderSide(color: t.border)),
      ),
      child: Row(children: [
        Expanded(
          child: DragToMoveArea(
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14),
              child: Row(children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(6),
                  child: Image.asset('assets/logo.png', width: 20, height: 20),
                ),
                const SizedBox(width: 9),
                Text('峰神引擎 · 切片生成器',
                    style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.ink)),
                const SizedBox(width: 10),
                Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
                  decoration: BoxDecoration(
                    color: t.primarySoft,
                    borderRadius: BorderRadius.circular(99),
                  ),
                  child: Text(
                    kAppEdition,
                    style: TextStyle(
                        fontSize: 10.5,
                        fontWeight: FontWeight.w700,
                        color: t.primaryInk),
                  ),
                ),
              ]),
            ),
          ),
        ),
        _WinBtn(icon: Icons.remove, tooltip: '最小化',
            onTap: () => windowManager.minimize()),
        _WinBtn(
            icon: Icons.crop_square,
            onTap: () async {
              if (await windowManager.isMaximized()) {
                windowManager.unmaximize();
              } else {
                windowManager.maximize();
              }
            }),
        _WinBtn(
            icon: Icons.close, danger: true, onTap: () => windowManager.close()),
      ]),
    );
  }
}

class _WinBtn extends StatefulWidget {
  final IconData icon;
  final VoidCallback onTap;
  final bool danger;
  final String? tooltip;
  const _WinBtn({required this.icon, required this.onTap, this.danger = false,
      this.tooltip});

  @override
  State<_WinBtn> createState() => _WinBtnState();
}

class _WinBtnState extends State<_WinBtn> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final dangerHover = widget.danger && _hover;
    final btn = Container(
      width: 46,
      height: 44,
      color: dangerHover
          ? const Color(0xFFE81123)
          : (_hover ? t.primarySoft : Colors.transparent),
      child: Icon(widget.icon,
          size: 16,
          color: dangerHover ? Colors.white : t.dim),
    );
    return MouseRegion(
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        onTap: widget.onTap,
        child: widget.tooltip != null
            ? Tooltip(message: widget.tooltip!, child: btn)
            : btn,
      ),
    );
  }
}

class _Sidebar extends StatelessWidget {
  final AppState state;
  final String current;
  final ValueChanged<String> onNav;
  const _Sidebar({required this.state, required this.current, required this.onNav});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      width: 236,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(right: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.fromLTRB(12, 18, 12, 14),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        // 品牌头
        Padding(
          padding: const EdgeInsets.fromLTRB(10, 2, 10, 16),
          child: Row(children: [
            ClipRRect(
              borderRadius: BorderRadius.circular(10),
              child: Image.asset('assets/logo.png', width: 36, height: 36),
            ),
            const SizedBox(width: 11),
            Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('峰神引擎',
                  style: TextStyle(
                      fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
              Text('切片生成器 $kAppEdition v$kAppVersion',
                  style: TextStyle(fontSize: 11, color: t.faint)),
            ]),
          ]),
        ),
        const Divider(),
        // 导航区可滚动:8 项(工作区 2 + 配置 6)在小窗口下不再截断(JSON 编辑可达)
        Expanded(
          child: ListView(
            padding: EdgeInsets.zero,
            children: [
              _SectionLabel('工作区'),
              for (final item in navWorkspace)
                _NavTile(
                    item: item,
                    on: current == item.id,
                    onTap: () => onNav(item.id)),
              const SizedBox(height: 10),
              _SectionLabel('配置'),
              for (final item in navConfig)
                _NavTile(
                    item: item,
                    on: current == item.id,
                    onTap: () => onNav(item.id)),
              const SizedBox(height: 10),
              _SectionLabel('版本管理'),
              _VersionList(state: state),
            ],
          ),
        ),
        // 内部版页脚:无授权概念,标识全参数可调
        Padding(
          padding: const EdgeInsets.fromLTRB(12, 0, 12, 2),
          child: Text('$kAppEdition · 全参数面板可调 · 不连服务器',
              style: TextStyle(fontSize: 10.5, color: t.faint)),
        ),
      ]),
    );
  }
}

class _SectionLabel extends StatelessWidget {
  final String text;
  const _SectionLabel(this.text);

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    // 强调:主色指示条 + 加粗墨色 + 延伸分隔线
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 14, 12, 8),
      child: Row(children: [
        Container(
          width: 3,
          height: 13,
          decoration: BoxDecoration(
            color: t.primary,
            borderRadius: BorderRadius.circular(2),
          ),
        ),
        const SizedBox(width: 7),
        Text(text,
            style: TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w700,
                letterSpacing: 1.5,
                color: t.ink)),
        const SizedBox(width: 10),
        Expanded(child: Container(height: 1, color: t.border)),
      ]),
    );
  }
}

class _NavTile extends StatelessWidget {
  final NavItem item;
  final bool on;
  final VoidCallback onTap;
  const _NavTile({required this.item, required this.on, required this.onTap});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    // 不用 AnimatedContainer:切换时新旧两项同时渐变会双双闪动
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 1),
      child: InkWell(
        borderRadius: BorderRadius.circular(8),
        onTap: onTap,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          decoration: BoxDecoration(
            color: on ? t.primarySoft : Colors.transparent,
            borderRadius: BorderRadius.circular(8),
            // 选中态加左侧主色指示条,对比度不再弱
            border: on
                ? Border(left: BorderSide(color: t.primary, width: 3))
                : null,
          ),
          child: Row(children: [
            Icon(item.icon,
                size: 17,
                color: on ? t.primaryInk : t.faint),
            const SizedBox(width: 11),
            Text(item.label,
                style: TextStyle(
                  fontSize: 13.5,
                  fontWeight: on ? FontWeight.w600 : FontWeight.w500,
                  color: on ? t.primaryInk : t.dim,
                )),
          ]),
        ),
      ),
    );
  }
}

/// 版本管理:配置历史列表(新→旧)。点击条目确认回滚——取历史 payload 回填
/// 唯一数据源,走正常防抖自动保存落盘(回滚本身产生新版本,链可追溯)。
class _VersionList extends StatefulWidget {
  final AppState state;
  const _VersionList({required this.state});

  @override
  State<_VersionList> createState() => _VersionListState();
}

class _VersionListState extends State<_VersionList> {
  List<ConfigHistEntry> _items = const [];
  SavePhase _lastPhase = SavePhase.idle;

  @override
  void initState() {
    super.initState();
    _lastPhase = widget.state.savePhase;
    widget.state.addListener(_onState);
    _load();
  }

  @override
  void dispose() {
    widget.state.removeListener(_onState);
    super.dispose();
  }

  // AppState 为共享可变对象:自记上一相位,转入 saved(回滚/编辑落盘完成)才刷新
  void _onState() {
    final ph = widget.state.savePhase;
    if (_lastPhase != SavePhase.saved && ph == SavePhase.saved) {
      _load();
    }
    _lastPhase = ph;
  }

  Future<void> _load() async {
    try {
      final items = await widget.state.client.configHistory();
      if (mounted) setState(() => _items = items);
    } catch (_) {
      // 历史只是回滚素材:读失败保留旧列表,不打断侧栏
    }
  }

  Future<void> _rollback(ConfigHistEntry e) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('回滚到版本 v${e.version}'),
        content: Text('当前配置将替换为 ${_fmt(e.savedAt)} 保存的内容,\n并作为新版本自动保存。'),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(c, false), child: const Text('取消')),
          FilledButton(
              onPressed: () => Navigator.pop(c, true), child: const Text('回滚')),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      final payload =
          await widget.state.client.configHistoryPayload(e.version);
      widget.state
          .setConfigJson(const JsonEncoder.withIndent('  ').convert(payload));
      if (mounted) TopToast.show(context, '已回滚到 v${e.version},自动保存中');
    } catch (err) {
      if (mounted) TopToast.show(context, '回滚失败:$err');
    }
  }

  String _fmt(int ts) {
    final d = DateTime.fromMillisecondsSinceEpoch(ts * 1000);
    String two(int v) => v.toString().padLeft(2, '0');
    return '${two(d.month)}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}';
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    if (_items.isEmpty) {
      return Padding(
        padding: const EdgeInsets.fromLTRB(12, 2, 12, 8),
        child: Text('暂无历史版本',
            style: TextStyle(fontSize: 11.5, color: t.faint)),
      );
    }
    return Column(children: [
      for (final e in _items.take(30))
        Padding(
          padding: const EdgeInsets.symmetric(vertical: 1),
          child: InkWell(
            borderRadius: BorderRadius.circular(8),
            onTap: () => _rollback(e),
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
              decoration: BoxDecoration(borderRadius: BorderRadius.circular(8)),
              child: Row(children: [
                Icon(Icons.history, size: 14, color: t.faint),
                const SizedBox(width: 9),
                Text('v${e.version}',
                    style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: t.dim)),
                const SizedBox(width: 8),
                Flexible(
                  child: Text(_fmt(e.savedAt),
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11, color: t.faint)),
                ),
              ]),
            ),
          ),
        ),
    ]);
  }
}

class _StatusBar extends StatelessWidget {
  final AppState state;
  const _StatusBar({required this.state});

  @override
  Widget build(BuildContext context) {
    final st = state;
    final t = context.tokens;
    return Container(
      height: 34,
      decoration: BoxDecoration(
        color: t.surface,
        border: Border(top: BorderSide(color: t.border)),
      ),
      padding: const EdgeInsets.symmetric(horizontal: 20),
      child: Row(children: [
        _Dot(ok: st.engineConnected),
        Text(st.engineConnected ? '引擎已连接' : '连接中断,重连中…',
            style: TextStyle(fontSize: 11.5, color: t.dim)),
        const SizedBox(width: 18),
        // ffmpeg 就绪状态机:检查/安装=黄点静默推进;就绪=绿点;
        // 失败=红点可点击重试(重新走 内置→系统→静默安装 流水线)
        _Dot(ok: st.ffmpegReady,
            warn: st.ffmpegPhase == 'checking' || st.ffmpegPhase == 'downloading'),
        st.ffmpegPhase == 'failed'
            ? InkWell(
                onTap: () => st.client.ffmpegRecheck().catchError((_) {}),
                child: Tooltip(
                  message: 'ffmpeg 未就绪,点击重新检查/安装',
                  child: Text(st.ffmpegInfo,
                      style: TextStyle(fontSize: 11.5, color: t.danger)),
                ),
              )
            : Text(st.ffmpegInfo,
                style: TextStyle(fontSize: 11.5, color: t.dim),
                overflow: TextOverflow.ellipsis),
        // 编码模式徽章(启动检查时探针判定并记录;模式内失败引擎自动切换 CPU)
        if (st.ffmpegReady && st.encodeMode.isNotEmpty) ...[
          const SizedBox(width: 8),
          Tooltip(
            message: st.encodeMode == 'gpu'
                ? '编码模式: GPU 硬编(${st.encodeCodec}),启动检查判定'
                : '编码模式: CPU 软编(libx264),启动检查判定${st.encodeCodec.isEmpty || st.encodeCodec == 'libx264' ? '' : ';硬编 ${st.encodeCodec} 不可用已回退'}',
            child: Container(
              padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
              decoration: BoxDecoration(
                color: st.encodeMode == 'gpu' ? t.primarySoft : t.surface,
                borderRadius: BorderRadius.circular(99),
                border: Border.all(
                    color: st.encodeMode == 'gpu' ? t.primaryInk : t.border),
              ),
              child: Text(st.encodeMode == 'gpu' ? 'GPU' : 'CPU',
                  style: TextStyle(
                      fontSize: 10,
                      fontWeight: FontWeight.w700,
                      color: st.encodeMode == 'gpu' ? t.primaryInk : t.dim)),
            ),
          ),
        ],
        // 自动保存态(FR-8):saving/saved/failed 三相位取代原「配置已修改(未保存)」
        if (st.savePhase == SavePhase.saving) ...[
          const SizedBox(width: 18),
          Text('自动保存…',
              style: TextStyle(fontSize: 11.5, color: t.dim)),
        ] else if (st.savePhase == SavePhase.saved) ...[
          const SizedBox(width: 18),
          Text('已自动保存',
              style: TextStyle(fontSize: 11.5, color: t.faint)),
        ] else if (st.savePhase == SavePhase.failed) ...[
          const SizedBox(width: 18),
          Flexible(
            child: Text('● 保存失败:${st.saveError}',
                style: TextStyle(fontSize: 11.5, color: t.danger),
                overflow: TextOverflow.ellipsis),
          ),
        ],
        const Spacer(),
        if (st.running)
          Text('运行中 · ${st.stage}',
              style: TextStyle(
                  fontSize: 11.5,
                  color: t.primaryInk,
                  fontWeight: FontWeight.w600)),
        const SizedBox(width: 16),
        Text('v$kAppVersion',
            style: TextStyle(fontSize: 11.5, color: t.faint)),
      ]),
    );
  }
}

class _Dot extends StatelessWidget {
  final bool ok;
  final bool warn; // 中间态(检查/安装中):黄点
  const _Dot({required this.ok, this.warn = false});
  @override
  Widget build(BuildContext context) {
    return Container(
      width: 7,
      height: 7,
      margin: const EdgeInsets.only(right: 6),
      decoration: BoxDecoration(
        shape: BoxShape.circle,
        color: ok
            ? context.tokens.success
            : (warn ? context.tokens.warn : context.tokens.danger),
      ),
    );
  }
}
