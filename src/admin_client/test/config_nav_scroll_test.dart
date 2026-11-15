import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/config_workspace.dart';

void main() {
  Future<void> pumpWorkspace(WidgetTester tester) async {
    tester.view.physicalSize = const Size(1440, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    await tester.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: ConfigWorkspace(
          icon: Icons.tune,
          title: '去重',
          sectionLabel: '用户配置',
          subtitle: '导航落点回归',
          sections: [
            for (var i = 0; i < 10; i++)
              ConfigWorkspaceSection(
                id: 's$i',
                title: '区块 $i',
                caption: '第 $i 个区块',
                icon: Icons.tune,
                child: const SizedBox(height: 600),
              ),
          ],
        ),
      ),
    ));
    await tester.pumpAndSettle();
  }

  Rect viewportOf(WidgetTester tester, String id) => tester.getRect(
        find.ancestor(
          of: find.byKey(Key('config-section-$id')),
          matching: find.byType(SingleChildScrollView),
        ),
      );

  ScrollPosition positionOf(WidgetTester tester, String id) {
    final scrollable = find.descendant(
      of: find.ancestor(
        of: find.byKey(Key('config-section-$id')),
        matching: find.byType(SingleChildScrollView),
      ),
      matching: find.byWidgetPredicate(
        (widget) => widget is Scrollable && widget.axisDirection == AxisDirection.down,
      ),
    );
    return tester.state<ScrollableState>(scrollable.first).position;
  }

  testWidgets('全展开态首次点导航:目标区块停在视口顶部,不落在折叠动画中途算出的旧位置', (tester) async {
    await pumpWorkspace(tester);
    await tester.tap(find.byKey(const Key('config-section-nav-s4')));
    await tester.pumpAndSettle();

    expect(
      tester.getRect(find.byKey(const Key('config-section-s4'))).top,
      closeTo(viewportOf(tester, 's4').top, 40),
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('滚到底后点靠前的导航项:仍然定位到视口顶部', (tester) async {
    await pumpWorkspace(tester);
    final position = positionOf(tester, 's9');
    position.jumpTo(position.maxScrollExtent);
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('config-section-nav-s1')));
    await tester.pumpAndSettle();

    expect(
      tester.getRect(find.byKey(const Key('config-section-s1'))).top,
      closeTo(viewportOf(tester, 's1').top, 40),
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('连续点多个导航项:每次都停在视口顶部且互斥展开不变', (tester) async {
    await pumpWorkspace(tester);
    for (final id in ['s3', 's6', 's2', 's5']) {
      await tester.tap(find.byKey(Key('config-section-nav-$id')));
      await tester.pumpAndSettle();
      expect(
        tester.getRect(find.byKey(Key('config-section-$id'))).top,
        closeTo(viewportOf(tester, id).top, 40),
        reason: id,
      );
      expect(
        tester.widget<AnimatedAlign>(find.byKey(Key('config-section-body-$id'))).heightFactor,
        1,
        reason: id,
      );
    }
    expect(tester.takeException(), isNull);
  });

  testWidgets('卡头折叠仍走 240ms 动画,导航跳转瞬时展开到位', (tester) async {
    await pumpWorkspace(tester);
    final body = find.byKey(const Key('config-section-body-s0'));
    final expanded = tester.getSize(body).height;
    await tester.tap(find.byKey(const Key('config-section-toggle-s0')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 120));
    expect(tester.getSize(body).height, greaterThan(0));
    expect(tester.getSize(body).height, lessThan(expanded));
    await tester.pumpAndSettle();
    expect(tester.getSize(body).height, 0);

    await tester.tap(find.byKey(const Key('config-section-nav-s1')));
    await tester.pumpAndSettle();
    final target = find.byKey(const Key('config-section-body-s4'));
    expect(tester.getSize(target).height, 0);
    final fullHeight =
        tester.getSize(find.byKey(const Key('config-section-body-s1'))).height;
    await tester.tap(find.byKey(const Key('config-section-nav-s4')));
    await tester.pump();
    expect(tester.getSize(target).height, fullHeight);
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  });
}