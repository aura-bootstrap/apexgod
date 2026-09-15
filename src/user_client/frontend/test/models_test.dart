import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/models.dart';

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

  test('字段定义覆盖:五个配置页 50 个可见字段,裁剪页截取区间+托管转场组', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 55);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configPages.map((p) => p.navId),
        ['master', 'clip', 'overlay', 'encoding', 'spec']);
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
      'clip.cropping.window_duration_sec',
      'clip.transition.probability',
      'clip.transition.kind',
      'clip.transition.frames',
      'clip.cropping.micro_segment_count',
      'clip.shuffle_align_shot',
      'clip.scene_threshold',
      'clip.avoid_bad_frames',
      'clip.black_min_dur',
      'clip.black_pix_th',
      'clip.freeze_min_dur',
      'clip.seg_black_budget',
    ]);
    expect(clip.groups.singleWhere((g) => g.title == '裁剪').serverManaged, isFalse);
    expect(clip.groups.singleWhere((g) => g.title == '段间转场').serverManaged, isTrue);
    expect(clip.groups.singleWhere((g) => g.title == '时间轴微裁').serverManaged, isTrue);
    expect(clip.groups.singleWhere((g) => g.title == '镜头吸附').serverManaged, isTrue);
    expect(clip.groups.singleWhere((g) => g.title == '帧缺陷避开').serverManaged, isTrue);
    final texts = configPages.singleWhere((p) => p.navId == 'overlay');
    expect(texts.groups.expand((g) => g.fields).map((f) => f.key),
        containsAll(['overlay.top_band.enabled', 'overlay.bottom_band.enabled']));
    // 四分组固定顺序:上色带/下色带/标题/滚动字幕;四个文字层开关齐备
    expect(texts.groups.map((g) => g.title), ['上色带', '下色带', '标题', '滚动字幕']);
    expect(
        texts.groups.expand((g) => g.fields).map((f) => f.key),
        containsAll([
          'overlay.title.top_enabled',
          'overlay.title.bottom_enabled',
          'overlay.scrolling_text.top_enabled',
          'overlay.scrolling_text.bottom_enabled',
        ]));
    expect(kEnabledConfigNavIds, {'clip', 'overlay'});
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
  });
}
