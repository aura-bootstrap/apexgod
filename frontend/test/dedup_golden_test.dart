import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_ui/app_state.dart';
import 'package:fengshen_ui/engine_client.dart';
import 'package:fengshen_ui/models.dart';
import 'package:fengshen_ui/pages/config_page.dart';
import 'package:fengshen_ui/theme.dart';

/// 生成去重参数页的明暗两版截图(供人工/工具验收,非 golden 比对)。
void main() {
  for (final brightness in Brightness.values) {
    testWidgets('去重参数页截图 ${brightness.name}', (t) async {
      t.view.physicalSize = const Size(1280, 860);
      t.view.devicePixelRatio = 1.0;
      addTearDown(t.view.resetPhysicalSize);
      final state = AppState(EngineClient());
      final page = configPages.firstWhere((p) => p.navId == 'dedup');
      final theme = brightness == Brightness.light
          ? buildAppTheme()
          : buildAppDarkTheme();
      await t.pumpWidget(MaterialApp(
        theme: theme,
        home: Scaffold(body: ConfigPageView(state: state, page: page)),
      ));
      await t.pumpAndSettle();
      expect(t.takeException(), isNull);
      await expectLater(
        find.byType(ConfigPageView),
        matchesGoldenFile('goldens/dedup_${brightness.name}.png'),
      );
    });
  }
}
