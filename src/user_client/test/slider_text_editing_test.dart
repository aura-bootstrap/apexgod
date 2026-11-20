import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/param_field.dart';

/// 数值编辑框输入体验回归:输入中不重写焦点框(保住 "0." 中间态与光标);
/// 编辑框输入受 hardMin/hardMax 极限保护(超极限取极限值),
/// 极限内可超滑杆行程(仅滑块显示顶到端点),失焦只还原无法解析的输入。
void main() {
  testWidgets('单滑杆编辑框:小数中间态保留,极限内自由超极限取极限值', (t) async {
    final def = FieldDef(
      'dedup.color_adjustment.hue_max_degrees',
      '色调幅度',
      FieldKind.slider,
      sliderMax: 5,
      hardMax: 180,
    );
    var value = 1.0;
    final emitted = <double>[];

    await t.pumpWidget(
      StatefulBuilder(
        builder: (context, setState) => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: Center(
              child: SizedBox(
                width: 420,
                child: SliderNumberField(
                  def: def,
                  value: value,
                  onChanged: (v) {
                    emitted.add(v);
                    setState(() => value = v);
                  },
                ),
              ),
            ),
          ),
        ),
      ),
    );

    final field = find.byType(TextField);
    await t.enterText(field, '0');
    await t.pump();
    expect(emitted.last, 0.0);
    expect(t.widget<TextField>(field).controller!.text, '0');

    // 中间态 "0." 不可解析:不触发 onChanged,文本不被改写
    await t.enterText(field, '0.');
    await t.pump();
    expect(emitted.last, 0.0);
    expect(t.widget<TextField>(field).controller!.text, '0.');

    await t.enterText(field, '0.5');
    await t.pump();
    expect(emitted.last, 0.5);
    expect(t.widget<TextField>(field).controller!.text, '0.5');

    // 极限内超程值原样保留并上报,失焦不改写,仅滑块显示顶到端点
    await t.enterText(field, '99');
    await t.pump();
    expect(emitted.last, 99.0);
    FocusManager.instance.primaryFocus?.unfocus();
    await t.pump();
    expect(t.widget<TextField>(field).controller!.text, '99');
    expect(emitted.last, 99.0);
    expect(t.widget<Slider>(find.byType(Slider)).value, 5.0);

    // 超极限值取极限值(180),失焦回显钳后值
    await t.enterText(field, '999');
    await t.pump();
    expect(emitted.last, 180.0);
    FocusManager.instance.primaryFocus?.unfocus();
    await t.pump();
    expect(t.widget<TextField>(field).controller!.text, '180');
    expect(emitted.last, 180.0);

    // 无法解析的输入失焦时还原为当前值
    await t.enterText(field, '-');
    await t.pump();
    expect(emitted.last, 180.0);
    FocusManager.instance.primaryFocus?.unfocus();
    await t.pump();
    expect(t.widget<TextField>(field).controller!.text, '180');
  });

  testWidgets('范围编辑框:焦点框原文保留,对侧框联动,失焦取整', (t) async {
    final def = FieldDef(
      'dedup.geometry_transform.pixel_shift_px',
      '像素偏移',
      FieldKind.range,
      sliderMin: 0,
      sliderMax: 18,
      unit: 'px',
      rangeInteger: true,
      hardMax: 64,
    );
    Map<String, double> value = {'min': 4, 'max': 12};
    final emitted = <RangeValues>[];

    await t.pumpWidget(
      StatefulBuilder(
        builder: (context, setState) => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: Center(
              child: SizedBox(
                width: 420,
                child: RangeField(
                  def: def,
                  value: value,
                  onChanged: (lo, hi) {
                    emitted.add(RangeValues(lo, hi));
                    setState(() => value = {'min': lo, 'max': hi});
                  },
                ),
              ),
            ),
          ),
        ),
      ),
    );

    final minBox = find.byKey(const ValueKey('range-dedup.geometry_transform.pixel_shift_px-min'));
    final maxBox = find.byKey(const ValueKey('range-dedup.geometry_transform.pixel_shift_px-max'));

    // 整数范围输入 "10.5":数值立即取整为 11,焦点框原文保留
    await t.enterText(minBox, '10.5');
    await t.pump();
    expect(emitted.last, const RangeValues(11, 12));
    expect(t.widget<TextField>(minBox).controller!.text, '10.5');

    // 失焦后本框规范化为取整值
    FocusManager.instance.primaryFocus?.unfocus();
    await t.pump();
    expect(t.widget<TextField>(minBox).controller!.text, '11');

    // min 推过 max 时以编辑侧为准推高对侧
    await t.enterText(minBox, '15');
    await t.pump();
    expect(emitted.last, const RangeValues(15, 15));
    expect(t.widget<TextField>(maxBox).controller!.text, '15');

    // 极限内超程输入:原样保存,滑块显示顶到端点
    await t.enterText(maxBox, '25');
    await t.pump();
    expect(emitted.last, const RangeValues(15, 25));
    expect(t.widget<TextField>(maxBox).controller!.text, '25');
    expect(t.widget<RangeSlider>(find.byType(RangeSlider)).values,
        const RangeValues(15, 18));

    // 超极限输入取极限值(64),失焦回显钳后值
    await t.enterText(maxBox, '99');
    await t.pump();
    expect(emitted.last, const RangeValues(15, 64));
    FocusManager.instance.primaryFocus?.unfocus();
    await t.pump();
    expect(t.widget<TextField>(maxBox).controller!.text, '64');
    expect(emitted.last, const RangeValues(15, 64));
  });

  testWidgets('范围编辑框:外部改值(回滚)同步进控件', (t) async {
    final def = FieldDef(
      'master.cropping.window_duration_sec',
      '窗口模式截取区间',
      FieldKind.range,
      sliderMin: 0,
      sliderMax: 900,
      unit: '秒',
      rangeInteger: true,
      expandableRange: true,
    );
    Map<String, double> value = {'min': 540, 'max': 780};

    Future<void> pump(StateSetter? _) => t.pumpWidget(
      StatefulBuilder(
        builder: (context, setState) => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: Center(
              child: SizedBox(
                width: 420,
                child: RangeField(
                  def: def,
                  value: value,
                  onChanged: (lo, hi) =>
                      setState(() => value = {'min': lo, 'max': hi}),
                ),
              ),
            ),
          ),
        ),
      ),
    );

    await pump(null);
    // 模拟回滚:外部直接把值改成另一组
    value = {'min': 60, 'max': 120};
    await pump(null);
    await t.pump();
    expect(
      t
          .widget<TextField>(
            find.byKey(const ValueKey('range-master.cropping.window_duration_sec-min')),
          )
          .controller!
          .text,
      '60',
    );
    expect(
      t
          .widget<TextField>(
            find.byKey(const ValueKey('range-master.cropping.window_duration_sec-max')),
          )
          .controller!
          .text,
      '120',
    );
    expect(
      t.widget<RangeSlider>(find.byType(RangeSlider)).values,
      const RangeValues(60, 120),
    );
  });
}
