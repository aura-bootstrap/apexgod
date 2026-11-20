import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/modes/traditional/widgets/param_field.dart';

/// 前段裁剪组双向滑条与管理版同构:整数取整回写 + 上限可随输入扩展超出预设滑程。
void main() {
  testWidgets('双向滑条:整数回写 + 上限扩展', (t) async {
    final def = FieldDef('master.cropping.window_duration_sec', '窗口模式截取区间', FieldKind.range,
        sliderMin: 0, sliderMax: 900, unit: '秒', rangeInteger: true,
        expandableRange: true);
    final emitted = <RangeValues>[];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Center(
          child: SizedBox(
            width: 420,
            child: RangeField(
              def: def,
              value: const {'min': 540, 'max': 780},
              onChanged: (lo, hi) => emitted.add(RangeValues(lo, hi)),
            ),
          ),
        ),
      ),
    ));
    final slider = t.widget<RangeSlider>(find.byType(RangeSlider));
    expect(slider.values, const RangeValues(540, 780));

    slider.onChanged!(const RangeValues(540.4, 780.6));
    await t.pump();
    expect(emitted.last, const RangeValues(540, 781));

    await t.enterText(
        find.byKey(const ValueKey('range-master.cropping.window_duration_sec-max')), '1200');
    await t.pump();
    expect(emitted.last, const RangeValues(540, 1200));
    expect(t.widget<RangeSlider>(find.byType(RangeSlider)).max, 1200);
  });
}
