import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/ai/app_state.dart';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/modes/ai/models.dart';
import 'package:fengshen_dev_client/modes/ai/pages/tasks_page.dart';
import 'package:fengshen_dev_client/theme.dart';

void main() {
  // 回归:顶部 60px 内曾无条件 jumpTo(0)(loadNewerTasks 空操作也回拽),
  // 滚轮单 notch 与滚动条拖拽永远逃不出顶部,表现为整页「不能滚动」。
  testWidgets('任务页:滚轮单格与滚动条拖拽能逃出顶部回拽区', (t) async {
    debugDefaultTargetPlatformOverride = TargetPlatform.windows;
    final state = AppState(EngineClient());
    state.taskList = [
      for (var i = 12; i >= 1; i--)
        TaskInfo(
          id: 'job-$i',
          sequence: i,
          name: 't$i',
          status: 'succeeded',
          createdAt: DateTime.utc(2026, 10, 1),
          updatedAt: DateTime.utc(2026, 10, 1),
        ),
    ];
    state.taskTotal = 12;
    t.view.physicalSize = const Size(1280, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: TasksPage(state: state)),
    ));
    await t.pumpAndSettle();
    final position =
        t.state<ScrollableState>(find.byType(Scrollable).first).position;
    expect(position.maxScrollExtent, greaterThan(0));

    final pointer = TestPointer(1, PointerDeviceKind.mouse);
    final center = t.getCenter(find.byType(ListView));
    pointer.hover(center);
    await t.sendEventToBinding(pointer.scroll(const Offset(0, 50)));
    await t.pump();
    expect(position.pixels, greaterThan(0),
        reason: '滚轮单格(50px,回拽区内)应累积而不是被拽回 0');

    final bar = t.getRect(find.byType(Scrollbar).first);
    final thumbH = bar.height *
        position.viewportDimension /
        (position.viewportDimension + position.maxScrollExtent);
    await t.dragFrom(
        Offset(bar.right - 5, bar.top + thumbH / 2), const Offset(0, 300));
    await t.pumpAndSettle();
    expect(position.pixels, greaterThan(60),
        reason: '滚动条拖拽应能离开顶部回拽区');
    debugDefaultTargetPlatformOverride = null;
  });
}