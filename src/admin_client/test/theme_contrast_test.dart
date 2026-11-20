import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/theme.dart';

double _contrast(Color foreground, Color background) {
  final first = foreground.computeLuminance();
  final second = background.computeLuminance();
  return (math.max(first, second) + .05) / (math.min(first, second) + .05);
}

void _expectContrast(
  String label,
  Color foreground,
  Color background,
  double minimum,
) {
  final ratio = _contrast(foreground, background);
  expect(
    ratio,
    greaterThanOrEqualTo(minimum),
    reason: '$label 对比度 ${ratio.toStringAsFixed(2)} 低于 $minimum',
  );
}

void main() {
  test('三套主题明暗三槽满足文字与边框对比度', () {
    for (final brightness in Brightness.values) {
      for (final color in ThemeColor.values) {
        final t = appTokensFor(color, brightness);
        final mode = '$color ${brightness.name}';
        _expectContrast('$mode 正文', t.ink, t.surface, 4.5);
        _expectContrast('$mode 次级正文', t.dim, t.surface, 4.5);
        _expectContrast('$mode 主槽 InK/Soft', t.primaryInk, t.primarySoft, 4.5);
        _expectContrast('$mode 副 1 InK/Soft', t.accent1Ink, t.accent1Soft, 4.5);
        _expectContrast('$mode 副 2 InK/Soft', t.accent2Ink, t.accent2Soft, 4.5);
        _expectContrast(
            '$mode 主按钮', t.onPrimaryAction, t.primaryAction, 4.5);
        _expectContrast('$mode 主焦点边框', t.primary, t.surface, 3);
        _expectContrast('$mode 副 1 填充', t.accent1, t.surface, 3);
        _expectContrast('$mode 副 2 填充', t.accent2, t.surface, 3);
        _expectContrast('$mode 错误色', t.danger, t.surface, 3);
      }
    }
  });
}