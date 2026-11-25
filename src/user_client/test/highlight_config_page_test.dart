import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/config_page.dart';
import 'package:fengshen_user_client/theme.dart';

/// 高光页 = 管理版高光配置 UI 的可编辑子集:两个分区(导出时长策略/质量与选取)
/// 经通用 config 工作区渲染,分区控件与管理版逐字同构。候选窗口上下限由成片
/// 时长区间推算,不再单列配置;本机环境(Whisper/VAD 路径)与模型中心不属管理版
/// 配置 UI,已从本页移除;编辑只写 config.json 本地覆盖域,不再触碰 highlight-config 档案。
class _HighlightPageClient extends EngineClient {
  int configWrites = 0;
  int serverReads = 0;
  Map<String, dynamic>? lastConfig;
  HighlightConfig serverConfig = const HighlightConfig();

  @override
  Future<HighlightConfig> highlightServerConfig() async {
    serverReads++;
    return serverConfig;
  }

  @override
  Future<HighlightConfigResponse> highlightConfig() async {
    throw StateError('服务器初始值不得读取本机高光模型配置');
  }

  @override
  Future<void> putConfig(Map<String, dynamic> config) async {
    configWrites++;
    lastConfig = config;
  }

  @override
  Future<List<String>> fonts() async => [];
}

