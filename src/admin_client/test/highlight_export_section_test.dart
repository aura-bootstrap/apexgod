import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/highlight_params.dart';
import 'package:fengshen_admin_client/pages/highlight_config_section.dart';
import 'package:fengshen_admin_client/pages/highlight_export_section.dart';
import 'package:fengshen_admin_client/params_store.dart';
import 'package:fengshen_admin_client/theme.dart';

import 'highlight_audio_text_config_test.dart'
    show HighlightParamsApi, highlightLoggedState;
import 'highlight_domain_fixture.dart';

Future<void> _pumpExport(
  WidgetTester tester,
  ConfigStore store, {
  bool dark = false,
}) async {
  tester.view.physicalSize = const Size(360, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  await tester.pumpWidget(MaterialApp(
    theme: dark ? buildAppDarkTheme() : buildAppTheme(),
    home: Scaffold(
      body: SingleChildScrollView(child: HighlightExportSection(store: store)),
    ),
  ));
  await tester.pumpAndSettle();
}

Finder _exportBox(String field) =>
    find.byKey(ValueKey('range-highlight-export-$field'));

String _text(WidgetTester tester, String field) =>
    tester.widget<TextField>(_exportBox(field)).controller!.text;

bool _exportDisabled(WidgetTester tester) => tester
    .widget<IgnorePointer>(find
        .ancestor(
          of: _exportBox('min'),
          matching: find.byType(IgnorePointer),
        )
        .first)
    .ignoring;

void main() {
  testWidgets('成片时长投影统一 JSON，min/max/default 同笔保存且无默认时长选项', (tester) async {
    final api = HighlightParamsApi();
    api.values[ConfigTrack.v2] = (
      2,
      jsonEncode({
        'marker': 'traditional-untouched',
        'highlight': highlightDomainFixture(
          export: {'min': 5, 'max': 45, 'default': 45},
        ),
      }),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpExport(tester, state.paramsV2);

    expect(_text(tester, 'min'), '5');
    expect(_text(tester, 'max'), '45');
    expect(find.byKey(const Key('highlight-export-default')), findsNothing);
    expect(find.byKey(const Key('highlight-export-create')), findsNothing);
    expect(find.textContaining('尚未发布'), findsNothing);

    await tester.enterText(_exportBox('max'), '40');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(1));
    expect(api.putRequests.single.track, ConfigTrack.v2);
    expect(api.putRequests.single.baseVersion, 2);
    final payload = api.putRequests.single.payload;
    expect(payload['marker'], 'traditional-untouched');
    expect(getPath(payload, highlightExportPath('min')), 5);
    expect(getPath(payload, highlightExportPath('max')), 40);
    expect(getPath(payload, highlightExportPath('default')), 40);
    expect(state.paramsV2.version, 3);
    expect(state.paramsV2.savePhase, SavePhase.saved);

    // 区间控件按整数秒吸附:40.5 取整为 41 上行;焦点框保留原文,服务端拒绝后横幅报错。
    api.putError = const ApiException(400, 'BAD_REQUEST', '成片时长须为整数秒');
    await tester.enterText(_exportBox('max'), '40.5');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(getPath(api.putRequests.last.payload, highlightExportPath('max')), 41);
    expect(state.paramsV2.savePhase, SavePhase.failed);
    expect(state.paramsV2.bannerError, contains('整数秒'));
    expect(_text(tester, 'max'), '40.5');
    expect(find.textContaining('整数秒'), findsWidgets);

    api.putError = null;
    await tester.enterText(_exportBox('max'), '45');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(getPath(api.putRequests.last.payload, highlightExportPath('max')), 45);
    expect(getPath(api.putRequests.last.payload, highlightExportPath('default')), 45);
    expect(state.paramsV2.savePhase, SavePhase.saved);
    expect(tester.takeException(), isNull);
  });

  testWidgets('数字框越界输入钳制到 3–60，不再触发保存拒绝', (tester) async {
    final api = HighlightParamsApi();
    api.values[ConfigTrack.v2] = (
      2,
      jsonEncode({
        'highlight': highlightDomainFixture(
          export: {'min': 5, 'max': 45, 'default': 45},
        ),
      }),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpExport(tester, state.paramsV2);

    await tester.enterText(_exportBox('min'), '2');
    await tester.enterText(_exportBox('max'), '99');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    final payload = api.putRequests.last.payload;
    expect(getPath(payload, highlightExportPath('min')), 3);
    expect(getPath(payload, highlightExportPath('max')), 60);
    expect(getPath(payload, highlightExportPath('default')), 60);
    expect(state.paramsV2.savePhase, SavePhase.saved);
    expect(tester.takeException(), isNull);
  });

  testWidgets('legacy 域只读；深色窄屏冲突自动接管远端档位后可重试', (tester) async {
    final api = HighlightParamsApi();
    api.values[ConfigTrack.v2] = (
      4,
      jsonEncode({'highlight': legacyHighlightDomainFixture()}),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    await _pumpExport(tester, state.paramsV2, dark: true);
    expect(_exportDisabled(tester), isTrue);
    expect(api.putRequests, isEmpty);

    api.values[ConfigTrack.v2] = (
      4,
      jsonEncode({'highlight': highlightDomainFixture()}),
    );
    await state.paramsV2.load();
    await tester.pumpAndSettle();
    expect(_text(tester, 'min'), '3');
    expect(_text(tester, 'max'), '60');

    await tester.enterText(_exportBox('max'), '40');
    final remote = {
      'highlight': highlightDomainFixture(export: {'min': 8, 'max': 50, 'default': 50}),
    };
    api.putError = ApiException(
      409,
      'CONFLICT',
      '参数已被他人修改',
      conflictSnapshot: ParamsSnapshot(9, jsonEncode(remote)),
    );
    api.values[ConfigTrack.v2] = (9, jsonEncode(remote));
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    // 统一 store 的冲突语义:远端整体接管,本地未保存编辑丢弃。
    expect(state.paramsV2.version, 9);
    expect(_text(tester, 'min'), '8');
    expect(_text(tester, 'max'), '50');
    expect(state.paramsV2.savePhase, SavePhase.idle);

    api.putError = null;
    await tester.enterText(_exportBox('max'), '40');
    await tester.pump(const Duration(seconds: 1));
    await tester.pumpAndSettle();
    expect(api.putRequests, hasLength(2));
    expect(api.putRequests.last.baseVersion, 9);
    expect(getPath(api.putRequests.last.payload, highlightExportPath('min')), 8);
    expect(getPath(api.putRequests.last.payload, highlightExportPath('max')), 40);
    expect(getPath(api.putRequests.last.payload, highlightExportPath('default')), 40);
    expect(state.paramsV2.version, 10);
    expect(tester.takeException(), isNull);
  });

  testWidgets('高光分组与导出策略共用同一 store，不产生额外加载', (tester) async {
    final api = HighlightParamsApi();
    api.values[ConfigTrack.v2] = (
      6,
      jsonEncode({'highlight': highlightDomainFixture()}),
    );
    final state = await highlightLoggedState(api);
    addTearDown(state.dispose);
    tester.view.physicalSize = const Size(1440, 1200);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: SingleChildScrollView(
          child: HighlightConfigSection(
            store: state.paramsV2,
            group: HighlightConfigGroup.quality,
          ),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(find.byType(HighlightExportSection), findsNothing);
    expect(api.loadCalls, 1);

    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: SingleChildScrollView(
          child: HighlightExportSection(store: state.paramsV2),
        ),
      ),
    ));
    await tester.pumpAndSettle();
    expect(api.loadCalls, 1);
    expect(_text(tester, 'min'), '3');
    expect(_text(tester, 'max'), '60');
    expect(tester.takeException(), isNull);
  });
}