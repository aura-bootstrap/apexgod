import 'dart:convert';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/modes/traditional/app_shell.dart';
import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/param_field.dart';

class _LocalClient extends EngineClient {
  Map<String, dynamic> saved = {};
  @override
  Future<void> putConfig(Map<String,dynamic> config) async {
    saved=jsonDecode(jsonEncode(config)) as Map<String,dynamic>;
  }
  @override
  Future<Map<String,dynamic>> getConfig() async => jsonDecode(jsonEncode(saved)) as Map<String,dynamic>;
  @override
  Future<List<String>> fonts() async => [];
}

void main() {
  test('mask page labels and server-managed matrix ownership', () {
    expect(navConfig.singleWhere((n)=>n.id=='overlay').label, '蒙版');
    expect(configPages.singleWhere((p)=>p.navId=='overlay').title, '蒙版');
    expect(kEnabledConfigNavIds, isNot(contains('dedup')));
    expect(configPages.expand((p)=>p.groups).expand((g)=>g.fields).map((f)=>f.key),
        isNot(contains('dedup.display_matrix.zero_key_values')));
  });
  testWidgets('local bookends and fusion save, reload, picker cancellation', (t) async {
    t.view.physicalSize=const Size(1100,1000);
    t.view.devicePixelRatio=1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client=_LocalClient();
    final state=AppState(client);
    addTearDown(state.dispose);
    state.config={
      'master':{'bookends':{'intro_enabled':false,'intro_path':'','outro_enabled':false,'outro_path':''}},
      'overlay':{'template_fusion':{'enabled':false,'mode':'mode1','skip_seconds':5,'opacity':.5}},
    };
    final bookends=configPages.singleWhere((p)=>p.navId=='master').groups.singleWhere((g)=>g.title=='片头片尾拼接');
    final fusion=configPages.singleWhere((p)=>p.navId=='overlay').groups.first;
    await t.pumpWidget(MaterialApp(theme:buildAppTheme(),home:Scaffold(
      body:AnimatedBuilder(animation:state,builder:(_,__)=>ConfigPageView(state:state,page:ConfigPage('media','蒙版','',[bookends,fusion]))),
    )));
    await t.tap(find.byType(Switch).first);
    await t.pump();
    expect(find.text('请选择片头视频，开始生成前需补齐。'),findsOneWidget);
    // 自动保存:防抖 1s 到点自动落盘(无「保存配置」按钮)
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    expect(getPath(client.saved,'master.bookends.intro_enabled'),true);
    const channel=MethodChannel('plugins.flutter.io/file_selector');
    t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel,(_) async=>null);
    addTearDown(()=>t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel,null));
    await t.tap(find.text('浏览').first);
    await t.pumpAndSettle();
    expect(getPath(state.config,'master.bookends.intro_path'),'');
    t.binding.defaultBinaryMessenger.setMockMethodCallHandler(channel,(_) async=>[r'E:\sandbox\intro.mp4']);
    await t.tap(find.text('浏览').first);
    await t.pumpAndSettle();
    expect(getPath(state.config,'master.bookends.intro_path'),r'E:\sandbox\intro.mp4');
    await t.tap(find.byType(Switch).last);
    await t.pump();
    await t.tap(find.byType(DropdownField));
    await t.pumpAndSettle();
    await t.tap(find.text('模式二').last);
    await t.pumpAndSettle();
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    expect(getPath(client.saved,'overlay.template_fusion.mode'),'mode2');
    expect(getPath(state.config,'overlay.template_fusion.mode'),'mode2');
    expect(getPath(state.config,'overlay.template_fusion.enabled'),true);
    expect(getPath(state.config,'master.bookends.intro_enabled'),true);
    expect(getPath(state.config,'master.bookends.outro_enabled'),false);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
    expect(t.takeException(),isNull);
  });
  testWidgets('crop modes save and reload, full disables duration, removed groups stay hidden', (t) async {
    t.view.physicalSize = const Size(1280, 1000);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _LocalClient();
    final state = AppState(client);
    addTearDown(state.dispose);
    state.config = {
      'master': {
        'cropping': {'mode': 'full', 'window_duration_sec': {'min': 3, 'max': 5}},
        'bookends': {'intro_enabled': false, 'intro_path': '', 'outro_enabled': false, 'outro_path': ''},
      },
    };
    final page = configPages.singleWhere((p) => p.navId == 'master');
    await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: AnimatedBuilder(animation: state, builder: (_, __) =>
        ConfigPageView(state: state, page: page)),
    )));
    for (final title in ['段间转场', '时间轴微裁', '镜头吸附', '帧缺陷避开']) {
      expect(find.text(title), findsNothing);
    }
    expect(find.text('跟随服务端'), findsNothing);
    expect(find.text('完整视频（不裁剪）'), findsOneWidget);
    for (final entry in {
      'full': '完整视频（不裁剪）',
      'window': '连续窗口',
      'shuffle': '随机分段',
    }.entries) {
      if (getPath(state.config, 'master.cropping.mode') == 'full') {
        await t.tap(find.byType(Switch).first);
        await t.pumpAndSettle();
      }
      await t.tap(find.byType(DropdownField));
      await t.pumpAndSettle();
      await t.tap(find.text(entry.value).last);
      await t.pumpAndSettle();
      expect(fieldDisabled(state.config, 'master.cropping.window_duration_sec'), entry.key == 'full');
      // 自动保存:防抖到点落盘,回读后 config 与 saved 一致
      await t.pump(const Duration(seconds: 2));
      await t.pumpAndSettle();
      expect(getPath(client.saved, 'master.cropping.mode'), entry.key);
      expect(getPath(state.config, 'master.cropping.mode'), entry.key);
    }
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
  });

  testWidgets('all-off crop-full state renders: every switch off', (t) async {
    t.view.physicalSize = const Size(1280, 1000);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final state = AppState(_LocalClient());
    addTearDown(state.dispose);
    state.config = {'master': {'cropping': {'mode': 'full'}}};
    Widget page(String navId) => MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: ConfigPageView(state: state,
          page: configPages.singleWhere((p) => p.navId == navId)),
    ));
    await t.pumpWidget(page('master'));
    await t.pumpAndSettle();
    expect(find.text('跟随服务端'), findsNothing);
    expect(find.text('完整视频（不裁剪）'), findsOneWidget);
    expect(find.text('已关闭'), findsNWidgets(3)); // 裁剪/片头/片尾开关
    for (final s in t.widgetList<Switch>(find.byType(Switch))) {
      expect(s.value, isFalse);
    }
    await t.pumpWidget(page('overlay'));
    await t.pumpAndSettle();
    expect(find.byType(Switch), findsWidgets);
    expect(find.text('已开启'), findsNothing);
    for (final s in t.widgetList<Switch>(find.byType(Switch))) {
      expect(s.value, isFalse);
    }
  });

}
