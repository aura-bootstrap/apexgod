import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/theme_color_capsule.dart';

void main() {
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

  testWidgets('三张界面预览应用主题色，明暗切换与换色正交', (tester) async {
    await tester.pumpWidget(const _ThemeHarness());
    await tester.tap(find.byKey(const Key('theme-color-switch')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('theme-color-dialog')), findsOneWidget);
    expect(find.text('主要操作'), findsNWidgets(3));
    for (final color in ThemeColor.values) {
      final preview = find.byKey(Key('theme-color-preview-${color.wire}'));
      expect(preview, findsOneWidget);
      expect(
        find.descendant(of: preview, matching: find.byType(FilledButton)),
        findsOneWidget,
      );
      final theme = tester.widget<Theme>(
        find.descendant(of: preview, matching: find.byType(Theme)).first,
      );
      expect(
        theme.data.extension<AppTokens>()!.primary,
        ThemePalette.of(color, Brightness.light).primary,
      );
    }

    await tester.tap(find.byKey(const Key('theme-color-green')));
    await tester.pumpAndSettle();
    var harness = tester.state<_ThemeHarnessState>(find.byType(_ThemeHarness));
    expect(harness.color, ThemeColor.green);
    expect(harness.mode, ThemeMode.light);
    expect(find.byKey(const Key('theme-color-dialog')), findsNothing);
    final dot = tester.widget<Container>(find.byKey(const Key('theme-color-dot')));
    expect((dot.decoration! as BoxDecoration).color, const Color(0xFF16A249));

    await tester.tap(find.byKey(const Key('theme-color-switch')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('theme-color-toggle-mode')));
    await tester.pumpAndSettle();
    harness = tester.state<_ThemeHarnessState>(find.byType(_ThemeHarness));
    expect(harness.mode, ThemeMode.dark);
    expect(harness.color, ThemeColor.green);
    expect(find.byIcon(Icons.light_mode_outlined), findsOneWidget);
    for (final color in ThemeColor.values) {
      final preview = find.byKey(Key('theme-color-preview-${color.wire}'));
      final theme = tester.widget<Theme>(
        find.descendant(of: preview, matching: find.byType(Theme)).first,
      );
      expect(theme.data.brightness, Brightness.dark);
      expect(
        theme.data.extension<AppTokens>()!.primary,
        ThemePalette.of(color, Brightness.dark).primary,
      );
    }

    await tester.tap(find.byKey(const Key('theme-color-blue')));
    await tester.pumpAndSettle();
    harness = tester.state<_ThemeHarnessState>(find.byType(_ThemeHarness));
    expect(harness.color, ThemeColor.blue);
    expect(harness.mode, ThemeMode.dark);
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
  ThemeMode mode = ThemeMode.light;

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      theme: buildAppTheme(color),
      darkTheme: buildAppDarkTheme(color),
      themeMode: mode,
      home: Scaffold(
        body: Align(
          alignment: Alignment.bottomRight,
          child: ThemeColorCapsule(
            currentColor: color,
            onColorChanged: (next) => setState(() => color = next),
            onCycleTheme: () => setState(() {
              mode = mode == ThemeMode.dark ? ThemeMode.light : ThemeMode.dark;
            }),
          ),
        ),
      ),
    );
  }
}
