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

enum AppAccent { slot0, slot1, slot2 }

/// 主题色板(ThemeExtension):浅色/深色两套,组件经 context.tokens 取色。
class AppTokens extends ThemeExtension<AppTokens> {
  final Color bg, surface, border, ink, dim, faint;

  // 0 号槽：主操作、选中态、焦点与主进度
  final Color primary, primaryInk, primarySoft;
  final Color primaryAction, onPrimaryAction;

  // 1 号槽：成功、完成、通过、许可有效与版本进度
  final Color accent1, accent1Ink, accent1Soft;

  // 2 号槽：警告、性能提示、次要数据与小面积重点
  final Color accent2, accent2Ink, accent2Soft;

  final Color danger, dangerSoft;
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
    required this.accent1,
    required this.accent1Ink,
    required this.accent1Soft,
    required this.accent2,
    required this.accent2Ink,
    required this.accent2Soft,
    required this.danger,
    required this.dangerSoft,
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
    danger: Color(0xFFC03535),
    dangerSoft: Color(0xFFFBEAEA),
    consoleBg: Color(0xFF101623),
    brandA: Color(0xFF3657C7),
    brandB: Color(0xFF2842A0),
  );

  /// 深色(跟随系统)。
  static const dark = AppTokens(
    bg: Color(0xFF0F141C),
    surface: Color(0xFF161D29),
    border: Color(0xFF263040),
    ink: Color(0xFFE9EDF5),
    dim: Color(0xFFB4BDCC),
    faint: Color(0xFF98A2B6),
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
    danger: Color(0xFFE26868),
    dangerSoft: Color(0xFF3D2020),
    consoleBg: Color(0xFF0A0F17),
    brandA: Color(0xFF7892F8),
    brandB: Color(0xFF4A68D8),
  );

  @override
  AppTokens copyWith({
    Color? primary,
    Color? primaryInk,
    Color? primarySoft,
    Color? primaryAction,
    Color? onPrimaryAction,
    Color? accent1,
    Color? accent1Ink,
    Color? accent1Soft,
    Color? accent2,
    Color? accent2Ink,
    Color? accent2Soft,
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
        accent1: accent1 ?? this.accent1,
        accent1Ink: accent1Ink ?? this.accent1Ink,
        accent1Soft: accent1Soft ?? this.accent1Soft,
        accent2: accent2 ?? this.accent2,
        accent2Ink: accent2Ink ?? this.accent2Ink,
        accent2Soft: accent2Soft ?? this.accent2Soft,
        danger: danger,
        dangerSoft: dangerSoft,
        consoleBg: consoleBg,
        brandA: brandA ?? this.brandA,
        brandB: brandB ?? this.brandB,
      );

  @override
  AppTokens lerp(AppTokens? other, double t) => t < 0.5 ? this : other!;
}

extension AppAccentX on AppTokens {
  ({Color ink, Color soft}) accent(AppAccent accent) => switch (accent) {
    AppAccent.slot0 => (ink: primaryInk, soft: primarySoft),
    AppAccent.slot1 => (ink: accent1Ink, soft: accent1Soft),
    AppAccent.slot2 => (ink: accent2Ink, soft: accent2Soft),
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
    accent1: palette.accent1,
    accent1Ink: palette.accent1Ink,
    accent1Soft: palette.accent1Soft,
    accent2: palette.accent2,
    accent2Ink: palette.accent2Ink,
    accent2Soft: palette.accent2Soft,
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
