import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/highlight_export_store.dart';
import 'package:fengshen_admin_client/pages/highlight_config_section.dart';
import 'package:fengshen_admin_client/pages/highlight_export_section.dart';
import 'package:fengshen_admin_client/params_store.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/primary_action_button.dart';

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
  testWidgets('缺策略空白，仅显式新建采用默认草稿，窄屏整数校验及自动保存', (tester) async {
    final api = ExportTestApi(); final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await pumpExport(tester, store);
    expect(find.textContaining('尚未发布'), findsWidgets);
    expect(find.byKey(const Key('highlight-export-min')), findsNothing);
    expect(find.byKey(const Key('highlight-export-default')), findsNothing);
    expect(find.byType(PrimaryActionButton), findsOneWidget);
    await tester.tap(find.byKey(const Key('highlight-export-create')));
    await tester.pump();
    final input = find.byKey(const Key('highlight-export-max'));
    expect(tester.widget<TextFormField>(input).controller!.text, '60');
    await tester.enterText(input, '60.5');
    await tester.pump(const Duration(seconds: 1));
    await tester.pump();
    expect(api.puts, isEmpty);
    expect(find.textContaining('整数'), findsWidgets);
    expect(tester.widget<TextFormField>(input).controller!.text, '60.5');
    expect(store.savePhase, SavePhase.failed);
    await tester.enterText(input, '45');
    await tester.pump(const Duration(seconds: 1));
    await tester.pump();
    expect(api.puts.single.policy.defaultSeconds, 45);
    expect(api.puts.single.policy.max, 45);
    expect(store.savePhase, SavePhase.saved);
    expect(tester.takeException(), isNull);
  });

  testWidgets('深色窄屏冲突自动接管保留输入并重试', (tester) async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api); final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await pumpExport(tester, store, dark: true);
    final input = find.byKey(const Key('highlight-export-max'));
    await tester.enterText(input, '40');
    api.current = exportSnapshot(version: 3);
    api.saveError = const ApiException(409, 'CONFLICT', '冲突');
    await tester.pump(const Duration(seconds: 1));
    await tester.pump();
    expect(tester.widget<TextFormField>(input).controller!.text, '40');
    expect(api.loads, 2);
    expect(store.current!.version, 3);
    api.saveError = null;
    await tester.pump(const Duration(seconds: 1));
    await tester.pump();
    expect(api.puts, hasLength(2));
    expect(api.puts.last.baseVersion, 3);
    expect(store.current!.version, 4);
    expect(store.draft['max'], '40');
    expect(tester.takeException(), isNull);
  });

  testWidgets('高光分组不接入导出策略，导出区块独立加载', (tester) async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api); addTearDown(state.dispose);
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: SingleChildScrollView(child: HighlightConfigSection(store: state.highlightConfig,
        group: HighlightConfigGroup.analysis)))));
    await tester.pumpAndSettle();
    expect(find.byType(HighlightExportSection), findsNothing);
    expect(api.loads, 0);
    final store = HighlightExportStore(state);
    addTearDown(store.dispose);
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
      body: SingleChildScrollView(child: HighlightExportSection(store: store)))));
    await tester.pumpAndSettle();
    expect(api.loads, greaterThan(0));
  });
}
