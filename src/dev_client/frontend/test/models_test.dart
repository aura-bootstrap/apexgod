import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_dev_client/models.dart';

void main() {
  test('getPath/setPath 嵌套读写', () {
    final cfg = <String, dynamic>{
      'concat': {'target_length': 900.0},
      'params': {'pixel_shift': {'min': 1.0, 'max': 2.0}},
    };
    expect(getPath(cfg, 'concat.target_length'), 900.0);
    expect(getPath(cfg, 'params.pixel_shift.min'), 1.0);
    expect(getPath(cfg, 'missing.path'), isNull);
    setPath(cfg, 'encode.codec', 'libx264');
    expect(getPath(cfg, 'encode.codec'), 'libx264');
    setPath(cfg, 'params.pixel_shift.max', 3.0);
    expect(getPath(cfg, 'params.pixel_shift.max'), 3.0);
  });

  test('EngineEvent 反序列化', () {
    final ev = EngineEvent.fromJson(
        {'type': 'task_progress', 'taskId': 3, 'pct': 0.62, 'msg': '', 'ts': '14:32:07'});
    expect(ev.type, 'task_progress');
    expect(ev.taskId, 3);
    expect(ev.pct, 0.62);
  });

  test('字段定义覆盖:七个配置页 81 个字段,并发/编码各带自动开关', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 81);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configTopKeys, contains('concurrency'));
    expect(configTopKeys, isNot(contains('workers')));
    expect(configPages.map((p) => p.navId),
        ['concat', 'clip', 'dedup', 'texts', 'encode', 'spec', 'concurrency']);
    final clip = configPages.singleWhere((p) => p.navId == 'clip');
    expect(clip.groups.expand((g) => g.fields).map((f) => f.key), [
      'clip.mode',
      'clip.target_min',
      'clip.head_trim_max',
      'clip.shuffle_segments'
    ]);
    final range = clip.groups
        .expand((g) => g.fields)
        .singleWhere((f) => f.key == 'clip.target_min');
    expect(range.rangeMaxKey, 'clip.target_max');
    expect(range.rangeInteger, isTrue);
    expect(range.expandableRange, isTrue);
    final texts = configPages.singleWhere((p) => p.navId == 'texts');
    final textKeys = texts.groups.expand((g) => g.fields).map((f) => f.key);
    expect(textKeys,
        containsAll(['params.band_top_enable', 'params.band_bottom_enable']));
    // 四分组固定顺序:上色带/下色带/标题/滚动字幕;四个文字层开关齐备
    expect(texts.groups.map((g) => g.title), ['上色带', '下色带', '标题', '滚动字幕']);
    expect(
        textKeys,
        containsAll([
          'params.top_title_enable',
          'params.bottom_title_enable',
          'params.top_scroll_enable',
          'params.bottom_scroll_enable',
        ]));
    final dedup = configPages.singleWhere((p) => p.navId == 'dedup');
    expect(dedup.groups.expand((g) => g.fields).map((f) => f.key),
        isNot(contains('params.band_top_enable')));
    final encode = configPages.singleWhere((p) => p.navId == 'encode');
    expect(encode.groups.expand((g) => g.fields).map((f) => f.key), [
      'encode.auto_encode',
      'encode.codec',
      'encode.preset',
      'encode.timeout',
      'encode.gpu_chain',
    ]);
    final spec = configPages.singleWhere((p) => p.navId == 'spec');
    expect(spec.groups.expand((g) => g.fields).map((f) => f.key), [
      'spec.bitrate',
      'spec.maxrate',
      'spec.bufsize',
      'spec.audio_bitrate',
      'spec.audio_sample_rate',
      'spec.min_size_mb',
    ]);
    final concurrency = configPages.singleWhere((p) => p.navId == 'concurrency');
    expect(concurrency.groups.expand((g) => g.fields).map((f) => f.key), [
      'concurrency.auto_concurrency',
      'concurrency.task_workers',
      'concurrency.version_workers',
      'concurrency.ffmpeg_decoder_threads',
      'concurrency.ffmpeg_filter_threads',
      'concurrency.ffmpeg_filter_complex_threads',
      'concurrency.ffmpeg_encoder_threads',
    ]);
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
