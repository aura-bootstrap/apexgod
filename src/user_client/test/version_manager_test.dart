import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_shell.dart';
import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:fengshen_user_client/modes/traditional/pages/versions_page.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/work_mode.dart';

/// 假引擎:内存 config(含非可见的 project/src_dir 本地键)+ 配置历史。
/// 版本管理只暴露 master 六叶/overlay/highlight;v1 的可见值直接放在 master,
/// 额外的 clip 原始结构用于验证历史详情/复制/回滚的通用可见域投影。
class _FakeClient extends EngineClient {
  Map<String, dynamic> cfg = {
    'project': '传奇',
    'src_dir': r'W:\素材',
    'master': {
      'cropping': {
        'mode': 'window',
        'window_duration_sec': {'min': 600, 'max': 720},
      },
      'bookends': {
        'intro_enabled': false,
        'intro_path': '',
        'outro_enabled': false,
        'outro_path': '',
      },
    },
    'overlay': {
      'top_band': {'enabled': true},
    },
  };
  final Map<int, Map<String, dynamic>> hist = {
    1: {
      'project': '传奇',
      'src_dir': r'W:\素材',
      'clip': {
        'cropping': {'mode': 'window'},
      },
      'master': {
        'cropping': {
          'mode': 'full',
          'window_duration_sec': {'min': 0, 'max': 0},
          'max_head_trim_sec': 8,
        },
        'bookends': {
          'intro_enabled': false,
          'intro_path': '',
          'outro_enabled': false,
          'outro_path': '',
        },
        'assembly': {'target_duration_sec': 900},
        'overlap_detection': {'window_sec': 8},
        'transition': {'probability': 1},
      },
      'overlay': {
        'top_band': {'enabled': false},
      },
      'subtitle': {
        'processing': {'mode': 'remove'},
        'text': {'conversion': 'none', 'rewrite': false},
      },
    },
    2: {
      'project': '传奇',
      'src_dir': r'W:\素材',
      'master': {
        'cropping': {
          'mode': 'window',
          'window_duration_sec': {'min': 600, 'max': 720},
        },
      },
      'overlay': {
        'top_band': {'enabled': true},
      },
    },
  };
  int putCalls = 0;
  Map<String, dynamic>? lastPut;
  bool failHist = false;
  bool failPayload = false;
  bool failValidation = false;

  @override
  Future<Map<String, dynamic>> getConfig() async =>
      jsonDecode(jsonEncode(cfg)) as Map<String, dynamic>;

  @override
  Future<void> putConfig(Map<String, dynamic> c) async {
    putCalls++;
    if (failValidation) {
      throw ConfigValidationException(
        [const FieldIssue('master.cropping.mode', '非法模式')],
        const ApiException(422, '校验失败'),
      );
    }
    lastPut = c;
    cfg = jsonDecode(jsonEncode(c)) as Map<String, dynamic>;
    hist[hist.length + 1] = jsonDecode(jsonEncode(c)) as Map<String, dynamic>;
  }

  @override
  Future<List<String>> fonts() async => [];

  @override
  Future<List<ConfigHistEntry>> configHistory() async {
    if (failHist) throw StateError('db down');
    return hist.keys
        .map((v) => ConfigHistEntry(version: v, savedAt: 1759737600 + v))
        .toList()
        .reversed
        .toList();
  }

  @override
  Future<Map<String, dynamic>> configHistoryPayload(int version) async {
    if (failPayload) throw StateError('db down');
    final p = hist[version];
    if (p == null) throw StateError('历史版本不存在');
    return jsonDecode(jsonEncode(p)) as Map<String, dynamic>;
  }
}

