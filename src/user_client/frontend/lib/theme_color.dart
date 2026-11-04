import 'package:flutter/material.dart';

enum ThemeColor {
  purple('purple', '紫色'),
  green('green', '绿色'),
  blue('blue', '蓝色');

  final String wire;
  final String label;
  const ThemeColor(this.wire, this.label);

  static ThemeColor fromWire(Object? value, ThemeColor fallback) {
    for (final color in ThemeColor.values) {
      if (color.wire == value) return color;
    }
    return fallback;
  }
}

class ThemePalette {
  final Color primary;
  final Color primaryInk;
  final Color primarySoft;
  final Color primaryAction;
  final Color onPrimaryAction;
  final Color brandA;
  final Color brandB;

  const ThemePalette({
    required this.primary,
    required this.primaryInk,
    required this.primarySoft,
    required this.primaryAction,
    required this.onPrimaryAction,
    required this.brandA,
    required this.brandB,
  });

  static ThemePalette of(ThemeColor color, Brightness brightness) {
    final dark = brightness == Brightness.dark;
    return switch (color) {
      ThemeColor.purple => dark ? _purpleDark : _purpleLight,
      ThemeColor.green => dark ? _greenDark : _greenLight,
      ThemeColor.blue => dark ? _blueDark : _blueLight,
    };
  }
}

const _purpleLight = ThemePalette(
  primary: Color(0xFF7C3AED),
  primaryInk: Color(0xFF5B21B6),
  primarySoft: Color(0xFFE6E1FB),
  primaryAction: Color(0xFF6D28D9),
  onPrimaryAction: Color(0xFFFFFFFF),
  brandA: Color(0xFF8B5CF6),
  brandB: Color(0xFF6D28D9),
);

const _purpleDark = ThemePalette(
  primary: Color(0xFFA78BFA),
  primaryInk: Color(0xFFD8CCFA),
  primarySoft: Color(0xFF2A2347),
  primaryAction: Color(0xFF9E8CFC),
  onPrimaryAction: Color(0xFF0E1219),
  brandA: Color(0xFFA78BFA),
  brandB: Color(0xFF6D28D9),
);

const _greenLight = ThemePalette(
  primary: Color(0xFF16A249),
  primaryInk: Color(0xFF147638),
  primarySoft: Color(0xFFDEF2E2),
  primaryAction: Color(0xFF157E3C),
  onPrimaryAction: Color(0xFFFFFFFF),
  brandA: Color(0xFF16A249),
  brandB: Color(0xFF147638),
);

const _greenDark = ThemePalette(
  primary: Color(0xFF38C276),
  primaryInk: Color(0xFFA2E6BB),
  primarySoft: Color(0xFF173626),
  primaryAction: Color(0xFF38C276),
  onPrimaryAction: Color(0xFF0E1219),
  brandA: Color(0xFF38C276),
  brandB: Color(0xFF147638),
);

const _blueLight = ThemePalette(
  primary: Color(0xFF3B5BFD),
  primaryInk: Color(0xFF2E49D6),
  primarySoft: Color(0xFFDEE6FF),
  primaryAction: Color(0xFF2E49D6),
  onPrimaryAction: Color(0xFFFFFFFF),
  brandA: Color(0xFF3B5BFD),
  brandB: Color(0xFF2E49D6),
);

const _blueDark = ThemePalette(
  primary: Color(0xFF6B85FF),
  primaryInk: Color(0xFFC3CFFF),
  primarySoft: Color(0xFF24305C),
  primaryAction: Color(0xFF6B85FF),
  onPrimaryAction: Color(0xFF0E1219),
  brandA: Color(0xFF5E79F0),
  brandB: Color(0xFF3B5BFD),
);
