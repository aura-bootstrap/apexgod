import 'package:flutter/material.dart';

import '../../../theme.dart';

class StyledDropdown extends StatefulWidget {
  final String? value;
  final List<String> options;
  final ValueChanged<String?> onChanged;
  final InputDecoration? decoration;
  final String Function(String)? labelOf;
  final bool showValue;
  const StyledDropdown({
    super.key,
    required this.value,
    required this.options,
    required this.onChanged,
    this.decoration,
    this.labelOf,
    this.showValue = true,
  });

  @override
  State<StyledDropdown> createState() => _StyledDropdownState();
}

class _StyledDropdownState extends State<StyledDropdown> {
  final LayerLink _link = LayerLink();
  final GlobalKey _triggerKey = GlobalKey();
  OverlayEntry? _entry;

  String _label(String option) => widget.labelOf == null ? option : widget.labelOf!(option);

  bool get _open => _entry != null;

  void _toggle() => _open ? _close() : _show();

  void _show() {
    final box = _triggerKey.currentContext!.findRenderObject() as RenderBox;
    final t = context.tokens;
    final dark = Theme.of(context).brightness == Brightness.dark;
    _entry = OverlayEntry(
      builder: (_) => Stack(children: [
        Positioned.fill(
          child: GestureDetector(
            onTap: _close,
            behavior: HitTestBehavior.translucent,
            child: const SizedBox.expand(),
          ),
        ),
        CompositedTransformFollower(
          link: _link,
          showWhenUnlinked: false,
          offset: Offset(0, box.size.height + 6),
          child: Align(
            alignment: Alignment.topLeft,
            child: Container(
              width: box.size.width,
              constraints: const BoxConstraints(maxHeight: 360),
              decoration: BoxDecoration(
                borderRadius: BorderRadius.circular(12),
                border: Border.all(color: dark ? t.border : const Color(0xFFE3E7EE)),
                boxShadow: [
                  BoxShadow(
                    color: dark ? Colors.black54 : const Color.fromRGBO(20, 30, 60, .16),
                    blurRadius: 24,
                    offset: const Offset(0, 6),
                  ),
                ],
              ),
              child: Material(
                color: t.surface,
                borderRadius: BorderRadius.circular(12),
                clipBehavior: Clip.antiAlias,
                child: Padding(
                  padding: const EdgeInsets.all(6),
                  child: SingleChildScrollView(
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [for (final option in widget.options) _item(t, option)],
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      ]),
    );
    Overlay.of(context).insert(_entry!);
    setState(() {});
  }

  Widget _item(AppTokens t, String option) {
    final selected = option == widget.value;
    return SizedBox(
      height: 38,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 2),
        child: InkResponse(
          borderRadius: BorderRadius.circular(8),
          highlightShape: BoxShape.rectangle,
          hoverColor: t.primarySoft,
          splashColor: Colors.transparent,
          highlightColor: Colors.transparent,
          onTap: () {
            _close();
            widget.onChanged(option);
          },
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: 10),
            decoration: selected
                ? BoxDecoration(color: t.primarySoft, borderRadius: BorderRadius.circular(8))
                : null,
            child: Row(children: [
              Expanded(
                child: Text(
                  _label(option),
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 13,
                    color: selected ? t.primaryInk : t.ink,
                    fontWeight: selected ? FontWeight.w600 : null,
                    fontFamily: AppConst.fontFamily,
                  ),
                ),
              ),
              if (selected) ...[
                const SizedBox(width: 8),
                Icon(Icons.check, size: 15, color: t.primary),
              ],
            ]),
          ),
        ),
      ),
    );
  }

  void _close() {
    if (_entry == null) return;
    _entry!.remove();
    _entry = null;
    setState(() {});
  }

  @override
  void dispose() {
    _entry?.remove();
    _entry = null;
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final decoration = widget.decoration ?? const InputDecoration();
    final showContent = widget.showValue || _open;
    final current = widget.value;
    return CompositedTransformTarget(
      link: _link,
      child: MouseRegion(
        cursor: SystemMouseCursors.click,
        child: GestureDetector(
          key: _triggerKey,
          behavior: HitTestBehavior.opaque,
          onTap: _toggle,
          child: InputDecorator(
            decoration: decoration,
            isEmpty: !widget.showValue,
            isFocused: _open,
            child: SizedBox(
              height: 19,
              child: Row(children: [
                Expanded(
                  child: !showContent
                      ? const SizedBox.shrink()
                      : Text(
                          current == null ? '' : _label(current),
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 13,
                            color: t.ink,
                            fontFamily: AppConst.fontFamily,
                          ),
                        ),
                ),
                Icon(Icons.expand_more_rounded, size: 18, color: t.dim),
              ]),
            ),
          ),
        ),
      ),
    );
  }
}
