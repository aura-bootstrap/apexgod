import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/modes/traditional/app_shell.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

void main() {
  test('getPath/setPath 嵌套读写', () {
    final cfg = <String, dynamic>{
      'master': {'assembly': {'target_duration_sec': 900.0}},
      'dedup': {
        'geometry_transform': {
          'pixel_shift_px': {'min': 1.0, 'max': 2.0},
        },
      },
    };
    expect(getPath(cfg, 'master.assembly.target_duration_sec'), 900.0);
    expect(getPath(cfg, 'dedup.geometry_transform.pixel_shift_px'),
        {'min': 1.0, 'max': 2.0});
    expect(getPath(cfg, 'missing.path'), isNull);
    setPath(cfg, 'encoding.encoder.codec', 'libx264');
    expect(getPath(cfg, 'encoding.encoder.codec'), 'libx264');
    setPath(cfg, 'dedup.geometry_transform.pixel_shift_px',
        {'min': 2.0, 'max': 3.0});
    expect(getPath(cfg, 'dedup.geometry_transform.pixel_shift_px'),
        {'min': 2.0, 'max': 3.0});
  });

  test('部分完成状态有独立中文标签，零产出按失败展示', () {
    final task = TaskInfo.fromJson(const {
      'id': 1, 'status': 'partial', 'done': 2, 'target': 3,
    });
    expect(task.statusLabel, '部分完成');
    expect(task.partialWithOutput, isTrue);
    final zero = TaskInfo.fromJson(const {'id': 2, 'status': 'partial'});
    expect(zero.statusLabel, '失败');
    expect(zero.zeroOutputPartial, isTrue);
  });

  test('字幕七叶保留显式 false/none，旧快照只读回退 off', () {
    const options = SubtitleTaskOptions(
      mode: 'remove',
      inpaintMode: 'lama',
      ocrModel: 'PP_OCRv5_MOBILE',
      conversion: 'none',
      rewrite: false,
      overrideFont: false,
      fontFile: SubtitleTaskOptions.defaultFontFile,
    );
    expect(options.toJson(), {
      'processing': {'mode': 'remove'},
      'detection': {'inpaint_mode': 'lama', 'ocr_model': 'PP_OCRv5_MOBILE'},
      'text': {'conversion': 'none', 'rewrite': false},
      'style': {
        'override_font': false,
        'font_file': 'SourceHanSansCN-Regular.otf',
      },
    });
    final old = TaskInfo.fromJson(const {'params_json': '{"project":"legacy"}'});
    expect(old.subtitle.mode, 'off');
    expect(old.subtitle.toJson(), SubtitleTaskOptions.off.toJson());
    expect(SubtitleTaskOptions.fromParams('{bad json').mode, 'off');
    expect(SubtitleTaskOptions.fromParams(null).mode, 'off');
  });

  test('字幕快照读取七叶并校验模型与字体 ID', () {
    final params = jsonEncode({
      'subtitle': {
        'processing': {'mode': 'remaster'},
        'detection': {'inpaint_mode': 'propainter', 'ocr_model': 'PP_OCRv5_MOBILE'},
        'text': {'conversion': 's2t', 'rewrite': true},
        'style': {'override_font': true, 'font_file': 'NotoSansCJK.ttc'},
      },
    });
    final task = TaskInfo.fromJson({'params_json': params});
    expect(task.subtitle.remaster, isTrue);
    expect(task.subtitle.inpaintMode, 'propainter');
    expect(task.subtitle.ocrModel, 'PP_OCRv5_MOBILE');
    expect(task.subtitle.conversion, 's2t');
    expect(task.subtitle.rewrite, isTrue);
    expect(task.subtitle.fontFile, 'NotoSansCJK.ttc');
    expect(SubtitleTaskOptions.fromJson(task.subtitle.toJson()).toJson(),
        task.subtitle.toJson());
    final unsafe = SubtitleTaskOptions.fromJson({
      'processing': {'mode': 'remaster'},
      'style': {'font_file': r'..\secret.otf'},
    });
    expect(unsafe.fontFile, SubtitleTaskOptions.defaultFontFile);
    expect(SubtitleTaskOptions.validFontID('Noto..Sans.otf'), isFalse);
    expect(SubtitleTaskOptions.validFontID(r'fonts\a.otf'), isFalse);
    expect(SubtitleTaskOptions.fromJson({
      'mode': 'remove',
      'processing': {'mode': 'remaster'},
    }).mode, 'remaster', reason: '旧根字段不参与任务快照读取');
    expect(SubtitleTaskOptions.fromJson({'mode': 'remove'}).mode, 'off');
  });

  test('fake 后端:普通/高光创建不含 subtitle，续跑只调用 run 且快照不变', () async {
    var nextId = 0;
    final tasks = <int, Map<String, dynamic>>{};
    final createBodies = <Map<String, dynamic>>[];
    final runBodies = <String>[];
    final client = EngineClient(httpClient: MockClient((request) async {
      if (request.method == 'POST' && request.url.path == '/api/tasks') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        createBodies.add(body);
        final id = ++nextId;
        final task = <String, dynamic>{
          'id': id,
          'name': body['name'],
          'status': 'created',
          'target': body['target'],
          'task_mode': body['task_mode'] == 'highlight' ? 'highlight' : 'standard',
          'params_json': jsonEncode({
            'subtitle': {
              'mode': body['name'] == 'ordinary' ? 'remaster' : 'remove',
              'text': {'conversion': 'none', 'rewrite': false},
              'style': {'override_font': false, 'font_file': 'TaskFont.otf'},
            },
          }),
        };
        tasks[id] = task;
        return http.Response(jsonEncode({'task': task}), 200);
      }
      if (request.method == 'POST' && request.url.path.endsWith('/run')) {
        runBodies.add(request.body);
        return http.Response(jsonEncode({'status': 'started'}), 200);
      }
      if (request.method == 'GET') {
        final id = int.parse(request.url.pathSegments.last);
        return http.Response(jsonEncode(tasks[id]), 200);
      }
      return http.Response(jsonEncode({'error': 'unexpected'}), 404);
    }));
    client.attach('http://127.0.0.1:34567', 'token');
    addTearDown(client.dispose);

    final ordinary = await client.createTask(
      name: 'ordinary',
      srcDir: r'W:\src',
      target: 2,
    );
    final highlight = await client.createTask(
      name: 'highlight',
      srcDir: r'W:\src',
      target: 2,
      taskMode: 'highlight',
    );
    expect(createBodies[0].containsKey('task_mode'), isFalse);
    expect(createBodies[1]['task_mode'], 'highlight');
    expect(createBodies, everyElement(isNot(contains('subtitle'))));

    expect(await client.runTask(ordinary.id), 'started');
    expect(await client.runTask(highlight.id), 'started');
    expect(runBodies, everyElement('{}'));
    expect((await client.taskDetail(ordinary.id)).subtitle.toJson(),
        ordinary.subtitle.toJson());
    expect((await client.taskDetail(highlight.id)).subtitle.toJson(),
        highlight.subtitle.toJson());
  });

  test('EngineEvent 反序列化', () {
    final ev = EngineEvent.fromJson(
        {'type': 'task_progress', 'taskId': 3, 'pct': 0.62, 'msg': '', 'ts': '14:32:07'});
    expect(ev.type, 'task_progress');
    expect(ev.taskId, 3);
    expect(ev.pct, 0.62);
    expect(ev.stageId, '');
    expect(ev.overallPct, isNull);
    expect(ev.stagePct, isNull);
    expect(ev.framesDone, isNull);
    expect(ev.cacheHit, isNull);

    final highlight = EngineEvent.fromJson({
      'type': 'stage_progress',
      'pct': -1,
      'stageId': 'traditional_generate',
      'overallPct': 0.75,
    });
    expect(highlight.stageId, 'traditional_generate');
    expect(highlight.overallPct, 0.75);

    final subtitle = EngineEvent.fromJson({
      'type': 'stage_progress',
      'taskId': 7,
      'pct': 0.625,
      'msg': '字幕渲染',
      'ts': '14:32:09',
      'stageId': 'subtitle_render',
      'stagePct': 0.5,
      'framesDone': 120,
      'framesTotal': 240,
      'eventsDone': 8,
      'eventsTotal': 16,
      'cuesDone': 30,
      'cuesTotal': 60,
      'segmentIndex': 1,
      'segmentCount': 3,
      'cacheHit': true,
    });
    expect(subtitle.taskId, 7);
    expect(subtitle.pct, 0.625);
    expect(subtitle.stagePct, 0.5);
    expect(subtitle.framesDone, 120);
    expect(subtitle.framesTotal, 240);
    expect(subtitle.eventsDone, 8);
    expect(subtitle.eventsTotal, 16);
    expect(subtitle.cuesDone, 30);
    expect(subtitle.cuesTotal, 60);
    expect(subtitle.segmentIndex, 1);
    expect(subtitle.segmentCount, 3);
    expect(subtitle.cacheHit, isTrue);
  });

  test('CardkeyStatus 脱敏态与到期标签', () {
    const inactive = CardkeyStatus.inactive;
    expect(inactive.activated, isFalse);
    expect(inactive.expiresLabel, '');
    final ck = CardkeyStatus.fromJson({
      'activated': true,
      'card_key': 'ABCD-****-****-NPQR',
      'machine_hash': '0123-4567-89AB-CDEF',
      'expires_at': 1893456000, // 2030-01-01
      'param_version': 4,
    });
    expect(ck.activated, isTrue);
    expect(ck.cardKey, 'ABCD-****-****-NPQR');
    expect(ck.machineHash, '0123-4567-89AB-CDEF');
    expect(ck.expiresLabel, '2030-01-01');
    expect(ck.paramVersion, 4);
  });

  test('字段定义覆盖:前段与字幕仅声明本地叶', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 56);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configPages.map((p) => p.navId),
        ['master', 'highlight', 'subtitle', 'overlay', 'encoding', 'spec']);
    final encode = configPages.singleWhere((p) => p.navId == 'encoding');
    expect(encode.groups.expand((g) => g.fields).map((f) => f.key),
        ['encoding.encoder.codec', 'encoding.encoder.preset', 'encoding.encoder.timeout_sec']);
    final spec = configPages.singleWhere((p) => p.navId == 'spec');
    expect(spec.groups.expand((g) => g.fields).map((f) => f.key), [
      'spec.output_spec.video_target_bitrate',
      'spec.output_spec.video_max_bitrate',
      'spec.output_spec.video_buffer_size',
      'spec.output_spec.audio_bitrate',
      'spec.output_spec.audio_sample_rate_hz',
      'spec.output_spec.minimum_file_size_mb',
    ]);
    for (final page in configPages) {
      for (final group in page.groups.where((group) => group.fields.isNotEmpty)) {
        for (final field in group.fields) {
          final parts = field.key.split('.');
          expect(parts, hasLength(3),
              reason: '${field.key} 必须为严格三级路径');
          expect(parts.first, page.navId, reason: '${field.key} 页面归属');
        }
        expect(group.fields.map((field) => field.key.split('.')[1]).toSet(),
            hasLength(1), reason: '${page.navId}/${group.title} 必须同一栏目对象');
      }
    }
    final master = configPages.singleWhere((p) => p.navId == 'master');
    expect(master.serverManaged, isFalse);
    expect(master.groups.map((g) => g.title), ['裁剪', '片头片尾拼接']);
    expect(master.groups.map((g) => g.section), ['取段', '拼接']);
    final masterKeys =
        master.groups.expand((g) => g.fields).map((f) => f.key);
    expect(masterKeys, localMasterFieldPaths);
    expect(masterKeys, isNot(contains('master.cropping.max_head_trim_sec')));
    expect(masterKeys, isNot(contains('master.transition.probability')));
    expect(masterKeys, isNot(contains('master.bad_frame_avoidance.avoid_bad_frames')));
    final texts = configPages.singleWhere((p) => p.navId == 'overlay');
    expect(texts.title, '蒙版');
    expect(texts.groups.expand((g) => g.fields).map((f) => f.key),
        containsAll(['overlay.top_band.enabled', 'overlay.bottom_band.enabled']));
    // 四分组固定顺序:上色带/下色带/标题/滚动字幕;四个文字层开关齐备
    expect(texts.groups.map((g) => g.title), ['模板融合', '上色带', '下色带', '标题', '滚动字幕']);
    expect(
        texts.groups.expand((g) => g.fields).map((f) => f.key),
        containsAll([
          'overlay.title.top_enabled',
          'overlay.title.bottom_enabled',
          'overlay.scrolling_text.top_enabled',
          'overlay.scrolling_text.bottom_enabled',
        ]));
    final subtitle = configPages.singleWhere((p) => p.navId == 'subtitle');
    expect(subtitle.groups.map((g) => g.title), ['处理模式', '检测与修复', '台词文本', '字幕样式']);
    expect(subtitle.groups.expand((g) => g.fields).map((f) => f.key),
        localSubtitleFieldPaths);
    expect(kEnabledConfigNavIds, {'master', 'overlay', 'highlight', 'subtitle'});
  });

  test('TaskInfo 解析:episode_files JSON 字符串容错 + 派生字段', () {
    final tk = TaskInfo.fromJson({
      'id': 3, 'name': '捕蟹王', 'src_dir': r'W:\s',
      'episode_regex': '', 'episode_files': r'["W:\\s\\第1集.mp4"]',
      'out_dir': r'W:\s\切片', 'out_name': 'a-{seq}.mp4',
      'status': 'running', 'target': 30, 'done': 12, 'failed': 1,
      'created_at': 1756700000, 'workdir': r'W:\ws\tasks\3',
    });
    expect(tk.id, 3);
    expect(tk.manual, isTrue);
    expect(tk.modeLabel, '手动指定');
    expect(tk.episodeFiles, [r'W:\s\第1集.mp4']);
    expect(tk.progress, closeTo(0.4, 0.001));
    expect(tk.statusLabel, '运行中');
    expect(tk.taskMode, 'standard');
    expect(tk.taskModeLabel, '前段切片');
    expect(tk.plannedTotal, isNull);
    // 空/坏 episode_files → 自动识别模式
    expect(TaskInfo.fromJson(const {}).manual, isFalse);
    expect(TaskInfo.fromJson(const {'episode_files': '不是JSON'}).modeLabel,
        '自动识别');
  });

  test('TaskInfo 高光实际计划数:缺失沿用目标,零产出合法', () {
    final unknown = TaskInfo.fromJson({
      'task_mode': 'highlight', 'target': 10, 'done': 0,
    });
    expect(unknown.taskModeLabel, '高光切片');
    expect(unknown.displayTotal, 10);
    final selected = TaskInfo.fromJson({
      'task_mode': 'highlight', 'target': 10, 'done': 1, 'planned_total': 3,
    });
    expect(selected.displayTotal, 3);
    expect(selected.progress, closeTo(1 / 3, 0.001));
    final zero = TaskInfo.fromJson({
      'task_mode': 'highlight', 'target': 10, 'planned_total': 0,
    });
    expect(zero.displayTotal, 0);
    expect(zero.progress, 0);
  });

  test('版本管理入口与可见配置域白名单', () {
    // 前段替换剪辑进入侧栏;独立 clip 导航与页面均删除。
    expect(navConfigVisible.map((i) => i.id),
        ['master', 'highlight', 'subtitle', 'overlay']);
    expect(navConfig.map((i) => i.id), isNot(contains('clip')));
    expect(versionsNavVisible(const {}), isFalse);
    expect(versionsNavVisible(const {kVersionsNavEnv: '0'}), isFalse);
    expect(versionsNavVisible(const {kVersionsNavEnv: '1'}), isTrue);
    expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).map((i) => i.id),
        ['master', 'highlight', 'subtitle', 'overlay', 'versions']);
    expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).last.label, '版本管理');
    expect(visibleConfigTopKeys, kEnabledConfigNavIds);
    expect(visibleConfigTopKeys, {'master', 'overlay', 'highlight', 'subtitle'});
  });

  test('高光页=管理版可编辑子集分区(空 FieldDef,控件由分区组件注入)', () {
    final page = configPages.firstWhere((p) => p.navId == 'highlight');
    expect(page.serverManaged, isFalse);
    // 分区标题与管理版高光配置页逐字一致(用户版仅取可本地覆盖的三块)。
    expect(page.groups.map((g) => g.title),
        ['导出时长策略', '质量与选取']);
    // 分组字段留空:实际控件由 config_page 注入管理版同款分区组件
    // (HighlightExportSection / HighlightConfigSection),不再用 FieldDef 渲染。
    expect(page.groups.expand((g) => g.fields), isEmpty);
    // 本机环境(Whisper/VAD 路径)与模型中心不属管理版配置 UI,已从本页移除;
    // 服务器托管的完整 analysis 域(并发/流式/VAD)同样不暴露。
    final keys = page.groups.expand((g) => g.fields).map((f) => f.key);
    expect(keys.where((k) => k.startsWith('highlight.local.')), isEmpty);
    expect(keys.where((k) => k.startsWith('highlight.analysis.')), isEmpty);
  });

  test('validateVisibleConfig 只接受界面配置域', () {
    expect(
        validateVisibleConfig({
          'master': {
            'cropping': {'mode': ''}
          },
          'overlay': {
            'top_band': {'enabled': false}
          },
          'subtitle': {
            'processing': {'mode': 'remaster'},
            'text': {'conversion': 'none', 'rewrite': false},
          },
        }),
        isNull);
    expect(validateVisibleConfig({'subtitle': {}}), isNull);
    expect(validateVisibleConfig({'overlay': {}}), isNull);
    expect(validateVisibleConfig({'master': {}}), isNull);
    expect(validateVisibleConfig({'master': {}, 'dedup': {}}), isNotNull);
    expect(validateVisibleConfig({'clip': {}}), isNotNull);
    expect(validateVisibleConfig({'concat': {}}), isNotNull);
    expect(validateVisibleConfig({}), isNotNull);
    expect(validateVisibleConfig({'master': 'x'}), isNotNull);
  });

  test('master 六叶直接读取,显式 false/0/空字符串保留且幂等', () {
    final source = <String, dynamic>{
      'project': '保留在历史原始输入',
      'clip': {
        'cropping': {'mode': 'window'},
        'bookends': {'intro_enabled': true},
      },
      'master': {
        'cropping': {
          'mode': '',
          'window_duration_sec': {'min': 0, 'max': 0},
          'max_head_trim_sec': 9,
        },
        'bookends': {
          'intro_enabled': false,
          'intro_path': '',
          'outro_enabled': false,
          'outro_path': '',
        },
        'assembly': {'target_duration_sec': 900},
        'overlap_detection': {'window_sec': 8},
        'bad_frame_avoidance': {'avoid_bad_frames': true},
        'transition': {'probability': 1},
      },
      'overlay': {
        'top_band': {'enabled': false}
      },
    };
    final normalized = normalizeVisibleConfig(source);
    expect(normalized['master'], {
      'cropping': {
        'mode': '',
        'window_duration_sec': {'min': 0, 'max': 0},
      },
      'bookends': {
        'intro_enabled': false,
        'intro_path': '',
        'outro_enabled': false,
        'outro_path': '',
      },
    });
    expect(normalized['clip'], source['clip'], reason: 'clip 原样保留且不迁入 master');
    expect(normalized['project'], '保留在历史原始输入');
    expect(getPath(normalized, 'master.assembly'), isNull);
    expect(getPath(normalized, 'master.overlap_detection'), isNull);
    expect(getPath(normalized, 'master.cropping.max_head_trim_sec'), isNull);
    expect(getPath(normalized, 'master.transition'), isNull);
    expect(getPath(normalized, 'master.bad_frame_avoidance'), isNull);
    expect(getPath(normalized, 'overlay.top_band.enabled'), isFalse);
    expect(normalizeVisibleConfig(normalized), normalized);
  });

  test('subtitle 当前三级投影保留 false/none 且不修改输入', () {
    final source = <String, dynamic>{
      'subtitle': {
        'processing': {'mode': 'remaster'},
        'text': {'conversion': 'none', 'rewrite': false, 'extra': 'drop'},
        'style': {
          'override_font': false,
          'font_file': '',
          'font_size': 48,
        },
        'detection': {'enabled': true},
        'output': {'format': 'ass'},
      },
    };
    final before = jsonEncode(source);
    final projected = normalizeVisibleConfig(source);
    expect(projected, {
      'subtitle': {
        'processing': {'mode': 'remaster'},
        'text': {'conversion': 'none', 'rewrite': false},
        'style': {'override_font': false, 'font_file': '', 'font_size': 48},
      },
    });
    expect(normalizeVisibleConfig(projected), projected);
    expect(jsonEncode(source), before);
  });

  test('subtitle 旧根 mode 与双路径均明确拒绝', () {
    for (final source in <Map<String, dynamic>>[
      <String, dynamic>{
        'subtitle': <String, dynamic>{'mode': 'remove'},
      },
      <String, dynamic>{
        'subtitle': <String, dynamic>{
          'mode': 'remove',
          'processing': <String, dynamic>{'mode': 'remaster'},
        },
      },
    ]) {
      final before = jsonEncode(source);
      expect(
        () => normalizeVisibleConfig(source),
        throwsA(isA<VisibleConfigException>().having(
          (error) => error.message,
          'message',
          contains('未知字段: mode'),
        )),
      );
      expect(jsonEncode(source), before);
    }
  });

  test('其它顶层配置按原始 JSON 深拷贝保留且不修改输入', () {
    final source = <String, dynamic>{
      'clip': {
        'cropping': {'mode': 'window'},
      },
      'project': {'name': '原始项目'},
      'master': {
        'bookends': {'intro_path': '原始片头'},
      },
    };
    final before = jsonEncode(source);
    final normalized = normalizeVisibleConfig(source);
    expect(jsonEncode(source), before, reason: '不得修改历史原始对象');
    expect(getPath(normalized, 'clip.cropping.mode'), 'window');
    expect(getPath(normalized, 'master.cropping.mode'), isNull,
        reason: 'clip 不再提供任何 master 六叶');
    expect(normalized['project'], source['project']);

    setPath(normalized, 'clip.cropping.mode', 'changed');
    setPath(normalized, 'project.name', 'changed');
    setPath(normalized, 'master.bookends.intro_path', 'changed');
    expect(getPath(source, 'clip.cropping.mode'), 'window');
    expect(getPath(source, 'project.name'), '原始项目');
    expect(getPath(source, 'master.bookends.intro_path'), '原始片头');
  });

  test('master/subtitle 非 object 时拒绝,clip 类型不由投影兼容校验', () {
    for (final invalid in [0, 'legacy', null, <dynamic>[]]) {
      expect(
        () => normalizeVisibleConfig(<String, dynamic>{'master': invalid}),
        throwsA(isA<VisibleConfigException>().having(
            (e) => e.message, 'message', 'master 必须是 object')),
      );
      expect(
        () => normalizeVisibleConfig(<String, dynamic>{'subtitle': invalid}),
        throwsA(isA<VisibleConfigException>().having(
            (e) => e.message, 'message', 'subtitle 必须是 object')),
      );
    }
    expect(normalizeVisibleConfig({'clip': 'legacy'}), {'clip': 'legacy'});
  });

  test('ConfigHistEntry 反序列化', () {
    final e = ConfigHistEntry.fromJson({'version': 7, 'saved_at': 1756700000});
    expect(e.version, 7);
    expect(e.savedAt, 1756700000);
  });
}
