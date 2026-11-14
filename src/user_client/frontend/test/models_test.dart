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

  test('字段定义覆盖:裁剪页开放模式并移除托管说明', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 66);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configPages.map((p) => p.navId),
        ['master', 'clip', 'highlight', 'overlay', 'encoding', 'spec']);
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
    final clip = configPages.singleWhere((p) => p.navId == 'clip');
    expect(clip.serverManaged, isFalse);
    expect(clip.groups.expand((g) => g.fields).map((f) => f.key), [
      'clip.cropping.mode',
      'clip.cropping.window_duration_sec',
      'clip.bookends.intro_enabled',
      'clip.bookends.intro_path',
      'clip.bookends.outro_enabled',
      'clip.bookends.outro_path',

    ]);
    expect(clip.groups.singleWhere((g) => g.title == '裁剪').serverManaged, isFalse);
    expect(clip.groups.map((g) => g.title), ['裁剪', '片头片尾拼接']);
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
    expect(kEnabledConfigNavIds, {'clip', 'overlay', 'highlight'});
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
    expect(tk.taskModeLabel, '普通切片');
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
    // 侧栏「配置」区 = 界面开启的配置页(clip/overlay)+ 高光页(独立 API,常显);
    // 版本管理入口默认隐藏,环境变量置 1 才显示
    expect(navConfigVisible.map((i) => i.id), ['highlight', 'clip', 'overlay']);
    expect(versionsNavVisible(const {}), isFalse);
    expect(versionsNavVisible(const {kVersionsNavEnv: '0'}), isFalse);
    expect(versionsNavVisible(const {kVersionsNavEnv: '1'}), isTrue);
    expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).map((i) => i.id),
        ['highlight', 'clip', 'overlay', 'versions']);
    expect(visibleConfigNav(const {kVersionsNavEnv: '1'}).last.label, '版本管理');
    // 可见配置域白名单必须与界面开启集一致(防漂移);高光可编辑子集并入通用覆盖域
    expect(visibleConfigTopKeys, kEnabledConfigNavIds);
    expect(visibleConfigTopKeys, {'clip', 'overlay', 'highlight'});
  });

  test('高光页=管理版可编辑子集 FieldDef 分组(剪辑页同款本地覆盖)', () {
    final page = configPages.firstWhere((p) => p.navId == 'highlight');
    expect(page.serverManaged, isFalse);
    expect(page.groups.map((g) => g.title),
        ['本地 Whisper 转写', '高光质量门槛', '候选窗口', '成片时长', '评分选择']);
    final keys = page.groups.expand((g) => g.fields).map((f) => f.key).toList();
    expect(keys, containsAll([
      'highlight.local.whisper_cli_path',
      'highlight.local.whisper_stream_cli_path',
      'highlight.local.whisper_model_path',
      'highlight.local.vad_model_path',
      'highlight.analysis.min_highlight_score',
      'highlight.analysis.min_completeness_score',
      'highlight.analysis.min_highlights_per_episode',
      'highlight.analysis.max_highlights_per_episode',
      'highlight.analysis.candidate_min_sec',
      'highlight.analysis.candidate_target_sec',
      'highlight.analysis.candidate_max_sec',
      'highlight.export.export_duration_seconds',
      'highlight.analysis.scoring_selection_disabled',
    ]));
    // 子集绝不暴露服务器完整 analysis 域(并发/流式/VAD 等仍由服务器托管);
    // 本机 Whisper/VAD 路径属 local 覆盖域,不在此限。
    final analysisKeys = keys.where((k) => k.startsWith('highlight.analysis.'));
    expect(analysisKeys.where((k) => k.contains('candidate_workers')), isEmpty);
    expect(analysisKeys.where((k) => k.contains('stream_')), isEmpty);
    expect(analysisKeys.where((k) => k.contains('vad_')), isEmpty);
    final export = page.groups.expand((g) => g.fields)
        .firstWhere((f) => f.key == 'highlight.export.export_duration_seconds');
    expect(export.kind, FieldKind.range);
    expect(export.rangeInteger, isTrue);
  });

  test('validateVisibleConfig 只接受界面配置域', () {
    expect(
        validateVisibleConfig({
          'clip': {
            'cropping': {'mode': ''}
          },
          'overlay': {
            'top_band': {'enabled': false}
          },
        }),
        isNull);
    // 仅含一个可见域也合法
    expect(validateVisibleConfig({'overlay': {}}), isNull);
    // 秘方域被拒(不进本地版本)
    expect(validateVisibleConfig({'master': {}}), isNotNull);
    expect(validateVisibleConfig({'clip': {}, 'dedup': {}}), isNotNull);
    // legacy 顶层键被拒
    expect(validateVisibleConfig({'concat': {}}), isNotNull);
    // 空 / 非 object 域被拒
    expect(validateVisibleConfig({}), isNotNull);
    expect(validateVisibleConfig({'clip': 'x'}), isNotNull);
  });

  test('ConfigHistEntry 反序列化', () {
    final e = ConfigHistEntry.fromJson({'version': 7, 'saved_at': 1756700000});
    expect(e.version, 7);
    expect(e.savedAt, 1756700000);
  });
}
