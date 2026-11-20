import 'package:flutter/material.dart';

import '../theme.dart';

class ThemeColorCapsule extends StatelessWidget {
  final ThemeColor currentColor;
  final ValueChanged<ThemeColor> onColorChanged;

  const ThemeColorCapsule({
    super.key,
    required this.currentColor,
    required this.onColorChanged,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Material(
      key: const Key('theme-color-capsule'),
      color: t.primarySoft.withValues(alpha: .45),
      shape: const StadiumBorder(),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: const Key('theme-color-switch'),
        onTap: () => showThemeColorDialog(
          context,
          currentColor: currentColor,
          onColorChanged: onColorChanged,
        ),
        customBorder: const StadiumBorder(),
        hoverColor: t.primarySoft.withValues(alpha: .65),
        child: SizedBox(
          height: 26,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 10),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.palette_outlined, size: 14, color: t.primaryInk),
                const SizedBox(width: 7),
                Text(
                  '主题颜色',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w500,
                    color: t.primaryInk,
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

void showThemeColorDialog(
  BuildContext context, {
  required ThemeColor currentColor,
  required ValueChanged<ThemeColor> onColorChanged,
}) {
  showDialog<void>(
    context: context,
    builder: (_) => _ThemeColorDialog(
      currentColor: currentColor,
      onColorChanged: onColorChanged,
    ),
  );
}

class _ThemeColorDialog extends StatelessWidget {
  final ThemeColor currentColor;
  final ValueChanged<ThemeColor> onColorChanged;

  const _ThemeColorDialog({
    required this.currentColor,
    required this.onColorChanged,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      key: const Key('theme-color-dialog'),
      title: SizedBox(
        width: 660,
        child: Stack(
          clipBehavior: Clip.none,
          children: [
            const Padding(
              padding: EdgeInsets.only(right: 40),
              child: Text('选择主题色'),
            ),
            Positioned(
              top: -16,
              right: -16,
              child: IconButton(
                key: const Key('theme-color-dialog-x'),
                onPressed: () => Navigator.pop(context),
                icon: const Icon(Icons.close, size: 19),
                color: t.faint,
                splashRadius: 16,
              ),
            ),
          ],
        ),
      ),
      content: SizedBox(
        width: 660,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              '点击缩略界面应用主题。',
              style: TextStyle(fontSize: 12, color: t.dim),
            ),
            const SizedBox(height: 16),
            Row(
              children: [
                for (final color in ThemeColor.values) ...[
                  if (color != ThemeColor.values.first) const SizedBox(width: 12),
                  Expanded(
                    child: _ThemePreviewCard(
                      color: color,
                      selected: color == currentColor,
                      onTap: () {
                        onColorChanged(color);
                        Navigator.pop(context);
                      },
                    ),
                  ),
                ],
              ],
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          key: const Key('theme-color-dialog-close'),
          onPressed: () => Navigator.pop(context),
          child: const Text('关闭'),
        ),
      ],
    );
  }
}

class _ThemePreviewCard extends StatelessWidget {
  final ThemeColor color;
  final bool selected;
  final VoidCallback onTap;

  const _ThemePreviewCard({
    required this.color,
    required this.selected,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final previewTheme = buildAppTheme(color);
    final previewTokens = previewTheme.extension<AppTokens>()!;

    Widget slotSwatch(String slot, Color swatchColor) => Expanded(
          child: Container(
            key: Key('theme-color-swatch-${color.wire}-$slot'),
            height: 7,
            decoration: BoxDecoration(
              color: swatchColor,
              borderRadius: BorderRadius.circular(4),
            ),
          ),
        );

    return Material(
      color: selected ? t.primarySoft : t.surface,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(12),
        side: BorderSide(
          color: selected ? t.primary : t.border,
          width: selected ? 1.5 : 1,
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        key: Key('theme-color-${color.wire}'),
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.all(10),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      color.label,
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w700,
                        color: selected ? t.primaryInk : t.ink,
                      ),
                    ),
                  ),
                  Icon(
                    selected ? Icons.check_circle : Icons.circle_outlined,
                    size: 18,
                    color: selected ? t.primary : t.faint,
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Row(
                children: [
                  slotSwatch('0', previewTokens.primary),
                  const SizedBox(width: 5),
                  slotSwatch('1', previewTokens.accent1),
                  const SizedBox(width: 5),
                  slotSwatch('2', previewTokens.accent2),
                ],
              ),
              const SizedBox(height: 8),
              SizedBox(
                key: Key('theme-color-preview-${color.wire}'),
                height: 126,
                child: Theme(
                  data: previewTheme,
                  child: const IgnorePointer(child: _MiniAppPreview()),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _MiniAppPreview extends StatelessWidget {
  const _MiniAppPreview();

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Container(
      decoration: BoxDecoration(
        color: t.bg,
        border: Border.all(color: t.border),
        borderRadius: BorderRadius.circular(8),
      ),
      clipBehavior: Clip.antiAlias,
      child: Row(
        children: [
          Container(
            width: 38,
            color: t.surface,
            padding: const EdgeInsets.symmetric(vertical: 8, horizontal: 6),
            child: Column(
              children: [
                Container(
                  width: 18,
                  height: 18,
                  decoration: BoxDecoration(
                    gradient: LinearGradient(colors: [t.brandA, t.brandB]),
                    borderRadius: BorderRadius.circular(5),
                  ),
                ),
                const SizedBox(height: 10),
                for (var i = 0; i < 3; i++)
                  Container(
                    height: 7,
                    margin: const EdgeInsets.only(bottom: 7),
                    decoration: BoxDecoration(
                      color: i == 0 ? t.primarySoft : t.border,
                      borderRadius: BorderRadius.circular(3),
                    ),
                  ),
              ],
            ),
          ),
          Expanded(
            child: Padding(
              padding: const EdgeInsets.all(9),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Container(width: 66, height: 8, color: t.ink),
                  const SizedBox(height: 5),
                  Container(width: 94, height: 5, color: t.faint),
                  const SizedBox(height: 12),
                  Container(
                    height: 39,
                    padding: const EdgeInsets.all(7),
                    decoration: BoxDecoration(
                      color: t.surface,
                      border: Border.all(color: t.border),
                      borderRadius: BorderRadius.circular(6),
                    ),
                    child: Row(
                      children: [
                        Icon(Icons.check_circle, size: 14, color: t.accent1),
                        const SizedBox(width: 6),
                        Expanded(
                          child: Container(height: 6, color: t.primarySoft),
                        ),
                      ],
                    ),
                  ),
                  const Spacer(),
                  SizedBox(
                    height: 23,
                    child: FilledButton(
                      onPressed: () {},
                      style: FilledButton.styleFrom(
                        padding: const EdgeInsets.symmetric(horizontal: 10),
                        textStyle: const TextStyle(fontSize: 9),
                      ),
                      child: const Text('主要操作'),
                    ),
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}
