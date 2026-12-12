import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_shell.dart';
import 'package:fengshen_dev_client/work_mode.dart';
import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/modes/traditional/pages/versions_page.dart';
import 'package:fengshen_dev_client/theme.dart';

/// 假引擎:内存 config + 配置历史(版本管理页单看/对比/回滚/失败重试用例)。
class _FakeClient extends EngineClient {
  _FakeClient();

  Map<String, dynamic> cfg = {
    'project': '传奇',
    'src_dir': 'W:\\素材',
    'master': {
        'assembly': {
            'target_duration_sec': 900
        }
    },
    'dedup': {},
    'overlay': {},
    'encoding': {},
    'spec': {},
    'concurrency': {
        'task_scheduling': {
            'worker_count': 4,
            'versions_per_task': 3
        },
        'ffmpeg_threads': {
            'decoder_threads': 2,
            'filter_threads': 5,
            'complex_filter_threads': 6,
            'encoder_threads': 7
        }
    }
};
  final Map<int, Map<String, dynamic>> hist = {
    1: {
    'project': '传奇',
    'src_dir': 'W:\\素材',
    'master': {
        'assembly': {
            'target_duration_sec': 600
        }
    },
    'dedup': {},
    'overlay': {},
    'encoding': {},
    'spec': {},
    'concurrency': {
        'task_scheduling': {
            'worker_count': 1,
            'versions_per_task': 1
        },
        'ffmpeg_threads': {
            'decoder_threads': 1,
            'filter_threads': 1,
            'complex_filter_threads': 1,
            'encoder_threads': 1
        }
    }
},
    2: {
    'project': '传奇',
    'src_dir': 'W:\\素材',
    'master': {
        'assembly': {
            'target_duration_sec': 900
        }
    },
    'dedup': {},
    'overlay': {},
    'encoding': {},
    'spec': {},
    'concurrency': {
        'task_scheduling': {
            'worker_count': 4,
            'versions_per_task': 3
        },
        'ffmpeg_threads': {
            'decoder_threads': 2,
            'filter_threads': 5,
            'complex_filter_threads': 6,
            'encoder_threads': 7
        }
    }
},
  };
  int putCalls = 0;
  Map<String, dynamic>? lastPut;
  bool failHist = false; // 历史列表失败开关(错误盒 + 重试用例)
  bool failPayload = false; // 历史详情失败开关
  final List<ParamLockEntry> locks = [];
  bool failLocks = false; // 锁定线列表失败开关
  String? lockErr; // 非空则创建锁定线抛 ApiException(规则回显用例)
  int _lockSeq = 0;

  @override
  Future<Map<String, dynamic>> getConfig() async => cfg;

  @override
  Future<int?> putConfig(Map<String, dynamic> c, {int? baseVersion}) async {
    putCalls++;
    lastPut = c;
    cfg = jsonDecode(jsonEncode(c)) as Map<String, dynamic>;
    hist[hist.length + 1] = jsonDecode(jsonEncode(c)) as Map<String, dynamic>;
    return hist.length;
  }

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

  @override
  Future<List<ParamLockEntry>> configLocks() async {
    if (failLocks) throw StateError('db down');
    return List.of(locks);
  }

  @override
  Future<ParamLockEntry> createConfigLock(
    int version,
    String maxClientVersion,
  ) async {
    if (lockErr != null) throw ApiException(409, lockErr!);
    final e = ParamLockEntry(
      ++_lockSeq,
      maxClientVersion,
      version,
      1759737600,
      'tester',
    );
    locks.add(e);
    return e;
  }

  @override
  Future<ParamLockDetail> configLockDetail(int id) async {
    final e = locks.firstWhere((l) => l.id == id);
    return ParamLockDetail(
      e.id,
      e.maxClientVersion,
      e.version,
      e.createdAt,
      e.actor,
      hist[e.version] ?? const {},
    );
  }

  @override
  Future<void> deleteConfigLock(int id) async {
    locks.removeWhere((l) => l.id == id);
  }
}

