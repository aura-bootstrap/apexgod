import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'highlight_center_runtime_test.dart' show policyJson;
import 'package:fengshen_user_client/modes/traditional/widgets/task_wizard_dialog.dart';
import 'package:fengshen_user_client/modes/traditional/widgets/param_field.dart';

class _FakeClient extends EngineClient {
  int policyCalls = 0;
  int fontCalls = 0;
  List<String> fontResponse = const [
    'SourceHanSansCN-Regular.otf',
    'NotoSansCJK-Very-Long-Font-Name.ttc',
  ];
  Object? fontError;

  @override
  Future<List<String>> fonts() async {
    fontCalls++;
    final error = fontError;
    if (error != null) throw error;
    return fontResponse;
  }

  @override
  Future<HighlightExportPolicyResponse> highlightExportPolicy() async {
    policyCalls++;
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

  AppState makeState() {
    final s = AppState(_FakeClient());
    s.config = {'versions_per_process': 30};
    // 默认 ffmpeg 就绪:第四步完成按钮可点(未就绪门禁用例单独构造)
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

  Future<void> openSubtitleStep(WidgetTester t, AppState state,
      List<TaskWizardResult?> box) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await openWizard(t, state, box)();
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
    expect(find.textContaining('字幕处理'), findsWidgets);
  }

  FilledButton nextButton(WidgetTester t) => t.widget(find.ancestor(
      of: find.text('下一步'), matching: find.byType(FilledButton)));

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

  test('创建 API:普通缺省模式字段,高光显式上行', () {
    expect(taskCreateModeField('standard'), isEmpty);
    expect(taskCreateModeField('highlight'), {'task_mode': 'highlight'});
  });

  test('TaskWizardResult 旧调用点缺省前段切片', () {
    const result = TaskWizardResult(
        name: 'n', srcDir: 's', outDir: 'o', target: 1, runNow: false);
    expect(result.taskMode, 'standard');
  });

  testWidgets('向导:高光互斥/往返/重开及目标上限与两阶段摘要', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box)();

    await t.tap(find.text('自定义母版'));
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextField).first, r'W:\母版\旧母版.mp4');
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();
    expect(find.text('自定义母版'), findsNothing);
    expect(find.text('母版文件'), findsNothing);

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
    expect(find.text('期望成片总数'), findsOneWidget);
    expect(find.text('总切片数'), findsNothing);
    await t.enterText(find.widgetWithText(TextField, '1'), '12');
    for (var i = 0; i < 2; i++) {
      await t.tap(find.text('上一步'));
      await t.pumpAndSettle();
    }
    expect(find.widgetWithText(TextField, r'W:\素材'), findsOneWidget);
    await t.tap(find.text('前段切片'));
    await t.pumpAndSettle();
    expect(find.text('自定义母版'), findsOneWidget);
    await t.tap(find.text('高光切片'));
    await t.pumpAndSettle();
    expect(find.text('自定义母版'), findsNothing);
    expect(find.widgetWithText(TextField, r'W:\素材'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.widgetWithText(TextField, '12'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('字幕处理'), findsWidgets);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('任务模式'), findsOneWidget);
    expect(find.text('目标上限'), findsOneWidget);
    // 确认步已去掉两阶段/成片规则说明块(90688057),不再渲染
    expect(find.textContaining('两阶段：高光母版'), findsNothing);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();

    expect(box, hasLength(1));
    final result = box.single!;
    expect(result.taskMode, 'highlight');
    expect(result.masterFile, isEmpty);
    expect(result.srcDir, r'W:\素材');
    expect(result.target, 12);
    expect(result.episodeRegex, r'^第(\d+)集\.mp4$');

    await openWizard(t, makeState(), box)();
    expect(find.text('自定义母版'), findsOneWidget);
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(box, hasLength(2));
    expect(box.last, isNull);
  });

  testWidgets('向导:中心未交付(center_missing)映射专用文案,不落兜底', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box, onSubmit: (r) async {
      throw const ApiException(503, 'center_binary_missing 原始路径', 'center_missing');
    })();
    await t.tap(find.text('高光切片'));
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

  testWidgets('向导:自动识别嵌套选剧 → 第三步默认值 → 第四步仅创建', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <TaskWizardResult?>[];
    final state = makeState();
    addTearDown(() async { state.dispose(); await state.client.dispose(); });
    await openWizard(t, state, box)();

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

    expect(find.byType(TextField), findsNWidgets(3));
    expect(find.text('本次每条成片时长（秒）'), findsNothing);
    expect(find.textContaining('执行位置'), findsNothing);

    // 字幕步骤默认 off，再进入第五步摘要。
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 5 步 · 字幕处理'), findsOneWidget);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 5 步 / 共 5 步 · 确认运行'), findsOneWidget);
    expect(find.textContaining('自动识别 · 捕蟹王 共 52 集'), findsOneWidget);
    expect(find.text('素材-批次号-001.mp4'), findsOneWidget);
    expect(find.text('执行位置'), findsNothing);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    final r = box.single!;
    expect(r.taskMode, 'standard');
    expect(r.modelExecution, 'center');
    expect(r.exportDurationSec, isNull);
    expect(r.exportPolicyRef, isNull);
    expect(r.runNow, isFalse);
    expect(r.name, '素材');
    expect(r.srcDir, r'W:\素材');
    expect(r.episodeRegex, r'^第(\d+)集\.mp4$');
    expect(r.episodeFiles, isEmpty);
    expect(r.outDir, r'W:\素材\切片');
    expect(r.subtitle.toJson(), SubtitleTaskOptions.off.toJson());
    expect((state.client as _FakeClient).policyCalls, 0);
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

    // 改为 5 → 第四步摘要显示所填值,结果带 target=5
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

  testWidgets('向导:自定义母版四步(跳过选集)→ 母版所在目录为素材根', (t) async {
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

    // 第三步字幕，第四步确认。
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 3 步 / 共 4 步 · 字幕处理'), findsOneWidget);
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
    expect(r.taskMode, 'standard');
    expect(r.modelExecution, 'center');
    expect(r.exportDurationSec, isNull);
    expect(r.exportPolicyRef, isNull);
    expect(r.runNow, isFalse);
  });

  testWidgets('字幕向导:off/remove 禁用文本与字体项，remove 不显示模型调用', (t) async {
    final box = <TaskWizardResult?>[];
    await openSubtitleStep(t, makeState(), box);
    StyledDropdown conversion =
        t.widget(find.byKey(const Key('subtitle-conversion')));
    expect(conversion.enabled, isFalse);
    expect(t.widget<SwitchListTile>(
        find.byKey(const Key('subtitle-rewrite'))).onChanged, isNull);
    expect(t.widget<SwitchListTile>(
        find.byKey(const Key('subtitle-override-font'))).onChanged, isNull);
    expect(find.textContaining('模型中心'), findsNothing);

    await t.tap(find.text('仅去字幕'));
    await t.pumpAndSettle();
    conversion = t.widget(find.byKey(const Key('subtitle-conversion')));
    expect(conversion.enabled, isFalse);
    expect(conversion.value, 'none');
    expect(find.textContaining('模型中心'), findsNothing);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('字幕处理'), findsOneWidget);
    expect(find.text('仅去字幕'), findsOneWidget);
    expect(find.text('不转换'), findsOneWidget);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.subtitle.toJson(), const SubtitleTaskOptions(
      mode: 'remove', conversion: 'none', rewrite: false, overrideFont: false,
    ).toJson());
  });

  testWidgets('字幕向导:remaster 组合、字体白名单与完整摘要进入结果', (t) async {
    final box = <TaskWizardResult?>[];
    final state = makeState();
    await openSubtitleStep(t, state, box);
    await t.tap(find.text('重做字幕'));
    await t.pumpAndSettle();
    expect(t.widget<StyledDropdown>(
        find.byKey(const Key('subtitle-conversion'))).enabled, isTrue);
    await t.tap(find.byKey(const Key('subtitle-conversion')));
    await t.pumpAndSettle();
    await t.tap(find.text('简体转繁体').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('subtitle-rewrite')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('subtitle-override-font')));
    await t.pumpAndSettle();
    expect((state.client as _FakeClient).fontCalls, 1);
    expect(find.byType(TextField), findsNothing);
    const longFont = 'NotoSansCJK-Very-Long-Font-Name.ttc';
    await t.tap(find.byKey(const Key('subtitle-font')));
    await t.pumpAndSettle();
    final longLabel = t.widget<Text>(find.text(longFont).last);
    expect(longLabel.textAlign, TextAlign.left);
    await t.tap(find.text(longFont).last);
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text('去字幕后重做'), findsOneWidget);
    expect(find.text('简体转繁体'), findsOneWidget);
    expect(find.text('开启'), findsOneWidget);
    expect(find.text(longFont), findsOneWidget);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    final subtitle = box.single!.subtitle;
    expect(subtitle.mode, 'remaster');
    expect(subtitle.conversion, 's2t');
    expect(subtitle.rewrite, isTrue);
    expect(subtitle.overrideFont, isTrue);
    expect(subtitle.fontFile, longFont);
  });

  testWidgets('字幕向导:字体加载失败和空清单禁用选择并阻塞下一步', (t) async {
    final box = <TaskWizardResult?>[];
    final state = makeState();
    final client = state.client as _FakeClient;
    client.fontError = StateError('offline');
    await openSubtitleStep(t, state, box);
    await t.tap(find.text('重做字幕'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('subtitle-override-font')));
    await t.pumpAndSettle();
    expect(find.textContaining('字体清单加载失败'), findsOneWidget);
    expect(t.widget<StyledDropdown>(
        find.byKey(const Key('subtitle-font'))).enabled, isFalse);
    expect(nextButton(t).onPressed, isNull);

    client.fontError = null;
    client.fontResponse = const [];
    await t.tap(find.text('重试'));
    await t.pumpAndSettle();
    expect(find.textContaining('字体清单为空'), findsOneWidget);
    expect(nextButton(t).onPressed, isNull);
    await t.tap(find.byKey(const Key('subtitle-override-font')));
    await t.pumpAndSettle();
    expect(nextButton(t).onPressed, isNotNull);
    expect(find.byKey(const Key('subtitle-font')), findsNothing);
  });

  testWidgets('字幕向导:非空清单缺少当前字体时保留选择并禁用，主动改选后恢复', (t) async {
    final box = <TaskWizardResult?>[];
    final state = makeState();
    const availableFont = 'NotoSansCJK-Very-Long-Font-Name.ttc';
    (state.client as _FakeClient).fontResponse = const [availableFont];
    await openSubtitleStep(t, state, box);
    await t.tap(find.text('重做字幕'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('subtitle-override-font')));
    await t.pumpAndSettle();

    expect(find.textContaining('当前字体 ${SubtitleTaskOptions.defaultFontFile} 已缺失'),
        findsOneWidget);
    expect(find.textContaining('不能静默回退'), findsOneWidget);
    expect(t.widget<StyledDropdown>(find.byKey(const Key('subtitle-font'))).value,
        isNull);
    expect(nextButton(t).onPressed, isNull);

    await t.tap(find.byKey(const Key('subtitle-font')));
    await t.pumpAndSettle();
    await t.tap(find.text(availableFont).last);
    await t.pumpAndSettle();
    expect(nextButton(t).onPressed, isNotNull);
    expect(find.textContaining('不能静默回退'), findsNothing);
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.text(availableFont), findsOneWidget);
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

  testWidgets('向导:提交进度条预留槽位,出现不改变对话框尺寸与内容位置', (t) async {
    t.view.physicalSize = const Size(1280, 960);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final hang = Completer<void>();
    final box = <TaskWizardResult?>[];
    await openWizard(t, makeState(), box, onSubmit: (r) => hang.future)();
    // 自定义母版经信息、字幕后进入确认步。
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
