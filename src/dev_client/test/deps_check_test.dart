import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_dev_client/deps_check.dart';
import 'package:fengshen_dev_client/work_mode.dart';

Future<List<SseEvent>> collect(Stream<String> chunks) async {
  final out = <SseEvent>[];
  await for (final event in parseSseChunks(chunks)) {
    out.add(event);
  }
  return out;
}

void main() {
  group('parseSseChunks(纯 SSE 解析,T3.26)', () {
    test('两个完整事件按空行派发,event/data 去一个前导空格', () async {
      final events = await collect(Stream.fromIterable([
        'event: dep-result\ndata: {"id":"ffmpeg","status":"pass","detail":""}\n\n',
        'event: done\ndata: {}\n\n',
      ]));
      expect(events, hasLength(2));
      expect(events[0].event, 'dep-result');
      expect(events[0].data, '{"id":"ffmpeg","status":"pass","detail":""}');
      expect(events[1].event, 'done');
      expect(events[1].data, '{}');
    });

    test('事件被切分到多个 chunk 仍跨缓冲正确重组', () async {
      final events = await collect(Stream.fromIterable([
        'event: dep',
        '-result\ndata: {"id":"ff',
        'mpeg","status":"pass"}\n',
        '\n',
      ]));
      expect(events, hasLength(1));
      expect(events.single.event, 'dep-result');
      expect(events.single.data, '{"id":"ffmpeg","status":"pass"}');
    });

    test('多条 data 行以换行拼接', () async {
      final events = await collect(Stream.fromIterable([
        'data: line1\ndata: line2\n\n',
      ]));
      expect(events, hasLength(1));
      expect(events.single.event, 'message'); // 缺 event 字段回落 message
      expect(events.single.data, 'line1\nline2');
    });

    test('注释行(: 开头)被忽略,空注释块不派发', () async {
      final events = await collect(Stream.fromIterable([
        ': keepalive\n\n',
        'event: done\ndata: {}\n\n',
      ]));
      expect(events, hasLength(1));
      expect(events.single.event, 'done');
    });

    test('CRLF 行尾:去掉 \\r 后正常派发', () async {
      final events = await collect(Stream.fromIterable([
        'event: done\r\ndata: {}\r\n\r\n',
      ]));
      expect(events, hasLength(1));
      expect(events.single.event, 'done');
      expect(events.single.data, '{}');
    });

    test('流结束时未遇空行收尾的尾事件按 SSE 规范丢弃', () async {
      // 引擎每个事件均以 \n\n 结束;此处无收尾空行 → 不派发,避免截断流伪造帧。
      final events = await collect(Stream.fromIterable([
        'event: done\ndata: {}',
      ]));
      expect(events, isEmpty);
    });

    test('仅去掉一个前导空格,多余空格保留', () async {
      final events = await collect(Stream.fromIterable([
        'data:  spaced\n\n',
      ]));
      expect(events.single.data, ' spaced');
    });
  });

  group('depsFrameFromSse(SSE → 帧映射)', () {
    test('dep-result 合法 JSON → result 帧', () {
      final frame = depsFrameFromSse(
        const SseEvent('dep-result', '{"id":"mask","status":"fail","detail":"缺少模板"}'),
      );
      expect(frame, isNotNull);
      expect(frame!.kind, DepsFrameKind.result);
      expect(frame.id, 'mask');
      expect(frame.status, DepsStatus.fail);
      expect(frame.detail, '缺少模板');
      expect(frame.isResult, isTrue);
    });

    test('dep-result 非法 JSON → error 帧', () {
      final frame = depsFrameFromSse(const SseEvent('dep-result', '{not json'));
      expect(frame, isNotNull);
      expect(frame!.kind, DepsFrameKind.error);
      expect(frame.isError, isTrue);
    });

    test('dep-result 非对象 JSON → error 帧(格式非法)', () {
      final frame = depsFrameFromSse(const SseEvent('dep-result', '42'));
      expect(frame, isNotNull);
      expect(frame!.kind, DepsFrameKind.error);
    });

    test('done → done 帧', () {
      final frame = depsFrameFromSse(const SseEvent('done', '{}'));
      expect(frame, isNotNull);
      expect(frame!.kind, DepsFrameKind.done);
      expect(frame.isDone, isTrue);
    });

    test('未知事件 → null(忽略)', () {
      expect(depsFrameFromSse(const SseEvent('ping', '')), isNull);
    });

    test('缺字段回落:id 空串 / status 未知归 fail / detail 空串', () {
      final frame = depsFrameFromSse(const SseEvent('dep-result', '{"status":"wat"}'));
      expect(frame, isNotNull);
      expect(frame!.id, '');
      expect(frame.status, DepsStatus.fail);
      expect(frame.detail, '');
    });
  });

  group('depsStatusFromWire(线值映射)', () {
    test('pass/degraded/fail 一一对应,未知与 null 归 fail', () {
      expect(depsStatusFromWire('pass'), DepsStatus.pass);
      expect(depsStatusFromWire('degraded'), DepsStatus.degraded);
      expect(depsStatusFromWire('fail'), DepsStatus.fail);
      expect(depsStatusFromWire('nonsense'), DepsStatus.fail);
      expect(depsStatusFromWire(null), DepsStatus.fail);
    });
  });

  group('depsIdsFor(与引擎 checks.go 严格一致,dev 发行版)', () {
    test('kDepsEdition = dev', () {
      expect(kDepsEdition, DepsEdition.dev);
    });
    test('traditional(dev) = 资源五项 + 模型三项 + localauth', () {
      expect(
        depsIdsFor(WorkMode.traditional),
        [
          'assets',
          'ffmpeg',
          'opencl',
          'mask',
          'fonts',
          'modelcenter',
          'modelcomponents',
          'modelweights',
          'localauth',
        ],
      );
      expect(depsLabel('localauth'), '本地授权');
    });
    test('ai(dev) = 资源两项 + 模型六项 + localauth', () {
      expect(
        depsIdsFor(WorkMode.ai),
        ['assets', 'ffmpeg',
          'modelcenter', 'modelcomponents', 'modelweights',
          'generation', 'modelconfig', 'facedetect', 'localauth'],
      );
    });
  });

  group('depsGroupsFor(三中心分组,方案 B)', () {
    test('分组键序固定为 资源 → 模型 → 授权', () {
      for (final mode in WorkMode.values) {
        expect(depsGroupsFor(mode).keys, DepsCenter.values);
      }
    });
    test('每 id 恰好出现一次,展平即清单序,无空中心', () {
      for (final mode in WorkMode.values) {
        final groups = depsGroupsFor(mode);
        final flat = [for (final ids in groups.values) ...ids];
        expect(flat, depsIdsFor(mode));
        expect(flat.toSet().length, flat.length);
        for (final ids in groups.values) {
          expect(ids, isNotEmpty);
        }
      }
    });
    test('traditional:资源含蒙版字体,模型只三项中心证据,授权 localauth', () {
      final groups = depsGroupsFor(WorkMode.traditional);
      expect(groups[DepsCenter.resource],
          ['assets', 'ffmpeg', 'opencl', 'mask', 'fonts']);
      expect(groups[DepsCenter.model],
          ['modelcenter', 'modelcomponents', 'modelweights']);
      expect(groups[DepsCenter.license], ['localauth']);
    });
    test('ai:模型含 generation/modelconfig/facedetect,授权 localauth', () {
      final groups = depsGroupsFor(WorkMode.ai);
      expect(groups[DepsCenter.resource], ['assets', 'ffmpeg']);
      expect(groups[DepsCenter.model],
          ['modelcenter', 'modelcomponents', 'modelweights',
            'generation', 'modelconfig', 'facedetect']);
      expect(groups[DepsCenter.license], ['localauth']);
    });
    test('assets 与 localauth 标签描述齐备', () {
      expect(depsLabel('assets'), '资源清单');
      expect(depsDescription('assets'), 'assets_manifest · 五类资源定位');
      expect(depsLabel('localauth'), '本地授权');
      expect(depsDescription('localauth'), '开发版本地授权凭据与设备绑定');
    });
  });

  test('模型中心清单唯一、标签准确，未知证据不升级通过', () {
    // 音色环境自检与音色库已随中心链路下线:既不在清单,也不再有标签与描述。
    for (final retired in ['sidemodel', 'voices']) {
      expect(kDepsLabels.containsKey(retired), isFalse);
      expect(kDepsDescriptions.containsKey(retired), isFalse);
      for (final mode in WorkMode.values) {
        expect(depsIdsFor(mode), isNot(contains(retired)));
      }
    }
    for (final mode in WorkMode.values) {
      final ids = depsIdsFor(mode);
      expect(ids.toSet().length, ids.length);
      for (final id in ['modelcenter', 'modelcomponents', 'modelweights']) {
        expect(ids.where((value) => value == id), hasLength(1));
        expect(depsLabel(id), isNot(id));
        final frame = depsFrameFromSse(SseEvent('dep-result',
          '{"id":"$id","status":"unknown"}'))!;
        expect(frame.status, DepsStatus.fail);
        expect(DepsRow(id, status: DepsStatus.degraded).isFatal, isFalse);
      }
    }
  });

  group('详单行视图模型与门禁', () {
    test('initialDepsRows 全部 checking 且标签解析为中文', () {
      final rows = initialDepsRows(WorkMode.traditional);
      expect(rows.map((r) => r.id), depsIdsFor(WorkMode.traditional));
      expect(rows.every((r) => r.status == DepsStatus.checking), isTrue);
      expect(rows.first.label, kDepsLabels['assets']);
    });

    test('isFatal 仅 fail 为真;degraded/checking/pass 非致命', () {
      expect(DepsRow('x', status: DepsStatus.fail).isFatal, isTrue);
      expect(DepsRow('x', status: DepsStatus.degraded).isFatal, isFalse);
      expect(DepsRow('x', status: DepsStatus.checking).isFatal, isFalse);
      expect(DepsRow('x', status: DepsStatus.pass).isFatal, isFalse);
    });

    test('depsRowsBlock:任一 fail 阻塞;全 pass/degraded/checking 不阻塞', () {
      expect(
        depsRowsBlock([
          DepsRow('a', status: DepsStatus.pass),
          DepsRow('b', status: DepsStatus.fail),
        ]),
        isTrue,
      );
      expect(
        depsRowsBlock([
          DepsRow('a', status: DepsStatus.pass),
          DepsRow('b', status: DepsStatus.degraded),
          DepsRow('c', status: DepsStatus.checking),
        ]),
        isFalse,
      );
      expect(depsRowsBlock(const []), isFalse);
    });

    test('depsLabel 未知 id 回落为 id 本身', () {
      expect(depsLabel('ffmpeg'), kDepsLabels['ffmpeg']);
      expect(depsLabel('mystery'), 'mystery');
    });
  });
}
