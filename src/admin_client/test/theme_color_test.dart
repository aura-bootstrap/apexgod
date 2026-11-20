import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/theme_color_capsule.dart';

const _expectedLight = <ThemeColor, List<Color>>{
  ThemeColor.blue: [
    Color(0xFF3657C7),
    Color(0xFF2842A0),
    Color(0xFFE2E7F9),
    Color(0xFF2842A0),
    Color(0xFFFFFFFF),
    Color(0xFF178A97),
    Color(0xFF0C6771),
    Color(0xFFDFF2F4),
    Color(0xFFB77A17),
    Color(0xFF7F5307),
    Color(0xFFFFF0D5),
    Color(0xFF3657C7),
    Color(0xFF2842A0),
  ],
  ThemeColor.green: [
    Color(0xFF24754B),
    Color(0xFF195B38),
    Color(0xFFDFEFE6),
    Color(0xFF195B38),
    Color(0xFFFFFFFF),
    Color(0xFFC77B35),
    Color(0xFF90541C),
    Color(0xFFFAEBDD),
    Color(0xFF4A5A9C),
    Color(0xFF344379),
    Color(0xFFE6E9F5),
    Color(0xFF24754B),
    Color(0xFF195B38),
  ],
  ThemeColor.purple: [
    Color(0xFF8552B8),
    Color(0xFF653A93),
    Color(0xFFEEE4F7),
    Color(0xFF653A93),
    Color(0xFFFFFFFF),
    Color(0xFFC97758),
    Color(0xFF96503A),
    Color(0xFFFAE9E2),
    Color(0xFF3B7FA6),
    Color(0xFF28607F),
    Color(0xFFE2EFF6),
    Color(0xFF8552B8),
    Color(0xFF653A93),
  ],
};

const _expectedDark = <ThemeColor, List<Color>>{
  ThemeColor.blue: [
    Color(0xFF7892F8),
    Color(0xFFC7D3FF),
    Color(0xFF1E2B57),
    Color(0xFF7892F8),
    Color(0xFF0E1219),
    Color(0xFF4FC5CD),
    Color(0xFFACEBEF),
    Color(0xFF123B40),
    Color(0xFFE3B158),
    Color(0xFFF3D89A),
    Color(0xFF3A2B10),
    Color(0xFF7892F8),
    Color(0xFF4A68D8),
  ],
  ThemeColor.green: [
    Color(0xFF63C28C),
    Color(0xFFB1E8C8),
    Color(0xFF173326),
    Color(0xFF63C28C),
    Color(0xFF0E1219),
    Color(0xFFE3A76D),
    Color(0xFFF4D3B5),
    Color(0xFF392716),
    Color(0xFF909FE5),
    Color(0xFFC8D1F7),
    Color(0xFF222B4C),
    Color(0xFF63C28C),
    Color(0xFF2F7D52),
  ],
  ThemeColor.purple: [
    Color(0xFFB993ED),
    Color(0xFFDECAF8),
    Color(0xFF312449),
    Color(0xFFB993ED),
    Color(0xFF0E1219),
    Color(0xFFE9A88F),
    Color(0xFFF4CEBD),
    Color(0xFF3B261E),
    Color(0xFF74B7DC),
    Color(0xFFB9E1F5),
    Color(0xFF17313F),
    Color(0xFFB993ED),
    Color(0xFF8552B8),
  ],
};

List<Color> _paletteValues(ThemePalette palette) => [
      palette.primary,
      palette.primaryInk,
      palette.primarySoft,
      palette.primaryAction,
      palette.onPrimaryAction,
      palette.accent1,
      palette.accent1Ink,
      palette.accent1Soft,
      palette.accent2,
      palette.accent2Ink,
      palette.accent2Soft,
      palette.brandA,
      palette.brandB,
    ];

void _expectTokens(AppTokens tokens, List<Color> values) {
  expect(
    [
      tokens.primary,
      tokens.primaryInk,
      tokens.primarySoft,
      tokens.primaryAction,
      tokens.onPrimaryAction,
      tokens.accent1,
      tokens.accent1Ink,
      tokens.accent1Soft,
      tokens.accent2,
      tokens.accent2Ink,
      tokens.accent2Soft,
      tokens.brandA,
      tokens.brandB,
    ],
    values,
  );
}

