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
            padding: const EdgeInsets.fromLTRB(28, 24, 28, 20),
            child: Column(
              children: [
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Wrap(
                            spacing: 8,
                            crossAxisAlignment: WrapCrossAlignment.center,
                            children: [
                              if (widget.sectionLabel.isNotEmpty)
                                Text(
                                  '${widget.sectionLabel} /',
                                  style: TextStyle(fontSize: 13, color: t.dim),
                                ),
                              Text(
                                widget.title,
                                style: TextStyle(
                                  fontSize: 21,
                                  fontWeight: FontWeight.w700,
                                  color: t.ink,
                                ),
                              ),
                            ],
                          ),
                          if (widget.subtitle.isNotEmpty) ...[
                            const SizedBox(height: 5),
                            Text(
                              widget.subtitle,
                              style: TextStyle(fontSize: 12.5, color: t.dim),
                            ),
                          ],
                        ],
                      ),
                    ),
                    ?widget.trailing,
                    if (widget.sections.isNotEmpty) ...[
                      if (widget.trailing != null)
                        const SizedBox(width: 12),
                      IconButton(
                        key: const Key('config-navigation-toggle'),
                        tooltip: _navigationVisible ? '隐藏导航' : '显示导航',
                        onPressed: () => setState(
                          () => _navigationVisible = !_navigationVisible,
                        ),
                        style: IconButton.styleFrom(
                          foregroundColor: t.dim,
                          side: BorderSide(color: t.border),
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
                  ],
                ),
                if (widget.errorMessage.isNotEmpty)
                  Container(
                    width: double.infinity,
                    margin: const EdgeInsets.only(top: 16),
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
}
