import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_ui/models.dart';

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

  test('LicenseStatus 试用态标签', () {
    expect(LicenseStatus.trial.planLabel, '试用版');
    expect(const LicenseStatus('pro', 5, 3, '2027-08').planLabel, '专业版');
  });

  test('字段定义覆盖:六个配置页 53 个字段 + 运行页 2 个 = Go Config 55 个叶子键', () {
    final total = configPages.fold<int>(
        0, (s, p) => s + p.groups.fold(0, (a, g) => a + g.fields.length));
    expect(total, 53);
    expect(runFields.length, 2);
    expect(configPages.map((p) => p.navId),
        ['project', 'concat', 'clip', 'dedup', 'texts', 'encode']);
  });
}
