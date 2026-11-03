import 'package:flutter/material.dart';

import '../responsive.dart';
import '../theme.dart';
import 'config_section_card.dart';

class ConfigWorkspaceSection {
  final String id;
  final String title;
  final String? navTitle;
  final String caption;
  final IconData icon;
  final AppAccent accent;
  final Widget child;
  final Widget? action;

  const ConfigWorkspaceSection({
    required this.id,
    required this.title,
    this.navTitle,
    required this.caption,
    required this.icon,
    this.accent = AppAccent.primary,
    required this.child,
    this.action,
  });
}

class ConfigWorkspace extends StatefulWidget {
  final String title;
  final String sectionLabel;
  final String subtitle;
  final List<ConfigWorkspaceSection> sections;
  final Widget? trailing;
  final String errorMessage;
  final bool loading;

  const ConfigWorkspace({
    super.key,
    required this.title,
    required this.sectionLabel,
    required this.subtitle,
    required this.sections,
    this.trailing,
    this.errorMessage = '',
    this.loading = false,
  });

  @override
  State<ConfigWorkspace> createState() => _ConfigWorkspaceState();
}

class _ConfigWorkspaceState extends State<ConfigWorkspace> {
  final ScrollController _scrollController = ScrollController();
  final Map<String, GlobalKey> _sectionKeys = {};
  final Set<String> _collapsed = {};
  String _activeId = '';
  bool _navigationVisible = true;

  @override
  void initState() {
    super.initState();
    _syncSections();
  }

  @override
  void didUpdateWidget(ConfigWorkspace oldWidget) {
    super.didUpdateWidget(oldWidget);
    _syncSections();
  }

  void _syncSections() {
    for (final section in widget.sections) {
      _sectionKeys.putIfAbsent(section.id, GlobalKey.new);
    }
    final ids = widget.sections.map((section) => section.id).toSet();
    _collapsed.removeWhere((id) => !ids.contains(id));
    if (!ids.contains(_activeId)) {
      _activeId = widget.sections.isEmpty ? '' : widget.sections.first.id;
    }
  }

  @override
  void dispose() {
    _scrollController.dispose();
    super.dispose();
  }

  void _toggle(String id) {
    setState(() {
      _activeId = id;
      if (!_collapsed.contains(id)) {
        _collapsed.add(id);
        return;
      }
      _collapsed.remove(id);
      for (final section in widget.sections) {
        if (section.id != id) _collapsed.add(section.id);
      }
    });
  }

  void _goTo(String id) {
    setState(() {
      _activeId = id;
      _collapsed.remove(id);
      for (final section in widget.sections) {
        if (section.id != id) _collapsed.add(section.id);
      }
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final target = _sectionKeys[id]?.currentContext;
      if (target == null || !mounted) return;
      Scrollable.ensureVisible(
        target,
        duration: const Duration(milliseconds: 260),
        curve: Curves.easeOutCubic,
        alignment: 0.02,
      );
    });
  }

