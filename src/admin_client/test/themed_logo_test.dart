import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/themed_logo.dart';

void main() {
  testWidgets('Logo 跟随三种主题色且保留白色双峰', (tester) async {
    final backgrounds = <Color>{};
    for (final themeColor in ThemeColor.values) {
      await tester.pumpWidget(MaterialApp(
        theme: buildAppTheme(themeColor),
        home: Align(
          alignment: Alignment.topLeft,
          child: RepaintBoundary(
            key: const Key('logo-boundary'),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(18),
              child: const SizedBox(
                width: 64,
                height: 64,
                child: ThemedLogo(size: 64),
              ),
            ),
          ),
        ),
      ));
      await tester.pumpAndSettle();
      await tester.runAsync(() => precacheImage(
            const AssetImage('assets/logo.png'),
            tester.element(find.byType(ThemedLogo)),
          ));
      await tester.pump();

      final boundary = tester.renderObject<RenderRepaintBoundary>(
        find.byKey(const Key('logo-boundary')),
      );
      final image = (await tester.runAsync(() => boundary.toImage()))!;
      final bytes = await tester.runAsync(
        () => image.toByteData(format: ui.ImageByteFormat.rawRgba),
      );
      final background = _pixel(bytes!, 8, 8);
      final expectedHue = HSVColor.fromColor(
        ThemePalette.of(themeColor, Brightness.light).primary,
      ).hue;
      expect((HSVColor.fromColor(background).hue - expectedHue).abs(), lessThan(2));
      for (final point in const [(40, 32), (16, 40)]) {
        final white = _pixel(bytes, point.$1, point.$2);
        expect(white.r, greaterThan(0.98));
        expect(white.g, greaterThan(0.98));
        expect(white.b, greaterThan(0.98));
      }
      expect(_pixel(bytes, 0, 0).a, 0);
      backgrounds.add(background);
      image.dispose();
    }
    expect(backgrounds, hasLength(ThemeColor.values.length));
    expect(tester.takeException(), isNull);
  });
}

Color _pixel(ByteData bytes, int x, int y) {
  final offset = (y * 64 + x) * 4;
  return Color.fromARGB(
    bytes.getUint8(offset + 3),
    bytes.getUint8(offset),
    bytes.getUint8(offset + 1),
    bytes.getUint8(offset + 2),
  );
}