void main() {
  testWidgets('高光页渲染管理版同款两分区,移除本机环境与模型卡片', (t) async {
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

    // 通用配置工作区(非独立卡片页)渲染两个管理版同名分区。
    expect(find.byKey(const ValueKey('config-body-highlight')), findsOneWidget);
    for (final title in ['导出时长策略', '质量与选取']) {
      expect(find.byKey(Key('config-group-toggle-$title')), findsOneWidget,
          reason: title);
    }
    // 分区组件注入(管理版同款),子集字段标签齐备。
    expect(find.byKey(const Key('highlight-export-section')), findsOneWidget);
    expect(find.byKey(const Key('highlight-config-section')), findsOneWidget);
    for (final label in [
      '成片时长区间',
      '每集最少高光数', '每集最多高光数',
      '快速模式',
    ]) {
      expect(find.textContaining(label, findRichText: true), findsWidgets,
          reason: label);
    }
    // 质量/完整度门槛不下放用户版:标签与控件均不在,恒用服务器值。
    for (final label in ['高光质量门槛', '完整度门槛']) {
      expect(find.textContaining(label, findRichText: true), findsNothing,
          reason: label);
    }
    for (final key in [
      'highlight-field-min_highlight_score',
      'highlight-field-min_completeness_score',
    ]) {
      expect(find.byKey(Key(key)), findsNothing, reason: key);
    }
    // 与管理版同形态:服务端视图缺失时以协议边界兜底回显(全彩滑杆+数值),不淡化/不留空/不挂"沿用服务器"。
    expect(find.text('沿用服务器'), findsNothing);
    expect(find.text('3'), findsOneWidget);
    expect(find.text('60'), findsOneWidget);
    // 本机环境与模型卡片已移除:Whisper/VAD 路径标签、旧卡片与旧编辑控件均不在。
    for (final label in [
      'Whisper CLI 路径', '流式 Whisper CLI 路径', 'Whisper 模型路径', 'VAD 模型路径',
      '本地 Whisper 转写',
    ]) {
      expect(find.textContaining(label, findRichText: true), findsNothing,
          reason: label);
    }
    expect(find.byKey(const Key('highlight-config-card')), findsNothing);
    for (final key in [
      'highlight-duration-min', 'highlight-duration-max',
      'highlight-min-per-episode', 'highlight-scoring-selection',
      'highlight-whisper-cli-path', 'highlight-whisper-model-path',
      'highlight-vad-model-path',
    ]) {
      expect(find.byKey(Key(key)), findsNothing, reason: key);
    }
    expect(t.takeException(), isNull);
  });

  testWidgets('子集编辑经 config.json 稀疏落盘,保留未触碰本机字段', (t) async {
    t.view.physicalSize = const Size(1400, 2400);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _HighlightPageClient();
    final state = AppState(client);
    addTearDown(state.dispose);
    // 镜像引擎下发的 config 类型(jsonDecode 递归 Map<String,dynamic>):Dart 字面量
    // 会推断出窄类型嵌套 map,setPath 新建 export 子域时会类型不符,故经 JSON 往返。
    state.config = jsonDecode(jsonEncode({
      'highlight': {
        'local': {
          'subtitle_enabled': true,
          'whisper_threads': 4,
          'scene_threshold': 0.3,
        },
        'quality': {'max_highlights_per_episode': 5},
      },
    }));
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

    // 已有本地覆盖(max_highlights_per_episode=5)也不挂"恢复沿用服务器":
    // 本地值恒胜服务器下发,不提供清回缺项的入口。
    expect(find.byTooltip('恢复沿用服务器'), findsNothing);
    expect(find.byIcon(Icons.undo), findsNothing);

    // 每集最少高光数 + 成片时长上下限:编辑只改显式项。
    await t.enterText(
        find.byKey(const Key('highlight-field-min_highlights_per_episode')), '2');
    await t.enterText(find.byKey(const Key('range-highlight-export-min')), '5');
    await t.enterText(find.byKey(const Key('range-highlight-export-max')), '20');
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();

    expect(client.configWrites, greaterThan(0));
    final cfg = client.lastConfig!;
    expect(getPath(cfg, 'highlight.quality.min_highlights_per_episode'), 2);
    expect(getPath(cfg, 'highlight.export.export_duration_seconds'),
        {'min': 5, 'max': 20, 'default': 20});
    // 同域未编辑项与本机 local 字段字节不动(稀疏覆盖只改显式编辑项)。
    expect(getPath(cfg, 'highlight.quality.max_highlights_per_episode'), 5);
    expect(getPath(cfg, 'highlight.local.whisper_threads'), 4);
    expect(getPath(cfg, 'highlight.local.scene_threshold'), 0.3);
    expect(getPath(cfg, 'highlight.local.subtitle_enabled'), true);
    // 数字框越界输入钳制到 3–900:引擎下限 3,输入 2 不再触发保存拒绝。
    await t.enterText(find.byKey(const Key('range-highlight-export-min')), '2');
    await t.enterText(find.byKey(const Key('range-highlight-export-max')), '901');
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    expect(
        getPath(client.lastConfig!, 'highlight.export.export_duration_seconds'),
        {'min': 3, 'max': 900, 'default': 900});
    expect(t.takeException(), isNull);
  });

  testWidgets('快速模式初始默认关闭,手动开启覆盖服务器', (t) async {
    t.view.physicalSize = const Size(1400, 2400);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final client = _HighlightPageClient();
    final state = AppState(client);
    addTearDown(state.dispose);
    client.serverConfig = const HighlightConfig(
      quality: {
        'min_highlights_per_episode': 1,
        'max_highlights_per_episode': 20,
        'scoring_selection_disabled': true,
      },
      export: {
        'export_duration_seconds': {'min': 3, 'max': 20, 'default': 20},
      },
    );
    await state.refreshHighlightServer();
    state.config = jsonDecode(jsonEncode({
      'highlight': {
        'quality': {'max_highlights_per_episode': 5},
      },
    }));
    final page = configPages.firstWhere((p) => p.navId == 'highlight');
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ConfigPageView(state: state, page: page)),
    ));
    await t.pumpAndSettle();

    // 缺项回显服务端数值;快速模式例外,本地初始默认关闭,不跟随服务器开启。
    expect(find.text('1'), findsOneWidget);
    expect(find.text('20'), findsOneWidget);
    expect(find.text('已关闭'), findsOneWidget);
    // 本地显式覆盖恒胜:最多高光数仍 5。
    expect(find.text('5'), findsOneWidget);
    expect(client.serverReads, 1);
    expect(client.configWrites, 0);
    expect(getPath(state.config, 'highlight.quality.min_highlights_per_episode'), isNull);
    expect(getPath(state.config, 'highlight.export'), isNull);

    await t.tap(find.byKey(const Key('highlight-field-scoring_selection_disabled')));
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    expect(getPath(client.lastConfig!, 'highlight.quality.scoring_selection_disabled'), isTrue);
    expect(getPath(client.lastConfig!, 'highlight.quality.min_highlights_per_episode'), isNull);
    expect(getPath(client.lastConfig!, 'highlight.quality.max_highlights_per_episode'), 5);
    expect(t.takeException(), isNull);
  });

  test('历史解码只保留链路与只读引用，直连/云端字段不再是可配置面', () {
    // 新档默认音频文本流式链;历史视觉链判为 legacy。
    final fresh = HighlightConfig.fromJson(const {'version': 0});
    expect(fresh.analysisChain, highlightAudioTextStreamChain);
    expect(fresh.isLegacy, isFalse);
    final old = HighlightConfig.fromJson(const {
      'version': 4,
      'analysis_chain': highlightLegacyChain,
      'scoring': {'provider': 'volcano', 'vision_enabled': true},
      'model_execution': 'cloud',
      'score_route': 'highlight_api',
    });
    expect(old.isLegacy, isTrue);
    // 已删除的子域既不解析也不投影,历史字节只作证据。
    expect(old.toJson().containsKey('scoring'), isFalse);
    expect(old.toJson().containsKey('model_execution'), isFalse);
    expect(old.toJson().containsKey('score_route'), isFalse);

    // 历史执行档一律折叠为不可续跑的 legacy,ConfigRef 原样保留。
    final legacy = HighlightTaskSnapshot.fromParams(jsonEncode({
      'highlight_execution': {
        'model_execution': 'local',
        'score_route': 'loopback',
        'config_ref': {
          'track': 'traditional', 'version': 4,
          'sha256': 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
        },
      },
    }));
    expect(legacy.kind, HighlightSnapshotKind.legacy);
    expect(legacy.configRef.version, 4);
    expect(legacy.configRef.complete, isTrue);
  });
}