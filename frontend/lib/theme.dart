import 'package:flutter/material.dart';

/// 设计 token,全部来自 designs/tauri.html(方案 A)。
abstract final class AppTokens {
  static const bg = Color(0xFFF5F6F8);
  static const surface = Color(0xFFFFFFFF);
  static const border = Color(0xFFE3E6EC);
  static const ink = Color(0xFF161C28);
  static const dim = Color(0xFF5B6472);
  static const faint = Color(0xFF8A93A3);
  static const primary = Color(0xFF3B5BFD);
  static const primaryInk = Color(0xFF2E49D6);
  static const primarySoft = Color(0xFFEDF1FF);
  static const success = Color(0xFF1E9E62);
  static const successSoft = Color(0xFFE4F6EC);
  static const warn = Color(0xFFC98A0B);
  static const danger = Color(0xFFC03535);
  static const dangerSoft = Color(0xFFFBEAEA);
  static const consoleBg = Color(0xFF101623);

  static const brandGreen = Color(0xFF16A34A);
  static const brandGreenDeep = Color(0xFF0D7A38);

  static const radiusCard = 12.0;
  static const radiusCtrl = 8.0;

  static const fontFamily = 'Microsoft YaHei';
  static const fontMono = 'Cascadia Code';
}

ThemeData buildAppTheme() {
  final base = ThemeData.light(useMaterial3: true);
  final scheme = ColorScheme.light(
    primary: AppTokens.primary,
    onPrimary: Colors.white,
    primaryContainer: AppTokens.primarySoft,
    onPrimaryContainer: AppTokens.primaryInk,
    surface: AppTokens.bg,
    onSurface: AppTokens.ink,
    surfaceContainerHighest: AppTokens.surface,
    outline: AppTokens.border,
    outlineVariant: AppTokens.border,
    error: AppTokens.danger,
  );
  return base.copyWith(
    colorScheme: scheme,
    scaffoldBackgroundColor: AppTokens.bg,
    textTheme: base.textTheme.apply(fontFamily: AppTokens.fontFamily),
    cardTheme: CardThemeData(
      color: AppTokens.surface,
      elevation: 0,
      margin: EdgeInsets.zero,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppTokens.radiusCard),
        side: const BorderSide(color: AppTokens.border),
      ),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        backgroundColor: AppTokens.primary,
        foregroundColor: Colors.white,
        textStyle: const TextStyle(fontSize: 13, fontWeight: FontWeight.w600),
        padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 12),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
        ),
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        foregroundColor: AppTokens.dim,
        textStyle: const TextStyle(fontSize: 13, fontWeight: FontWeight.w600),
        padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 12),
        side: const BorderSide(color: AppTokens.border),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
        ),
      ),
    ),
    inputDecorationTheme: InputDecorationTheme(
      isDense: true,
      filled: true,
      fillColor: AppTokens.surface,
      contentPadding: const EdgeInsets.symmetric(horizontal: 13, vertical: 11),
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
        borderSide: const BorderSide(color: AppTokens.border),
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
        borderSide: const BorderSide(color: AppTokens.border),
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
        borderSide: const BorderSide(color: AppTokens.primary, width: 1.5),
      ),
      errorBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppTokens.radiusCtrl),
        borderSide: const BorderSide(color: AppTokens.danger),
      ),
    ),
    sliderTheme: const SliderThemeData(
      trackHeight: 4,
      activeTrackColor: AppTokens.primary,
      inactiveTrackColor: Color(0xFFE6E9F0),
      thumbColor: Colors.white,
      overlayColor: Color(0x143B5BFD),
    ),
    dividerTheme: const DividerThemeData(color: AppTokens.border, thickness: 1, space: 1),
    snackBarTheme: SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10)),
    ),
  );
}
