import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/top_toast.dart';

/// 生成颜色与文案页(含色带开关)的明暗两版截图(供人工/工具验收,非 golden 比对)。
void main() {
  for (final brightness in Brightness.values) {
    testWidgets('颜色与文案页截图 ${brightness.name}', (t) async {
      t.view.physicalSize = const Size(1280, 860);
      t.view.devicePixelRatio = 1.0;
      addTearDown(t.view.resetPhysicalSize);
      final state = AppState(EngineClient());
      final page = configPages.firstWhere((p) => p.navId == 'overlay');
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
        matchesGoldenFile('goldens/texts_${brightness.name}.png'),
      );
    });
  }

  testWidgets('顶部提示框滑出(浅色卡片)', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Builder(
        builder: (c) => Scaffold(
          body: Center(
            child: FilledButton(
              onPressed: () => TopToast.show(c, '配置已保存'),
              child: const Text('save'),
            ),
          ),
        ),
      ),
    ));
    await t.tap(find.byType(FilledButton));
    await t.pump();
    await t.pump(const Duration(milliseconds: 400)); // 滑入完成
    expect(t.takeException(), isNull);
    await expectLater(
      find.byType(MaterialApp),
      matchesGoldenFile('goldens/toast.png'),
    );
    // 走完自动消失定时器与退场动画,避免 pending timer 报错
    await t.pump(const Duration(milliseconds: 2400));
    await t.pump(const Duration(milliseconds: 400));
  });
}
