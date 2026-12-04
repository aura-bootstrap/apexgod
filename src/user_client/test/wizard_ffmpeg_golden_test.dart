import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/task_wizard_dialog.dart';

class _FakeClient extends EngineClient {
  @override
  Future<Map<String, dynamic>> smartScan(String dir) async => {
        'candidates': [
          {
            'name': '捕蟹王',
            'regex': r'^第(\d+)集\.mp4$',
            'count': 52,
            'first': 1,
            'last': 52,
            'size_bytes': 1024 * 1024 * 1024,
            'samples': ['第1集.mp4'],
          }
        ],
      };
}

/// flutter_tester 不枚举系统字体,中文默认渲染成豆腐块;
/// 手动加载微软雅黑(ttc 不支持时回退黑体 ttf)注册到主题族名。
Future<void> _loadCjkFont() async {
  // Material Icons 字体:golden 环境默认不带,图标会渲染成豆腐块
  final icons =
      File(r'C:\flutter\bin\cache\artifacts\material_fonts\MaterialIcons-Regular.otf');
  if (icons.existsSync()) {
    final b = await icons.readAsBytes();
    final l = FontLoader('MaterialIcons')
      ..addFont(Future.value(ByteData.sublistView(b)));
    await l.load();
  }
  for (final path in [r'C:\Windows\Fonts\msyh.ttc', r'C:\Windows\Fonts\simhei.ttf']) {
    final f = File(path);
    if (!f.existsSync()) continue;
    try {
      final bytes = await f.readAsBytes();
      final loader = FontLoader('Microsoft YaHei')
        ..addFont(Future.value(ByteData.sublistView(bytes)));
      await loader.load();
      break;
    } catch (_) {
      // 试下一候选
    }
  }
}

AppState _state({required bool ready, String phase = 'ready'}) {
  final s = AppState(_FakeClient());
  s.config = {'versions_per_process': 30};
  s.ffmpegReady = ready;
  s.ffmpegPhase = phase;
  s.ffmpegSource = ready ? '内置' : '';
  s.ffmpegError = ready ? '' : '下载失败(3 次重试后): HTTP 502';
  s.ffmpegInfo = ready ? 'ffmpeg 就绪(内置)' : 'ffmpeg 未就绪';
  return s;
}

Future<void> _pumpWizardToStep5(WidgetTester t, AppState st) async {
  t.view.physicalSize = const Size(2560, 1920);
  t.view.devicePixelRatio = 2.0;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  await t.pumpWidget(MaterialApp(
    theme: buildAppTheme(),
    home: Scaffold(
      body: Builder(
        builder: (c) => FilledButton(
          onPressed: () => showTaskWizard(c, st),
          child: const Text('go'),
        ),
      ),
    ),
  ));
  await t.tap(find.text('go'));
  await t.pumpAndSettle();
  await t.enterText(find.byType(TextField).first, r'W:\素材');
  await t.pumpAndSettle();
  await t.tap(find.text('下一步'));
  await t.pumpAndSettle();
  await t.tap(find.text('自动识别'));
  await t.pumpAndSettle();
  await t.tap(find.text('使用这部剧'));
  await t.pumpAndSettle();
  await t.tap(find.text('下一步'));
  await t.pumpAndSettle();
  await t.tap(find.text('下一步'));
  await t.pumpAndSettle();
  expect(find.textContaining('第 4 步 / 共 5 步 · 字幕处理'), findsOneWidget);
  await t.tap(find.text('下一步'));
  await t.pumpAndSettle();
  expect(find.textContaining('第 5 步 / 共 5 步 · 确认运行'), findsOneWidget);
}

void main() {
  setUpAll(_loadCjkFont);

  testWidgets('golden: 向导第五步 ffmpeg 已就绪(隐藏状态行,可创建)', (t) async {
    await _pumpWizardToStep5(t, _state(ready: true));
    await expectLater(find.byType(AlertDialog),
        matchesGoldenFile('goldens/wizard_step4_ffmpeg_ready.png'));
  });

  testWidgets('golden: 向导第五步 ffmpeg 未就绪(红,阻塞创建)', (t) async {
    await _pumpWizardToStep5(t, _state(ready: false, phase: 'failed'));
    await expectLater(find.byType(AlertDialog),
        matchesGoldenFile('goldens/wizard_step4_ffmpeg_blocked.png'));
  });
}
