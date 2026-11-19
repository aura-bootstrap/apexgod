import 'package:flutter/material.dart';

/// 非颜色常量(不随明暗变化)。与开发版 AppConst 对齐。
abstract final class AppConst {
  static const radiusCard = 16.0;
  static const radiusCtrl = 10.0;
  static const fontFamily = 'Microsoft YaHei';
  static const fontMono = 'Cascadia Code';
}

enum AppAccent { primary, info, warning, violet }

/// 主题色板(ThemeExtension):组件经 context.tokens 取色。
/// 字段与开发版 AppTokens 同名,便于后续复用同款控件;构建管理器固定浅色。
class AppTokens extends ThemeExtension<AppTokens> {
  final Color bg, surface, border, ink, dim, faint;
  final Color primary, primaryInk, primarySoft;
  final Color primaryAction, onPrimaryAction;
  final Color success, successSoft, warn, warnSoft, danger, dangerSoft;
  final Color info, infoSoft;
  final Color violet, violetSoft;
  final Color consoleBg;
  final Color brandA, brandB;

  const AppTokens({
    required this.bg,
    required this.surface,
    required this.border,
    required this.ink,
    required this.dim,
    required this.faint,
    required this.primary,
    required this.primaryInk,
    required this.primarySoft,
    required this.primaryAction,
    required this.onPrimaryAction,
    required this.success,
    required this.successSoft,
    required this.warn,
    required this.warnSoft,
    required this.danger,
    required this.dangerSoft,
    required this.info,
    required this.infoSoft,
    required this.violet,
    required this.violetSoft,
    required this.consoleBg,
    required this.brandA,
    required this.brandB,
  });

  /// 浅色(默认蓝,与三端默认主题一致)。
  static const light = AppTokens(
    bg: Color(0xFFFFFFFF),
    surface: Color(0xFFFFFFFF),
    border: Color(0xFFE3E6ED),
    ink: Color(0xFF191C24),
    dim: Color(0xFF58616F),
    faint: Color(0xFF6A7381),
    primary: Color(0xFF2563EB),
    primaryInk: Color(0xFF1D4ED8),
    primarySoft: Color(0xFFE8F0FE),
    primaryAction: Color(0xFF1D4ED8),
    onPrimaryAction: Color(0xFFFFFFFF),
    success: Color(0xFF1E9E62),
    successSoft: Color(0xFFE4F6EC),
    warn: Color(0xFF9A6700),
    warnSoft: Color(0xFFFFF4D6),
    danger: Color(0xFFC03535),
    dangerSoft: Color(0xFFFBEAEA),
    info: Color(0xFF2563EB),
    infoSoft: Color(0xFFE8F0FE),
    violet: Color(0xFF6D28D9),
    violetSoft: Color(0xFFF0EBFF),
    consoleBg: Color(0xFF101623),
    brandA: Color(0xFF2563EB),
    brandB: Color(0xFF1D4ED8),
  );

  @override
  AppTokens copyWith({
    Color? primary,
    Color? primaryInk,
    Color? primarySoft,
    Color? primaryAction,
    Color? onPrimaryAction,
    Color? brandA,
    Color? brandB,
  }) =>
      AppTokens(
        bg: bg,
        surface: surface,
        border: border,
        ink: ink,
        dim: dim,
        faint: faint,
        primary: primary ?? this.primary,
        primaryInk: primaryInk ?? this.primaryInk,
        primarySoft: primarySoft ?? this.primarySoft,
        primaryAction: primaryAction ?? this.primaryAction,
        onPrimaryAction: onPrimaryAction ?? this.onPrimaryAction,
        success: success,
        successSoft: successSoft,
        warn: warn,
        warnSoft: warnSoft,
        danger: danger,
        dangerSoft: dangerSoft,
        info: info,
        infoSoft: infoSoft,
        violet: violet,
        violetSoft: violetSoft,
        consoleBg: consoleBg,
        brandA: brandA ?? this.brandA,
        brandB: brandB ?? this.brandB,
      );

  @override
  AppTokens lerp(AppTokens? other, double t) => t < 0.5 ? this : other!;
}

extension AppAccentX on AppTokens {
  ({Color ink, Color soft}) accent(AppAccent accent) => switch (accent) {
    AppAccent.primary => (ink: primaryInk, soft: primarySoft),
    AppAccent.info => (ink: info, soft: infoSoft),
    AppAccent.warning => (ink: warn, soft: warnSoft),
    AppAccent.violet => (ink: violet, soft: violetSoft),
  };
}

extension AppTokensX on BuildContext {
  AppTokens get tokens => Theme.of(this).extension<AppTokens>()!;
}

ThemeData _build(AppTokens t) {
  final base = ThemeData.light(useMaterial3: true);
  final scheme = ColorScheme.light(
    primary: t.primaryAction,
    onPrimary: t.onPrimaryAction,
    primaryContainer: t.primarySoft,
    onPrimaryContainer: t.primaryInk,
    surface: t.bg,
    onSurface: t.ink,
    surfaceContainerHighest: t.surface,
    outline: t.border,
    outlineVariant: t.border,
    error: t.danger,
  );
  return base.copyWith(
    colorScheme: scheme,
    scaffoldBackgroundColor: t.bg,
    textTheme: base.textTheme.apply(fontFamily: AppConst.fontFamily),
    extensions: [t],
    cardTheme: CardThemeData(
      color: t.surface,
      elevation: 0.6,
      shadowColor: const Color(0x0F161C28),
      margin: EdgeInsets.zero,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCard),
        side: BorderSide(color: t.border),
      ),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        backgroundColor: t.primaryAction,
        foregroundColor: t.onPrimaryAction,
        textStyle: const TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w600,
            fontFamily: AppConst.fontFamily),
        padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 12),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        ),
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        foregroundColor: t.dim,
        textStyle: const TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w600,
            fontFamily: AppConst.fontFamily),
        padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 12),
        side: BorderSide(color: t.border),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        ),
      ),
    ),
    inputDecorationTheme: InputDecorationTheme(
      isDense: true,
      filled: true,
      fillColor: t.surface,
      contentPadding: const EdgeInsets.symmetric(horizontal: 13, vertical: 11),
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        borderSide: BorderSide(color: t.border),
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        borderSide: BorderSide(color: t.border),
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        borderSide: BorderSide(color: t.primary, width: 1.5),
      ),
      errorBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(AppConst.radiusCtrl),
        borderSide: BorderSide(color: t.danger),
      ),
      hintStyle: TextStyle(fontSize: 12, color: t.faint),
    ),
    dividerTheme: DividerThemeData(color: t.border, thickness: 1, space: 1),
    snackBarTheme: SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      contentTextStyle: const TextStyle(fontFamily: AppConst.fontFamily),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10)),
    ),
    progressIndicatorTheme: ProgressIndicatorThemeData(
      linearTrackColor: Color.lerp(t.primary, t.surface, 0.7),
    ),
    scrollbarTheme: ScrollbarThemeData(
      thumbVisibility: const WidgetStatePropertyAll(true),
      thickness: WidgetStateProperty.resolveWith((states) =>
          states.contains(WidgetState.hovered) ? 10.0 : 7.0),
      radius: const Radius.circular(4),
      thumbColor: WidgetStateProperty.resolveWith((states) =>
          states.contains(WidgetState.hovered)
              ? t.faint.withValues(alpha: .85)
              : t.faint.withValues(alpha: .55)),
      crossAxisMargin: 2,
    ),
  );
}

ThemeData buildAppTheme() => _build(AppTokens.light);