Future<ThemeData> _uiTheme(WidgetTester t) async {
  t.view.physicalSize = const Size(1440, 900);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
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

/// 版本管理页单页宿主(与管理版同构页的页面级用例)。
Widget _page(AppState st, ThemeData theme) => MaterialApp(
  theme: theme,
  home: Scaffold(body: VersionsPage(state: st)),
);

/// 外壳回归宿主:验证开发版侧栏版本管理与已移除入口。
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
  testWidgets('版本管理页:当前版本徽章 + 历史新→旧 + 默认单选最新的只读 JSON 视图', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    expect(find.text('版本管理'), findsOneWidget); // 页标题
    expect(find.text('当前版本 2'), findsOneWidget); // 徽章=历史头条(最新落盘版)
    // 页头工具组已图标化:按 Key 定位并校验图标语义
    expect(
      find.descendant(
        of: find.byKey(const Key('copy-btn')),
        matching: find.byIcon(Icons.copy_all),
      ),
      findsOneWidget,
    );
    expect(
      find.descendant(
        of: find.byKey(const Key('rollback-btn')),
        matching: find.byIcon(Icons.history),
      ),
      findsOneWidget,
    );
    // 列表新→旧:v2 在 v1 之上,且只有最新版本标为使用中
    expect(find.text('v2'), findsOneWidget);
    expect(find.text('v1'), findsOneWidget);
    expect(find.byKey(const Key('current-version-chip-2')), findsOneWidget);
    expect(find.byKey(const Key('current-version-chip-1')), findsNothing);
    expect(find.text('使用中'), findsOneWidget);
    expect(
      t.getTopLeft(find.text('v2')).dy,
      lessThan(t.getTopLeft(find.text('v1')).dy),
    );
    // 默认单选最新 v2:单版本只读视图,只有 900 没有 600
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 600'), findsNothing);
    // 任务字段与旧 workers 不属于当前配置参数,不展示;六项并发完整展示
    expect(find.textContaining('"project"'), findsNothing);
    expect(find.textContaining('"src_dir"'), findsNothing);
    expect(find.textContaining('"workers"'), findsNothing);
    expect(find.text('    "concurrency": {'), findsOneWidget);
    expect(find.text('            "worker_count": 4,'), findsOneWidget);
    expect(find.text('            "versions_per_task": 3'), findsOneWidget);
    expect(find.text('            "decoder_threads": 2,'), findsOneWidget);
    expect(find.text('            "filter_threads": 5,'), findsOneWidget);
    expect(
      find.text('            "complex_filter_threads": 6,'),
      findsOneWidget,
    );
    expect(find.text('            "encoder_threads": 7'), findsOneWidget);
    expect(find.text('    "master": {'), findsOneWidget);
    expect(find.text('            "target_duration_sec": 900'), findsOneWidget);
  });

  testWidgets('版本管理页:单击单看;Ctrl+单击两版本 → sign-chip 与红−/绿+对比;对比态回滚禁用', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    // 默认单选 → 回滚按钮可用
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNotNull,
    );
    // 单击 v1 → 改为单看 v1(点行不再直接弹回滚)
    await t.tap(find.byKey(const Key('version-item-1')));
    await t.pumpAndSettle();
    expect(find.text('回滚到版本 v1'), findsNothing);
    expect(find.textContaining('"target_duration_sec": 600'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 900'), findsNothing);
    // Ctrl+单击 v2 → 两版本对比:基线 v1 红 −(600),目标 v2 绿 +(900)
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('version-item-2')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('sign-chip-1')), findsOneWidget);
    expect(find.byKey(const Key('sign-chip-2')), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 600'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(find.textContaining('"worker_count": 1'), findsOneWidget);
    expect(find.textContaining('"worker_count": 4'), findsOneWidget);
    expect(find.textContaining('"encoder_threads": 1'), findsOneWidget);
    expect(find.textContaining('"encoder_threads": 7'), findsOneWidget);
    expect(find.textContaining('"project"'), findsNothing);
    // 对比模式下回滚按钮禁用(回滚仅针对单选版本)
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNull,
    );
    // 再单击 v1 → 退出对比回单看,回滚按钮恢复可用
    await t.tap(find.byKey(const Key('version-item-1')));
    await t.pumpAndSettle();
    expect(find.textContaining('"target_duration_sec": 900'), findsNothing);
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNotNull,
    );
  });

  testWidgets('版本管理页:Ctrl+单击唯一选中版本不退选——任何时刻都有选中', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    // 默认单选最新 v2;Ctrl+单击 v2 不退选
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('version-item-2')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    expect(find.text('在左侧选择一个历史版本'), findsNothing);
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNotNull,
    );

    // 对比态 Ctrl+单击其一仍可退出对比回单看(不为空)
    await t.tap(find.byKey(const Key('version-item-1')));
    await t.pumpAndSettle();
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('version-item-2')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('sign-chip-2')), findsOneWidget); // 对比中
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('version-item-2')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    // 退掉 v2 后剩 v1 单看,仍非空且按钮可用
    expect(find.textContaining('"target_duration_sec": 600'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 900'), findsNothing);
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNotNull,
    );
  });

  testWidgets('版本管理页:显式按钮确认回滚 → 回填唯一数据源并防抖自动保存为新版本', (t) async {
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
    expect(c.putCalls, 0); // 防抖 1s 未到点,不发保存
    await t.pump(const Duration(milliseconds: 1200));
    await t.pumpAndSettle();
    expect(c.putCalls, 1);
    expect(c.lastPut, c.hist[1]);
    // 落盘完成后列表刷新:回滚本身产生新版本 v3,徽章与使用中标记同步
    expect(find.text('v3'), findsOneWidget);
    expect(find.text('当前版本 3'), findsOneWidget);
    expect(find.byKey(const Key('current-version-chip-3')), findsOneWidget);
    expect(find.byKey(const Key('current-version-chip-2')), findsNothing);
    expect(find.text('使用中'), findsOneWidget);
    await t.pump(const Duration(seconds: 3)); // TopToast 关闭定时器到期
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:行内拷贝按钮——拷贝该版本配置域 JSON,不含任务/引擎键且不改选中态', (t) async {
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
    expect(clip, contains('"target_duration_sec": 600')); // v1 的配置域
    expect(clip, contains('"worker_count": 1'));
    expect(clip, isNot(contains('project'))); // 任务/引擎键不进拷贝
    expect(clip, isNot(contains('src_dir')));
    expect(find.text('已拷贝 v1 配置 JSON(仅配置项)'), findsOneWidget);
    // 拷贝不改动当前选中态(默认单选 v2,视图仍显示 900)
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
    expect(find.textContaining('"target_duration_sec": 600'), findsNothing);
    await t.pump(const Duration(seconds: 3)); // TopToast 关闭定时器到期
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:顶部拷贝配置按钮作用于选中版本(而非当前版本)', (t) async {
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

    // 默认单选 v2:顶部拷贝 = v2 配置域(900)
    await t.tap(find.byKey(const Key('copy-btn')));
    await t.pumpAndSettle();
    expect(clip, contains('"target_duration_sec": 900'));
    expect(clip, isNot(contains('project')));
    expect(find.text('已拷贝 v2 配置 JSON(仅配置项)'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();

    // 改选 v1:顶部拷贝 = v1 配置域(600),不再是当前版本 v2
    clip = null;
    await t.tap(find.byKey(const Key('version-item-1')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('copy-btn')));
    await t.pumpAndSettle();
    expect(clip, contains('"target_duration_sec": 600'));
    expect(find.text('已拷贝 v1 配置 JSON(仅配置项)'), findsOneWidget);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:多字幕块历史版本查看/复制不迁移不写回', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    final subtitle = jsonDecode(jsonEncode(subtitleDefaults))
        as Map<String, dynamic>;
    subtitle['text'] = {'conversion': 'none', 'rewrite': false};
    subtitle['style'] = {
      ...subtitle['style'] as Map<String, dynamic>,
      'override_font': false,
      'font_size': 0,
    };
    subtitle['output'] = {
      ...subtitle['output'] as Map<String, dynamic>,
      'crf': 0,
    };
    c.cfg = {...c.cfg, 'subtitle': subtitle};
    c.hist[3] = jsonDecode(jsonEncode(c.cfg)) as Map<String, dynamic>;
    (c.hist[2] as Map<String, dynamic>)['subtitle'] = <String, dynamic>{
      'processing': <String, dynamic>{'mode': 'remaster'},
      'text': <String, dynamic>{'conversion': 'none', 'rewrite': false},
    };
    String historySnapshot() =>
        jsonEncode(c.hist.map((key, value) => MapEntry('$key', value)));
    final before = historySnapshot();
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
    t.view.physicalSize = const Size(1440, 4000);
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();
    expect(find.text('当前版本 3'), findsOneWidget);
    expect(find.textContaining('"subtitle"'), findsWidgets);
    expect(find.textContaining('"conversion": "none"'), findsOneWidget);
    expect(find.textContaining('"rewrite": false'), findsOneWidget);
    expect(find.textContaining('"font_size": 0'), findsOneWidget);
    expect(find.textContaining('"crf": 0'), findsOneWidget);
    expect(c.putCalls, 0);

    await t.tap(find.byKey(const Key('version-item-2')));
    await t.pumpAndSettle();
    expect(find.textContaining('"subtitle"'), findsWidgets);
    expect(find.textContaining('"mode": "remaster"'), findsOneWidget);
    expect(find.textContaining('"processing"'), findsOneWidget);
    await t.tap(find.byKey(const Key('copy-btn')));
    await t.pumpAndSettle();
    expect(clip, contains('"mode": "remaster"'));
    expect(clip, contains('"processing"'));
    expect(clip, contains('"target_duration_sec": 900'));
    expect(historySnapshot(), before);
    expect(c.putCalls, 0);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:右键版本行——菜单拷贝配置 / 回滚配置(不经显式按钮)', (t) async {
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
    // 方案A:图标菜单项 + 圆角 hover 主题蓝底高亮
    expect(
      find.descendant(
        of: find.byKey(const Key('menu-copy')),
        matching: find.byIcon(Icons.copy_all),
      ),
      findsOneWidget,
    );
    final mouse = await t.createGesture(kind: PointerDeviceKind.mouse);
    await mouse.addPointer(location: Offset.zero);
    addTearDown(mouse.removePointer);
    await mouse.moveTo(t.getCenter(find.byKey(const Key('menu-copy'))));
    await t.pumpAndSettle();
    final hoverBox = t.widget<Container>(
      find.descendant(
        of: find.byKey(const Key('menu-copy')),
        matching: find.byType(Container),
      ),
    );
    expect(
      (hoverBox.decoration! as BoxDecoration).color,
      isNot(Colors.transparent),
    );
    await mouse.moveTo(Offset.zero);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('menu-copy')));
    await t.pumpAndSettle();
    expect(clip, contains('"target_duration_sec": 600'));
    expect(clip, isNot(contains('project')));
    expect(find.text('已拷贝 v1 配置 JSON(仅配置项)'), findsOneWidget);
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
    expect(c.lastPut, c.hist[1]);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:粘贴新建版本——弹框校验与顶层合并立即落盘', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    await t.tap(find.byKey(const Key('paste-create-btn')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('paste-json-field')), findsOneWidget);

    // 语法错误:弹框内红字、不关闭、不落盘
    await t.enterText(find.byKey(const Key('paste-json-field')), '{"master"');
    await t.tap(find.byKey(const Key('paste-create-confirm')));
    await t.pumpAndSettle();
    expect(find.text('JSON 语法错误'), findsOneWidget);
    expect(c.putCalls, 0);
    // 顶层不是 object
    await t.enterText(find.byKey(const Key('paste-json-field')), '["x"]');
    await t.tap(find.byKey(const Key('paste-create-confirm')));
    await t.pumpAndSettle();
    expect(find.text('JSON 顶层不是 object'), findsOneWidget);
    expect(c.putCalls, 0);
    // 合法配置 JSON:配置顶层键以粘贴为准,任务/引擎键(project/src_dir)保留,立即落盘不等防抖
    await t.enterText(
      find.byKey(const Key('paste-json-field')),
      '{"master":{"assembly":{"target_duration_sec":700}},'
      '"dedup":{},"overlay":{},"encoding":{},"spec":{},'
      '"concurrency":{"task_scheduling":{"worker_count":2,"versions_per_task":3},'
      '"ffmpeg_threads":{"decoder_threads":4,"filter_threads":5,'
      '"complex_filter_threads":6,"encoder_threads":7}}}',
    );
    await t.tap(find.byKey(const Key('paste-create-confirm')));
    await t.pumpAndSettle();
    expect(c.putCalls, 1);
    expect(getPath(c.lastPut!, 'master.assembly.target_duration_sec'), 700);
    expect(getPath(c.lastPut!, 'concurrency.task_scheduling.worker_count'), 2);
    expect(getPath(c.lastPut!, 'concurrency.ffmpeg_threads.encoder_threads'), 7);
    expect(c.lastPut?['project'], '传奇');
    expect(c.lastPut?['src_dir'], r'W:\素材');
    // 落盘即新版本 v3:列表刷新、徽章与 Toast 同步
    expect(find.text('已新建版本 v3'), findsOneWidget);
    expect(find.text('当前版本 3'), findsOneWidget);
    expect(find.byKey(const Key('current-version-chip-3')), findsOneWidget);
    await t.pump(const Duration(seconds: 3)); // TopToast 关闭定时器到期
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页空态:暂无历史版本 + 引导提示 + 无徽章且回滚禁用', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()..hist.clear();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();
    expect(find.text('暂无历史版本'), findsOneWidget);
    expect(find.text('保存过一版配置后,这里可查看与对比历史版本'), findsOneWidget);
    expect(find.textContaining('当前版本'), findsNothing);
    expect(
      t.widget<OutlinedButton>(find.byKey(const Key('rollback-btn'))).onPressed,
      isNull,
    );
  });

  testWidgets('版本管理页:历史列表加载失败 → 错误盒与重试恢复', (t) async {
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
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
  });

  testWidgets('版本管理页:历史详情加载失败 → 错误盒与重试恢复', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()..failPayload = true;
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();
    expect(find.textContaining('历史版本 v2 加载失败'), findsOneWidget);

    c.failPayload = false;
    await t.tap(find.text('重试'));
    await t.pumpAndSettle();
    expect(find.textContaining('加载失败'), findsNothing);
    expect(find.textContaining('"target_duration_sec": 900'), findsOneWidget);
  });

  testWidgets('外壳回归:版本管理保留为配置组末项,文本配置入口已移除', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    final st = _state(c);
    await t.pumpWidget(_app(st, theme));
    await t.pump();

    expect(find.text('版本管理'), findsOneWidget);
    expect(find.text('暂无历史版本'), findsNothing);
    expect(find.text('文本配置'), findsNothing);
    expect(navConfig.last.id, 'versions');
  });

  // ---- 锁定线(与管理版同构;落点在本机参数库,零远端) ----

  testWidgets('版本管理页:右键菜单四项——未锁定可锁不可解,禁用项置灰', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    await t.tap(
      find.byKey(const Key('version-item-1')),
      buttons: kSecondaryMouseButton,
    );
    await t.pumpAndSettle();
    for (final k in ['menu-copy', 'menu-rollback', 'menu-lock', 'menu-unlock']) {
      expect(find.byKey(Key(k)), findsOneWidget);
    }
    expect(
      find.descendant(
        of: find.byKey(const Key('menu-lock')),
        matching: find.text('锁定版本'),
      ),
      findsOneWidget,
    );
    expect(
      t.widget<VersionMenuItem>(find.byKey(const Key('menu-lock'))).enabled,
      isTrue,
    );
    expect(
      t.widget<VersionMenuItem>(find.byKey(const Key('menu-unlock'))).enabled,
      isFalse,
    );
    // 禁用置灰:图标与文案同用 t.dim
    final dim = theme.extension<AppTokens>()!.dim;
    expect(
      t
          .widget<Icon>(
            find.descendant(
              of: find.byKey(const Key('menu-unlock')),
              matching: find.byType(Icon),
            ),
          )
          .color,
      dim,
    );
  });

  testWidgets('版本管理页:已锁定版本右键——锁定置灰、解锁可用', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()
      ..locks.add(const ParamLockEntry(1, '2.12.16', 1, 1759737600, 'tester'));
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    await t.tap(
      find.byKey(const Key('version-item-1')),
      buttons: kSecondaryMouseButton,
    );
    await t.pumpAndSettle();
    expect(
      t.widget<VersionMenuItem>(find.byKey(const Key('menu-lock'))).enabled,
      isFalse,
    );
    expect(
      t.widget<VersionMenuItem>(find.byKey(const Key('menu-unlock'))).enabled,
      isTrue,
    );
  });

  testWidgets('版本管理页:四个图标工具——单选未锁定可锁不可解,对比态四工具全禁用', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    bool on(String k) =>
        t.widget<OutlinedButton>(find.byKey(Key(k))).onPressed != null;
    // 默认单选最新 v2,未锁定
    expect(on('copy-btn'), isTrue);
    expect(on('rollback-btn'), isTrue);
    expect(on('lock-version-button'), isTrue);
    expect(on('unlock-version-button'), isFalse);

    // Ctrl+单击 v1 → 两版对比:四工具一律禁用(与管理版同规格)
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('version-item-1')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    for (final k in [
      'copy-btn',
      'rollback-btn',
      'lock-version-button',
      'unlock-version-button',
    ]) {
      expect(on(k), isFalse);
    }

    // 退回单选:锁定/解锁互斥恢复
    await t.tap(find.byKey(const Key('version-item-2')));
    await t.pumpAndSettle();
    expect(on('lock-version-button'), isTrue);
    expect(on('unlock-version-button'), isFalse);
  });

  testWidgets('版本管理页:锁定版本——阈值校验文案、成功落库、徽章渲染与工具翻转', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient();
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    await t.tap(find.byKey(const Key('lock-version-button')));
    await t.pumpAndSettle();
    expect(find.text('锁定 v2'), findsOneWidget);
    expect(
      find.textContaining('客户端版本不高于所填阈值的请求将固定读取 v2'),
      findsOneWidget,
    );

    // 非法阈值:弹框内红字、不关闭、不落库
    await t.enterText(find.byKey(const Key('lock-max-version-field')), '2.12.x');
    await t.tap(find.byKey(const Key('lock-confirm-button')));
    await t.pumpAndSettle();
    expect(find.text('阈值须为点分非负整数,如 2.12.16'), findsOneWidget);
    expect(c.locks, isEmpty);

    await t.enterText(
      find.byKey(const Key('lock-max-version-field')),
      '2.12.16',
    );
    await t.tap(find.byKey(const Key('lock-confirm-button')));
    await t.pumpAndSettle();
    expect(find.text('已锁定 v2:客户端 ≤ 2.12.16 固定读此快照'), findsOneWidget);
    expect(c.locks.single.version, 2);
    expect(c.locks.single.maxClientVersion, '2.12.16');
    // 行内徽章 + 阈值文案
    expect(find.byKey(const Key('lock-chip-2')), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const Key('lock-chip-2')),
        matching: find.text('≤ 2.12.16'),
      ),
      findsOneWidget,
    );
    // 工具翻转:已锁版本不可再锁,可解锁
    expect(
      t
          .widget<OutlinedButton>(find.byKey(const Key('lock-version-button')))
          .onPressed,
      isNull,
    );
    expect(
      t
          .widget<OutlinedButton>(find.byKey(const Key('unlock-version-button')))
          .onPressed,
      isNotNull,
    );
    await t.pump(const Duration(seconds: 3)); // TopToast 关闭定时器到期
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:解锁版本——二次确认取消不动、确认后删线且徽章消失', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()
      ..locks.add(const ParamLockEntry(1, '2.12.16', 2, 1759737600, 'tester'));
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('lock-chip-2')), findsOneWidget);

    await t.tap(find.byKey(const Key('unlock-version-button')));
    await t.pumpAndSettle();
    expect(find.text('解锁 v2'), findsOneWidget);
    expect(find.textContaining('确认这批客户端已淘汰再解锁'), findsOneWidget);
    // 取消:锁定线与徽章都还在
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(c.locks, hasLength(1));
    expect(find.byKey(const Key('lock-chip-2')), findsOneWidget);

    await t.tap(find.byKey(const Key('unlock-version-button')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('unlock-confirm-button')));
    await t.pumpAndSettle();
    expect(find.text('已解锁 v2'), findsOneWidget);
    expect(c.locks, isEmpty);
    expect(find.byKey(const Key('lock-chip-2')), findsNothing);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:锁定线加载失败只降级提示,历史列表照常', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()..failLocks = true;
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();
    expect(find.textContaining('锁定线加载失败'), findsOneWidget);
    expect(find.text('v2'), findsOneWidget);
    expect(find.text('当前版本 2'), findsOneWidget);
  });

  testWidgets('版本管理页:锁定规则失败回显引擎消息(阈值重复)', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()..lockErr = '阈值不得重复';
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();

    await t.tap(find.byKey(const Key('lock-version-button')));
    await t.pumpAndSettle();
    await t.enterText(
      find.byKey(const Key('lock-max-version-field')),
      '2.12.16',
    );
    await t.tap(find.byKey(const Key('lock-confirm-button')));
    await t.pumpAndSettle();
    expect(find.text('锁定失败[409]: 阈值不得重复'), findsOneWidget);
    expect(c.locks, isEmpty);
    expect(find.byKey(const Key('lock-chip-2')), findsNothing);
    await t.pump(const Duration(seconds: 3));
    await t.pumpAndSettle();
  });

  testWidgets('版本管理页:窄屏版本片带锁定图标(未锁版本不带)', (t) async {
    final theme = await _uiTheme(t);
    t.view.physicalSize = const Size(600, 900); // < 720 走窄屏版本片
    final c = _FakeClient()
      ..locks.add(const ParamLockEntry(1, '2.12.16', 2, 1759737600, 'tester'));
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byKey(const Key('version-item-2')),
        matching: find.byIcon(Icons.lock_outline),
      ),
      findsOneWidget,
    );
    expect(
      find.descendant(
        of: find.byKey(const Key('version-item-1')),
        matching: find.byIcon(Icons.lock_outline),
      ),
      findsNothing,
    );
  });

  testWidgets('版本管理页:336 宽侧栏最坏组合(对比标记+使用中+最长锁定阈值)不溢出', (t) async {
    final theme = await _uiTheme(t);
    final c = _FakeClient()
      ..locks.add(
        const ParamLockEntry(1, '2.12.16.9', 2, 1759737600, 'tester'),
      );
    await t.pumpWidget(_page(_state(c), theme));
    await t.pumpAndSettle();
    // v2 行同时挂:对比 + 标记、使用中徽章、锁定徽章(阈值取最长 4 组点分)
    await t.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await t.tap(find.byKey(const Key('version-item-1')));
    await t.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('sign-chip-2')), findsOneWidget);
    expect(find.byKey(const Key('current-version-chip-2')), findsOneWidget);
    expect(find.byKey(const Key('lock-chip-2')), findsOneWidget);
    expect(t.takeException(), isNull); // RenderFlex overflow 会在此暴露
  });
}
