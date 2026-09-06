import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/app_shell.dart';
import 'package:fengshen_dev_client/app_state.dart';
import 'package:fengshen_dev_client/engine_client.dart';
import 'package:fengshen_dev_client/models.dart';
import 'package:fengshen_dev_client/pages/json_page.dart';
import 'package:fengshen_dev_client/theme.dart';

/// 假引擎:内存 config + 配置历史(版本管理回滚用例)。
class _FakeClient extends EngineClient {
  _FakeClient();

  Map<String, dynamic> cfg = {'a': 2};
  final Map<int, Map<String, dynamic>> hist = {
    1: {'a': 1},
    2: {'a': 2},
  };
  int putCalls = 0;
  Map<String, dynamic>? lastPut;

  @override
  Future<Map<String, dynamic>> getConfig() async => cfg;

  @override
  Future<void> putConfig(Map<String, dynamic> c) async {
    putCalls++;
    lastPut = c;
    cfg = jsonDecode(jsonEncode(c)) as Map<String, dynamic>;
    hist[hist.length + 1] = jsonDecode(jsonEncode(c)) as Map<String, dynamic>;
  }

  @override
  Future<List<ConfigHistEntry>> configHistory() async => hist.keys
      .map((v) => ConfigHistEntry(version: v, savedAt: 1759737600 + v))
      .toList()
      .reversed
      .toList();

  @override
  Future<Map<String, dynamic>> configHistoryPayload(int version) async {
    final p = hist[version];
    if (p == null) throw StateError('历史版本不存在');
    return jsonDecode(jsonEncode(p)) as Map<String, dynamic>;
  }
}

Future<ThemeData> _uiTheme(WidgetTester t) async {
  t.view.physicalSize = const Size(1440, 900);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
  const candidates = [
    'C:/Windows/Fonts/simhei.ttf',
    'C:/Windows/Fonts/simkai.ttf',
    'C:/Windows/Fonts/simsun.ttc',
  ];
  for (final p in candidates) {
    final f = File(p);
    if (!f.existsSync()) continue;
    final bytes = f.readAsBytesSync();
    final loader = FontLoader('CJK')
      ..addFont(Future.value(ByteData.view(bytes.buffer)));
    try {
      await loader.load();
      break;
    } catch (_) {
      continue;
    }
  }
  final base = buildAppTheme();
  return base.copyWith(
    textTheme: base.textTheme.apply(fontFamily: 'CJK'),
    primaryTextTheme: base.primaryTextTheme.apply(fontFamily: 'CJK'),
  );
}

Widget _app(AppState st, ThemeData theme) => MaterialApp(
      theme: theme,
      home: AnimatedBuilder(
        animation: st,
        builder: (context, _) => AppShell(
          state: st,
          currentNav: 'json',
          onNav: (_) {},
          themeMode: ThemeMode.light,
          onCycleTheme: () {},
          child: JsonPageView(state: st),
        ),
      ),
    );

void main() {
  testWidgets('侧栏版本管理:历史列表新→旧 + 确认回滚 → 回填并自动保存为新版本', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    final st = AppState(c);
    st.config = {'a': 2};
    await t.pumpWidget(_app(st, theme));
    await t.pump();

    expect(find.text('版本管理'), findsOneWidget);
    expect(find.text('v2'), findsOneWidget);
    expect(find.text('v1'), findsOneWidget);

    // 点 v1 → 确认对话框 → 回滚
    await t.tap(find.text('v1'));
    await t.pumpAndSettle();
    expect(find.text('回滚到版本 v1'), findsOneWidget);
    await t.tap(find.text('回滚'));
    await t.pump();
    // 防抖 1s 后落盘为新版本(v3)
    await t.pump(const Duration(milliseconds: 1200));
    await t.pump();
    expect(c.putCalls, 1);
    expect(c.lastPut, {'a': 1});
    await t.pumpAndSettle();
    expect(find.text('v3'), findsOneWidget); // 保存完成后列表刷新
    await t.pump(const Duration(seconds: 3)); // TopToast 关闭定时器到期
  });

  testWidgets('版本管理空态:暂无历史版本', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()..hist.clear();
    final st = AppState(c);
    st.config = {'a': 2};
    await t.pumpWidget(_app(st, theme));
    await t.pump();
    expect(find.text('暂无历史版本'), findsOneWidget);
  });

  testWidgets('文本配置页标题与拷贝按钮在位', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    final st = AppState(c);
    st.config = {'a': 2};
    await t.pumpWidget(_app(st, theme));
    await t.pump();
    expect(find.text('文本配置'), findsNWidgets(2)); // 侧栏导航 + 页标题
    expect(find.text('拷贝'), findsOneWidget);
  });
}
