import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/widgets/top_toast.dart';

void main() {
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
      matchesGoldenFile('goldens_v3/toast.png'),
    );
    // 走完自动消失定时器与退场动画,避免 pending timer 报错
    await t.pump(const Duration(milliseconds: 2400));
    await t.pump(const Duration(milliseconds: 400));
  });
}
