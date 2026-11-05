import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/deps_check.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/deps_check_capsule.dart';
import 'package:fengshen_admin_client/work_mode.dart';

class _FakeDeps {
  StreamController<DepsFrame>? _current;
  final requested = <WorkMode>[];
  int cancels = 0;

  DepsCheckHandler get handler => (mode) {
        late StreamController<DepsFrame> controller;
        controller = StreamController<DepsFrame>(
          sync: true,
          onCancel: () => cancels++,
        );
        _current = controller;
        requested.add(mode);
        return controller.stream;
      };

  void result(String id, DepsStatus status, [String detail = '']) =>
      _current?.add(DepsFrame.result(id, status, detail));
  void engineDown() => _current?.add(const DepsFrame.engineDown());
  void done() => _current?.close();
}

Widget _harness(WorkMode current, _FakeDeps fake) => MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Align(
          alignment: Alignment.bottomRight,
          child: DepsCheckCapsule(currentMode: current, onCheckDeps: fake.handler),
        ),
      ),
    );

Future<void> _openDialog(WidgetTester tester) async {
  await tester.tap(find.byKey(const Key('deps-check-switch')));
  await tester.pump();
}

void main() {
  test('SSE 单项结果与完成帧逐帧解析', () async {
    final frames = await parseSseChunks(Stream.fromIterable(const [
      'event: dep-result\ndata: {"id":"engine","status":"pass",',
      '"detail":"引擎可用"}\n\nevent: done\ndata: {}\n\n',
    ])).map(depsFrameFromSse).toList();

    expect(frames, hasLength(2));
    expect(frames.singleWhere((frame) => frame?.kind == DepsFrameKind.result)?.id,
        'engine');
    expect(frames.last?.kind, DepsFrameKind.done);
  });

  testWidgets('打开即检查当前模式并显示引擎详单', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);

    expect(fake.requested, [WorkMode.ai]);
    expect(find.text('生成模式依赖检查'), findsOneWidget);
    expect(find.text('引擎连接与本地控制服务'), findsOneWidget);
    expect(find.text('检查中'), findsOneWidget);

    fake.result('engine', DepsStatus.pass, '引擎可用');
    await tester.pump();
    expect(find.text('通过'), findsOneWidget);
    expect(find.text('引擎可用'), findsOneWidget);
    fake.done();
    await tester.pumpAndSettle();
  });

  testWidgets('重检取消旧订阅并保留当前工作模式', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.traditional, fake));
    await _openDialog(tester);
    await tester.tap(find.byKey(const Key('deps-check-recheck')));
    await tester.pump();

    expect(fake.requested, [WorkMode.traditional, WorkMode.traditional]);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    expect(find.text('切片模式依赖检查'), findsOneWidget);
    expect(find.text('检查中'), findsOneWidget);
    fake.result('engine', DepsStatus.pass, '引擎可用');
    fake.done();
    await tester.pumpAndSettle();
  });

  testWidgets('关闭对话框取消订阅', (tester) async {
    final fake = _FakeDeps();
    await tester.pumpWidget(_harness(WorkMode.ai, fake));
    await _openDialog(tester);
    await tester.tap(find.byKey(const Key('deps-check-dialog-close')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('deps-check-dialog')), findsNothing);
    expect(fake.cancels, greaterThanOrEqualTo(1));
    expect(tester.takeException(), isNull);
  });
}
