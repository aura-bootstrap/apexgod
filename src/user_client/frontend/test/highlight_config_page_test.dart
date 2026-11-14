import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/highlight_models.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/theme.dart';

/// 高光页并入剪辑页同款本地覆盖域后的渲染/行为回归:
/// 四个 FieldDef 分组(质量门槛/候选窗口/成片时长/评分选择)经通用 config 工作区渲染,
/// 模型卡片仅保留 Whisper 路径,旧的三项覆盖控件已移出卡片。
class _HighlightPageClient extends EngineClient {
  int configWrites = 0;
  Map<String, dynamic>? lastConfig;

  @override
  Future<HighlightConfigResponse> highlightConfig() async =>
      const HighlightConfigResponse(
        HighlightConfig(
          version: 1,
          local: {'whisper_threads': 4},
          modelExecution: 'local',
          scoreRoute: 'loopback',
        ),
        true,
      );

  @override
  Future<HighlightConfigResponse> putHighlightConfig(
    HighlightConfig config, {
    String apiKey = '',
    String localVisionApiKey = '',
  }) async =>
      HighlightConfigResponse(config, true);

  @override
  Future<Map<String, dynamic>> modelCenterStatus() async => {};
  @override
  Future<Map<String, dynamic>> openModelCenter() async => {};
  @override
  Future<void> putConfig(Map<String, dynamic> config) async {
    configWrites++;
    lastConfig = config;
  }

  @override
  Future<List<String>> fonts() async => [];
}

void main() {
  testWidgets('高光页渲染管理版子集 FieldDef 分组,卡片仅留 Whisper', (t) async {
    t.view.physicalSize = const Size(1400, 1600);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _HighlightPageClient();
    final state = AppState(client);
    addTearDown(state.dispose);
    final page = configPages.firstWhere((p) => p.navId == 'highlight');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pumpAndSettle();

    // 通用配置工作区(非独立卡片页)渲染四个分组。
    expect(find.byKey(const ValueKey('config-body-highlight')), findsOneWidget);
    for (final title in ['高光质量门槛', '候选窗口', '成片时长', '评分选择']) {
      expect(find.byKey(Key('config-group-toggle-$title')), findsOneWidget,
          reason: title);
    }
    // 子集字段标签齐备(镜像管理版)。
    for (final label in [
      '高光质量门槛', '完整度门槛', '每集最少高光数', '每集最多高光数',
      '候选最短秒数', '候选目标秒数', '候选最长秒数', '成片时长区间',
      '跳过评分(全部候选出片)',
    ]) {
      expect(find.textContaining(label, findRichText: true), findsWidgets,
          reason: label);
    }
    // 模型卡片仍在(Whisper 路径),但旧三项覆盖控件已移出。
    expect(find.text('本地 Whisper 转写'), findsOneWidget);
    expect(find.byKey(const Key('highlight-whisper-cli-path')), findsOneWidget);
    for (final key in [
      'highlight-duration-min', 'highlight-duration-max',
      'highlight-min-per-episode', 'highlight-scoring-selection',
    ]) {
      expect(find.byKey(Key(key)), findsNothing, reason: key);
    }
    expect(t.takeException(), isNull);
  });
}