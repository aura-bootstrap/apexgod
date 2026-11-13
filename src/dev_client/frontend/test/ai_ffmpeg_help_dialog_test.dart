import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/ai/app_state.dart';
import 'package:fengshen_dev_client/modes/ai/engine_client.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/modes/ai/widgets/ffmpeg_help_dialog.dart';

class _FakeClient extends EngineClient {
  int recheckCalls = 0;

  @override
  Future<void> ffmpegRecheck() async {
    recheckCalls++;
  }
}

AppState makeState({
  String phase = 'failed',
  bool ready = false,
  String error = '本地检查失败: 内置与 PATH 均不可用',
  double pct = 0,
}) {
  final s = AppState(_FakeClient());
  s.ffmpegPhase = phase;
  s.ffmpegReady = ready;
  s.ffmpegError = error;
  s.ffmpegPct = pct;
  s.ffmpegInfo = 'FFmpeg 未连接';
  return s;
}

Future<void> openDialog(WidgetTester t, AppState st) async {
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(
      body: Builder(
        builder: (c) => FilledButton(
          onPressed: () => showFFmpegHelpDialog(c, st),
          child: const Text('go'),
        ),
      ),
    ),
  ));
  await t.tap(find.text('go'));
  await t.pumpAndSettle();
}

void main() {
  testWidgets('失败引导框:安装提示+错误详情+已安装按钮,无官方下载段', (t) async {
    await openDialog(t, makeState());

    expect(find.text('ffmpeg 本地检查未通过'), findsOneWidget);
    expect(find.textContaining('官方下载地址'), findsNothing);
    expect(find.textContaining('ffmpeg.org'), findsNothing);
    expect(find.textContaining('系统 PATH'), findsWidgets);
    expect(find.textContaining('开发版不会联网下载'), findsOneWidget);
    expect(find.textContaining('bin 文件夹'), findsOneWidget);
    expect(find.text('本地检查失败: 内置与 PATH 均不可用'), findsOneWidget);
    expect(find.text('已安装,重新检查'), findsOneWidget);
    expect(find.text('关闭'), findsOneWidget);
  });

  testWidgets('点「已安装」触发引擎重新检查', (t) async {
    final st = makeState();
    await openDialog(t, st);

    await t.tap(find.text('已安装,重新检查'));
    await t.pumpAndSettle();
    expect((st.client as _FakeClient).recheckCalls, 1);
  });

  testWidgets('重新检查通过(ready)后框自动关闭', (t) async {
    final st = makeState();
    await openDialog(t, st);
    expect(find.byType(AlertDialog), findsOneWidget);

    st.ffmpegPhase = 'ready';
    st.ffmpegReady = true;
    st.ffmpegSource = '系统 PATH';
    st.ffmpegError = '';
    st.notifyListeners();
    await t.pumpAndSettle();

    expect(find.byType(AlertDialog), findsNothing);
  });

  testWidgets('仍未就绪(failed)框不消失且错误文案刷新', (t) async {
    final st = makeState();
    await openDialog(t, st);

    // 点「已安装」→ 引擎重跑 → 仍失败(新错误)
    await t.tap(find.text('已安装,重新检查'));
    st.ffmpegPhase = 'failed';
    st.ffmpegError = '本地检查失败: HTTP 404';
    st.notifyListeners();
    await t.pumpAndSettle();

    expect(find.byType(AlertDialog), findsOneWidget);
    expect(find.text('本地检查失败: HTTP 404'), findsOneWidget);
    // 失败恢复后按钮重新可点
    final FilledButton btn = t.widget(find.ancestor(
        of: find.text('已安装,重新检查'), matching: find.byType(FilledButton)));
    expect(btn.onPressed, isNotNull);
  });

  testWidgets('重新检查中按钮禁用并显示检查文案', (t) async {
    final st = makeState();
    await openDialog(t, st);

    st.ffmpegPhase = 'checking';
    st.notifyListeners();
    await t.pumpAndSettle();
    expect(find.text('正在重新检查…'), findsOneWidget);
    FilledButton btn = t.widget(find.ancestor(
        of: find.text('正在重新检查…'), matching: find.byType(FilledButton)));
    expect(btn.onPressed, isNull);
  });
}