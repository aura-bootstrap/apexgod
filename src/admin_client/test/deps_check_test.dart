import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/deps_check.dart';
import 'package:fengshen_admin_client/work_mode.dart';

void main() {
  test('admin two modes keep engine, three evidence projections and session', () {
    for (final mode in WorkMode.values) {
      final ids = depsIdsFor(mode);
      expect(ids, ['engine', 'modelcenter', 'modelcomponents', 'modelweights', 'session']);
      expect(ids.toSet().length, ids.length);
      final rows = initialDepsRows(mode);
      expect(rows.every((row) => row.status == DepsStatus.checking), isTrue);
      for (final id in ids) {
        expect(depsLabel(id), isNot(id));
        expect(depsDescription(id), isNotEmpty);
      }
    }
  });
  test('三中心分组固定:资源 engine / 模型三项 / 授权 session', () {
    for (final mode in WorkMode.values) {
      final groups = depsGroupsFor(mode);
      expect(groups.keys, DepsCenter.values);
      expect(groups[DepsCenter.resource], ['engine']);
      expect(groups[DepsCenter.model], ['modelcenter', 'modelcomponents', 'modelweights']);
      expect(groups[DepsCenter.license], ['session']);
      final flat = [for (final ids in groups.values) ...ids];
      expect(flat, depsIdsFor(mode));
      expect(flat.toSet().length, flat.length);
    }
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