import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/deps_check.dart';

void main() {
  test('admin deps keep engine, three evidence projections and session', () {
    final ids = depsIdsFor();
    expect(ids, ['engine', 'modelcenter', 'modelcomponents', 'modelweights', 'session']);
    expect(ids.toSet().length, ids.length);
    final rows = initialDepsRows();
    expect(rows.every((row) => row.status == DepsStatus.checking), isTrue);
    for (final id in ids) {
      expect(depsLabel(id), isNot(id));
      expect(depsDescription(id), isNotEmpty);
    }
  });
  test('三中心分组固定:资源 engine / 模型三项 / 授权 session', () {
    final groups = depsGroupsFor();
    expect(groups.keys, DepsCenter.values);
    expect(groups[DepsCenter.resource], ['engine']);
    expect(groups[DepsCenter.model], ['modelcenter', 'modelcomponents', 'modelweights']);
    expect(groups[DepsCenter.license], ['session']);
    final flat = [for (final ids in groups.values) ...ids];
    expect(flat, depsIdsFor());
    expect(flat.toSet().length, flat.length);
    expect(depsLabel('session'), '管理会话');
    expect(depsDescription('session'), '登录态与记住令牌有效性');
  });
  test('unknown evidence never passes', () {
    expect(depsStatusFromWire(null), DepsStatus.fail);
    expect(depsStatusFromWire('unknown'), DepsStatus.fail);
    for (final id in ['modelcenter', 'modelcomponents', 'modelweights']) {
      final result = depsFrameFromSse(SseEvent('dep-result',
        '{"id":"$id","status":"degraded","detail":"未检查"}'))!;
      expect(result.id, id);
      expect(result.status, DepsStatus.degraded);
    }
  });
}