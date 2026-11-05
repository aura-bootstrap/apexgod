import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/theme_color_capsule.dart';

void main() {
  test('主题色选择顺序为蓝绿紫', () {
    expect(ThemeColor.values, [ThemeColor.blue, ThemeColor.green, ThemeColor.purple]);
  });

  test('六套品牌 token 主色精确且浅深各异', () {
    const expected = {
      ThemeColor.purple: (Color(0xFF7C3AED), Color(0xFFA78BFA)),
      ThemeColor.green: (Color(0xFF16A249), Color(0xFF38C276)),
      ThemeColor.blue: (Color(0xFF3B5BFD), Color(0xFF6B85FF)),
    };
    for (final color in ThemeColor.values) {
      final light = ThemePalette.of(color, Brightness.light);
      final dark = ThemePalette.of(color, Brightness.dark);
      expect(light.primary, expected[color]!.$1);
      expect(dark.primary, expected[color]!.$2);
      expect(light.primary, isNot(dark.primary));
      expect(appTokensFor(color, Brightness.light).primaryAction, light.primaryAction);
      expect(appTokensFor(color, Brightness.dark).brandA, dark.brandA);
    }
  });

  test('success/danger 等语义色不随主题色变化', () {
    for (final brightness in Brightness.values) {
      final base = brightness == Brightness.dark ? AppTokens.dark : AppTokens.light;
      for (final color in ThemeColor.values) {
        final tokens = appTokensFor(color, brightness);
        expect(tokens.success, base.success);
        expect(tokens.successSoft, base.successSoft);
        expect(tokens.danger, base.danger);
        expect(tokens.dangerSoft, base.dangerSoft);
        expect(tokens.warn, base.warn);
        expect(tokens.info, base.info);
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

  testWidgets('固定白色浅色，主题预览与切换只改变品牌色', (tester) async {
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
      expect(theme.data.brightness, Brightness.light);
      expect(theme.data.scaffoldBackgroundColor, const Color(0xFFFFFFFF));
      expect(
        theme.data.extension<AppTokens>()!.primary,
        ThemePalette.of(color, Brightness.light).primary,
      );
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
