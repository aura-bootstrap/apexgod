import 'dart:convert';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:file_selector/file_selector.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';
import 'package:fengshen_user_client/theme.dart';
import 'package:fengshen_user_client/modes/ai/widgets/param_field.dart';
import 'package:fengshen_user_client/modes/ai/widgets/task_wizard_dialog.dart';

class _MemoryImage extends XFile {
  final Uint8List bytes;
  _MemoryImage(super.path, this.bytes);

  @override
  Future<int> length() => Future.value(bytes.length);

  @override
  Future<Uint8List> readAsBytes() => Future.value(bytes);
}

class _FakeEngineClient extends EngineClient {
  int detailCalls = 0;

  static const details = <String, TextTemplateDetailInfo>{
    'portrait-ocean': TextTemplateDetailInfo(
      id: 'portrait-ocean',
      version: 3,
      name: '海边口播',
      visualRequirement: '清晨海边，人物自然看向镜头',
      cameraRequirement: '固定机位，缓慢推近，原始运镜保持不变',
      dialogueText: '大家好，今天一起看看海边的风景。',
    ),
    'portrait-studio': TextTemplateDetailInfo(
      id: 'portrait-studio',
      version: 1,
      name: '演播室口播',
      visualRequirement: '简洁演播室背景',
      cameraRequirement: '正面中景',
      dialogueText: '欢迎收看本期内容。',
    ),
  };

  @override
  Future<TextTemplateDetailInfo> getTemplateDetail(String id) async {
    detailCalls++;
    return details[id]!;
  }
}