void main() {
  test('主题色选择顺序为蓝绿紫', () {
    expect(ThemeColor.values, [ThemeColor.blue, ThemeColor.green, ThemeColor.purple]);
  });

  test('三套主题的浅色与深色三槽颜色精确', () {
    for (final color in ThemeColor.values) {
      final light = ThemePalette.of(color, Brightness.light);
      final dark = ThemePalette.of(color, Brightness.dark);
      expect(_paletteValues(light), _expectedLight[color], reason: '$color light');
      expect(_paletteValues(dark), _expectedDark[color], reason: '$color dark');
      expect(light.primary, isNot(dark.primary));
      _expectTokens(appTokensFor(color, Brightness.light), _expectedLight[color]!);
      _expectTokens(appTokensFor(color, Brightness.dark), _expectedDark[color]!);
    }
  });

  test('默认三槽与蓝色主题一致', () {
    _expectTokens(AppTokens.light, _expectedLight[ThemeColor.blue]!);
    _expectTokens(AppTokens.dark, _expectedDark[ThemeColor.blue]!);
  });

  test('三槽随主题切换，中性色与危险色保持稳定', () {
    for (final brightness in Brightness.values) {
      final base = brightness == Brightness.dark ? AppTokens.dark : AppTokens.light;
      for (final color in ThemeColor.values) {
        final tokens = appTokensFor(color, brightness);
        final palette = ThemePalette.of(color, brightness);
        expect(tokens.primary, palette.primary);
        expect(tokens.accent1, palette.accent1);
        expect(tokens.accent1Ink, palette.accent1Ink);
        expect(tokens.accent1Soft, palette.accent1Soft);
        expect(tokens.accent2, palette.accent2);
        expect(tokens.accent2Ink, palette.accent2Ink);
        expect(tokens.accent2Soft, palette.accent2Soft);
        expect(tokens.bg, base.bg);
        expect(tokens.surface, base.surface);
        expect(tokens.border, base.border);
        expect(tokens.ink, base.ink);
        expect(tokens.dim, base.dim);
        expect(tokens.faint, base.faint);
        expect(tokens.danger, base.danger);
        expect(tokens.dangerSoft, base.dangerSoft);
      }
    }
  });

  test('ThemeColor 未知持久化值回退到指定原生色', () {
    expect(ThemeColor.fromWire('purple', ThemeColor.blue), ThemeColor.purple);
    expect(ThemeColor.fromWire('green', ThemeColor.blue), ThemeColor.green);
    expect(ThemeColor.fromWire('blue', ThemeColor.purple), ThemeColor.blue);
    expect(ThemeColor.fromWire('other', ThemeColor.green), ThemeColor.green);
    expect(ThemeColor.fromWire(null, ThemeColor.blue), ThemeColor.blue);
  });

  testWidgets('右上角X与右下角关闭均可关闭主题弹窗', (tester) async {
    await tester.pumpWidget(const _ThemeHarness());
    await tester.tap(find.byKey(const Key('theme-color-switch')));
    await tester.pumpAndSettle();

    final dialog = find.byKey(const Key('theme-color-dialog'));
    final dialogRect = tester.getRect(
      find.descendant(of: dialog, matching: find.byType(Material)).first,
    );
    final x = find.byKey(const Key('theme-color-dialog-x'));
    final xButton = tester.widget<IconButton>(x);
    expect(xButton.color, tester.element(x).tokens.faint);
    expect(xButton.splashRadius, 16);
    final xIcon = tester.widget<Icon>(find.descendant(of: x, matching: find.byType(Icon)));
    expect(xIcon.icon, Icons.close);
    expect(xIcon.size, 19);
    final xRect = tester.getRect(x);
    expect(dialogRect.right - xRect.center.dx, 32);
    expect(xRect.center.dy - dialogRect.top, 32);
    final close = find.byKey(const Key('theme-color-dialog-close'));
    expect(tester.widget(close), isA<TextButton>());
    final closeRect = tester.getRect(close);
    expect(closeRect.center.dx, greaterThan(dialogRect.center.dx));
    expect(closeRect.center.dy, greaterThan(dialogRect.center.dy));
    await tester.tap(close);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('theme-color-dialog')), findsNothing);

    await tester.tap(find.byKey(const Key('theme-color-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('theme-color-dialog-x')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('theme-color-dialog')), findsNothing);
  });

  testWidgets('固定白色浅色，主题预览与切换同步三槽', (tester) async {
    await tester.pumpWidget(const _ThemeHarness());
    var app = tester.widget<MaterialApp>(find.byType(MaterialApp));
    expect(app.themeMode, ThemeMode.light);
    expect(app.theme!.scaffoldBackgroundColor, const Color(0xFFFFFFFF));
    expect(find.byKey(const Key('theme-color-toggle-mode')), findsNothing);

    await tester.tap(find.byKey(const Key('theme-color-switch')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('theme-color-dialog')), findsOneWidget);
    expect(find.text('主要操作'), findsNWidgets(3));
    for (final color in ThemeColor.values) {
      final preview = find.byKey(Key('theme-color-preview-${color.wire}'));
      final theme = tester.widget<Theme>(
        find.descendant(of: preview, matching: find.byType(Theme)).first,
      );
      final tokens = theme.data.extension<AppTokens>()!;
      final expected = ThemePalette.of(color, Brightness.light);
      expect(theme.data.brightness, Brightness.light);
      expect(theme.data.scaffoldBackgroundColor, const Color(0xFFFFFFFF));
      expect(tokens.primary, expected.primary);
      expect(tokens.accent1, expected.accent1);
      expect(tokens.accent2, expected.accent2);
      for (final (slot, swatchColor) in [
        ('0', expected.primary),
        ('1', expected.accent1),
        ('2', expected.accent2),
      ]) {
        final swatch = tester.widget<Container>(
          find.byKey(Key('theme-color-swatch-${color.wire}-$slot')),
        );
        expect((swatch.decoration! as BoxDecoration).color, swatchColor);
      }
    }

    await tester.tap(find.byKey(const Key('theme-color-green')));
    await tester.pumpAndSettle();
    final harness = tester.state<_ThemeHarnessState>(find.byType(_ThemeHarness));
    expect(harness.color, ThemeColor.green);
    expect(find.byKey(const Key('theme-color-dialog')), findsNothing);
    final capsule = find.byKey(const Key('theme-color-switch'));
    final icon = tester.widget<Icon>(
      find.descendant(of: capsule, matching: find.byIcon(Icons.palette_outlined)),
    );
    expect(icon.color, tester.element(capsule).tokens.primaryInk);
    expect(icon.size, 14);

    await tester.tap(find.byKey(const Key('theme-color-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('theme-color-blue')));
    await tester.pumpAndSettle();
    expect(harness.color, ThemeColor.blue);
    app = tester.widget<MaterialApp>(find.byType(MaterialApp));
    expect(app.themeMode, ThemeMode.light);
    expect(app.theme!.scaffoldBackgroundColor, const Color(0xFFFFFFFF));
    expect(find.byKey(const Key('theme-color-toggle-mode')), findsNothing);
    expect(tester.takeException(), isNull);
  });
}

class _ThemeHarness extends StatefulWidget {
  const _ThemeHarness();

  @override
  State<_ThemeHarness> createState() => _ThemeHarnessState();
}

class _ThemeHarnessState extends State<_ThemeHarness> {
  ThemeColor color = ThemeColor.purple;

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      theme: buildAppTheme(color),
      themeMode: ThemeMode.light,
      home: Scaffold(
        body: Align(
          alignment: Alignment.bottomRight,
          child: ThemeColorCapsule(
            currentColor: color,
            onColorChanged: (next) => setState(() => color = next),
          ),
        ),
      ),
    );
  }
}
