import 'dart:convert';
import 'dart:io';

import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/operations/model_center.dart';
import 'package:fengshen_build_manager/pages/model_center_page.dart';
import 'package:fengshen_build_manager/theme.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'helpers/fake_identity.dart';
import 'helpers/fake_process.dart';

void main() {
  testWidgets('ModelCenterPage 仅 user/dev,无 admin 构建入口',
      (tester) async {
    final tmp = Directory.systemTemp.createTempSync('bm_mc_ui_');
    File('${tmp.path}\\settings.json')
        .writeAsStringSync(jsonEncode({'repoRoot': ''}));
    final app = AppState(
      dataRoot: tmp.path,
      runner: FakeProcessRunner(),
      identity: FakeIdentity(),
      preflight: OkPreflight(),
    );
    await tester.runAsync(() => app.init());
    registerModelCenterAdapters(app);
    addTearDown(() async {
      await app.tasks.cancelAll();
      await app.sessions.stopAll();
      try {
        tmp.deleteSync(recursive: true);
      } catch (_) {}
    });

    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: ModelCenterPage(app: app)),
    ));
    await tester.pumpAndSettle();

    expect(find.text('用户渠道'), findsOneWidget);
    expect(find.text('开发渠道'), findsOneWidget);
    expect(find.textContaining('admin'), findsNothing);
    expect(find.textContaining('管理版'), findsNothing);
    expect(find.text('构建 model-center'), findsOneWidget);

    await tester.tap(find.text('开发渠道'));
    await tester.pumpAndSettle();
    expect(find.text('构建 model-center(dev)'), findsOneWidget);
    expect(find.textContaining('admin'), findsNothing);
  });
}