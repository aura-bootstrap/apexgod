import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_ui/app_state.dart';
import 'package:fengshen_ui/engine_client.dart';
import 'package:fengshen_ui/theme.dart';
import 'package:fengshen_ui/widgets/task_wizard_dialog.dart';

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

  AppState makeState() {
    final s = AppState(_FakeClient());
    s.config = {'out_name': '剧-{prefix}{seq:03d}.mp4', 'versions_per_process': 30};
    return s;
  }

  Future<TaskWizardResult?> Function() openWizard(
      WidgetTester t, AppState state, List<TaskWizardResult?> box) {
    return () async {
      await t.pumpWidget(MaterialApp(
        theme: buildAppTheme(),
        home: Scaffold(
          body: Builder(
            builder: (c) => FilledButton(
              onPressed: () async => box.add(await showTaskWizard(c, state)),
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

    expect(find.textContaining('第 1 步 / 共 4 步'), findsOneWidget);
    // 空目录:下一步禁用
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);
    // 填目录后可下一步
    await t.enterText(find.byType(TextField).first, r'W:\素材');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 2 步 / 共 4 步 · 选择剧集'), findsOneWidget);
    expect(find.text('自动识别'), findsOneWidget);
    expect(find.text('手动选取'), findsOneWidget);
    // 未选剧集:下一步禁用
    next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);
  });

  testWidgets('向导:自动识别嵌套选剧 → 第三步默认值 → 第四步仅创建', (t) async {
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

    // 第三步:默认值预填(basename / <dir>\切片 / 全局 out_name)
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 3 步 / 共 4 步 · 填写信息'), findsOneWidget);
    expect(find.widgetWithText(TextField, '素材'), findsOneWidget);
    expect(find.widgetWithText(TextField, r'W:\素材\切片'), findsOneWidget);
    expect(find.widgetWithText(TextField, '剧-{prefix}{seq:03d}.mp4'),
        findsOneWidget);

    // 第四步:摘要 + 仅创建
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('第 4 步 / 共 4 步 · 确认运行'), findsOneWidget);
    expect(find.textContaining('自动识别 · 捕蟹王 共 52 集'), findsOneWidget);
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
    expect(r.outName, '剧-{prefix}{seq:03d}.mp4');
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
    // 命名模板去 {seq} → 错误提示 + 下一步禁用
    // (按位置取第三个字段:项目名/切片目录/命名模板;按内容取的 finder 改完文本就失效)
    final nameField = find.byType(TextField).at(2);
    expect(t.widget<TextField>(nameField).controller!.text,
        '剧-{prefix}{seq:03d}.mp4');
    await t.enterText(nameField, '无占位.mp4');
    await t.pumpAndSettle();
    expect(find.text('命名模板需包含 {seq} 占位'), findsOneWidget);
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);
    await t.enterText(nameField, '片-{seq}.mp4');
    await t.pumpAndSettle();

    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    await t.tap(find.text('立即开始运行'));
    await t.pumpAndSettle();
    expect(box, hasLength(1));
    final r = box.single!;
    expect(r.runNow, isTrue);
    expect(r.episodeFiles, [r'W:\素材\第1集.mp4', r'W:\素材\第2集.mp4']);
    expect(r.episodeRegex, isEmpty);
    expect(r.outName, '片-{seq}.mp4');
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

    // 预填全局配置 versions_per_process(出厂 30);字段按位置:0名/1目录/2命名/3总数
    final targetField = find.byType(TextField).at(3);
    expect(t.widget<TextField>(targetField).controller!.text, '30');

    // 非法值:错误提示 + 下一步禁用
    await t.enterText(targetField, '0');
    await t.pumpAndSettle();
    expect(find.text('总切片数至少为 1'), findsOneWidget);
    FilledButton next = t.widget(find.ancestor(
        of: find.text('下一步'), matching: find.byType(FilledButton)));
    expect(next.onPressed, isNull);

    // 改为 5 → 第四步摘要显示所填值,结果带 target=5
    await t.enterText(find.byType(TextField).at(3), '5');
    await t.pumpAndSettle();
    await t.tap(find.text('下一步'));
    await t.pumpAndSettle();
    expect(find.textContaining('5 版本'), findsOneWidget);
    await t.tap(find.text('暂不运行,仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.target, 5);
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
}
