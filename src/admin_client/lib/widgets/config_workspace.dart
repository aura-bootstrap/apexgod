import 'package:flutter/material.dart';

import '../responsive.dart';
import '../theme.dart';
import 'config_section_card.dart';
import 'page_banner.dart';

class ConfigWorkspaceSection {
  final String id;
  final String title;
  final String? navTitle;
  final String caption;
  final IconData icon;
  final AppAccent accent;
  final Widget child;
  final Widget? action;

  /// 导航簇名:相邻同簇区块共用一个簇头,留空则不归簇。
  final String navSection;

  const ConfigWorkspaceSection({
    required this.id,
    required this.title,
    this.navTitle,
    required this.caption,
    required this.icon,
    this.accent = AppAccent.primary,
    required this.child,
    this.action,
    this.navSection = '',
  });
}

class ConfigWorkspace extends StatefulWidget {
  final IconData icon;
  final String title;
  final String sectionLabel;
  final String subtitle;
  final List<ConfigWorkspaceSection> sections;
  final Widget? trailing;
  final String errorMessage;
  final bool loading;

  const ConfigWorkspace({
    super.key,
    required this.icon,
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
  // 导航跳转瞬时折叠:折叠动画与滚动动画并行时 ensureVisible 按中途布局算落点,动画结束后目标已偏离视口顶部。
  bool _snapCollapse = false;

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
      _snapCollapse = true;
      _activeId = id;
      _collapsed.remove(id);
      for (final section in widget.sections) {
        if (section.id != id) _collapsed.add(section.id);
      }
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      setState(() => _snapCollapse = false);
      final target = _sectionKeys[id]?.currentContext;
      if (target == null) return;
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
                children: _navEntries(true),
              )
            else
              ..._navEntries(false),
          ],
        ),
      ),
    );
  }

  List<Widget> _navEntries(bool compact) {
    final out = <Widget>[];
    var cluster = '';
    for (var i = 0; i < widget.sections.length; i++) {
      final section = widget.sections[i];
      if (section.navSection.isNotEmpty && section.navSection != cluster) {
        cluster = section.navSection;
        // 簇内只有一项时簇头凭空多一层层级,退化为与未分簇页相同的平铺形态。
        var size = 0;
        while (i + size < widget.sections.length &&
            widget.sections[i + size].navSection == cluster) {
          size++;
        }
        if (size > 1) {
          final label = _navClusterLabel(cluster, out.isEmpty);
          out.add(compact
              ? SizedBox(width: double.infinity, child: label)
              : label);
        }
      }
      out.add(_navItem(section, compact));
    }
    return out;
  }

  /// 导航簇头:把同一页内的区块按语义分簇(如剪辑页的取段/拼接)。
  Widget _navClusterLabel(String label, bool first) {
    final t = context.tokens;
    return Padding(
      key: Key('config-nav-cluster-$label'),
      padding: EdgeInsets.fromLTRB(4, first ? 0 : 12, 4, 6),
      child: Row(children: [
        Container(
          width: 3,
          height: 10,
          decoration: BoxDecoration(
            color: t.primary.withValues(alpha: .55),
            borderRadius: BorderRadius.circular(2),
          ),
        ),
        const SizedBox(width: 6),
        Text(label,
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.w700,
              letterSpacing: 1,
              color: t.faint,
            )),
        const SizedBox(width: 8),
        Expanded(child: Container(height: 1, color: t.border)),
      ]),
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
            collapseDuration: _snapCollapse
                ? Duration.zero
                : const Duration(milliseconds: 240),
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
            padding: const EdgeInsets.fromLTRB(24, 20, 24, 0),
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
                            padding: const EdgeInsets.fromLTRB(24, 0, 24, 28),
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
                                padding: const EdgeInsets.fromLTRB(24, 0, 0, 28),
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
                                  left: _navigationVisible ? 0 : 24,
                                  right: 24,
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

  Widget _headerBanner() {
    final t = context.tokens;
    final softBorder = Color.lerp(t.primarySoft, t.primary, 0.10)!;
    return PageBanner(
      icon: widget.icon,
      breadcrumb: widget.sectionLabel,
      title: widget.title,
      subtitle: widget.subtitle.isEmpty ? null : widget.subtitle,
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          ?widget.trailing,
          if (widget.trailing != null && widget.sections.isNotEmpty)
            const SizedBox(width: 12),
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
    );
  }
}
