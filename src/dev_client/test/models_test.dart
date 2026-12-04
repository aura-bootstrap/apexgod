import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'highlight_center_snapshot_test.dart' show policyJson;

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

  test('最新完整配置为七域且旧六域只读兼容、保留额外顶层配置', () {
    final valid = <String, dynamic>{
      for (final key in configSchemaDomains) key: <String, dynamic>{},
    };
    expect(configSchemaDomains, {
      'master', 'dedup', 'overlay', 'encoding', 'spec', 'concurrency', 'subtitle',
    });
    expect(validateSixDomainConfig(valid), isNull);
    expect(validateSixDomainConfig({...valid, 'clip': <String, dynamic>{}}), isNull);
    final legacy = <String, dynamic>{...valid}..remove('subtitle');
    expect(validateSixDomainConfig(legacy), isNull);
    final missing = <String, dynamic>{...valid}..remove('spec');
    expect(validateSixDomainConfig(missing), contains('配置缺少六域:spec'));
  });

  test('配置页说明与运行时参数版本语义一致', () {
    for (final page in configPages) {
      expect(page.subtitle, isNot(contains('随任务快照固化')));
    }
    expect(configPages.singleWhere((p) => p.navId == 'master').subtitle,
        contains('按本地参数库版本执行'));
    expect(configPages.singleWhere((p) => p.navId == 'dedup').subtitle,
        contains('按本地参数库版本执行'));
  });

  test('部分完成状态有独立中文标签，零产出按失败展示', () {
    final task = TaskInfo.fromJson(const {
      'id': 1, 'status': 'partial', 'done': 1, 'target': 2,
    });
    expect(task.statusLabel, '部分完成');
    expect(task.partialWithOutput, isTrue);
    final zero = TaskInfo.fromJson(const {'id': 2, 'status': 'partial'});
    expect(zero.statusLabel, '失败');
    expect(zero.zeroOutputPartial, isTrue);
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

  test('字段定义覆盖:七个配置页 176 个字段,字幕规范树允许 mode 二级叶', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 176);
    final fields = configPages
        .expand((page) => page.groups)
        .expand((group) => group.fields)
        .toList();
    for (final page in configPages) {
      for (final group in page.groups) {
        expect(group.fields, isNotEmpty, reason: '${page.navId}/${group.title} 空栏目');
        for (final field in group.fields) {
          final parts = field.key.split('.');
          if (field.key == 'subtitle.mode') {
            expect(parts, hasLength(2));
            expect(page.navId, 'subtitle');
          } else {
            expect(parts, hasLength(3), reason: '${field.key} 必须严格三级');
            expect(parts.first,
                field.key.startsWith('subtitle.') ? 'subtitle' : page.navId,
                reason: '${field.key} 页面/配置域归属');
          }
        }
        expect(group.fields.map((field) => field.key.split('.')[1]).toSet(),
            hasLength(1), reason: '${page.navId}/${group.title} 必须同一栏目对象');
      }
    }
    expect(fields.any((field) => field.key.endsWith('.min')), isFalse);
    expect(fields.any((field) => field.key.endsWith('.max')), isFalse);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configTopKeys, contains('concurrency'));
    expect(configTopKeys, isNot(contains('workers')));
    expect(configTopKeys, isNot(contains('clip')));
    expect(configPages.map((p) => p.navId),
        ['master', 'dedup', 'overlay', 'encoding', 'spec', 'subtitle', 'concurrency']);
    final master = configPages.singleWhere((p) => p.navId == 'master');
    expect(master.title, '前段');
    expect(master.groups.map((g) => g.title), [
      '拼接', '重叠检测', '裁剪', '镜头吸附', '帧缺陷避开', '片头片尾拼接', '段间转场',
    ]);
    expect(master.groups.map((g) => g.section),
        ['', '', '取段', '取段', '取段', '拼接', '拼接']);
    expect(master.groups.skip(2).expand((g) => g.fields).map((f) => f.key), [
      'master.cropping.mode',
      'master.cropping.window_duration_sec',
      'master.cropping.max_head_trim_sec',
      'master.cropping.shuffle_segment_count',
      'master.cropping.micro_segment_count',
      'master.shot_alignment.shuffle_align_shot',
      'master.shot_alignment.scene_threshold',
      'master.bad_frame_avoidance.avoid_bad_frames',
      'master.bad_frame_avoidance.black_min_dur',
      'master.bad_frame_avoidance.black_pix_th',
      'master.bad_frame_avoidance.freeze_min_dur',
      'master.bad_frame_avoidance.seg_black_budget',
      'master.bookends.intro_enabled',
      'master.bookends.intro_path',
      'master.bookends.outro_enabled',
      'master.bookends.outro_path',
      'master.transition.probability',
      'master.transition.kind',
      'master.transition.frames',
    ]);
    final range = master.groups
        .expand((g) => g.fields)
        .singleWhere((f) => f.key == 'master.cropping.window_duration_sec');
    expect(range.kind, FieldKind.range);
    expect(range.rangeInteger, isTrue);
    expect(range.expandableRange, isTrue);
    final texts = configPages.singleWhere((p) => p.navId == 'overlay');
    expect(texts.title, '蒙版');
    final textKeys = texts.groups.expand((g) => g.fields).map((f) => f.key);
    expect(textKeys,
        containsAll(['overlay.top_band.enabled', 'overlay.bottom_band.enabled']));
    // 模板融合独立分组；四个文字层开关齐备
    expect(texts.groups.map((g) => g.title), ['模板融合', '上色带', '下色带', '标题', '滚动字幕']);
    expect(
        textKeys,
        containsAll([
          'overlay.title.top_enabled',
          'overlay.title.bottom_enabled',
          'overlay.scrolling_text.top_enabled',
          'overlay.scrolling_text.bottom_enabled',
        ]));
    final dedup = configPages.singleWhere((p) => p.navId == 'dedup');
    final dedupFields = dedup.groups.expand((g) => g.fields).toList();
    expect(dedupFields.length, 79);
    expect(dedupFields.map((f) => f.key),
        isNot(contains('overlay.top_band.enabled')));
    final fps = dedupFields.indexWhere((f) => f.key == 'dedup.temporal_processing.frame_rate_candidates_fps');
    expect(dedupFields.sublist(fps + 1, fps + 6).map((f) => f.key), [
      'dedup.temporal_processing.interpolation_probability',
      'dedup.temporal_processing.interpolation_mode',
      'dedup.temporal_processing.black_frame_ratio',
      'dedup.temporal_processing.drop_probability',
      'dedup.temporal_processing.drop_candidates_fps',
    ]);
    final mode = dedupFields
        .singleWhere((f) => f.key == 'dedup.temporal_processing.interpolation_mode');
    expect(mode.kind, FieldKind.dropdown);
    expect(mode.options, ['linear', 'blend', 'duplicate', 'black']);
    expect(mode.optionLabels, {
      'linear': '线性插值',
      'blend': '帧混合插值',
      'duplicate': '重复帧插值',
      'black': '黑屏帧插值',
    });
    final geometry = dedup.groups.singleWhere((g) => g.title == '几何变换');
    expect(geometry.fields.map((f) => f.key), containsAll([
      'dedup.geometry_transform.drift_amplitude_px',
      'dedup.geometry_transform.drift_speed_px_per_sec',
      'dedup.geometry_transform.drift_path',
      'dedup.geometry_transform.zoom_keyframe_ratio',
      'dedup.geometry_transform.zoom_ease',
    ]));
    final driftPath =
        geometry.fields.singleWhere((f) => f.key == 'dedup.geometry_transform.drift_path');
    expect(driftPath.kind, FieldKind.dropdown);
    expect(driftPath.options, ['lissajous', 'random_walk', 'linear']);
    final zoomEase =
        geometry.fields.singleWhere((f) => f.key == 'dedup.geometry_transform.zoom_ease');
    expect(zoomEase.kind, FieldKind.dropdown);
    expect(zoomEase.options, ['sine', 'linear', 'ease_in_out']);
    final softGlow = dedup.groups.singleWhere((g) => g.title == '分层柔光');
    expect(softGlow.fields.map((f) => f.key), [
      'dedup.soft_glow.probability',
      'dedup.soft_glow.blend_mode',
      'dedup.soft_glow.opacity',
      'dedup.soft_glow.implementation',
      'dedup.soft_glow.sigma',
    ]);
    final blendMode =
        softGlow.fields.singleWhere((f) => f.key == 'dedup.soft_glow.blend_mode');
    expect(blendMode.kind, FieldKind.dropdown);
    expect(blendMode.options, ['softlight', 'overlay', 'screen']);
    final glowImpl =
        softGlow.fields.singleWhere((f) => f.key == 'dedup.soft_glow.implementation');
    expect(glowImpl.kind, FieldKind.dropdown);
    expect(glowImpl.options, ['tblend', 'gblur']);
    final encode = configPages.singleWhere((p) => p.navId == 'encoding');
    expect(encode.groups.expand((g) => g.fields).map((f) => f.key), [
      'encoding.automatic_encoding.enabled',
      'encoding.encoder.codec',
      'encoding.encoder.preset',
      'encoding.encoder.timeout_sec',
      'encoding.gpu_color_pipeline.enabled',
    ]);
    final spec = configPages.singleWhere((p) => p.navId == 'spec');
    final specKeys = spec.groups.expand((g) => g.fields).map((f) => f.key).toList();
    expect(specKeys, [
      'spec.output_spec.video_target_bitrate',
      'spec.output_spec.video_max_bitrate',
      'spec.output_spec.video_buffer_size',
      'spec.output_spec.audio_bitrate',
      'spec.output_spec.audio_sample_rate_hz',
      'spec.output_spec.minimum_file_size_mb',
    ]);
    final subtitle = configPages.singleWhere((p) => p.navId == 'subtitle');
    final subtitleKeys =
        subtitle.groups.expand((g) => g.fields).map((f) => f.key);
    expect(subtitleKeys, [
      'subtitle.mode',
      'subtitle.detection.band_start',
      'subtitle.detection.scene_threshold',
      'subtitle.detection.close_gap',
      'subtitle.detection.edge_pad',
      'subtitle.detection.motion',
      'subtitle.detection.alpha',
      'subtitle.detection.grain',
      'subtitle.text.conversion',
      'subtitle.text.rewrite',
      'subtitle.style.override_font',
      'subtitle.style.font_file',
      'subtitle.style.font_size',
      'subtitle.style.max_lines',
      'subtitle.style.bottom_margin',
      'subtitle.style.outline',
      'subtitle.style.shadow',
      'subtitle.output.write_srt',
      'subtitle.output.write_ass',
      'subtitle.output.burn_in',
      'subtitle.output.verify',
      'subtitle.output.crf',
    ]);
    expect(configTopKeys, contains('subtitle'));
    final concurrency = configPages.singleWhere((p) => p.navId == 'concurrency');
    final concurrencyFields = concurrency.groups.expand((g) => g.fields).toList();
    expect(concurrencyFields.map((f) => f.key), [
      'concurrency.automatic_concurrency.enabled',
      'concurrency.task_scheduling.worker_count',
      'concurrency.task_scheduling.versions_per_task',
      'concurrency.ffmpeg_threads.decoder_threads',
      'concurrency.ffmpeg_threads.filter_threads',
      'concurrency.ffmpeg_threads.complex_filter_threads',
      'concurrency.ffmpeg_threads.encoder_threads',
    ]);
    for (final field in concurrencyFields.where((f) => f.kind == FieldKind.integer)) {
      expect(field.hardMin, 1, reason: field.key);
      expect(field.hardMax, 64, reason: field.key);
    }
  });

  test('字幕完整默认值、显式值与值域校验不改名不平铺', () {
    final root = <String, dynamic>{'subtitle': subtitleDefaults};
    expect(validateSubtitleTree(root), isNull);
    expect(getPath(root, 'subtitle.mode'), 'off');
    expect(getPath(root, 'subtitle.detection.band_start'), 0.58);
    expect(getPath(root, 'subtitle.text.conversion'), 'none');
    expect(getPath(root, 'subtitle.text.rewrite'), isFalse);
    expect(getPath(root, 'subtitle.style.override_font'), isFalse);
    expect(getPath(root, 'subtitle.style.font_size'), 0);
    expect(getPath(root, 'subtitle.output.crf'), 17);
    expect(fieldDisabled(root, 'subtitle.detection.motion'), isTrue);
    setPath(root, 'subtitle.mode', 'remove');
    expect(fieldDisabled(root, 'subtitle.detection.motion'), isFalse);
    expect(fieldDisabled(root, 'subtitle.text.rewrite'), isTrue);
    expect(fieldDisabled(root, 'subtitle.output.crf'), isFalse);
    setPath(root, 'subtitle.mode', 'remaster');
    expect(fieldDisabled(root, 'subtitle.text.rewrite'), isFalse);
    expect(fieldDisabled(root, 'subtitle.style.font_file'), isTrue);
    setPath(root, 'subtitle.style.override_font', true);
    expect(fieldDisabled(root, 'subtitle.style.font_file'), isFalse);
    expect(getPath(root, 'subtitle.text.conversion'), 'none');
    expect(getPath(root, 'subtitle.style.font_size'), 0);

    setPath(root, 'subtitle.detection.band_start', 0.49);
    expect(validateSubtitleTree(root), contains('band_start'));
    setPath(root, 'subtitle.detection.band_start', 0.58);
    setPath(root, 'subtitle.output.crf', 52);
    expect(validateSubtitleTree(root), contains('crf'));
    setPath(root, 'subtitle.output.crf', 0);
    setPath(root, 'subtitle.output.write_srt', false);
    expect(validateSubtitleTree(root), contains('remaster'));
    setPath(root, 'subtitle.style.font_file', '../secret.otf');
    expect(validateSubtitleTree(root), contains('font_file'));
  });

  test('字幕任务快照仅投影五叶，旧任务缺省 off 且显式 false/none 不丢', () {
    final legacy = TaskInfo.fromJson(const {'id': 1, 'params_json': '{}'});
    expect(legacy.subtitle.mode, 'off');
    expect(legacy.subtitle.conversion, 'none');
    expect(legacy.subtitle.rewrite, isFalse);
    final task = TaskInfo.fromJson({
      'id': 2,
      'params_json': jsonEncode({
        'subtitle': {
          'mode': 'remaster',
          'detection': {'motion': false},
          'text': {'conversion': 'none', 'rewrite': false},
          'style': {
            'override_font': false,
            'font_file': 'TaskFont.otf',
            'font_size': 0,
          },
          'output': {'crf': 0},
        },
      }),
    });
    expect(task.subtitle.mode, 'remaster');
    expect(task.subtitle.conversion, 'none');
    expect(task.subtitle.rewrite, isFalse);
    expect(task.subtitle.overrideFont, isFalse);
    expect(task.subtitle.fontFile, 'TaskFont.otf');
    expect(task.subtitle.toCreateOverlay(), {
      'mode': 'remaster',
      'text': {'conversion': 'none', 'rewrite': false},
      'style': {'override_font': false, 'font_file': 'TaskFont.otf'},
    });
    expect(jsonEncode(task.subtitle.toCreateOverlay()), isNot(contains('detection')));
    expect(jsonEncode(task.subtitle.toCreateOverlay()), isNot(contains('output')));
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
    // 空/坏 episode_files → 自动识别模式
    expect(TaskInfo.fromJson(const {}).manual, isFalse);
    expect(TaskInfo.fromJson(const {'episode_files': '不是JSON'}).modeLabel,
        '自动识别');
    expect(TaskInfo.fromJson(const {}).taskMode, 'standard');
    expect(TaskInfo.fromJson(const {}).taskModeLabel, '前段切片');

    final zero = TaskInfo.fromJson(const {
      'task_mode': 'highlight',
      'target': 10,
      'done': 0,
      'planned_total': 0,
    });
    expect(zero.taskModeLabel, '高光切片');
    expect(zero.plannedTotal, 0);
    expect(zero.displayTotal, 0);
    expect(zero.progress, 0);
    final partial = TaskInfo.fromJson(const {
      'task_mode': 'highlight',
      'target': 10,
      'done': 1,
      'planned_total': 2,
    });
    expect(partial.progress, 0.5);
  });

  test('传统创建请求:普通/高光均只冻结字幕五叶且保留 false/none', () async {
    final bodies = <Map<String, dynamic>>[];
    final client = EngineClient(httpClient: MockClient((request) async {
      expect(request.method, 'POST');
      expect(request.url.path, '/api/tasks');
      bodies.add(jsonDecode(request.body) as Map<String, dynamic>);
      return http.Response(jsonEncode({'task': const {'id': 1}}), 200);
    }));
    client.attach('http://127.0.0.1:34567', 'token');
    addTearDown(client.dispose);
    await client.createTask(
      srcDir: r'W:\src',
      target: 3,
      subtitle: const SubtitleTaskSnapshot(
        mode: 'remaster',
        conversion: 'none',
        rewrite: false,
        overrideFont: false,
        fontFile: 'TaskFont.otf',
      ),
    );
    await client.createTask(
      srcDir: r'W:\src',
      target: 3,
      taskMode: 'highlight',
      subtitle: const SubtitleTaskSnapshot(
        mode: 'remove',
        conversion: 'none',
        rewrite: false,
        overrideFont: false,
        fontFile: 'TaskFont.otf',
      ),
    );
    expect(bodies[0].containsKey('task_mode'), isFalse);
    expect(bodies[1]['task_mode'], 'highlight');
    for (final (index, mode) in const ['remaster', 'remove'].indexed) {
      expect(bodies[index]['subtitle'], {
        'mode': mode,
        'text': {'conversion': 'none', 'rewrite': false},
        'style': {'override_font': false, 'font_file': 'TaskFont.otf'},
      });
      expect(jsonEncode(bodies[index]['subtitle']), isNot(contains('detection')));
      expect(jsonEncode(bodies[index]['subtitle']), isNot(contains('output')));
      expect(jsonEncode(bodies[index]['subtitle']), isNot(contains('font_size')));
    }
  });

  test('高光任务只从 params_json 快照投影身份分类,历史执行档一律只读 legacy', () {
    Map<String, dynamic> legacy(
      String execution,
      String route,
      String provider, {
      bool vision = false,
    }) =>
        {
          'version': 12,
          'analysis_chain': 'audio_text_v1',
          'audio_feature_schema': 'audio_features_v1',
          'prompt_version': 'audio_text_prompt_v1',
          'model_execution': execution,
          'score_route': route,
          'scoring': {
            'provider': provider,
            'base_url': execution == 'local'
                ? 'http://127.0.0.1:11434/v1'
                : 'https://ark.cn-beijing.volces.com/api/v3',
            'model': 'explicit-model',
            'timeout_sec': 120,
            'vision_enabled': false,
          },
          if (vision)
            'local_vision': {
              'enabled': true,
              'base_url': 'http://[::1]:11434/v1',
              'model': 'llava:latest',
              'timeout_sec': 90,
            },
        };

    // 身份矩阵已删除:local/cloud、视觉开关与矛盾组合都不再判 ambiguous,
    // 一律只读 legacy,续跑拒绝由引擎稳定码承担。
    for (final identity in [
      ('local', 'loopback', 'local', true),
      ('cloud', 'direct', 'volcano', false),
      ('cloud', 'direct', 'volcano', true),
      ('local', 'direct', 'volcano', false),
    ]) {
      final task = TaskInfo.fromJson({
        'id': 1,
        'task_mode': 'highlight',
        'params_json': jsonEncode({
          'highlight': legacy(identity.$1, identity.$2, identity.$3,
              vision: identity.$4),
        }),
      });
      expect(task.highlightExecution!.isLegacy, isTrue, reason: '$identity');
      expect(task.highlightExecution!.isAmbiguous, isFalse, reason: '$identity');
      expect(task.highlightExecution!.version, 12);
      expect(task.highlightExecution?.isAmbiguous ?? false, isFalse, reason: '$identity');
    }

    final center = TaskInfo.fromJson({
      'id': 2,
      'task_mode': 'highlight',
      'params_json': jsonEncode({
        'highlight_center_execution': {
          'schema': 2,
          'model_execution': 'center',
          'score_route': 'center',
          'analysis_chain': 'audio_text_stream_v1',
          'audio_feature_schema': 'audio_features_v1',
          'prompt_version': 'audio_text_prompt_v1',
          'vision_enabled': false,
          'export': {'duration_sec': 37, ...policyJson()},
        },
      }),
    });
    expect(center.highlightExecution!.isCenter, isTrue);
    expect(center.highlightExecution!.frozenExport?.durationSec, 37);
    expect(center.highlightExecution?.isAmbiguous ?? false, isFalse);

    // 缺快照与坏快照仍判 ambiguous:不能拿当前全局配置顶替。
    expect(TaskInfo.fromJson(const {'task_mode': 'highlight'})
        .highlightExecution?.isAmbiguous ?? false, isTrue);
    expect(TaskInfo.fromJson({
      'task_mode': 'highlight',
      'params_json': jsonEncode({'highlight': 'not-a-map'}),
    }).highlightExecution?.isAmbiguous ?? false, isTrue);
  });

  test('fake 后端:普通/高光创建续跑冻结字幕快照，续跑 body 为空对象', () async {
    var nextId = 0;
    final tasks = <int, Map<String, dynamic>>{};
    final createBodies = <Map<String, dynamic>>[];
    final runBodies = <String>[];

    Map<String, dynamic> centerSnapshot() => {
          'schema': 2,
          'model_execution': 'center',
          'score_route': 'center',
          'analysis_chain': 'audio_text_stream_v1',
          'audio_feature_schema': 'audio_features_v1',
          'prompt_version': 'audio_text_prompt_v1',
          'vision_enabled': false,
          'export': {'duration_sec': 37, ...policyJson()},
        };

    final client = EngineClient(httpClient: MockClient((request) async {
      if (request.method == 'POST' && request.url.path == '/api/tasks') {
        final body = jsonDecode(request.body) as Map<String, dynamic>;
        createBodies.add(body);
        final id = ++nextId;
        final highlight = body['task_mode'] == 'highlight';
        final task = <String, dynamic>{
          'id': id,
          'name': body['name'],
          'status': 'created',
          'target': body['target'],
          'task_mode': highlight ? 'highlight' : 'standard',
          'params_json': jsonEncode({
            if (highlight) 'highlight_center_execution': centerSnapshot(),
            'subtitle': body['subtitle'],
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

    final first = await client.createTask(
      name: 'center-a',
      srcDir: r'W:\src',
      target: 2,
      taskMode: 'highlight',
      subtitle: const SubtitleTaskSnapshot(
        mode: 'remaster',
        conversion: 'none',
        rewrite: false,
        overrideFont: false,
        fontFile: 'TaskFont.otf',
      ),
    );
    expect(first.highlightExecution!.isCenter, isTrue);
    expect(await client.runTask(first.id), 'started');
    final resumedFirst = await client.taskDetail(first.id);
    expect(resumedFirst.highlightExecution!.isCenter, isTrue);
    expect(resumedFirst.highlightExecution!.frozenExport?.durationSec,
        first.highlightExecution!.frozenExport?.durationSec);
    expect(resumedFirst.highlightExecution!.analysisChain,
        first.highlightExecution!.analysisChain);
    expect(resumedFirst.subtitle.toCreateOverlay(), first.subtitle.toCreateOverlay());
    expect(resumedFirst.subtitle.mode, 'remaster');
    expect(resumedFirst.subtitle.conversion, 'none');
    expect(resumedFirst.subtitle.rewrite, isFalse);

    final second = await client.createTask(
      name: 'center-b',
      srcDir: r'W:\src',
      target: 2,
      taskMode: 'highlight',
      subtitle: const SubtitleTaskSnapshot(
        mode: 'remove',
        conversion: 'none',
        rewrite: false,
        overrideFont: false,
        fontFile: 'TaskFont.otf',
      ),
    );
    expect(second.highlightExecution!.isCenter, isTrue);
    expect(await client.runTask(second.id), 'started');
    final resumedSecond = await client.taskDetail(second.id);
    expect(resumedSecond.highlightExecution!.frozenExport?.durationSec,
        second.highlightExecution!.frozenExport?.durationSec);

    final ordinary = await client.createTask(
      srcDir: r'W:\src',
      target: 3,
      subtitle: const SubtitleTaskSnapshot(
        mode: 'remaster',
        conversion: 's2t',
        rewrite: true,
        overrideFont: true,
        fontFile: 'OtherFont.otf',
      ),
    );
    expect(ordinary.highlight, isFalse);
    expect(ordinary.highlightExecution, isNull);
    expect(ordinary.subtitle.fontFile, 'OtherFont.otf');
    expect(await client.runTask(ordinary.id), 'started');
    expect((await client.taskDetail(ordinary.id)).subtitle.toCreateOverlay(),
        ordinary.subtitle.toCreateOverlay());
    expect(createBodies[0]['task_mode'], 'highlight');
    expect(createBodies[1]['task_mode'], 'highlight');
    expect(createBodies[2].containsKey('task_mode'), isFalse);
    expect(createBodies[2].containsKey('highlight'), isFalse);
    expect(runBodies, everyElement('{}'));
  });
}
