import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/highlight_params_section.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

class _Harness extends StatefulWidget {
  final HighlightConfig initial;
  const _Harness(this.initial);

  @override
  State<_Harness> createState() => _HarnessState();
}

class _HarnessState extends State<_Harness> {
  late HighlightConfig config = widget.initial;
  final changes = <HighlightConfig>[];

  void replace(HighlightConfig next) {
    setState(() => config = next);
  }

  @override
  Widget build(BuildContext context) => HighlightParamsSection(
        config: config,
        onChanged: (next) {
          changes.add(next);
          setState(() => config = next);
        },
      );
}

Future<_HarnessState> _pumpSection(
  WidgetTester t, {
  String chain = highlightAudioTextStreamChain,
  Map<String, dynamic> analysis = const {},
}) async {
  t.view.physicalSize = const Size(1400, 3200);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  final harness = _Harness(HighlightConfig(
    version: 1,
    analysisChain: chain,
    analysis: analysis,
  ));
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(body: SingleChildScrollView(child: harness)),
  ));
  await t.pumpAndSettle();
  return t.state<_HarnessState>(find.byType(_Harness));
}

Future<void> editField(WidgetTester t, String key, String text) async {
  final finder = find.byKey(Key(key));
  await t.ensureVisible(finder);
  await t.enterText(finder, text);
  await t.pump();
}

void main() {
  testWidgets('已存批处理档仍恒显流式区块与每集最多候选数,导出默认 3/60', (t) async {
    await _pumpSection(t, chain: highlightAudioTextChain);
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-audio_feature_schema')), findsNothing);
    expect(find.byKey(const Key('highlight-field-min_highlight_score')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-duplicate_overlap_ratio')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-max_candidates_per_episode')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-stream_window_sec')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-pitch_min_hz')), findsOneWidget);
    expect(find.byKey(const Key('highlight-stream-only-hidden')), findsNothing);
    expect(
      t
          .widget<TextFormField>(
              find.byKey(const Key('highlight-export-min')))
          .controller!
          .text,
      '3',
    );
    expect(
      t
          .widget<TextFormField>(
              find.byKey(const Key('highlight-export-max')))
          .controller!
          .text,
      '60',
    );
  });

  testWidgets('流式链显示全部 41 个数值字段', (t) async {
    await _pumpSection(t, chain: highlightAudioTextStreamChain);
    expect(find.byKey(const Key('highlight-stream-only-hidden')), findsNothing);
    expect(find.byKey(const Key('highlight-field-max_candidates_per_episode')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-stream_finalize_delay_sec')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-overlap_min_confidence')),
        findsOneWidget);
    expect(find.byType(TextFormField), findsNWidgets(43));
  });

  testWidgets('legacy 链数值与导出禁用,只读提示保留', (t) async {
    await _pumpSection(t, chain: highlightLegacyChain);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsOneWidget);
    for (final key in [
      'highlight-field-min_highlight_score',
      'highlight-export-min',
      'highlight-export-max',
    ]) {
      expect(t.widget<TextFormField>(find.byKey(Key(key))).enabled, isFalse,
          reason: key);
    }
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-field-stream_window_sec')),
        findsOneWidget);
  });

  testWidgets('数值编辑写回 analysis,未解析原文原样提交', (t) async {
    final harness = await _pumpSection(t);
    await editField(t, 'highlight-field-min_highlight_score', '0.75');
    expect(harness.changes.last.analysis['min_highlight_score'], 0.75);
    await editField(t, 'highlight-field-candidate_workers', 'abc');
    expect(harness.changes.last.analysis['candidate_workers'], 'abc');
    expect(harness.config.analysis['candidate_workers'], 'abc');
  });

  testWidgets('成片时长编辑联动 default=max', (t) async {
    final harness = await _pumpSection(t);
    await editField(t, 'highlight-export-min', '5');
    expect(harness.changes.last.export, {
      'export_duration_seconds': {'min': 5, 'max': 60, 'default': 60},
    });
    await editField(t, 'highlight-export-max', '30');
    expect(harness.changes.last.export, {
      'export_duration_seconds': {'min': 5, 'max': 30, 'default': 30},
    });
  });

  testWidgets('外部回读重同步控制器,自编辑期间不回冲光标', (t) async {
    final harness = await _pumpSection(t);
    await editField(t, 'highlight-field-min_highlight_score', '0.');
    expect(harness.config.analysis['min_highlight_score'], 0.0);
    expect(
      t
          .widget<TextFormField>(
              find.byKey(const Key('highlight-field-min_highlight_score')))
          .controller!
          .text,
      '0.',
    );
    harness.replace(harness.config.copyWith(analysis: {
      ...harness.config.analysis,
      'min_highlight_score': 0.9,
    }));
    await t.pump();
    expect(
      t
          .widget<TextFormField>(
              find.byKey(const Key('highlight-field-min_highlight_score')))
          .controller!
          .text,
      '0.9',
    );
  });
}