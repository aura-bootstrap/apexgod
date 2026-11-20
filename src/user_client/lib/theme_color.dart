import 'package:flutter/material.dart';

enum ThemeColor {
  blue('blue', '蓝色'),
  green('green', '绿色'),
  purple('purple', '紫色');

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
  // 0 号槽：主操作、选中态、焦点与主进度
  final Color primary;
  final Color primaryInk;
  final Color primarySoft;
  final Color primaryAction;
  final Color onPrimaryAction;

  // 1 号槽：成功、完成、通过、许可有效与版本进度
  final Color accent1;
  final Color accent1Ink;
  final Color accent1Soft;

  // 2 号槽：警告、性能提示、次要数据与小面积重点
  final Color accent2;
  final Color accent2Ink;
  final Color accent2Soft;

  final Color brandA;
  final Color brandB;

  const ThemePalette({
    required this.primary,
    required this.primaryInk,
    required this.primarySoft,
    required this.primaryAction,
    required this.onPrimaryAction,
    required this.accent1,
    required this.accent1Ink,
    required this.accent1Soft,
    required this.accent2,
    required this.accent2Ink,
    required this.accent2Soft,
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
  primary: Color(0xFF8552B8),
  primaryInk: Color(0xFF653A93),
  primarySoft: Color(0xFFEEE4F7),
  primaryAction: Color(0xFF653A93),
  onPrimaryAction: Color(0xFFFFFFFF),
  accent1: Color(0xFFC97758),
  accent1Ink: Color(0xFF96503A),
  accent1Soft: Color(0xFFFAE9E2),
  accent2: Color(0xFF3B7FA6),
  accent2Ink: Color(0xFF28607F),
  accent2Soft: Color(0xFFE2EFF6),
  brandA: Color(0xFF8552B8),
  brandB: Color(0xFF653A93),
);

const _purpleDark = ThemePalette(
  primary: Color(0xFFB993ED),
  primaryInk: Color(0xFFDECAF8),
  primarySoft: Color(0xFF312449),
  primaryAction: Color(0xFFB993ED),
  onPrimaryAction: Color(0xFF0E1219),
  accent1: Color(0xFFE9A88F),
  accent1Ink: Color(0xFFF4CEBD),
  accent1Soft: Color(0xFF3B261E),
  accent2: Color(0xFF74B7DC),
  accent2Ink: Color(0xFFB9E1F5),
  accent2Soft: Color(0xFF17313F),
  brandA: Color(0xFFB993ED),
  brandB: Color(0xFF8552B8),
);

const _greenLight = ThemePalette(
  primary: Color(0xFF24754B),
  primaryInk: Color(0xFF195B38),
  primarySoft: Color(0xFFDFEFE6),
  primaryAction: Color(0xFF195B38),
  onPrimaryAction: Color(0xFFFFFFFF),
  accent1: Color(0xFFC77B35),
  accent1Ink: Color(0xFF90541C),
  accent1Soft: Color(0xFFFAEBDD),
  accent2: Color(0xFF4A5A9C),
  accent2Ink: Color(0xFF344379),
  accent2Soft: Color(0xFFE6E9F5),
  brandA: Color(0xFF24754B),
  brandB: Color(0xFF195B38),
);

const _greenDark = ThemePalette(
  primary: Color(0xFF63C28C),
  primaryInk: Color(0xFFB1E8C8),
  primarySoft: Color(0xFF173326),
  primaryAction: Color(0xFF63C28C),
  onPrimaryAction: Color(0xFF0E1219),
  accent1: Color(0xFFE3A76D),
  accent1Ink: Color(0xFFF4D3B5),
  accent1Soft: Color(0xFF392716),
  accent2: Color(0xFF909FE5),
  accent2Ink: Color(0xFFC8D1F7),
  accent2Soft: Color(0xFF222B4C),
  brandA: Color(0xFF63C28C),
  brandB: Color(0xFF2F7D52),
);

const _blueLight = ThemePalette(
  primary: Color(0xFF3657C7),
  primaryInk: Color(0xFF2842A0),
  primarySoft: Color(0xFFE2E7F9),
  primaryAction: Color(0xFF2842A0),
  onPrimaryAction: Color(0xFFFFFFFF),
  accent1: Color(0xFF178A97),
  accent1Ink: Color(0xFF0C6771),
  accent1Soft: Color(0xFFDFF2F4),
  accent2: Color(0xFFB77A17),
  accent2Ink: Color(0xFF7F5307),
  accent2Soft: Color(0xFFFFF0D5),
  brandA: Color(0xFF3657C7),
  brandB: Color(0xFF2842A0),
);

const _blueDark = ThemePalette(
  primary: Color(0xFF7892F8),
  primaryInk: Color(0xFFC7D3FF),
  primarySoft: Color(0xFF1E2B57),
  primaryAction: Color(0xFF7892F8),
  onPrimaryAction: Color(0xFF0E1219),
  accent1: Color(0xFF4FC5CD),
  accent1Ink: Color(0xFFACEBEF),
  accent1Soft: Color(0xFF123B40),
  accent2: Color(0xFFE3B158),
  accent2Ink: Color(0xFFF3D89A),
  accent2Soft: Color(0xFF3A2B10),
  brandA: Color(0xFF7892F8),
  brandB: Color(0xFF4A68D8),
);
