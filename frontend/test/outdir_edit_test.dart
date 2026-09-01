import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_ui/app_state.dart';
import 'package:fengshen_ui/engine_client.dart';
import 'package:fengshen_ui/models.dart';
import 'package:fengshen_ui/pages/config_page.dart';
import 'package:fengshen_ui/theme.dart';

/// 回归:在输出目录字段输入文本,必须实时写进 state.config。
void main() {
  testWidgets('输出目录编辑写进 state.config', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient());
    state.config = {
      'src_dir': r'W:\src',
      'out_dir': '',
    };
    final page = configPages.firstWhere((p) => p.navId == 'project');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pumpAndSettle();

    // 项目页字段顺序: project, src_dir, episode_regex, out_dir, out_name
    final fields = find.byType(TextField);
    expect(fields, findsNWidgets(5));
    await t.enterText(fields.at(3), r'D:\出片');
    await t.pump();
    expect(getPath(state.config, 'out_dir'), r'D:\出片');
  });

  test(r'isAutoOutDir 判定:空或\切片结尾算自动形态', () {
    expect(isAutoOutDir(null), isTrue);
    expect(isAutoOutDir(''), isTrue);
    expect(isAutoOutDir(r'W:\素材\切片'), isTrue);
    expect(isAutoOutDir(r'D:\出片'), isFalse);
    expect(isAutoOutDir(r'D:\切片工坊'), isFalse);
  });
}
