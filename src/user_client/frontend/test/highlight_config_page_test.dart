import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/highlight_models.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/theme.dart';

/// 高光页并入剪辑页同款本地覆盖域后的渲染/行为回归:
/// 五个 FieldDef 分组(本地 Whisper 转写/质量门槛/候选窗口/成片时长/评分选择)
/// 经通用 config 工作区渲染;模型卡片只呈现身份与凭据状态,不再编辑任何字段。
class _HighlightPageClient extends EngineClient {
  int configWrites = 0;
  int highlightWrites = 0;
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
  }) async {
    highlightWrites++;
    return HighlightConfigResponse(config, true);
  }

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
  testWidgets('高光页渲染五个 FieldDef 分组,卡片不再编辑 Whisper', (t) async {
    t.view.physicalSize = const Size(1400, 2400);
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

    // 通用配置工作区(非独立卡片页)渲染五个分组。
    expect(find.byKey(const ValueKey('config-body-highlight')), findsOneWidget);
    for (final title in ['本地 Whisper 转写', '高光质量门槛', '候选窗口', '成片时长', '评分选择']) {
      expect(find.byKey(Key('config-group-toggle-$title')), findsOneWidget,
          reason: title);
    }
    // 子集字段标签齐备(镜像管理版)+ 本机 Whisper 路径四项。
    for (final label in [
      'Whisper CLI 路径', '流式 Whisper CLI 路径', 'Whisper 模型路径', 'VAD 模型路径',
      '高光质量门槛', '完整度门槛', '每集最少高光数', '每集最多高光数',
      '候选最短秒数', '候选目标秒数', '候选最长秒数', '成片时长区间',
      '跳过评分(全部候选出片)',
    ]) {
      expect(find.textContaining(label, findRichText: true), findsWidgets,
          reason: label);
    }
    // 模型卡片仍在(身份/凭据状态),但所有编辑控件都已移出。
    expect(find.byKey(const Key('highlight-config-card')), findsOneWidget);
    for (final key in [
      'highlight-duration-min', 'highlight-duration-max',
      'highlight-min-per-episode', 'highlight-scoring-selection',
      'highlight-whisper-cli-path', 'highlight-whisper-model-path',
      'highlight-vad-model-path',
    ]) {
      expect(find.byKey(Key(key)), findsNothing, reason: key);
    }
    expect(client.highlightWrites, 0);
    expect(t.takeException(), isNull);
  });

  testWidgets('Whisper 路径经 config.json 落盘,不再写 highlight-config 档案', (t) async {
    t.view.physicalSize = const Size(1400, 2400);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _HighlightPageClient();
    final state = AppState(client);
    addTearDown(state.dispose);
    state.config = {
      'highlight': {
        'local': {
          'subtitle_enabled': true,
          'transcript_cache_dir': 'highlight-cache',
          'whisper_cli_path': '',
          'whisper_stream_cli_path': '',
          'whisper_model_path': '',
          'vad_model_path': '',
          'whisper_threads': 4,
          'scene_threshold': 0.3,
        },
      },
    };
    final page = configPages.firstWhere((p) => p.navId == 'highlight');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: AnimatedBuilder(
          animation: state,
          builder: (_, __) => ConfigPageView(state: state, page: page),
        ),
      ),
    ));
    await t.pumpAndSettle();

    final fields = find.descendant(
      of: find.byKey(const Key('config-group-body-本地 Whisper 转写')),
      matching: find.byType(TextField),
    );
    expect(fields, findsNWidgets(4));
    await t.enterText(fields.at(0), r'W:\bin\whisper-cli.exe');
    await t.enterText(fields.at(2), r'W:\models\ggml.bin');
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();

    expect(client.configWrites, greaterThan(0));
    expect(client.highlightWrites, 0);
    expect(getPath(client.lastConfig!, 'highlight.local.whisper_cli_path'),
        r'W:\bin\whisper-cli.exe');
    expect(getPath(client.lastConfig!, 'highlight.local.whisper_model_path'),
        r'W:\models\ggml.bin');
    // 同组其余本机字段字节不动(稀疏覆盖只改显式编辑项)。
    expect(getPath(client.lastConfig!, 'highlight.local.whisper_threads'), 4);
    expect(getPath(client.lastConfig!, 'highlight.local.scene_threshold'), 0.3);
    expect(getPath(client.lastConfig!, 'highlight.local.subtitle_enabled'), true);
    expect(t.takeException(), isNull);
  });
}