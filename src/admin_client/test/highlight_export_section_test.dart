import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/highlight_export_store.dart';
import 'package:fengshen_admin_client/pages/highlight_config_section.dart';
import 'package:fengshen_admin_client/pages/highlight_export_section.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/primary_action_button.dart';
import 'package:fengshen_admin_client/widgets/secondary_action_button.dart';

import 'highlight_export_store_test.dart' show ExportTestApi, exportSnapshot, exportState;

Future<void> pumpExport(WidgetTester tester, HighlightExportStore store, {bool dark = false}) async {
  tester.view.physicalSize = const Size(360, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  await tester.pumpWidget(MaterialApp(theme: dark ? buildAppDarkTheme() : buildAppTheme(),
    home: Scaffold(body: SingleChildScrollView(child: HighlightExportSection(store: store)))));
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('缺策略空白，仅显式新建采用默认草稿，窄屏整数校验及保存反馈', (tester) async {
    final api = ExportTestApi(); final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await pumpExport(tester, store);
    expect(find.textContaining('尚未发布'), findsWidgets);
    expect(find.byKey(const Key('highlight-export-min')), findsNothing);
    expect(find.byType(PrimaryActionButton), findsWidgets);
    expect(find.byType(SecondaryActionButton), findsWidgets);
    await tester.tap(find.byKey(const Key('highlight-export-create')));
    await tester.pumpAndSettle();
    final input = find.byKey(const Key('highlight-export-default'));
    expect(tester.widget<TextFormField>(input).controller!.text, '60');
    expect(find.textContaining('未发布草稿'), findsOneWidget);
    await tester.enterText(input, '60.5');
    await tester.tap(find.byKey(const Key('highlight-export-save')));
    await tester.pumpAndSettle();
    expect(api.puts, isEmpty);
    expect(find.textContaining('整数'), findsWidgets);
    expect(tester.widget<TextFormField>(input).controller!.text, '60.5');
    await tester.enterText(input, '75');
    await tester.sendKeyEvent(LogicalKeyboardKey.tab);
    await tester.tap(find.byKey(const Key('highlight-export-save')));
    await tester.pumpAndSettle();
    expect(api.puts.single.policy.defaultSeconds, 75);
    expect(find.textContaining('已保存'), findsOneWidget);
    expect(find.textContaining('当前版本 1'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('深色窄屏冲突保留输入，显式刷新，历史只读不替换当前', (tester) async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api); final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await pumpExport(tester, store, dark: true);
    final input = find.byKey(const Key('highlight-export-default'));
    await tester.enterText(input, '80');
    api.saveError = const ApiException(409, 'CONFLICT', '冲突');
    await tester.tap(find.byKey(const Key('highlight-export-save')));
    await tester.pumpAndSettle();
    expect(find.textContaining('请显式刷新'), findsOneWidget);
    expect(tester.widget<TextFormField>(input).controller!.text, '80');
    expect(api.loads, 1);
    api.current = exportSnapshot(version: 3);
    await tester.tap(find.byKey(const Key('highlight-export-refresh')));
    await tester.pumpAndSettle();
    expect(tester.widget<TextFormField>(input).controller!.text, '80');
    expect(find.text('当前版本 3'), findsOneWidget);
    await tester.tap(find.byKey(const Key('highlight-export-history')));
    await tester.pumpAndSettle();
    final history = find.byKey(const Key('highlight-export-history-1'));
    await tester.ensureVisible(history); await tester.tap(history);
    await tester.pumpAndSettle();
    expect(find.textContaining('历史版本 1（只读）'), findsOneWidget);
    expect(store.current!.version, 3);
    expect(store.draft['default'], '80');
    expect(api.puts, hasLength(1));
    expect(tester.takeException(), isNull);
  });

  testWidgets('模型页不显示或请求导出策略，处理分支才接入', (tester) async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api); addTearDown(state.dispose);
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: SingleChildScrollView(child: HighlightConfigSection(store: state.highlightConfig,
        showProcessing: false, showModels: true)))));
    await tester.pumpAndSettle();
    expect(find.byType(HighlightExportSection), findsNothing);
    expect(api.loads, 0);
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: SingleChildScrollView(child: HighlightConfigSection(store: state.highlightConfig,
        showProcessing: true, showModels: false)))));
    await tester.pumpAndSettle();
    expect(find.byType(HighlightExportSection), findsOneWidget);
    expect(api.loads, greaterThan(0));
  });
}
