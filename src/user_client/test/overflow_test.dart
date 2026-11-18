import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/modes/traditional/pages/run_page.dart';
import 'package:fengshen_user_client/theme.dart';

/// 窄窗口(175% DPI 下 1280 物理像素 ≈ 731 逻辑像素)不溢出回归。
/// Flutter 会在溢出时抛 RenderFlex overflow 异常,takeException 捕获。
void main() {
  AppState makeState() => AppState(EngineClient());

  for (final brightness in Brightness.values) {
    for (final page in configPages) {
      testWidgets('配置页 ${page.navId} @731px @${brightness.name} 无溢出',
          (t) async {
        t.view.physicalSize = const Size(731, 860);
        t.view.devicePixelRatio = 1.0;
        addTearDown(t.view.resetPhysicalSize);
        final theme = brightness == Brightness.light
            ? buildAppTheme()
            : buildAppDarkTheme();
        await t.pumpWidget(MaterialApp(
          theme: theme,
          home: Scaffold(
            body: ConfigPageView(state: makeState(), page: page),
          ),
        ));
        await t.pumpAndSettle();
        expect(t.takeException(), isNull);
      });
    }
    testWidgets('运行页 @731px @${brightness.name} 无溢出', (t) async {
      t.view.physicalSize = const Size(731, 860);
      t.view.devicePixelRatio = 1.0;
      addTearDown(t.view.resetPhysicalSize);
      final theme = brightness == Brightness.light
          ? buildAppTheme()
          : buildAppDarkTheme();
      await t.pumpWidget(MaterialApp(
        theme: theme,
        home: Scaffold(body: RunPage(state: makeState())),
      ));
      await t.pumpAndSettle();
      expect(t.takeException(), isNull);
    });
  }

  test('主题扩展:明暗两套 token 均注册', () {
    final l = buildAppTheme();
    final d = buildAppDarkTheme();
    expect(l.extension<AppTokens>(), isNotNull);
    expect(d.extension<AppTokens>(), isNotNull);
    expect(l.brightness, Brightness.light);
    expect(d.brightness, Brightness.dark);
  });
}
