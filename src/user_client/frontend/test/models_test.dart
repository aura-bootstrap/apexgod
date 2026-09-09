import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/models.dart';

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

  test('CardkeyStatus 脱敏态与到期标签', () {
    const inactive = CardkeyStatus.inactive;
    expect(inactive.activated, isFalse);
    expect(inactive.expiresLabel, '');
    final ck = CardkeyStatus.fromJson({
      'activated': true,
      'card_key': 'ABCD-****-****-NPQR',
      'machine_hash': '01234567…',
      'expires_at': 1893456000, // 2030-01-01
      'param_version': 4,
    });
    expect(ck.activated, isTrue);
    expect(ck.cardKey, 'ABCD-****-****-NPQR');
    expect(ck.expiresLabel, '2030-01-01');
    expect(ck.paramVersion, 4);
  });

  test('字段定义覆盖:五个配置页 30 个可见字段,裁剪页仅截取区间', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 30);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configPages.map((p) => p.navId),
        ['concat', 'clip', 'texts', 'encode', 'concurrency']);
    final clip = configPages.singleWhere((p) => p.navId == 'clip');
    expect(clip.serverManaged, isFalse);
    expect(clip.groups.expand((g) => g.fields).map((f) => f.key),
        ['clip.target_min']);
    final texts = configPages.singleWhere((p) => p.navId == 'texts');
    expect(texts.groups.expand((g) => g.fields).map((f) => f.key),
        contains('params.band_enable'));
    expect(kEnabledConfigNavIds, {'clip', 'texts', 'encode', 'concurrency'});
    final enc = configPages.singleWhere((p) => p.navId == 'encode');
    expect(enc.groups.expand((g) => g.fields).map((f) => f.key), [
      'encode.auto_encode',
      'encode.codec',
      'encode.preset',
      'encode.bitrate',
      'encode.maxrate',
      'encode.bufsize',
      'encode.audio_bitrate',
      'encode.audio_sample_rate',
      'encode.timeout',
      'encode.min_size_mb',
      'encode.gpu_chain',
    ]);
    final conc = configPages.singleWhere((p) => p.navId == 'concurrency');
    expect(conc.groups.expand((g) => g.fields).map((f) => f.key), [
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
