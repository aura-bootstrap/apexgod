import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:fengshen_dev_client/theme.dart';
import 'package:fengshen_dev_client/modes/traditional/widgets/task_wizard_dialog.dart';

import 'highlight_center_snapshot_test.dart' show policyJson;

class _FakeClient extends EngineClient {
  int policyCalls = 0;
  int fontCalls = 0;
  bool policyFailure = false;
  bool fontFailure = false;
  List<String> fontFiles = const [defaultSubtitleFontFile, 'TaskFont.otf'];

  @override
  Future<List<String>> fonts() async {
    fontCalls++;
    if (fontFailure) throw const ApiException(503, '字体清单不可用');
    return fontFiles;
  }

  @override
  Future<HighlightExportPolicyResponse> highlightExportPolicy() async {
    policyCalls++;
    if (policyFailure) throw const ApiException(503, '策略不可用');
    return HighlightExportPolicyResponse.fromJson(policyJson());
  }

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

  @override
  Future<List<Map<String, dynamic>>> scanFiles(String dir) async => [
        {'name': '第1集.mp4', 'path': r'W:\素材\第1集.mp4', 'size': 1024 * 1024},
        {'name': '第2集.mp4', 'path': r'W:\素材\第2集.mp4', 'size': 2048 * 1024},
      ];
}