void main() {
  late XFile firstImage;
  late XFile secondImage;
  late Uint8List firstBytes;
  late Uint8List secondBytes;

  setUp(() {
    firstBytes = base64Decode(
        'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=');
    secondBytes = Uint8List.fromList([...firstBytes, 0]);
    firstImage = _MemoryImage(r'W:\input\first.png', firstBytes);
    secondImage = _MemoryImage(r'W:\input\second.png', secondBytes);
  });

  AppState makeState(
      {bool templates = true,
      List<String>? resolutions,
      Map<String, dynamic>? generation}) {
    final state = AppState(_FakeEngineClient());
    state.config = {
      'templates': templates ? ['portrait-ocean', 'portrait-studio'] : [],
      if (resolutions != null) 'resolutions': resolutions,
      ...?generation,
    };
    state.templates = templates
        ? const [
            TextTemplateInfo(id: 'portrait-ocean', version: 3, name: '海边口播'),
            TextTemplateInfo(id: 'portrait-studio', version: 1, name: '演播室口播'),
          ]
        : const [];
    return state;
  }

  Future<List<PortraitVideoDraft?>> showWizard(
      WidgetTester t, AppState state, PortraitImagePicker picker) async {
    t.view.physicalSize = const Size(1100, 800);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    final box = <PortraitVideoDraft?>[];
    await t.pumpWidget(MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: Builder(
          builder: (context) => Center(
            child: FilledButton(
              onPressed: () async => box.add(
                  await showTaskWizard(context, state, imagePicker: picker)),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    ));
    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    return box;
  }

  Future<void> pickImage(WidgetTester t) async {
    await t.tap(find.byKey(const ValueKey('portrait-image-picker')));
    await t.pumpAndSettle();
  }

  Future<void> enterOutput(WidgetTester t) async {
    final output = find.byKey(const ValueKey('output-dir'));
    await t.scrollUntilVisible(output, 250,
        scrollable: find
            .descendant(
                of: find.byKey(const ValueKey('task-wizard-scroll')),
                matching: find.byType(Scrollable))
            .first);
    await t.enterText(output, r'W:\videos');
  }

  test('官方生成枚举与正脸模板 ID 及摘要 DTO 完整', () {
    expect(generationResolutions, ['480p', '768P', '1080p', '2K']);
    expect(generationRatios, ['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16']);
    expect(resolutionsFromConfig({'resolutions': ['2K']}), ['2K']);
    expect(resolutionsFromConfig({'resolutions': ['4K']}), ['480p', '768P', '1080p', '2K']);
    final state = makeState();
    expect(templateIDsFromConfig(state.config), ['portrait-ocean', 'portrait-studio']);
    expect(state.templates, hasLength(2));
    expect(state.templates.first.selectionKey, 'portrait-ocean@3');
    expect(state.templates.first.name, '海边口播');
    state.dispose();
  });

  testWidgets('生成表单:截图模板必填并返回严格 V3 草稿', (t) async {
    final state = makeState();
    final box = await showWizard(t, state, () async => firstImage);
    expect(find.byType(StyledDropdown), findsNWidgets(4));
    expect(state.ffmpegReady, isFalse);
    expect(find.text('创建并运行'), findsOneWidget);
    expect(find.text('视频描述'), findsNothing);
    expect(find.byKey(const ValueKey('generation-prompt')), findsNothing);

    await t.enterText(find.byKey(const ValueKey('task-name')), '海边测试');
    await pickImage(t);
    expect(find.byKey(const ValueKey('portrait-image-preview')), findsOneWidget);
    expect(find.text('待服务端正脸校验'), findsOneWidget);
    await enterOutput(t);
    await t.ensureVisible(find.byKey(const ValueKey('resolution-dropdown')));
    await t.tap(find.byKey(const ValueKey('resolution-dropdown')));
    await t.pumpAndSettle();
    expect(find.text('480P · 1 credits'), findsOneWidget);
    expect(find.text('480p · 1 credits'), findsNothing);
    await t.tap(find.text('2K · 2 credits').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const ValueKey('ratio-dropdown')));
    await t.pumpAndSettle();
    await t.tap(find.text('9:16').last);
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const ValueKey('duration-seconds')));
    await t.enterText(find.byKey(const ValueKey('duration-seconds')), '15');
    await t.tap(find.text('创建并运行'));
    await t.pumpAndSettle();

    expect(t.takeException(), isNull);
    expect(box, hasLength(1));
    final result = box.single!;
    expect(result.name, '海边测试');
    expect(result.localImagePath, firstImage.path);
    expect(result.imageSHA256, sha256.convert(firstBytes).toString());
    expect(result.templateId, 'portrait-ocean');
    expect(result.templateVersion, 3);
    expect(result.resolution, '2K');
    expect(result.ratio, '9:16');
    expect(result.durationSeconds, 15);
    expect(result.outputResolution, 'original');
    expect(result.outputDir, r'W:\videos');
    expect(result.runNow, isTrue);
    state.dispose();
  });

  testWidgets('生成表单:仅创建保留默认规格且 runNow=false', (t) async {
    final state = makeState();
    final box = await showWizard(t, state, () async => firstImage);
    await pickImage(t);
    await enterOutput(t);
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    final result = box.single!;
    expect(result.resolution, '768P');
    expect(result.ratio, '16:9');
    expect(result.durationSeconds, 8);
    expect(result.runNow, isFalse);
    state.dispose();
  });

  testWidgets('生成表单:分辨率选项跟随当前授权配置', (t) async {
    final state = makeState(resolutions: ['2K']);
    final box = await showWizard(t, state, () async => firstImage);
    await pickImage(t);
    await enterOutput(t);
    await t.ensureVisible(find.byKey(const ValueKey('resolution-dropdown')));
    await t.tap(find.byKey(const ValueKey('resolution-dropdown')));
    await t.pumpAndSettle();
    expect(find.text('768P · 1 credits'), findsNothing);
    await t.tap(find.text('2K · 2 credits').last);
    await t.pumpAndSettle();
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.resolution, '2K');
    state.dispose();
  });

  testWidgets('生成表单:credit、时长、比例与成品默认值跟随授权配置', (t) async {
    final state = makeState(generation: {
      'resolutions': ['2K'],
      'resolution_credits': {'768P': 1, '2K': 3},
      'duration_seconds': {'min': 6, 'max': 12, 'default': 10},
      'allowed_ratios': ['9:16'],
      'allowed_output_resolutions': ['original', '1080P'],
      'default_output_resolution': '1080P',
    });
    final box = await showWizard(t, state, () async => firstImage);
    expect(find.text('2K · 3 credits'), findsOneWidget);
    expect(find.text('AI生成分辨率'), findsOneWidget);
    expect(find.text('AI生成分辨率（影响 credit 计费）'), findsOneWidget);
    expect(find.textContaining('AI生成帧率'), findsNothing);
    expect(find.text('10'), findsOneWidget);
    expect(find.text('9:16'), findsOneWidget);
    await pickImage(t);
    await enterOutput(t);
    await t.ensureVisible(find.byKey(const ValueKey('output-resolution-dropdown')));
    await t.tap(find.byKey(const ValueKey('output-resolution-dropdown')));
    await t.pumpAndSettle();
    expect(find.text('720P'), findsNothing);
    expect(find.text('4K'), findsNothing);
    await t.tap(find.text('1080P').last);
    await t.pumpAndSettle();
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    expect(t.takeException(), isNull);
    final result = box.single!;
    expect(result.resolution, '2K');
    expect(result.durationSeconds, 10);
    expect(result.ratio, '9:16');
    expect(result.outputResolution, '1080P');
    state.dispose();
  });

  testWidgets('生成表单:截图和模板缺失时不能返回草稿', (t) async {
    final state = makeState();
    final box = await showWizard(t, state, () async => firstImage);
    await enterOutput(t);
    await t.tap(find.text('仅创建'));
    await t.pump();
    expect(find.text('请选择一张 PNG/JPEG 正脸截图'), findsOneWidget);
    expect(box, isEmpty);
    state.dispose();
  });

  testWidgets('生成表单:无授权模板时明确阻止创建', (t) async {
    final state = makeState(templates: false);
    final box = await showWizard(t, state, () async => firstImage);
    expect(find.text('当前授权配置没有可用模板，无法创建任务'), findsOneWidget);
    await pickImage(t);
    await enterOutput(t);
    await t.tap(find.text('仅创建'));
    await t.pump();
    expect(find.text('请选择一个文本模板'), findsOneWidget);
    expect(box, isEmpty);
    state.dispose();
  });

  testWidgets('生成表单:换图后使用新路径与新 SHA-256', (t) async {
    final state = makeState();
    final files = [firstImage, secondImage];
    var picks = 0;
    final box = await showWizard(
        t, state, () async => files[picks++]);
    await pickImage(t);
    expect(find.text('更换截图'), findsOneWidget);
    await pickImage(t);
    await enterOutput(t);
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    expect(picks, 2);
    expect(box.single!.localImagePath, secondImage.path);
    expect(box.single!.imageSHA256, sha256.convert(secondBytes).toString());
    expect(box.single!.imageSHA256, isNot(sha256.convert(firstBytes).toString()));
    state.dispose();
  });

  testWidgets('生成表单:拒绝非 PNG/JPEG 字节且不误当已选图', (t) async {
    final invalid = _MemoryImage(
        r'W:\input\fake.png', Uint8List.fromList(utf8.encode('not an image')));
    final state = makeState();
    final box = await showWizard(t, state, () async => invalid);
    await pickImage(t);
    expect(find.text('请选择有效的 PNG/JPEG 截图'), findsOneWidget);
    expect(find.byKey(const ValueKey('portrait-image-preview')), findsNothing);
    await enterOutput(t);
    await t.tap(find.text('仅创建'));
    await t.pump();
    expect(box, isEmpty);
    state.dispose();
  });

  testWidgets('生成表单:标题常驻且完整模板按需查看并复用缓存', (t) async {
    final state = makeState();
    await showWizard(t, state, () async => firstImage);
    expect(find.byKey(const ValueKey('template-summary')), findsOneWidget);
    expect(find.byKey(const ValueKey('template-details')), findsNothing);
    expect(find.text('海边口播'), findsWidgets);
    expect(find.text('清晨海边，人物自然看向镜头'), findsNothing);

    await t.tap(find.text('查看完整模板'));
    await t.pumpAndSettle();
    expect(find.byKey(const ValueKey('template-details')), findsOneWidget);
    expect(find.text('清晨海边，人物自然看向镜头'), findsOneWidget);
    expect(find.text('固定机位，缓慢推近，原始运镜保持不变'), findsOneWidget);
    expect(find.text('大家好，今天一起看看海边的风景。'), findsOneWidget);
    expect(find.text('运镜需求（原文保留）'), findsOneWidget);
    await t.tap(find.text('关闭'));
    await t.pumpAndSettle();
    await t.tap(find.text('查看完整模板'));
    await t.pumpAndSettle();
    expect((state.client as _FakeEngineClient).detailCalls, 1);
    state.dispose();
  });

  testWidgets('生成表单:时长只接受 4～30 整数', (t) async {
    final state = makeState();
    final box = await showWizard(t, state, () async => firstImage);
    await pickImage(t);
    await enterOutput(t);
    await t.ensureVisible(find.byKey(const ValueKey('duration-seconds')));
    for (final invalid in ['3', '31', '4.5']) {
      await t.enterText(find.byKey(const ValueKey('duration-seconds')), invalid);
      await t.tap(find.text('仅创建'));
      await t.pump();
      expect(find.text('时长必须是 4～30 秒的整数'), findsOneWidget);
      expect(box, isEmpty);
    }
    await t.enterText(find.byKey(const ValueKey('duration-seconds')), '30');
    await t.tap(find.text('仅创建'));
    await t.pumpAndSettle();
    expect(box.single!.durationSeconds, 30);
    state.dispose();
  });
}
