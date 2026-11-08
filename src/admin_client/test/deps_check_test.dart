import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/deps_check.dart';
import 'package:fengshen_admin_client/work_mode.dart';

void main() {
  test('admin two modes keep engine and three evidence projections', () {
    for (final mode in WorkMode.values) {
      final ids = depsIdsFor(mode);
      expect(ids, ['engine', 'modelcenter', 'modelcomponents', 'modelweights']);
      expect(ids.toSet().length, ids.length);
      final rows = initialDepsRows(mode);
      expect(rows.every((row) => row.status == DepsStatus.checking), isTrue);
      for (final id in ids) {
        expect(depsLabel(id), isNot(id));
        expect(depsDescription(id), isNotEmpty);
      }
    }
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
