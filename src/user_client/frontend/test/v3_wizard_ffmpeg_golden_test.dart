import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/ai/widgets/task_wizard_dialog.dart';

void main() {
  testWidgets('V3 截图模板创建不经过 V2 ffmpeg 就绪门禁', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final state = AppState(EngineClient())
      ..ffmpegReady = false
      ..ffmpegPhase = 'failed'
      ..ffmpegInfo = 'ffmpeg 未就绪';
    final box = <PortraitVideoDraft?>[];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Builder(
          builder: (context) => FilledButton(
            onPressed: () async => box.add(await showTaskWizard(context, state)),
            child: const Text('go'),
          ),
        ),
      ),
    ));
    await t.tap(find.text('go'));
    await t.pumpAndSettle();

    final create = t.widget<OutlinedButton>(find.ancestor(
        of: find.text('仅创建'),
        matching: find.byWidgetPredicate((w) => w is OutlinedButton)));
    expect(create.onPressed, isNotNull);
    expect(find.textContaining('就绪前不能创建任务'), findsNothing);

    expect(find.byKey(const ValueKey('generation-prompt')), findsNothing);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(box.single, isNull);
    state.dispose();
  });
}
