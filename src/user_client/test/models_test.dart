import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/modes/traditional/app_shell.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';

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

  test('EngineEvent 反序列化', () {
    final ev = EngineEvent.fromJson(
        {'type': 'task_progress', 'taskId': 3, 'pct': 0.62, 'msg': '', 'ts': '14:32:07'});
    expect(ev.type, 'task_progress');
    expect(ev.taskId, 3);
    expect(ev.pct, 0.62);
    expect(ev.stageId, '');
    expect(ev.overallPct, isNull);

    final highlight = EngineEvent.fromJson({
      'type': 'stage_progress',
      'pct': -1,
      'stageId': 'traditional_generate',
      'overallPct': 0.75,
    });
    expect(highlight.stageId, 'traditional_generate');
    expect(highlight.overallPct, 0.75);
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

  test('字段定义覆盖:前段合并六叶并保持混合所有权', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 53);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configPages.map((p) => p.navId),
        ['master', 'highlight', 'overlay', 'encoding', 'spec']);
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
    final master = configPages.singleWhere((p) => p.navId == 'master');
    expect(master.serverManaged, isFalse);
    expect(master.groups.map((g) => g.title),
        ['拼接', '重叠检测', '裁剪', '片头片尾拼接']);
    expect(master.groups.map((g) => g.section), ['', '', '取段', '拼接']);
    expect(master.groups.map((g) => g.serverManaged),
        [true, true, false, false]);
    final masterKeys =
        master.groups.expand((g) => g.fields).map((f) => f.key);
    expect(masterKeys, [
      'master.assembly.target_duration_sec',
      'master.assembly.minimum_overlap_sec',
      'master.overlap_detection.window_sec',
      'master.overlap_detection.sample_fps',
      'master.overlap_detection.hash_size',
      'master.overlap_detection.max_hamming_distance',
      ...localMasterFieldPaths,
    ]);
    expect(masterKeys, isNot(contains('master.cropping.max_head_trim_sec')));
    expect(masterKeys, isNot(contains('master.transition.probability')));
    expect(masterKeys, isNot(contains('master.avoid_bad_frames')));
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
    expect(kEnabledConfigNavIds, {'master', 'overlay', 'highlight'});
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
    expect(navConfigVisible.map((i) => i.id), ['master', 'highlight', 'overlay']);
    expect(navConfig.map((i) => i.id), isNot(contains('clip')));
    expect(versionsNavVisible(const {}), isFalse);
    expect(versionsNavVisible(const {kVersionsNavEnv: '0'}), isFalse);
    expect(versionsNavVisible(const {kVersionsNavEnv: '1'}), isTrue);
    expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).map((i) => i.id),
        ['master', 'highlight', 'overlay', 'versions']);
    expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).last.label, '版本管理');
    expect(visibleConfigTopKeys, kEnabledConfigNavIds);
    expect(visibleConfigTopKeys, {'master', 'overlay', 'highlight'});
    expect(resolveTraditionalNavId('clip'), 'master');
    expect(resolveTraditionalNavId('master'), 'master');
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
        }),
        isNull);
    expect(validateVisibleConfig({'overlay': {}}), isNull);
    expect(validateVisibleConfig({'master': {}}), isNull);
    expect(validateVisibleConfig({'master': {}, 'dedup': {}}), isNotNull);
    expect(validateVisibleConfig({'clip': {}}), isNotNull);
    expect(validateVisibleConfig({'concat': {}}), isNotNull);
    expect(validateVisibleConfig({}), isNotNull);
    expect(validateVisibleConfig({'master': 'x'}), isNotNull);
  });

  test('旧 clip 原始 JSON 副本只迁六叶,保留显式值且幂等', () {
    final legacy = <String, dynamic>{
      'project': '保留在历史原始输入',
      'clip': {
        'cropping': {
          'mode': 'window',
          'window_duration_sec': {'min': 0, 'max': 0},
          'max_head_trim_sec': 9,
          'shuffle_segment_count': {'min': 6, 'max': 12},
        },
        'bookends': {
          'intro_enabled': false,
          'intro_path': '',
          'outro_enabled': false,
          'outro_path': '',
        },
        'avoid_bad_frames': true,
        'transition': {'probability': 1},
      },
      'master': {
        'assembly': {'target_duration_sec': 900},
        'overlap_detection': {'window_sec': 8},
        'scene_threshold': 0.3,
      },
      'overlay': {
        'top_band': {'enabled': false}
      },
    };
    final before = jsonEncode(legacy);
    final migrated = normalizeVisibleConfig(legacy);
    expect(jsonEncode(legacy), before, reason: '不得修改历史原始对象');
    expect(migrated['clip'], isNull);
    expect(migrated['master'], {
      'cropping': {
        'mode': 'window',
        'window_duration_sec': {'min': 0, 'max': 0},
      },
      'bookends': {
        'intro_enabled': false,
        'intro_path': '',
        'outro_enabled': false,
        'outro_path': '',
      },
    });
    expect(getPath(migrated, 'master.assembly'), isNull);
    expect(getPath(migrated, 'master.overlap_detection'), isNull);
    expect(getPath(migrated, 'master.cropping.max_head_trim_sec'), isNull);
    expect(getPath(migrated, 'master.transition'), isNull);
    expect(getPath(migrated, 'master.avoid_bad_frames'), isNull);
    expect(getPath(migrated, 'overlay.top_band.enabled'), isFalse);
    expect(migrated['project'], '保留在历史原始输入');
    expect(normalizeVisibleConfig(migrated), migrated);
  });

  test('六叶新旧路径同时存在时报告完整冲突路径', () {
    for (final newPath in localMasterFieldPaths) {
      final oldPath = 'clip.${newPath.substring('master.'.length)}';
      final input = <String, dynamic>{};
      setPath(input, oldPath, false);
      setPath(input, newPath, true);
      expect(
        () => normalizeVisibleConfig(input),
        throwsA(isA<VisibleConfigMigrationException>().having(
            (e) => e.message, 'message',
            allOf(contains(oldPath), contains(newPath)))),
      );
    }
  });

  test('新旧六叶不重叠时合并,旧域非 object 时拒绝迁移', () {
    final merged = normalizeVisibleConfig({
      'clip': {
        'cropping': {
          'mode': 'shuffle',
          'window_duration_sec': {'min': 60, 'max': 120},
        },
      },
      'master': {
        'bookends': {
          'intro_enabled': false,
          'intro_path': '',
          'outro_enabled': false,
          'outro_path': '',
        },
      },
    });
    expect(getPath(merged, 'master.cropping.mode'), 'shuffle');
    expect(getPath(merged, 'master.cropping.window_duration_sec'),
        {'min': 60, 'max': 120});
    expect(getPath(merged, 'master.bookends.intro_enabled'), isFalse);
    expect(getPath(merged, 'master.bookends.outro_path'), '');
    expect(
      () => normalizeVisibleConfig({'clip': 'legacy'}),
      throwsA(isA<VisibleConfigMigrationException>().having(
          (e) => e.message, 'message', contains('clip 必须是 object'))),
    );
    expect(
      () => normalizeVisibleConfig({'master': 0}),
      throwsA(isA<VisibleConfigMigrationException>().having(
          (e) => e.message, 'message', contains('master 必须是 object'))),
    );
  });

  test('ConfigHistEntry 反序列化', () {
    final e = ConfigHistEntry.fromJson({'version': 7, 'saved_at': 1756700000});
    expect(e.version, 7);
    expect(e.savedAt, 1756700000);
  });
}
