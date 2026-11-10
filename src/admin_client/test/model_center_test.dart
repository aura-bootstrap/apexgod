import 'dart:async';
import 'dart:io';

import 'package:fengshen_admin_client/model_center_opener_io.dart' as opener;

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/model_center.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/model_center_action.dart';

void main() {
  test('system opener is non-shell and propagates nonzero exit and process failures', () async {
    const url = 'http://127.0.0.1:12345/';
    await expectLater(opener.openModelCenter(url, runner: (exe, args, {runInShell = false}) async {
      expect(runInShell, isFalse);
      expect(args.last, url);
      expect(exe.toLowerCase(), isNot(contains('cmd.exe')));
      return ProcessResult(1, 7, '', 'failure');
    }), throwsStateError);
    await expectLater(opener.openModelCenter(url, runner: (exe, args, {runInShell = false}) async {
      throw const ProcessException('browser', [], 'missing');
    }), throwsA(isA<ProcessException>()));
  });
  test('only explicit-port literal loopback roots are allowed', () {
    for (final url in ['http://127.0.0.1:12345/', 'http://[::1]:65535/']) {
      expect(validateModelCenterUrl(url).toString(), url);
    }
    for (final url in <Object?>[
      null, '', 1, 'http://localhost:18120/', 'https://127.0.0.1:18120/',
      'http://127.0.0.2:18120/', 'http://127.0.0.1/',
      'http://127.0.0.1:0/', 'http://127.0.0.1:65536/',
      'http://127.0.0.1:18120', 'http://127.0.0.1:18120/other',
      'http://127.0.0.1:18120/?', 'http://127.0.0.1:18120/#',
      'http://user@127.0.0.1:18120/', 'http://@127.0.0.1:18120/',
      'http://127.0.0.1:18120/../', 'http://127.0.0.1:18120/%2f',
      'http://127.0.0.1:18120/\n', 'http://[::ffff:127.0.0.1]:18120/',
      'http://2130706433:18120/', 'file:///tmp/a',
    ]) {
      expect(() => validateModelCenterUrl(url), throwsFormatException, reason: '$url');
    }
  });

  testWidgets('status never opens; double open is guarded and only requests browser', (tester) async {
    final response = Completer<Map<String, dynamic>>();
    var statusCalls = 0;
    var opens = 0;
    final urls = <Object?>[];
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body: ModelCenterAction(
      status: () async { statusCalls++; return {'reason': '中心未运行'}; },
      open: () { opens++; return response.future; },
      openUrl: (url) async { urls.add(url); },
    ))));
    await tester.pump();
    expect(statusCalls, 1);
    expect(opens, 0);
    expect(urls, isEmpty);
    await tester.tap(find.byKey(const Key('open-model-center')));
    await tester.pump();
    await tester.tap(find.byKey(const Key('open-model-center')));
    expect(opens, 1);
    response.complete({'url': 'http://127.0.0.1:12345/'});
    await tester.pumpAndSettle();
    expect(urls, ['http://127.0.0.1:12345/']);
    expect(find.textContaining('已请求打开模型中心'), findsOneWidget);
  });

  testWidgets('auto open runs once per mount and ignores rebuilds while opening', (tester) async {
    final response = Completer<Map<String, dynamic>>();
    var statusCalls = 0;
    var opens = 0;
    final urls = <Object?>[];
    Widget page() => MaterialApp(theme: buildAppTheme(), home: Scaffold(body: ModelCenterAction(
      autoOpen: true,
      status: () async { statusCalls++; return {}; },
      open: () { opens++; return response.future; },
      openUrl: (url) async { urls.add(url); },
    )));
    await tester.pumpWidget(page());
    expect(statusCalls, 0);
    expect(opens, 1);
    expect(find.text('正在打开…'), findsOneWidget);
    await tester.tap(find.byKey(const Key('open-model-center')));
    await tester.pumpWidget(page());
    expect(opens, 1);
    response.complete({'url': 'http://127.0.0.1:12345/'});
    await tester.pumpAndSettle();
    expect(urls, ['http://127.0.0.1:12345/']);
    expect(find.textContaining('已请求打开模型中心'), findsOneWidget);
    await tester.pumpWidget(page());
    await tester.pumpAndSettle();
    expect(opens, 1);
    expect(urls, hasLength(1));
    await tester.pumpWidget(const SizedBox.shrink());
    await tester.pumpWidget(page());
    await tester.pumpAndSettle();
    expect(opens, 2);
    expect(urls, hasLength(2));
    expect(statusCalls, 0);
    expect(tester.takeException(), isNull);
  });

  testWidgets('auto open does not launch a late response after leaving the page', (tester) async {
    final response = Completer<Map<String, dynamic>>();
    final urls = <Object?>[];
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body: ModelCenterAction(
      autoOpen: true,
      status: () async => throw StateError('不应读取状态'),
      open: () => response.future,
      openUrl: (url) async { urls.add(url); },
    ))));
    await tester.pumpWidget(const SizedBox.shrink());
    response.complete({'url': 'http://127.0.0.1:12345/'});
    await tester.pumpAndSettle();
    expect(urls, isEmpty);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a UI-less center confirms without a browser, later errors stay retryable', (tester) async {
    var attempt = 0;
    var browserCalls = 0;
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body: ModelCenterAction(
      status: () async => throw StateError('状态不可用'),
      open: () async {
        attempt++;
        if (attempt == 1) return {};
        if (attempt == 2) throw StateError('中心缺失');
        return {'url': 'http://[::1]:12345/'};
      },
      openUrl: (_) async { browserCalls++; throw StateError('退出码 7'); },
    ))));
    await tester.pumpAndSettle();
    expect(find.textContaining('中心状态读取失败'), findsOneWidget);
    // The external center has no built-in web UI: a confirmed status without a
    // URL is success, and no browser is opened.
    await tester.tap(find.byKey(const Key('open-model-center')));
    await tester.pumpAndSettle();
    expect(find.textContaining('已确认模型中心可用'), findsOneWidget);
    expect(browserCalls, 0);
    for (final message in ['中心缺失', '退出码 7']) {
      await tester.tap(find.byKey(const Key('open-model-center')));
      await tester.pumpAndSettle();
      expect(find.textContaining(message), findsOneWidget);
      expect(find.textContaining('打开模型中心失败'), findsOneWidget);
    }
    expect(browserCalls, 1);
  });
}
