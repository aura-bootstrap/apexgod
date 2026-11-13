import 'package:flutter/material.dart';

import 'widgets/slider_thumb.dart';
import 'theme_color.dart';

export 'theme_color.dart';

/// 非颜色常量(不随明暗变化)。
abstract final class AppConst {
  static const radiusCard = 16.0;
  static const radiusCtrl = 10.0;
  static const fontFamily = 'Microsoft YaHei';
  static const fontMono = 'Cascadia Code';
}

enum AppAccent { primary, info, warning, violet }

/// 主题色板(ThemeExtension):浅色/深色两套,组件经 context.tokens 取色。
class AppTokens extends ThemeExtension<AppTokens> {
  final Color bg, surface, border, ink, dim, faint;
  final Color primary, primaryInk, primarySoft;
  final Color primaryAction, onPrimaryAction;
  final Color success, successSoft, warn, warnSoft, danger, dangerSoft;
  final Color info, infoSoft;
  final Color violet, violetSoft;
  final Color consoleBg;
  final Color brandA, brandB; // 品牌 logo 渐变起止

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

  /// 浅色(方案 B:ModelSurge Upstream 翡翠绿控制台)。
  static const light = AppTokens(
    bg: Color(0xFFFFFFFF),
    surface: Color(0xFFFFFFFF),
    border: Color(0xFFE3E6ED),
    ink: Color(0xFF191C24),
    dim: Color(0xFF58616F),
    faint: Color(0xFF6A7381),
    primary: Color(0xFF16A249),
    primaryInk: Color(0xFF147638),
    primarySoft: Color(0xFFDEF2E2),
    primaryAction: Color(0xFF157E3C),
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
    brandA: Color(0xFF16A249),
    brandB: Color(0xFF147638),
  );

  /// 深色(跟随系统)。
  static const dark = AppTokens(
    bg: Color(0xFF0F141C),
    surface: Color(0xFF161D29),
    border: Color(0xFF263040),
    ink: Color(0xFFE9EDF5),
    dim: Color(0xFFB4BDCC),
    faint: Color(0xFF98A2B6),
    primary: Color(0xFF38C276),
    primaryInk: Color(0xFFA2E6BB),
    primarySoft: Color(0xFF173626),
    primaryAction: Color(0xFF38C276),
    onPrimaryAction: Color(0xFF0E1219),
    success: Color(0xFF3FBF7F),
    successSoft: Color(0xFF15362B),
    warn: Color(0xFFE0A83C),
    warnSoft: Color(0xFF3A2E15),
    danger: Color(0xFFE26868),
    dangerSoft: Color(0xFF3D2020),
    info: Color(0xFF7DD3FC),
    infoSoft: Color(0xFF172D44),
    violet: Color(0xFF9E8CFC),
    violetSoft: Color(0xFF2B2547),
    consoleBg: Color(0xFF0A0F17),
    brandA: Color(0xFF38C276),
    brandB: Color(0xFF147638),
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

ThemeData _build(AppTokens t, Brightness brightness) {
  final isDark = brightness == Brightness.dark;
  final base = isDark
      ? ThemeData.dark(useMaterial3: true)
      : ThemeData.light(useMaterial3: true);
  final scheme = (isDark ? ColorScheme.dark : ColorScheme.light)(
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
      shadowColor: isDark ? Colors.transparent : const Color(0x0F161C28),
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
        // 显式钉字体族:按钮 textStyle 若缺 fontFamily,合并链上会丢掉
        // textTheme 的族设置回退 Roboto(中文 tofu;golden 离屏渲染实锤)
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
    sliderTheme: SliderThemeData(
      trackHeight: 4,
      activeTrackColor: t.primary,
      inactiveTrackColor: isDark ? const Color(0xFF2A3446) : const Color(0xFFC2C9D6),
      overlayColor: t.primary.withValues(alpha: .08),
      // 白芯+主色描边环:浅色底上清晰、不笨重
      thumbShape: RingThumbShape(fill: t.surface, ring: t.primary),
      rangeThumbShape: RingRangeThumbShape(fill: t.surface, ring: t.primary),
      overlayShape: const RoundSliderOverlayShape(overlayRadius: 16),
    ),
    dividerTheme: DividerThemeData(color: t.border, thickness: 1, space: 1),
    snackBarTheme: SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      backgroundColor: isDark ? const Color(0xFF263040) : null,
      contentTextStyle: TextStyle(color: isDark ? t.ink : null, fontFamily: AppConst.fontFamily),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10)),
    ),
    progressIndicatorTheme: ProgressIndicatorThemeData(
      // 轨道色随主题色派生(主色向卡面混 70%),总进度/子任务进度条整条跟随主题
      linearTrackColor: Color.lerp(t.primary, t.surface, 0.7),
    ),
    // 滚动条全局常驻:桌面端 Material 默认 thumbVisibility=null(闲置自动隐藏),
    // 用户感知为「滚动条失效」——无可抓滑块、不知页面可滚;主题级钉常驻,
    // 悬停加粗加深,对话框/下拉菜单等嵌套滚动一并生效;
    // 无溢出时 SDK 自动隐藏(_handleScrollNotification 判 maxScrollExtent<=min),不占位。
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

AppTokens appTokensFor(ThemeColor color, Brightness brightness) {
  final palette = ThemePalette.of(color, brightness);
  final base = brightness == Brightness.dark ? AppTokens.dark : AppTokens.light;
  return base.copyWith(
    primary: palette.primary,
    primaryInk: palette.primaryInk,
    primarySoft: palette.primarySoft,
    primaryAction: palette.primaryAction,
    onPrimaryAction: palette.onPrimaryAction,
    brandA: palette.brandA,
    brandB: palette.brandB,
  );
}

ThemeData buildAppTheme([ThemeColor? color]) => _build(
      color == null
          ? AppTokens.light
          : appTokensFor(color, Brightness.light),
      Brightness.light,
    );

ThemeData buildAppDarkTheme([ThemeColor? color]) => _build(
      color == null ? AppTokens.dark : appTokensFor(color, Brightness.dark),
      Brightness.dark,
    );