  Widget _navigation(bool compact) {
    final t = context.tokens;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(4, 2, 4, 10),
              child: Text(
                '导航',
                style: TextStyle(
                  fontSize: 12.5,
                  fontWeight: FontWeight.w700,
                  color: t.faint,
                ),
              ),
            ),
            if (compact)
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: [
                  for (final section in widget.sections)
                    _navItem(section, true),
                ],
              )
            else
              for (final section in widget.sections) _navItem(section, false),
          ],
        ),
      ),
    );
  }

  Widget _navItem(ConfigWorkspaceSection section, bool compact) {
    final t = context.tokens;
    final active = section.id == _activeId;
    final accentColors = t.accent(section.accent);
    return SizedBox(
      width: compact ? null : double.infinity,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 1),
        child: InkWell(
          key: Key('config-section-nav-${section.id}'),
          borderRadius: BorderRadius.circular(10),
          onTap: () => _goTo(section.id),
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 9),
            decoration: BoxDecoration(
              color: active ? accentColors.soft : Colors.transparent,
              borderRadius: BorderRadius.circular(10),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(
                  section.icon,
                  size: 16,
                  color: accentColors.ink,
                ),
                const SizedBox(width: 8),
                Flexible(
                  child: Text(
                    section.navTitle ?? section.title,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 12.5,
                      fontWeight: active ? FontWeight.w700 : FontWeight.w500,
                      color: active ? accentColors.ink : t.dim,
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  List<Widget> _cards() => [
        for (var i = 0; i < widget.sections.length; i++) ...[
          ConfigSectionCard(
            key: _sectionKeys[widget.sections[i].id],
            id: widget.sections[i].id,
            title: widget.sections[i].title,
            caption: widget.sections[i].caption,
            icon: widget.sections[i].icon,
            accent: widget.sections[i].accent,
            collapsed: _collapsed.contains(widget.sections[i].id),
            onToggle: () => _toggle(widget.sections[i].id),
            action: widget.sections[i].action,
            child: widget.sections[i].child,
          ),
          if (i < widget.sections.length - 1) const SizedBox(height: 22),
        ],
      ];

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return CenteredContent(
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 18, 20, 0),
            child: Column(
              children: [
                _headerBanner(),
                if (widget.errorMessage.isNotEmpty)
                  Container(
                    width: double.infinity,
                    margin: const EdgeInsets.only(top: 12),
                    padding: const EdgeInsets.symmetric(
                      horizontal: 12,
                      vertical: 10,
                    ),
                    decoration: BoxDecoration(
                      color: t.dangerSoft,
                      borderRadius: BorderRadius.circular(10),
                    ),
                    child: Text(
                      widget.errorMessage,
                      style: TextStyle(fontSize: 12.5, color: t.danger),
                    ),
                  ),
                const SizedBox(height: 18),
              ],
            ),
          ),
          Expanded(
            child: widget.loading
                ? const Center(child: CircularProgressIndicator())
                : LayoutBuilder(
                    builder: (context, constraints) {
                      final compact = constraints.maxWidth < 760;
                      if (compact) {
                        return Scrollbar(
                          controller: _scrollController,
                          thumbVisibility: true,
                          child: SingleChildScrollView(
                            controller: _scrollController,
                            padding: const EdgeInsets.fromLTRB(28, 0, 28, 28),
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.stretch,
                              children: [
                                if (_navigationVisible) ...[
                                  _navigation(true),
                                  const SizedBox(height: 18),
                                ],
                                ..._cards(),
                              ],
                            ),
                          ),
                        );
                      }
                      return Row(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          if (_navigationVisible) ...[
                            SizedBox(
                              width: 212,
                              child: SingleChildScrollView(
                                padding: const EdgeInsets.fromLTRB(28, 0, 0, 28),
                                child: SizedBox(
                                  width: 184,
                                  child: _navigation(false),
                                ),
                              ),
                            ),
                            const SizedBox(width: 22),
                          ],
                          Expanded(
                            child: Scrollbar(
                              controller: _scrollController,
                              thumbVisibility: true,
                              child: SingleChildScrollView(
                                controller: _scrollController,
                                padding: EdgeInsets.only(
                                  left: _navigationVisible ? 0 : 28,
                                  right: 28,
                                  bottom: 28,
                                ),
                                child: Column(
                                  crossAxisAlignment: CrossAxisAlignment.stretch,
                                  children: _cards(),
                                ),
                              ),
                            ),
                          ),
                        ],
                      );
                    },
                  ),
          ),
        ],
      ),
    );
  }

  /// 方案 C 页头:品牌浅色渐变横幅 + 装饰圆弧 + 白面控件(面包屑/标题/副标题/保存状态/导航开关)。
  Widget _headerBanner() {
    final t = context.tokens;
    // 浅色底随品牌色派生:紫主题得淡紫、蓝主题得淡蓝。
    final softBorder = Color.lerp(t.primarySoft, t.primary, 0.10)!;
    final softDeco = Color.lerp(t.primarySoft, t.primary, 0.30)!;
    return Container(
      clipBehavior: Clip.antiAlias,
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: const Alignment(-1.0, -0.35),
          end: const Alignment(1.0, 0.35),
          colors: [
            Color.lerp(t.surface, t.primarySoft, 0.35)!,
            Color.lerp(t.surface, t.primarySoft, 0.68)!,
            t.primarySoft,
          ],
          stops: const [0.0, 0.55, 1.0],
        ),
        border: Border.all(color: softBorder),
        borderRadius: BorderRadius.circular(14),
      ),
      child: Stack(
        children: [
          Positioned(
            right: -30,
            top: -46,
            child: _decoArc(150, softDeco.withValues(alpha: .55)),
          ),
          Positioned(
            right: 26,
            bottom: -70,
            child: _decoArc(120, softDeco.withValues(alpha: .40)),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 16, 20, 16),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Container(
                  width: 38,
                  height: 38,
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: softBorder),
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Icon(Icons.tune, size: 19, color: t.primaryAction),
                ),
                const SizedBox(width: 14),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      if (widget.sectionLabel.isNotEmpty)
                        Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Text(
                              widget.sectionLabel,
                              style: TextStyle(
                                fontSize: 12,
                                color: t.primaryAction.withValues(alpha: .85),
                              ),
                            ),
                            Icon(
                              Icons.chevron_right,
                              size: 12,
                              color: t.primaryAction.withValues(alpha: .6),
                            ),
                          ],
                        ),
                      Text(
                        widget.title,
                        style: TextStyle(
                          fontSize: 21,
                          fontWeight: FontWeight.w700,
                          color: t.ink,
                        ),
                      ),
                      if (widget.subtitle.isNotEmpty)
                        Padding(
                          padding: const EdgeInsets.only(top: 6),
                          child: Text(
                            widget.subtitle,
                            style: TextStyle(fontSize: 12, color: t.dim),
                          ),
                        ),
                    ],
                  ),
                ),
                ?widget.trailing,
                if (widget.trailing != null) const SizedBox(width: 12),
                if (widget.sections.isNotEmpty)
                  IconButton(
                    key: const Key('config-navigation-toggle'),
                    tooltip: _navigationVisible ? '隐藏导航' : '显示导航',
                    onPressed: () => setState(
                      () => _navigationVisible = !_navigationVisible,
                    ),
                    style: IconButton.styleFrom(
                      foregroundColor: t.dim,
                      backgroundColor: t.surface,
                      side: BorderSide(color: softBorder),
                      shape: RoundedRectangleBorder(
                        borderRadius: BorderRadius.circular(10),
                      ),
                    ),
                    icon: Icon(
                      _navigationVisible ? Icons.menu_open : Icons.menu,
                      size: 20,
                    ),
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  /// 方案 C 装饰圆弧:仅描边的半透明圆,压低存在感。
  Widget _decoArc(double size, Color color) => Container(
        width: size,
        height: size,
        decoration: BoxDecoration(
          shape: BoxShape.circle,
          border: Border.all(color: color, width: 1.5),
        ),
      );
}
