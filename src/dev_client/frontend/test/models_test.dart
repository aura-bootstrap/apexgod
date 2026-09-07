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

  test('字段定义覆盖:五个配置页 54 个字段 + 运行页 2 个 = 56(Go Config 共 61 叶,项目 5 字段由任务向导接管、env 4 字段引擎内置不进界面)', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 54);
    expect(runFields.length, 2);
    expect(configPages.map((p) => p.navId),
        ['concat', 'clip', 'dedup', 'texts', 'encode']);
    final texts = configPages.singleWhere((p) => p.navId == 'texts');
    expect(texts.groups.expand((g) => g.fields).map((f) => f.key),
        contains('params.band_enable'));
    final dedup = configPages.singleWhere((p) => p.navId == 'dedup');
    expect(dedup.groups.expand((g) => g.fields).map((f) => f.key),
        isNot(contains('params.band_enable')));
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
