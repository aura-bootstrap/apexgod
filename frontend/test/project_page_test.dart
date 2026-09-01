import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_ui/app_state.dart';
import 'package:fengshen_ui/engine_client.dart';
import 'package:fengshen_ui/pages/project_page.dart';
import 'package:fengshen_ui/theme.dart';

void main() {
  AppState makeState(Map<String, dynamic> cfg) {
    final s = AppState(EngineClient());
    s.config = cfg;
    return s;
  }

  testWidgets('项目页:空态不展示详细信息,创建项目弹二选一', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = makeState({'src_dir': '', 'project': '', 'episode_files': []});
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ProjectPage(state: state)),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
    // 未创建:只有占位卡片,详细信息一律不出现
    expect(find.text('尚未创建项目'), findsOneWidget);
    expect(find.text('创建项目'), findsOneWidget);
    expect(find.text('项目信息'), findsNothing);
    expect(find.text('已选剧集'), findsNothing);
    expect(find.text('切片目录'), findsNothing);
    // 点「创建项目」弹出二选一
    await t.tap(find.text('创建项目'));
    await t.pumpAndSettle();
    expect(find.text('自动识别'), findsOneWidget);
    expect(find.text('手动指定'), findsOneWidget);
    // 关掉对话框回到空态(点遮罩)
    await t.tapAt(const Offset(10, 10));
    await t.pumpAndSettle();
    expect(find.text('尚未创建项目'), findsOneWidget);
  });

  testWidgets('项目页:手动指定模式剧集默认收起,展开后显示列表', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = makeState({
      'src_dir': r'W:\素材',
      'project': '素材',
      'episode_files': [r'W:\素材\第2集.mp4', r'W:\素材\第1集.mp4'],
    });
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ProjectPage(state: state)),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
    expect(find.text('手动指定'), findsWidgets); // 按钮+徽标
    expect(find.text('共 2 集'), findsOneWidget);
    // 默认收起:只有摘要行,网格文件名不可见
    expect(find.text('第1集 ~ 第2集 · 点击展开'), findsOneWidget);
    expect(find.text('第1集.mp4'), findsNothing);
    expect(find.text('第2集.mp4'), findsNothing);
    // 点展开按钮后网格出现
    await t.tap(find.byTooltip('展开'));
    await t.pumpAndSettle();
    expect(find.text('第1集.mp4'), findsOneWidget);
    expect(find.text('第2集.mp4'), findsOneWidget);
    // 再点收起恢复摘要
    await t.tap(find.byTooltip('收起'));
    await t.pumpAndSettle();
    expect(find.text('第1集.mp4'), findsNothing);
    expect(find.text('第1集 ~ 第2集 · 点击展开'), findsOneWidget);
  });

  testWidgets('项目页 @731px 无溢出', (t) async {
    t.view.physicalSize = const Size(731, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = makeState({'src_dir': '', 'episode_files': []});
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ProjectPage(state: state)),
    ));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
  });
}
