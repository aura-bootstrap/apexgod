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

  test('字段定义覆盖:五个配置页 44 个可见字段,裁剪页仅截取区间', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 44);
    expect(runFields.map((f) => f.key), ['versions_per_process']);
    expect(configPages.map((p) => p.navId),
        ['concat', 'clip', 'texts', 'encode', 'spec']);
    final encode = configPages.singleWhere((p) => p.navId == 'encode');
    expect(encode.groups.expand((g) => g.fields).map((f) => f.key),
        ['encode.codec', 'encode.preset', 'encode.timeout']);
    final spec = configPages.singleWhere((p) => p.navId == 'spec');
    expect(spec.groups.expand((g) => g.fields).map((f) => f.key), [
      'spec.bitrate',
      'spec.maxrate',
      'spec.bufsize',
      'spec.audio_bitrate',
      'spec.audio_sample_rate',
      'spec.min_size_mb',
    ]);
    final clip = configPages.singleWhere((p) => p.navId == 'clip');
    expect(clip.serverManaged, isFalse);
    expect(clip.groups.expand((g) => g.fields).map((f) => f.key),
        ['clip.target_min']);
    final texts = configPages.singleWhere((p) => p.navId == 'texts');
    expect(texts.groups.expand((g) => g.fields).map((f) => f.key),
        containsAll(['params.band_top_enable', 'params.band_bottom_enable']));
    // 四分组固定顺序:上色带/下色带/标题/滚动字幕;四个文字层开关齐备
    expect(texts.groups.map((g) => g.title), ['上色带', '下色带', '标题', '滚动字幕']);
    expect(
        texts.groups.expand((g) => g.fields).map((f) => f.key),
        containsAll([
          'params.top_title_enable',
          'params.bottom_title_enable',
          'params.top_scroll_enable',
          'params.bottom_scroll_enable',
        ]));
    expect(kEnabledConfigNavIds, {'clip', 'texts'});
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