void main() {
  test('basenameOf 各形态', () {
    expect(basenameOf(r'W:\a\b'), 'b');
    expect(basenameOf(r'W:/a/b/'), 'b');
    expect(basenameOf('W:\\传奇捕蟹王'), '传奇捕蟹王');
    expect(basenameOf(r'W:\'), 'W:');
    expect(basenameOf('/'), isNull);
    expect(basenameOf(''), isNull);
  });

  test('dirnameOf / baseNameNoExt:母版路径推导素材根与项目名', () {
    expect(dirnameOf(r'W:\母版\我的母带.mp4'), r'W:\母版');
    expect(dirnameOf('W:/母版/我的母带.mp4'), r'W:\母版');
    // 盘符根补回分隔符,免得被当成驱动器相对路径
    expect(dirnameOf(r'W:\我的母带.mp4'), r'W:\');
    expect(dirnameOf('我的母带.mp4'), isNull);
    expect(dirnameOf(''), isNull);
    expect(baseNameNoExt(r'W:\母版\我的母带.mp4'), '我的母带');
    expect(baseNameNoExt(r'W:\母版\无扩展名'), '无扩展名');
    expect(baseNameNoExt(''), isNull);
  });

  test('sanitizeFilePart 与引擎净化一致', () {
    expect(sanitizeFilePart('捕蟹王'), '捕蟹王');
    expect(sanitizeFilePart('a/b\\c:d*e?f"g<h>i|j'), 'abcdefghij');
    expect(sanitizeFilePart('  spaced  '), 'spaced');
    expect(sanitizeFilePart('..'), '');
    // 全角冒号(U+FF1A)是合法文件名字符,保留(转义书写防传输归一化)
    expect(sanitizeFilePart('第1季\u{FF1A}终章'), '第1季\u{FF1A}终章');
  });

  AppState makeState([_FakeClient? client]) {
    final s = AppState(client ?? _FakeClient());
    s.config = {'versions_per_process': 30};
    // 默认 ffmpeg 就绪:第五步完成按钮可点(未就绪门禁用例单独构造)
    s.ffmpegReady = true;
    s.ffmpegPhase = 'ready';
    s.ffmpegSource = '内置';
    s.ffmpegInfo = 'ffmpeg 就绪(内置)';
    return s;
  }

  Future<TaskWizardResult?> Function() openWizard(
      WidgetTester t, AppState state, List<TaskWizardResult?> box,
      {Future<void> Function(TaskWizardResult)? onSubmit}) {
    return () async {
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: Builder(
            builder: (c) => FilledButton(
              onPressed: () async =>
                  box.add(await showTaskWizard(c, state, onSubmit: onSubmit)),
              child: const Text('go'),
            ),
          ),
        ),
      ));
      await t.tap(find.text('go'));
      await t.pumpAndSettle();
      return null;
    };
  }

  testWidgets('向导:第一步门禁(空目录禁下一步)→ 第二步选剧集方法', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();

    expect(find.textContaining('第 1 步 / 共 5 步'), findsOneWidget);
    // 空目录:下一步禁用
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);
    // 填目录后可下一步
    await t.enterText(find.byType(TextField).first, r'W:\素材');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 2 步 / 共 5 步 · 选择剧集'), findsOneWidget);
    expect(find.text('自动识别'), findsOneWidget);
    expect(find.text('手动选取'), findsOneWidget);
    // 未选剧集:下一步禁用
    next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);
  });

  testWidgets('向导:自动识别嵌套选剧 → 第三步默认值 → 第五步仅创建', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();

    await t.enterText(find.byType(TextField).first, r'W:\素材');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();

    // 自动识别 → 嵌套扫描对话框(唯一候选预选)
    await t.tap(find.text('自动识别'));
    await t.pumpAndSettle();
    expect(find.text('选择连续剧'), findsOneWidget);
    await t.tap(find.text('使用这部剧'));
    await t.pumpAndSettle();
    expect(find.textContaining('已识别「捕蟹王」共 52 集'), findsOneWidget);

    // 第三步:默认值预填(basename / <dir>\切片;命名不再手填,引擎按项目名派生)
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 3 步 / 共 5 步 · 填写信息'), findsOneWidget);
    expect(find.widgetWithText(TextField, '素材'), findsOneWidget);
    expect(find.widgetWithText(TextField, r'W:\素材\切片'), findsOneWidget);

    // 字幕步保留显式默认 off/none/false，再进入第五步摘要。
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 5 步 · 字幕设置'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 5 步 / 共 5 步 · 确认运行'), findsOneWidget);
    expect(find.textContaining('自动识别 · 捕蟹王 共 52 集'), findsOneWidget);
    expect(find.text('素材-批次号-001.mp4'), findsOneWidget);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    final r = box.single!;
    expect(r.runNow, isFalse);
    expect(r.name, '素材');
    expect(r.srcDir, r'W:\素材');
    expect(r.episodeRegex, r'^第(\d+)集\.mp4$');
    expect(r.episodeFiles, isEmpty);
    expect(r.outDir, r'W:\素材\切片');
    expect(r.subtitleMode, 'off');
    expect(r.subtitleConversion, 'none');
    expect(r.subtitleRewrite, isFalse);
    expect(r.subtitleOverrideFont, isFalse);
    expect(r.subtitleFontFile, defaultSubtitleFontFile);
  });

  testWidgets('向导:手动选取嵌套对话框 → 立即运行返回 runNow=true', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();

    await t.enterText(find.byType(TextField).first, r'W:\素材');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();

    await t.tap(find.text('手动选取'));
    await t.pumpAndSettle();
    expect(find.text('手动指定剧集'), findsOneWidget);
    await t.tap(find.text('确定')); // 默认全选
    await t.pumpAndSettle();
    expect(find.textContaining('已手动选取 2 个剧集文件'), findsOneWidget);

    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    // 项目名清空 → 错误提示 + 下一步禁用
    // (按位置取第一个字段:项目名/切片目录/总切片数;按内容取的 finder 改完文本就失效)
    final nameField = find.byType(TextField).at(0);
    expect(t.widget<TextField>(nameField).controller!.text, '素材');
    await t.enterText(nameField, '');
    await t.pumpAndSettle();
    expect(find.text('项目名不能为空'), findsOneWidget);
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);
    await t.enterText(nameField, '捕蟹王二季');
    await t.pumpAndSettle();

    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    // 摘要:切片命名预览跟随项目名(含引擎同款净化,仅预览用)
    expect(find.text('捕蟹王二季-批次号-001.mp4'), findsOneWidget);
    await t.tap(find.text('立即开始运行'));
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    final r = box.single!;
    expect(r.runNow, isTrue);
    expect(r.name, '捕蟹王二季');
    expect(r.episodeFiles, [r'W:\素材\第1集.mp4', r'W:\素材\第2集.mp4']);
    expect(r.episodeRegex, isEmpty);
  });

  testWidgets('向导:手动选取长路径目录头部不溢出(全不选在框内)', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();

    await t.enterText(find.byType(TextField).first,
        r'F:\视频号\downloads\重返高三奔向你\刚上大学，就和校花老婆同居了');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('手动选取'));
    await t.pumpAndSettle();
    expect(find.text('手动指定剧集'), findsOneWidget);
    expect(t.takeException(), isNull);
    final dialog = t.getRect(find.byType(AlertDialog).last);
    final btn = t.getRect(find.widgetWithText(TextButton, '全不选'));
    expect(btn.right, lessThanOrEqualTo(dialog.right));
  });

  testWidgets('向导:第三步总切片数(预填30/可改/门禁)', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();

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

    // 预填全局配置 versions_per_process(出厂 30);字段按位置:0名/1目录/2总数
    final targetField = find.byType(TextField).at(2);
    expect(t.widget<TextField>(targetField).controller!.text, '30');

    // 非法值:错误提示 + 下一步禁用
    await t.enterText(targetField, '0');
    await t.pumpAndSettle();
    expect(find.text('总切片数至少为 1'), findsOneWidget);
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);

    // 改为 5 → 第五步摘要显示所填值,结果带 target=5
    await t.enterText(find.byType(TextField).at(2), '5');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('5 版本'), findsOneWidget);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.target, 5);
  });

  testWidgets('向导:高光模式空目录禁下一步,填目录即放行', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();

    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);

    await t.enterText(find.byType(TextField).first, r'W:\素材');
    await t.pumpAndSettle();
    next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNotNull);
  });

  testWidgets('向导:高光模式禁用自定义母版,目标上限摘要独立', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final dir = Directory.systemTemp.createTempSync('highlight-wizard-');
    addTearDown(() => dir.deleteSync(recursive: true));
    await openWizard(t, makeState(), box)();

    // 即使先填过自定义母版，切换高光也会清空并回到四步剧集流程。
    await t.tap(find.text('自定义母版'));
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextField).first, r'W:\母版\不应提交.mp4');
    await t.pumpAndSettle();
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 1 步 / 共 5 步'), findsOneWidget);
    expect(find.text('自定义母版'), findsNothing);
    expect(find.widgetWithText(TextField, '母版文件'), findsNothing);

    await t.enterText(find.byType(TextField).first, dir.path);
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('自动识别'));
    await t.pumpAndSettle();
    await t.tap(find.text('使用这部剧'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('期望成片总数'), findsOneWidget);
    expect(find.text('总切片数'), findsNothing);
    await t.enterText(find.byType(TextField).at(2), '0');
    await t.pumpAndSettle();
    expect(find.text('期望成片总数至少为 1'), findsOneWidget);
    await t.enterText(find.byType(TextField).at(2), '2');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('任务模式'), findsOneWidget);
    expect(find.text('高光切片'), findsOneWidget);
    expect(find.text('目标上限'), findsOneWidget);
    expect(find.text('最多 2 个高光成片'), findsOneWidget);
    // 确认步不渲染两阶段/成片规则说明块(与用户版一致)
    expect(find.textContaining('两阶段生成'), findsNothing);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    final result = box.single!;
    expect(result.taskMode, 'highlight');
    expect(result.masterFile, isEmpty);
    expect(result.target, 2);
    expect(result.episodeRegex, isNotEmpty);
  });

  /// 高光四步走到「填写信息」步(目录真实存在,剧集自动识别)。
  Future<void> toHighlightInfo(WidgetTester t, String dir) async {
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextField).first, dir);
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('自动识别'));
    await t.pumpAndSettle();
    await t.tap(find.text('使用这部剧'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
  }

  testWidgets('向导:高光导出策略缺失禁提交,恢复后解禁且只在高光加载', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final dir = Directory.systemTemp.createTempSync('highlight-policy-');
    addTearDown(() => dir.deleteSync(recursive: true));
    final client = _FakeClient()..policyFailure = true;
    await openWizard(t, makeState(client), box)();
    expect(client.policyCalls, 0); // 普通模式不读策略

    await toHighlightInfo(t, dir.path);
    expect(client.policyCalls, 1);
    expect(find.text('期望成片总数'), findsOneWidget);
    final next = t.widget<FilledButton>(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull, reason: '策略缺失不得进入确认步');

    // 切回普通再切回高光:策略恢复后门禁解禁。
    await t.tap(find.text('上一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('上一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('前段切片'));
    await t.pumpAndSettle();
    client.policyFailure = false;
    await toHighlightInfo(t, dir.path);
    expect(client.policyCalls, 2);
    final retry = t.widget<FilledButton>(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(retry.onPressed, isNotNull);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    final create = t.widget<OutlinedButton>(find.ancestor(
        of: find.text('暂不运行,仅创建'), matching: find.byType(OutlinedButton)));
    expect(create.onPressed, isNotNull);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.taskMode, 'highlight');
  });

  testWidgets('向导:高光默认目标 1 且模式间各自记忆,提交携带中心契约', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final dir = Directory.systemTemp.createTempSync('highlight-target-');
    addTearDown(() => dir.deleteSync(recursive: true));
    await openWizard(t, makeState(), box)();
    await toHighlightInfo(t, dir.path);
    expect(t.widget<TextField>(find.byType(TextField).at(2)).controller!.text, '1',
        reason: '高光默认最多成片数 1,不沿用普通预填 30');
    await t.enterText(find.byType(TextField).at(2), '5');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    final result = box.single!;
    expect(result.target, 5);
    expect(result.modelExecution, 'center');
    expect(result.exportPolicyRef, isNotNull);
    expect(result.exportPolicyRef!.version, 1);
    expect(result.exportDurationSec, isNull);
  });

  testWidgets('向导:普通模式同样请求中心执行,但不带高光导出契约与策略引用', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final client = _FakeClient();
    await openWizard(t, makeState(client), box)();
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
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    final result = box.single!;
    expect(result.taskMode, 'standard');
    expect(result.modelExecution, 'center');
    expect(result.exportPolicyRef, isNull);
    expect(client.policyCalls, 0);
  });

  testWidgets('向导:策略变化回信息步并保留输入,不自动关框', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final dir = Directory.systemTemp.createTempSync('highlight-conflict-');
    addTearDown(() => dir.deleteSync(recursive: true));
    var attempts = 0;
    final current = HighlightExportPolicyResponse.fromJson(
        policyJson(min: 5, max: 20, def: 15, version: 2));
    await openWizard(t, makeState(), box, onSubmit: (r) async {
      attempts++;
      if (attempts == 1) {
        throw HighlightExportPolicyChangedException('策略已更新', current);
      }
    })();
    await toHighlightInfo(t, dir.path);
    await t.enterText(find.byType(TextField).at(2), '3');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box, isEmpty);
    expect(find.textContaining('第 3 步 / 共 5 步'), findsOneWidget);
    expect(find.text('策略已更新，请核对新范围和原输入后再次按创建按钮'), findsOneWidget);
    expect(t.widget<TextField>(find.byType(TextField).at(2)).controller!.text, '3');
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(attempts, 2);
    expect(box.single!.exportPolicyRef!.version, 2);
  });

  testWidgets('向导:中心错误码映射本机文案,输入保留且不泄露原始错误', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final dir = Directory.systemTemp.createTempSync('highlight-center-error-');
    addTearDown(() => dir.deleteSync(recursive: true));
    await openWizard(t, makeState(), box, onSubmit: (r) async {
      throw const ApiException(422, 'sk-secret-原始细节', 'center_binding_missing');
    })();
    await toHighlightInfo(t, dir.path);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box, isEmpty);
    expect(find.textContaining('中心模型绑定缺失或已变化'), findsOneWidget);
    expect(find.textContaining('输入已保留'), findsOneWidget);
    expect(find.textContaining('sk-secret'), findsNothing);
    expect(find.textContaining('原始细节'), findsNothing);
  });

  testWidgets('向导:中心未交付(center_missing)映射专用文案,不落兜底', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final dir = Directory.systemTemp.createTempSync('highlight-center-missing-');
    addTearDown(() => dir.deleteSync(recursive: true));
    await openWizard(t, makeState(), box, onSubmit: (r) async {
      throw const ApiException(503, 'center_binary_missing 原始路径', 'center_missing');
    })();
    await toHighlightInfo(t, dir.path);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box, isEmpty);
    expect(find.textContaining('模型中心二进制未交付'), findsOneWidget);
    expect(find.textContaining('输入已保留'), findsOneWidget);
    expect(find.textContaining('高光操作失败'), findsNothing);
    expect(find.textContaining('原始路径'), findsNothing);
  });

  testWidgets('向导:自定义母版三步(跳过选集)→ 母版所在目录为素材根', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();

    // 缺省「引擎拼接」:四步,第一步是素材目录
    expect(find.textContaining('第 1 步 / 共 5 步'), findsOneWidget);
    expect(find.widgetWithText(TextField, '素材目录'), findsOneWidget);

    // 切自定义母版:变三步,素材目录换成母版文件
    await t.tap(find.text('自定义母版'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 1 步 / 共 4 步 · 选取母版'), findsOneWidget);
    expect(find.widgetWithText(TextField, '素材目录'), findsNothing);
    expect(find.widgetWithText(TextField, '母版文件'), findsOneWidget);
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull); // 空母版禁下一步

    await t.enterText(find.byType(TextField).first, r'W:\母版\我的母带.mp4');
    await t.pumpAndSettle();

    // 第二步直接是填写信息(无选集步),按母版预填项目名与切片目录
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 2 步 / 共 4 步 · 填写信息'), findsOneWidget);
    expect(find.byType(TextField), findsNWidgets(3)); // 项目名/切片目录/总切片数
    expect(t.widget<TextField>(find.byType(TextField).at(0)).controller!.text,
        '我的母带');
    expect(find.widgetWithText(TextField, r'W:\母版\切片'), findsOneWidget);

    // 第三步字幕、第四步确认:母版行替换素材目录行,剧集行说明跳过拼接与重叠
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 3 步 / 共 4 步 · 字幕设置'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 4 步 · 确认运行'), findsOneWidget);
    expect(find.text('母版'), findsOneWidget);
    expect(find.text(r'W:\母版\我的母带.mp4'), findsOneWidget);
    expect(find.text('素材目录'), findsNothing);
    expect(find.text('自定义母版(跳过拼接与重叠)'), findsOneWidget);
    expect(find.text('我的母带-批次号-001.mp4'), findsOneWidget);

    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    final r = box.single!;
    expect(r.masterFile, r'W:\母版\我的母带.mp4');
    expect(r.srcDir, r'W:\母版'); // 素材根兜底 = 母版所在目录
    expect(r.episodeRegex, isEmpty);
    expect(r.episodeFiles, isEmpty);
    expect(r.name, '我的母带');
    expect(r.outDir, r'W:\母版\切片');
    expect(r.runNow, isFalse);
  });

  testWidgets('向导:取消返回 null', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    expect(box.single, isNull);
  });

  testWidgets('向导:第五步 ffmpeg 未就绪阻塞创建,就绪后解禁', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final st = makeState();
    // ffmpeg 仍在后台静默安装:两个完成按钮都禁用,状态行可见
    st.ffmpegReady = false;
    st.ffmpegPhase = 'downloading';
    st.ffmpegPct = 0.42;
    st.ffmpegInfo = 'ffmpeg 安装中 42%';
    final box = <TaskWizardResult?>[];
    await openWizard(t, st, box)();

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
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();

    expect(find.textContaining('第 5 步 / 共 5 步'), findsOneWidget);
    expect(find.textContaining('ffmpeg 安装中 42%'), findsOneWidget);
    expect(find.textContaining('就绪前不能创建任务'), findsOneWidget);
    OutlinedButton create = t.widget(find.ancestor(
        of: find.text('暂不运行,仅创建'), matching: find.byType(OutlinedButton)));
    expect(create.onPressed, isNull);
    final FilledButton run = t.widget(find.ancestor(
        of: find.text('立即开始运行'), matching: find.byType(FilledButton)));
    expect(run.onPressed, isNull);

    // ffmpeg 就绪(模拟状态机迁移 → AppState 刷新):按钮解禁,状态行隐藏
    st.ffmpegReady = true;
    st.ffmpegPhase = 'ready';
    st.ffmpegSource = '内置';
    st.ffmpegInfo = 'ffmpeg 就绪(内置)';
    st.notifyListeners();
    await t.pumpAndSettle();
    expect(find.text('ffmpeg'), findsNothing);
    expect(find.textContaining('可以创建任务'), findsNothing);
    create = t.widget(find.ancestor(
        of: find.text('暂不运行,仅创建'), matching: find.byType(OutlinedButton)));
    expect(create.onPressed, isNotNull);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    expect(box.single!.runNow, isFalse);
  });

  Future<void> advanceToSubtitle(WidgetTester t) async {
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
  }

  Future<void> advanceToConfirm(WidgetTester t) async {
    await advanceToSubtitle(t);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
  }

  Future<void> selectSubtitleDropdown(
      WidgetTester t, String key, String option) async {
    await t.ensureVisible(find.byKey(Key(key)));
    await t.tap(find.byKey(Key(key)));
    await t.pumpAndSettle();
    await t.tap(find.text(option).last);
    await t.pumpAndSettle();
  }

  testWidgets('向导:重做字幕冻结五叶且 remove/off 联动不清空显式值', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final box = <TaskWizardResult?>[];
    final client = _FakeClient();
    await openWizard(t, makeState(client), box)();
    await advanceToSubtitle(t);
    expect(client.fontCalls, 1);
    expect(t.widget<SwitchListTile>(find.byKey(const Key('subtitle-rewrite'))).onChanged,
        isNull);

    await t.tap(find.byKey(const Key('subtitle-mode-remove')));
    await t.pumpAndSettle();
    expect(t.widget<SwitchListTile>(find.byKey(const Key('subtitle-rewrite'))).onChanged,
        isNull);
    await t.tap(find.byKey(const Key('subtitle-mode-remaster')));
    await t.pumpAndSettle();
    await selectSubtitleDropdown(t, 'subtitle-conversion', '繁体转简体');
    await t.tap(find.byKey(const Key('subtitle-rewrite')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('subtitle-override-font')));
    await t.pumpAndSettle();
    await selectSubtitleDropdown(t, 'subtitle-font-file', 'TaskFont.otf');
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('去除并重做字幕'), findsOneWidget);
    expect(find.text('繁体转简体'), findsOneWidget);
    expect(find.text('TaskFont.otf'), findsOneWidget);

    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    final result = box.single!;
    expect(result.subtitleMode, 'remaster');
    expect(result.subtitleConversion, 't2s');
    expect(result.subtitleRewrite, isTrue);
    expect(result.subtitleOverrideFont, isTrue);
    expect(result.subtitleFontFile, 'TaskFont.otf');
  });

  testWidgets('向导:字体加载失败可重试，缺失字体阻止创建而非静默回退', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final box = <TaskWizardResult?>[];
    final client = _FakeClient()
      ..fontFailure = true
      ..fontFiles = const ['TaskFont.otf'];
    await openWizard(t, makeState(client), box)();
    await advanceToSubtitle(t);
    await t.tap(find.byKey(const Key('subtitle-mode-remaster')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('subtitle-override-font')));
    await t.pumpAndSettle();
    expect(find.textContaining('预植字体清单加载失败'), findsOneWidget);
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);

    client.fontFailure = false;
    await t.tap(find.byKey(const Key('subtitle-fonts-retry')));
    await t.pumpAndSettle();
    expect(find.textContaining('当前字体 $defaultSubtitleFontFile 已缺失'), findsOneWidget);
    expect(find.textContaining('不能静默回退'), findsOneWidget);
    next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);
    await selectSubtitleDropdown(t, 'subtitle-font-file', 'TaskFont.otf');
    next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNotNull);
    expect(client.fontCalls, 2);
  });

  testWidgets('向导:字幕中心失败脱敏且保留五叶选择，重试仍提交原值', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    final box = <TaskWizardResult?>[];
    var fail = true;
    await openWizard(t, makeState(), box, onSubmit: (r) async {
      if (fail) {
        throw const ApiException(503, 'sk-secret /private/center', 'subtitle_rewrite_failed');
      }
    })();
    await advanceToSubtitle(t);
    await t.tap(find.byKey(const Key('subtitle-mode-remaster')));
    await t.pumpAndSettle();
    await selectSubtitleDropdown(t, 'subtitle-conversion', '繁体转简体');
    await t.tap(find.byKey(const Key('subtitle-rewrite')));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(find.textContaining('字幕微改失败'), findsOneWidget);
    expect(find.textContaining('输入已保留'), findsOneWidget);
    expect(find.textContaining('sk-secret'), findsNothing);
    expect(find.textContaining('/private/center'), findsNothing);
    fail = false;
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.subtitleMode, 'remaster');
    expect(box.single!.subtitleConversion, 't2s');
    expect(box.single!.subtitleRewrite, isTrue);
    expect(box.single!.subtitleOverrideFont, isFalse);
  });

  testWidgets('向导:onSubmit 失败保留输入与框体内联错误,重试成功才关框', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final submitted = <TaskWizardResult>[];
    var fail = true;
    await openWizard(t, makeState(), box, onSubmit: (r) async {
      submitted.add(r);
      if (fail) throw const ApiException(422, '引擎拒绝创建');
    })();
    await advanceToConfirm(t);

    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    // 失败:框不关、不返回结果,内联错误可见,输入保留在第五步
    expect(find.text('创建任务'), findsOneWidget);
    expect(find.text('引擎拒绝创建'), findsOneWidget);
    expect(find.textContaining('第 5 步 / 共 5 步'), findsOneWidget);
    expect(find.textContaining('自动识别 · 捕蟹王 共 52 集'), findsOneWidget);
    expect(box, isEmpty);
    // 失败后按钮复位可重试
    final create = t.widget<OutlinedButton>(find.ancestor(
        of: find.text('暂不运行,仅创建'), matching: find.byType(OutlinedButton)));
    expect(create.onPressed, isNotNull);

    fail = false;
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    expect(box.single!.name, '素材');
    expect(submitted, hasLength(2));
  });

  testWidgets('向导:提交中阻断取消/上一步/提交并显示进度', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final gate = Completer<void>();
    await openWizard(t, makeState(), box, onSubmit: (r) => gate.future)();
    await advanceToConfirm(t);

    await t.tap(find.text('立即开始运行'));
    await t.pump();
    expect(find.text('正在创建任务，请稍候'), findsOneWidget);
    expect(find.byType(LinearProgressIndicator), findsOneWidget);
    expect(
        t
            .widget<AbsorbPointer>(find.descendant(
                of: find.byType(AlertDialog),
                matching: find.byType(AbsorbPointer)))
            .absorbing,
        isTrue);
    final cancel = t.widget<TextButton>(find.ancestor(
        of: find.text('取消'), matching: find.byType(TextButton)));
    expect(cancel.onPressed, isNull);
    final back = t.widget<OutlinedButton>(find.ancestor(
        of: find.text('上一步'), matching: find.byType(OutlinedButton)));
    expect(back.onPressed, isNull);
    final create = t.widget<OutlinedButton>(find.ancestor(
        of: find.text('暂不运行,仅创建'), matching: find.byType(OutlinedButton)));
    expect(create.onPressed, isNull);
    final run = t.widget<FilledButton>(find.ancestor(
        of: find.text('立即开始运行'), matching: find.byType(FilledButton)));
    expect(run.onPressed, isNull);
    expect(box, isEmpty);

    gate.complete();
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    expect(box.single!.runNow, isTrue);
  });

  testWidgets('向导:提交进度条预留槽位,出现不改变对话框尺寸与内容位置', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final hang = Completer<void>();
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box, onSubmit: (r) => hang.future)();
    // 自定义母版三步直达确认步
    await t.tap(find.text('自定义母版'));
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextField).first, r'W:\母版\我的母带.mp4');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();

    final panel = find
        .descendant(of: find.byType(AlertDialog), matching: find.byType(Material))
        .first;
    final anchor = find.text('确认任务信息,选择创建方式:');
    final sizeBefore = t.getSize(panel);
    final anchorBefore = t.getTopLeft(anchor);
    expect(find.byType(LinearProgressIndicator), findsNothing);

    await t.tap(find.text('立即开始运行'));
    await t.pump();
    await t.pump(const Duration(milliseconds: 100));
    expect(find.byType(LinearProgressIndicator), findsOneWidget);
    expect(t.getSize(panel), sizeBefore);
    expect(t.getTopLeft(anchor), anchorBefore);
    hang.complete();
    await t.pumpAndSettle();
  });
}
