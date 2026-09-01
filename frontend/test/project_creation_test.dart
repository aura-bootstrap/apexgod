import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_ui/app_state.dart';
import 'package:fengshen_ui/engine_client.dart';
import 'package:fengshen_ui/models.dart';
import 'package:fengshen_ui/pages/config_page.dart';
import 'package:fengshen_ui/theme.dart';

class _FakeClient extends EngineClient {
  Object? response;
  @override
  Future<Map<String, dynamic>> previewScan(String dir, String regex) async {
    if (response is Exception) throw response!;
    return response as Map<String, dynamic>;
  }
}

void main() {
  test('basenameOf 各形态', () {
    expect(basenameOf(r'W:\a\b'), 'b');
    expect(basenameOf(r'W:/a/b/'), 'b');
    expect(basenameOf('W:\\传奇捕蟹王'), '传奇捕蟹王');
    expect(basenameOf(r'W:\'), 'W:');
    expect(basenameOf('/'), isNull);
    expect(basenameOf(''), isNull);
  });

  testWidgets('手改正则后即时显示匹配数(不保存)', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final client = _FakeClient()
      ..response = {'count': 52, 'first': 1, 'last': 52};
    final state = AppState(client);
    state.config = {'src_dir': r'W:\src', 'episode_regex': ''};
    final page = configPages.firstWhere((p) => p.navId == 'project');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pumpAndSettle();

    // 项目页字段顺序: project, src_dir, episode_regex, out_dir, out_name
    await t.enterText(find.byType(TextField).at(2), r'^第(\d+)集\.mp4$');
    await t.pump(const Duration(milliseconds: 700));
    await t.pumpAndSettle();
    expect(find.textContaining('匹配到 52 集'), findsOneWidget);
  });

  testWidgets('坏正则显示错误提示', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final client = _FakeClient()
      ..response = const ApiException(422, '正则必须包含至少一个捕获组');
    final state = AppState(client);
    state.config = {'src_dir': r'W:\src', 'episode_regex': ''};
    final page = configPages.firstWhere((p) => p.navId == 'project');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pumpAndSettle();

    await t.enterText(find.byType(TextField).at(2), r'^第\d+集$');
    await t.pump(const Duration(milliseconds: 700));
    await t.pumpAndSettle();
    expect(find.textContaining('正则必须包含至少一个捕获组'), findsOneWidget);
  });

  testWidgets('无匹配显示「无匹配文件」', (t) async {
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final client = _FakeClient()..response = {'count': 0};
    final state = AppState(client);
    state.config = {'src_dir': r'W:\src', 'episode_regex': ''};
    final page = configPages.firstWhere((p) => p.navId == 'project');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pumpAndSettle();

    await t.enterText(find.byType(TextField).at(2), r'^第(\d+)话$');
    await t.pump(const Duration(milliseconds: 700));
    await t.pumpAndSettle();
    expect(find.textContaining('无匹配文件'), findsOneWidget);
  });
}
