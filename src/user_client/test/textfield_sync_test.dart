import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/param_field.dart';

/// 素材目录浏览后输入框不回显的回归:外部改值必须同步进 TextField。
void main() {
  testWidgets('TextFieldWidget 外部改值回显(浏览选目录)', (t) async {
    const def = FieldDef('src_dir', '素材目录', FieldKind.path);
    var value = r'W:\old\dir';

    Widget build() => MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(
            body: TextFieldWidget(
                def: def, value: value, onChanged: (_) {}),
          ),
        );

    await t.pumpWidget(build());
    expect(find.text(r'W:\old\dir'), findsOneWidget);

    // 模拟"浏览"选了新目录后 state 更新触发重建
    value = r'W:\new\dir';
    await t.pumpWidget(build());
    await t.pump();
    expect(find.text(r'W:\new\dir'), findsOneWidget);
  });
}
