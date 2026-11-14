import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/highlight_params_section.dart';
import 'package:fengshen_dev_client/modes/traditional/widgets/param_field.dart';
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

Finder _sliderBox(String key) => find.descendant(
      of: find.byKey(Key('highlight-field-$key')),
      matching: find.byType(TextField),
    );

String fieldText(WidgetTester t, String key) =>
    t.widget<TextField>(_sliderBox(key)).controller!.text;

bool fieldDisabled(WidgetTester t, String key) => t
    .widget<IgnorePointer>(find
        .descendant(
          of: find.byKey(Key('highlight-field-$key')),
          matching: find.byType(IgnorePointer),
        )
        .first)
    .ignoring;

Finder _exportBox(String edge) =>
    find.byKey(ValueKey('range-highlight-export-$edge'));

String exportText(WidgetTester t, String edge) =>
    t.widget<TextField>(_exportBox(edge)).controller!.text;

bool exportDisabled(WidgetTester t) => t
    .widget<IgnorePointer>(find
        .ancestor(
          of: _exportBox('min'),
          matching: find.byType(IgnorePointer),
        )
        .first)
    .ignoring;

Future<void> editField(WidgetTester t, String key, String text) async {
  final finder = _sliderBox(key);
  await t.ensureVisible(finder);
  await t.enterText(finder, text);
  await t.pump();
}

Future<void> editExport(WidgetTester t, String edge, String text) async {
  final finder = _exportBox(edge);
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
    expect(exportText(t, 'min'), '3');
    expect(exportText(t, 'max'), '60');
  });

  testWidgets('流式链显示全部 41 个滑杆数值字段 + 1 个时长区间', (t) async {
    await _pumpSection(t, chain: highlightAudioTextStreamChain);
    expect(find.byKey(const Key('highlight-stream-only-hidden')), findsNothing);
    expect(find.byKey(const Key('highlight-field-max_candidates_per_episode')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-stream_finalize_delay_sec')),
        findsOneWidget);
    expect(find.byKey(const Key('highlight-field-overlap_min_confidence')),
        findsOneWidget);
    expect(find.byType(SliderNumberField), findsNWidgets(41));
    expect(find.byType(RangeField), findsOneWidget);
    expect(find.byType(TextFormField), findsNothing);
  });

  testWidgets('legacy 链数值与导出禁用,只读提示保留', (t) async {
    await _pumpSection(t, chain: highlightLegacyChain);
    expect(find.byKey(const Key('highlight-legacy-readonly')), findsOneWidget);
    expect(fieldDisabled(t, 'min_highlight_score'), isTrue);
    expect(exportDisabled(t), isTrue);
    expect(find.byKey(const Key('highlight-analysis_chain')), findsNothing);
    expect(find.byKey(const Key('highlight-field-stream_window_sec')),
        findsOneWidget);
  });

  testWidgets('数值编辑写回 analysis,整数项取整、超程钳到极限', (t) async {
    final harness = await _pumpSection(t);
    await editField(t, 'min_highlight_score', '0.75');
    expect(harness.changes.last.analysis['min_highlight_score'], 0.75);
    await editField(t, 'candidate_workers', '3');
    expect(harness.changes.last.analysis['candidate_workers'], 3);
    expect(harness.changes.last.analysis['candidate_workers'], isA<int>());
    // 候选并发硬上限 4:输入 9 钳到 4 后取整写回。
    await editField(t, 'candidate_workers', '9');
    expect(harness.changes.last.analysis['candidate_workers'], 4);
  });

  testWidgets('成片时长编辑联动 default=max', (t) async {
    final harness = await _pumpSection(t);
    await editExport(t, 'min', '5');
    expect(harness.changes.last.export, {
      'export_duration_seconds': {'min': 5, 'max': 60, 'default': 60},
    });
    await editExport(t, 'max', '30');
    expect(harness.changes.last.export, {
      'export_duration_seconds': {'min': 5, 'max': 30, 'default': 30},
    });
  });

  testWidgets('外部回读(版本前进)重同步滑杆,自编辑期间不回冲光标', (t) async {
    final harness = await _pumpSection(t);
    await editField(t, 'min_highlight_score', '0.');
    expect(harness.config.analysis['min_highlight_score'], 0.0);
    expect(fieldText(t, 'min_highlight_score'), '0.');
    // copyWith 不前进版本号;外部回读须显式构造更高版本触发控件重建。
    harness.replace(HighlightConfig(
      version: harness.config.version + 1,
      analysisChain: harness.config.analysisChain,
      analysis: {
        ...harness.config.analysis,
        'min_highlight_score': 0.9,
      },
    ));
    await t.pump();
    expect(fieldText(t, 'min_highlight_score'), '0.9');
  });
}