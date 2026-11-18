import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/ffmpeg_help_dialog.dart';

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
  String error = '下载 ffmpeg 失败: 连接超时',
  double pct = 0,
}) {
  final s = AppState(_FakeClient());
  s.ffmpegPhase = phase;
  s.ffmpegReady = ready;
  s.ffmpegError = error;
  s.ffmpegPct = pct;
  s.ffmpegInfo = 'ffmpeg 未就绪';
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
  testWidgets('失败引导框:官方地址可点文案+安装提示+错误详情+已安装按钮', (t) async {
    await openDialog(t, makeState());

    expect(find.text('ffmpeg 自动安装失败'), findsOneWidget);
    expect(find.text(kFfmpegDownloadUrl), findsOneWidget);
    expect(find.textContaining('官方下载地址'), findsOneWidget);
    expect(find.textContaining('系统 PATH'), findsWidgets);
    expect(find.textContaining('bin 文件夹'), findsOneWidget);
    expect(find.text('下载 ffmpeg 失败: 连接超时'), findsOneWidget);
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
    st.ffmpegError = '下载 ffmpeg 失败: HTTP 404';
    st.notifyListeners();
    await t.pumpAndSettle();

    expect(find.byType(AlertDialog), findsOneWidget);
    expect(find.text('下载 ffmpeg 失败: HTTP 404'), findsOneWidget);
    // 失败恢复后按钮重新可点
    final FilledButton btn = t.widget(find.ancestor(
        of: find.text('已安装,重新检查'), matching: find.byType(FilledButton)));
    expect(btn.onPressed, isNotNull);
  });

  testWidgets('重新检查中(checking/downloading)按钮禁用并显示进度文案', (t) async {
    final st = makeState();
    await openDialog(t, st);

    st.ffmpegPhase = 'checking';
    st.notifyListeners();
    await t.pumpAndSettle();
    expect(find.text('正在重新检查…'), findsOneWidget);
    FilledButton btn = t.widget(find.ancestor(
        of: find.text('正在重新检查…'), matching: find.byType(FilledButton)));
    expect(btn.onPressed, isNull);

    st.ffmpegPhase = 'downloading';
    st.ffmpegPct = 0.35;
    st.notifyListeners();
    await t.pumpAndSettle();
    expect(find.text('正在重试自动安装 35%…'), findsOneWidget);
    btn = t.widget(find.ancestor(
        of: find.text('正在重试自动安装 35%…'), matching: find.byType(FilledButton)));
    expect(btn.onPressed, isNull);
  });
}