/// 载入一款真实 CJK 字体:测试环境默认回退字体把每个汉字量成等宽方盒,
/// 比真实字体宽,会在版本行/对比视图标出溢出;换真实字体后度量与线上一致。
Future<ThemeData> _uiTheme(WidgetTester t) async {
  t.view.physicalSize = const Size(1440, 900);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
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

Widget _page(AppState st, ThemeData theme) => MaterialApp(
      theme: theme,
      home: Scaffold(body: VersionsPage(state: st)),
    );

Widget _app(AppState st, ThemeData theme) => MaterialApp(
      theme: theme,
      home: AnimatedBuilder(
        animation: st,
        builder: (context, _) => AppShell(
          state: st,
          currentNav: 'versions',
          onNav: (_) {},
          workMode: WorkMode.traditional,
          onSwitchWorkMode: (_) async => null,
          child: const SizedBox(),
        ),
      ),
    );

AppState _state(_FakeClient c) =>
    AppState(c)..config = jsonDecode(jsonEncode(c.cfg)) as Map<String, dynamic>;

void main() {
  group('AppState 自动保存', () {
    testWidgets('editConfig 防抖 1s 后 PUT,SavePhase 走到 saved', (t) async {
      final c = _FakeClient();
      final st = _state(c);
      addTearDown(st.dispose);
      st.editConfig('master.cropping.mode', 'shuffle');
      expect(st.savePhase, SavePhase.idle);
      expect(c.putCalls, 0);
      await t.pump(const Duration(milliseconds: 900));
      expect(c.putCalls, 0); // 未到防抖点
      await t.pump(const Duration(milliseconds: 200));
      await t.pumpAndSettle();
      expect(c.putCalls, 1);
      expect(getPath(c.lastPut!, 'master.cropping.mode'), 'shuffle');
      expect(st.savePhase, SavePhase.saved);
    });

    testWidgets('校验失败(422)→ SavePhase.failed 且不落盘', (t) async {
      final c = _FakeClient()..failValidation = true;
      final st = _state(c);
      addTearDown(st.dispose);
      st.editConfig('master.cropping.mode', 'bad');
      await t.pump(const Duration(milliseconds: 1100));
      await t.pumpAndSettle();
      expect(st.savePhase, SavePhase.failed);
      expect(st.saveError, contains('非法模式'));
      expect(c.lastPut, isNull); // 抛异常前未记录落盘
    });

    testWidgets('setConfigJson 只合并可见域,拒绝秘方/未知键', (t) async {
      final c = _FakeClient();
      final st = _state(c);
      addTearDown(st.dispose);
      // 合法:直接读取 master/overlay/subtitle,保留 project/src_dir
      st.setConfigJson('{"master":{"cropping":{"mode":"full"}},"overlay":{},'
          '"subtitle":{"processing":{"mode":"remove"},"text":{"conversion":"none","rewrite":false},'
          '"style":{"override_font":false,"font_file":"SourceHanSansCN-Regular.otf"},'
          '"detection":{"enabled":true}}}');
      expect(st.jsonError, '');
      expect(getPath(st.config, 'master.cropping.mode'), 'full');
      expect(getPath(st.config, 'subtitle.processing.mode'), 'remove');
      expect(getPath(st.config, 'subtitle.mode'), isNull);
      expect(getPath(st.config, 'subtitle.text.conversion'), 'none');
      expect(getPath(st.config, 'subtitle.text.rewrite'), isFalse);
      expect(getPath(st.config, 'subtitle.detection'), isNull);
      expect(getPath(st.config, 'master.cropping.window_duration_sec'), isNull,
          reason: 'JSON 缺键时不得补值,继续继承服务器窗口');
      expect(st.config['project'], '传奇');
      // 非法:clip 在粘贴/本地版本边界被拒绝,而不是由运行配置投影删除。
      st.setConfigJson('{"clip":{"cropping":{"mode":"shuffle"}}}');
      expect(st.jsonError, contains('非可见键'));
      expect(getPath(st.config, 'master.cropping.mode'), 'full');
      // 其它秘方域同样被拒绝,不写回。
      st.setConfigJson('{"master":{},"dedup":{}}');
      expect(st.jsonError, isNotEmpty);
      expect(getPath(st.config, 'master.cropping.mode'), 'full'); // 未被覆盖
      // 冲掉首次合法 setConfigJson 排下的防抖定时器(避免遗留 pending timer)
      await t.pump(const Duration(seconds: 2));
      await t.pumpAndSettle();
    });

    testWidgets('旧根字幕 mode 拒绝写回与保存', (t) async {
      final c = _FakeClient();
      final st = _state(c);
      addTearDown(st.dispose);
      final legacy = <String, dynamic>{
        'subtitle': <String, dynamic>{
          'mode': 'remove',
          'processing': <String, dynamic>{'mode': 'remaster'},
        },
      };
      st.setConfigJson(jsonEncode(legacy));
      expect(st.jsonError, contains('未知字段: mode'));
      expect(st.config.containsKey('subtitle'), isFalse);
      await st.mergeConfigAndSave(legacy);
      expect(st.saveError, contains('未知字段: mode'));
      expect(c.putCalls, 0);
      await t.pump(const Duration(seconds: 2));
    });

    testWidgets('mergeConfigAndSave 顶层替换可见域并保留本地键,立即落盘', (t) async {
      final c = _FakeClient();
      final st = _state(c);
      addTearDown(st.dispose);
      await st.mergeConfigAndSave({
        'master': {
          'cropping': {'mode': 'shuffle', 'max_head_trim_sec': 8},
          'assembly': {'target_duration_sec': 900},
          'overlap_detection': {'window_sec': 8},
          'transition': {'probability': 1},
        },
        'overlay': {
          'top_band': {'enabled': false}
        },
        'subtitle': {
          'processing': {'mode': 'remove'},
          'text': {'conversion': 'none', 'rewrite': false},
          'style': {
            'override_font': false,
            'font_file': 'SourceHanSansCN-Regular.otf',
            'font_size': 48,
          },
          'detection': {'enabled': true},
          'output': {'format': 'ass'},
        },
      });
      expect(c.putCalls, 1); // 不等防抖,立即保存
      expect(getPath(c.lastPut!, 'master.cropping.mode'), 'shuffle');
      expect(getPath(c.lastPut!, 'master.cropping.max_head_trim_sec'), isNull);
      expect(getPath(c.lastPut!, 'master.transition'), isNull);
      expect(getPath(c.lastPut!, 'master.assembly'), isNull);
      expect(getPath(c.lastPut!, 'master.overlap_detection'), isNull);
      expect(getPath(c.lastPut!, 'overlay.top_band.enabled'), false);
      expect(c.lastPut!['subtitle'], {
        'processing': {'mode': 'remove'},
        'text': {'conversion': 'none', 'rewrite': false},
        'style': {
          'override_font': false,
          'font_file': 'SourceHanSansCN-Regular.otf',
          'font_size': 48,
        },
      });
      expect(c.lastPut!['project'], '传奇');
      expect(c.lastPut!['src_dir'], r'W:\素材');
      expect(st.savePhase, SavePhase.saved);
    });
  });

  group('版本管理页', () {
    testWidgets('当前版本徽章 + 历史新→旧 + 默认单选最新只读视图(master 六叶/overlay)', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();

      expect(find.text('版本管理'), findsOneWidget);
      expect(find.text('当前版本 2'), findsOneWidget);
      expect(find.text('拷贝配置'), findsOneWidget);
      expect(find.text('回滚配置'), findsOneWidget);
      expect(find.text('v2'), findsOneWidget);
      expect(find.text('v1'), findsOneWidget);
      expect(find.byKey(const Key('current-version-chip-2')), findsOneWidget);
      expect(find.byKey(const Key('current-version-chip-1')), findsNothing);
      expect(
        t.getTopLeft(find.text('v2')).dy,
        lessThan(t.getTopLeft(find.text('v1')).dy),
      );
      // 默认单选 v2:只读视图显示 window,不显示 v1 的 full
      expect(find.textContaining('"mode": "window"'), findsOneWidget);
      expect(find.textContaining('"mode": "full"'), findsNothing);
      // 非可见本地键不展示
      expect(find.textContaining('"project"'), findsNothing);
      expect(find.textContaining('"src_dir"'), findsNothing);
      // 可见域展示
      expect(find.text('    "master": {'), findsOneWidget);
      expect(find.textContaining('"clip"'), findsNothing);
      expect(find.textContaining('"assembly"'), findsNothing);
      expect(find.textContaining('"overlap_detection"'), findsNothing);
      expect(find.text('    "overlay": {'), findsOneWidget);
    });

    testWidgets('Ctrl+单击两版本 → sign-chip 与红−/绿+对比;对比态回滚禁用', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();

      expect(
        t.widget<FilledButton>(find.byKey(const Key('rollback-btn'))).onPressed,
        isNotNull,
      );
      await t.tap(find.byKey(const Key('version-item-1')));
      await t.pumpAndSettle();
      expect(find.textContaining('"mode": "full"'), findsOneWidget);
      await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
      await t.tap(find.byKey(const Key('version-item-2')));
      await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
      await t.pumpAndSettle();
      expect(find.byKey(const Key('sign-chip-1')), findsOneWidget);
      expect(find.byKey(const Key('sign-chip-2')), findsOneWidget);
      expect(find.textContaining('"mode": "full"'), findsOneWidget);
      expect(find.textContaining('"mode": "window"'), findsOneWidget);
      expect(
        t.widget<FilledButton>(find.byKey(const Key('rollback-btn'))).onPressed,
        isNull,
      );
    });

    testWidgets('显式按钮确认回滚 → 回填可见域并防抖自动保存为新版本', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();

      await t.tap(find.byKey(const Key('version-item-1')));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('rollback-btn')));
      await t.pumpAndSettle();
      expect(find.text('回滚到版本 v1'), findsOneWidget);
      await t.tap(find.text('回滚'));
      await t.pump();
      expect(find.textContaining('已回滚到 v1'), findsOneWidget);
      expect(c.putCalls, 0); // 防抖未到点
      await t.pump(const Duration(milliseconds: 1200));
      await t.pumpAndSettle();
      expect(c.putCalls, 1);
      // 回滚取 v1 的可见域:六叶直接来自 master,非可见 clip 由通用投影排除;本地键保留
      expect(getPath(c.lastPut!, 'master.cropping.mode'), 'full');
      expect(getPath(c.lastPut!, 'master.cropping.window_duration_sec'),
          {'min': 0, 'max': 0});
      expect(getPath(c.lastPut!, 'master.bookends.intro_enabled'), isFalse);
      expect(getPath(c.lastPut!, 'master.bookends.intro_path'), '');
      expect(getPath(c.lastPut!, 'overlay.top_band.enabled'), false);
      expect(getPath(c.lastPut!, 'subtitle.processing.mode'), 'remove');
      expect(getPath(c.lastPut!, 'subtitle.mode'), isNull);
      expect(c.lastPut!['clip'], isNull);
      expect(getPath(c.lastPut!, 'master.assembly'), isNull);
      expect(getPath(c.lastPut!, 'master.overlap_detection'), isNull);
      expect(getPath(c.lastPut!, 'master.transition'), isNull);
      expect(c.lastPut!['project'], '传奇');
      // 落盘产生新版本 v3
      expect(find.text('v3'), findsOneWidget);
      expect(find.text('当前版本 3'), findsOneWidget);
      expect(find.byKey(const Key('current-version-chip-3')), findsOneWidget);
      await t.pump(const Duration(seconds: 3)); // TopToast 关闭
      await t.pumpAndSettle();
    });

    testWidgets('行内拷贝按钮:拷贝该版本可见域 JSON,不含本地键且不改选中态', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      String? clip;
      t.binding.defaultBinaryMessenger.setMockMethodCallHandler(
          SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') {
          clip = call.arguments['text'] as String?;
        }
        return null;
      });
      addTearDown(() => t.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null));
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();

      expect(find.byKey(const Key('copy-version-2')), findsOneWidget);
      expect(find.byKey(const Key('copy-version-1')), findsOneWidget);
      await t.tap(find.byKey(const Key('copy-version-1')));
      await t.pumpAndSettle();
      expect(clip, isNotNull);
      expect(clip, contains('"mode": "full"')); // v1 六叶直接来自 master
      expect(clip, contains('"master"'));
      expect(clip, contains('"min": 0'));
      expect(clip, contains('"max": 0'));
      expect(clip, contains('"intro_enabled": false'));
      expect(clip, contains('"top_band"'));
      expect(clip, isNot(contains('"clip"')));
      expect(clip, isNot(contains('assembly')));
      expect(clip, isNot(contains('overlap_detection')));
      expect(clip, isNot(contains('transition')));
      expect(clip, isNot(contains('max_head_trim_sec')));
      expect(clip, isNot(contains('project'))); // 本地键/秘方域不进拷贝
      expect(clip, isNot(contains('src_dir')));
      expect(find.text('已拷贝 v1 配置 JSON(仅界面配置项)'), findsOneWidget);
      // 拷贝不改动当前选中态(默认单选 v2,视图仍显示 window)
      expect(find.textContaining('"mode": "window"'), findsOneWidget);
      expect(find.textContaining('"mode": "full"'), findsNothing);
      await t.pump(const Duration(seconds: 3)); // 放完 Toast 定时器
      await t.pumpAndSettle();
    });

    testWidgets('顶部拷贝配置按钮作用于选中版本(而非当前版本)', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      String? clip;
      t.binding.defaultBinaryMessenger.setMockMethodCallHandler(
          SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') {
          clip = call.arguments['text'] as String?;
        }
        return null;
      });
      addTearDown(() => t.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null));
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();

      // 默认单选 v2:顶部拷贝 = v2 可见域(window)
      await t.tap(find.byKey(const Key('copy-btn')));
      await t.pumpAndSettle();
      expect(clip, contains('"mode": "window"'));
      expect(clip, isNot(contains('project')));
      expect(find.text('已拷贝 v2 配置 JSON(仅界面配置项)'), findsOneWidget);
      await t.pump(const Duration(seconds: 3));
      await t.pumpAndSettle();

      // 改选 v1:顶部拷贝 = v1 可见域(full),不再是当前版本 v2
      clip = null;
      await t.tap(find.byKey(const Key('version-item-1')));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('copy-btn')));
      await t.pumpAndSettle();
      expect(clip, contains('"mode": "full"'));
      expect(find.text('已拷贝 v1 配置 JSON(仅界面配置项)'), findsOneWidget);
      await t.pump(const Duration(seconds: 3));
      await t.pumpAndSettle();
    });

    testWidgets('右键版本行:菜单拷贝配置 / 回滚配置(不经显式按钮)', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      String? clip;
      t.binding.defaultBinaryMessenger.setMockMethodCallHandler(
          SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') {
          clip = call.arguments['text'] as String?;
        }
        return null;
      });
      addTearDown(() => t.binding.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null));
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();

      // 右键 v1 → 菜单两项(按 Key 断言:菜单项文案与页顶回滚按钮同名)
      await t.tap(
        find.byKey(const Key('version-item-1')),
        buttons: kSecondaryMouseButton,
      );
      await t.pumpAndSettle();
      expect(find.byKey(const Key('menu-copy')), findsOneWidget);
      expect(find.byKey(const Key('menu-rollback')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(const Key('menu-copy')),
          matching: find.text('拷贝配置'),
        ),
        findsOneWidget,
      );
      await t.tap(find.byKey(const Key('menu-copy')));
      await t.pumpAndSettle();
      expect(clip, contains('"mode": "full"'));
      expect(clip, isNot(contains('project')));
      expect(find.text('已拷贝 v1 配置 JSON(仅界面配置项)'), findsOneWidget);
      await t.pump(const Duration(seconds: 3));
      await t.pumpAndSettle();

      // 再右键 v1 → 回滚:确认对话框与显式按钮路径一致
      await t.tap(
        find.byKey(const Key('version-item-1')),
        buttons: kSecondaryMouseButton,
      );
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('menu-rollback')));
      await t.pumpAndSettle();
      expect(find.text('回滚到版本 v1'), findsOneWidget);
      await t.tap(find.text('回滚'));
      await t.pump();
      expect(find.textContaining('已回滚到 v1'), findsOneWidget);
      await t.pump(const Duration(milliseconds: 1200));
      await t.pumpAndSettle();
      expect(c.putCalls, 1);
      expect(getPath(c.lastPut!, 'master.cropping.mode'), 'full');
      expect(c.lastPut!['project'], '传奇');
      await t.pump(const Duration(seconds: 3));
      await t.pumpAndSettle();
    });

    testWidgets('粘贴新建版本:拒绝秘方域,接受可见域并立即落盘', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();

      await t.tap(find.byKey(const Key('paste-create-btn')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('paste-json-field')), findsOneWidget);

      // 语法错误:红字、不关闭、不落盘
      await t.enterText(find.byKey(const Key('paste-json-field')), '{"clip"');
      await t.tap(find.byKey(const Key('paste-create-confirm')));
      await t.pumpAndSettle();
      expect(find.text('JSON 语法错误'), findsOneWidget);
      expect(c.putCalls, 0);

      // 其它秘方域仍被拒绝。
      await t.enterText(
        find.byKey(const Key('paste-json-field')),
        '{"dedup":{"geometry_transform":{}}}',
      );
      await t.tap(find.byKey(const Key('paste-create-confirm')));
      await t.pumpAndSettle();
      expect(find.textContaining('非可见键'), findsOneWidget);
      expect(c.putCalls, 0);

      // 未知顶层 clip 在粘贴边界被拒绝,不做兼容迁移或静默删除。
      await t.enterText(
        find.byKey(const Key('paste-json-field')),
        '{"clip":{"cropping":{"mode":"full"}},'
        '"master":{"cropping":{"mode":"window"}}}',
      );
      await t.tap(find.byKey(const Key('paste-create-confirm')));
      await t.pumpAndSettle();
      expect(find.textContaining('非可见键'), findsOneWidget);
      expect(
        find.text('本地版本只管理界面配置项(master/overlay/highlight/subtitle),含非可见键:clip'),
        findsOneWidget,
      );
      expect(c.putCalls, 0);

      // 合法 master:六叶直接读取,assembly/overlap/transition 被投影掉。
      await t.enterText(
        find.byKey(const Key('paste-json-field')),
        '{"master":{"cropping":{"mode":"shuffle"},'
        '"assembly":{"target_duration_sec":700},'
        '"overlap_detection":{"window_sec":8},'
        '"transition":{"probability":1}},'
        '"overlay":{"top_band":{"enabled":true}}}',
      );
      await t.tap(find.byKey(const Key('paste-create-confirm')));
      await t.pumpAndSettle();
      expect(c.putCalls, 1);
      expect(getPath(c.lastPut!, 'master.cropping.mode'), 'shuffle');
      expect(getPath(c.lastPut!, 'master.assembly'), isNull);
      expect(getPath(c.lastPut!, 'master.overlap_detection'), isNull);
      expect(getPath(c.lastPut!, 'master.transition'), isNull);
      expect(c.lastPut!['project'], '传奇'); // 本地键保留
      expect(find.text('已新建版本 v3'), findsOneWidget);
      expect(find.text('当前版本 3'), findsOneWidget);
      await t.pump(const Duration(seconds: 3));
      await t.pumpAndSettle();
    });

    testWidgets('空态:暂无历史版本 + 引导提示 + 回滚禁用', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient()..hist.clear();
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();
      expect(find.text('暂无历史版本'), findsOneWidget);
      expect(find.text('保存过一版配置后,这里可查看与对比历史版本'), findsOneWidget);
      expect(find.textContaining('当前版本'), findsNothing);
      expect(
        t.widget<FilledButton>(find.byKey(const Key('rollback-btn'))).onPressed,
        isNull,
      );
    });

    testWidgets('历史列表加载失败 → 错误盒与重试恢复', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient()..failHist = true;
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();
      expect(find.textContaining('历史版本加载失败'), findsOneWidget);
      c.failHist = false;
      await t.tap(find.text('重试'));
      await t.pumpAndSettle();
      expect(find.textContaining('历史版本加载失败'), findsNothing);
      expect(find.text('v2'), findsOneWidget);
    });

    testWidgets('历史详情加载失败 → 错误盒与重试恢复', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient()..failPayload = true;
      await t.pumpWidget(_page(_state(c), theme));
      await t.pumpAndSettle();
      expect(find.textContaining('历史版本 v2 加载失败'), findsOneWidget);
      c.failPayload = false;
      await t.tap(find.text('重试'));
      await t.pumpAndSettle();
      expect(find.textContaining('加载失败'), findsNothing);
      expect(find.textContaining('"mode": "window"'), findsOneWidget);
    });

    testWidgets('外壳回归:版本管理入口默认隐藏,环境变量开启才入侧栏', (t) async {
      final theme = await _uiTheme(t);
      final c = _FakeClient();
      final st = _state(c);
      addTearDown(st.dispose);
      await t.pumpWidget(_app(st, theme));
      await t.pump();
      expect(find.text('版本管理'), findsNothing);
      expect(navConfigVisible.map((i) => i.id),
          ['master', 'highlight', 'subtitle', 'overlay']);
      // 环境变量开启时入口落在配置组末项;旧 clip 与其它秘方域页永不在侧栏。
      expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).last.id, 'versions');
      expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).map((i) => i.id),
          contains('master'));
      expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).map((i) => i.id),
          isNot(contains('clip')));
      expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).map((i) => i.id),
          isNot(contains('dedup')));
    });
  });
}
