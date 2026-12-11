// 开发版配置 IO 对齐管理版语义:加载失败禁写回、base_version 乐观锁、
// 冲突整体接管、粘贴/表单整包保存(无增量 diff)。

import 'dart:async';
import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';

Map<String, dynamic> _domains({int target = 900}) => <String, dynamic>{
      'master': <String, dynamic>{
        'assembly': <String, dynamic>{
          'target_duration_sec': target,
          'minimum_overlap_sec': 1,
        },
      },
      'dedup': <String, dynamic>{},
      'overlay': <String, dynamic>{},
      'encoding': <String, dynamic>{},
      'spec': <String, dynamic>{},
      'subtitle':
          jsonDecode(jsonEncode(subtitleDefaults)) as Map<String, dynamic>,
      'concurrency': <String, dynamic>{},
    };

Map<String, dynamic> _clone(Map<String, dynamic> m) =>
    jsonDecode(jsonEncode(m)) as Map<String, dynamic>;

class _ConfigClient extends EngineClient {
  Map<String, dynamic> disk = _domains();
  int version = 0;
  final List<int?> bases = [];
  final List<Map<String, dynamic>> puts = [];

  Object? loadError;
  Object? histError;
  Object? putError;
  Duration putDelay = Duration.zero;

  /// 旧引擎:200 响应不带 version 字段。
  bool omitVersion = false;

  /// 非空则 PUT 抛冲突;[conflictConfig] 为 null 时模拟响应缺配置。
  int? conflictVersion;
  Map<String, dynamic>? conflictConfig;
  bool conflictOmitsVersion = false;

  final _events = StreamController<EngineEvent>.broadcast();

  @override
  Stream<EngineEvent> events() => _events.stream;

  @override
  Future<Map<String, dynamic>> getConfig() async {
    final e = loadError;
    if (e != null) throw e;
    return _clone(disk);
  }

  @override
  Future<List<ConfigHistEntry>> configHistory() async {
    final e = histError;
    if (e != null) throw e;
    return version == 0
        ? <ConfigHistEntry>[]
        : [ConfigHistEntry(version: version, savedAt: 1759737600 + version)];
  }

  @override
  Future<int?> putConfig(Map<String, dynamic> c, {int? baseVersion}) async {
    bases.add(baseVersion);
    puts.add(_clone(c));
    if (putDelay > Duration.zero) {
      await Future<void>.delayed(putDelay);
    }
    final e = putError;
    if (e != null) throw e;
    if (conflictVersion != null || conflictOmitsVersion) {
      throw ConfigVersionConflictException(
          '配置已被其他窗口修改，已加载最新版本',
          conflictOmitsVersion ? null : conflictVersion,
          conflictConfig);
    }
    disk = _clone(c);
    version++;
    return omitVersion ? null : version;
  }

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async => <String, dynamic>{
        'phase': 'ready',
        'ready': true,
        'pct': 1,
        'source': '内置',
        'encode_mode': 'gpu',
        'encode_codec': 'h264_nvenc',
        'cpu_usage': 0,
        'gpu_usage': 0,
        'process_count': 0,
      };

  @override
  Future<Map<String, dynamic>> runState() async => <String, dynamic>{};

  @override
  Future<TaskWindow> tasks(
          {int beforeId = 0, int afterId = 0, int limit = 100}) async =>
      const TaskWindow([], 0, false, false);

  Future<void> close() => _events.close();
}

/// 注册拆卸:LIFO 下 dispose 先跑(取消 SSE 订阅),close 后跑,
/// 否则关流会触发 _reconnect 的延迟重连,在用例结束后抛错污染后续用例。
AppState _state(_ConfigClient c) {
  addTearDown(c.close);
  final st = AppState(c);
  addTearDown(st.dispose);
  return st;
}

/// 走完整 init(含基线建立)的状态;失败用例由调用方自行 expectLater。
Future<AppState> _booted(_ConfigClient c) async {
  final st = _state(c);
  await st.init();
  return st;
}

/// 直接构造已加载态(跳过 init 的引擎握手),用于纯保存语义用例。
AppState _loaded(_ConfigClient c, {int? base = 0}) {
  final st = _state(c);
  st.config = _clone(c.disk);
  st.configBaseVersion = base;
  st.lastOrigin = EditOrigin.remote;
  return st;
}

Future<void> _settle() async {
  await Future<void>.delayed(const Duration(milliseconds: 1300));
}

void main() {
  group('乐观锁基线', () {
    test('init 读配置+历史建立基线,空历史为 0', () async {
      final c = _ConfigClient()..version = 3;
      final st = await _booted(c);
      expect(st.configBaseVersion, 3);
      expect(st.loadFailed, isFalse);
      expect(st.lastOrigin, EditOrigin.remote);
      expect(getPath(st.config, 'master.assembly.target_duration_sec'), 900);

      final empty = _ConfigClient();
      final st2 = await _booted(empty);
      expect(st2.configBaseVersion, 0);
    });

    test('当前配置旧根 mode 仅内存规范化,后续保存不含根 mode', () async {
      final c = _ConfigClient()..version = 3;
      final subtitle = c.disk['subtitle'] as Map<String, dynamic>;
      subtitle['mode'] = 'remaster';
      subtitle.remove('processing');
      final before = jsonEncode(c.disk);
      final st = await _booted(c);

      expect(jsonEncode(c.disk), before);
      expect(getPath(st.config, 'subtitle.processing.mode'), 'remaster');
      expect(getPath(st.config, 'subtitle.mode'), isNull);
      st.editConfig('subtitle.text.rewrite', true);
      await _settle();
      expect(getPath(c.puts.single, 'subtitle.processing.mode'), 'remaster');
      expect(getPath(c.puts.single, 'subtitle.mode'), isNull);
    });

    test('当前配置双路径冲突加载禁存,JSON 与粘贴均明确拒绝', () async {
      final c = _ConfigClient();
      final subtitle = c.disk['subtitle'] as Map<String, dynamic>;
      subtitle['mode'] = 'remaster';
      final st = _state(c);
      await expectLater(st.reloadConfig(), throwsA(isA<FormatException>()));
      expect(st.loadFailed, isTrue);
      expect(st.saveError, contains('不得同时出现'));

      st.setConfigJson(jsonEncode(c.disk));
      expect(st.jsonError, contains('不得同时出现'));
      await st.mergeConfigAndSave(c.disk);
      expect(c.puts, isEmpty);
      expect(st.saveError, contains('不得同时出现'));
    });

    test('保存携带当前基线,成功后按 PUT 返回值推进(不读历史)', () async {
      final c = _ConfigClient();
      final st = _loaded(c);

      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.bases, [0]);
      expect(st.configBaseVersion, 1);
      expect(st.savePhase, SavePhase.saved);

      st.editConfig('master.assembly.target_duration_sec', 1500);
      await _settle();
      expect(c.bases, [0, 1]);
      expect(st.configBaseVersion, 2);
    });

    test('基线未知(null)时 PUT 不带 base_version:旧引擎兼容路径', () async {
      final c = _ConfigClient();
      final st = _loaded(c, base: null);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.bases, [null]);
    });

    test('引擎不回传 version 时保留原基线,不清空也不臆造', () async {
      final c = _ConfigClient()..omitVersion = true;
      final st = _loaded(c, base: 7);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.bases, [7]);
      expect(st.configBaseVersion, 7);
      expect(st.savePhase, SavePhase.saved);
    });
  });

  group('加载失败禁写回', () {
    test('init 配置读取失败:抛出 + loadFailed + 禁存文案', () async {
      final c = _ConfigClient()..loadError = const ApiException(500, '库挂了');
      final st = _state(c);
      await expectLater(st.init(), throwsA(isA<ApiException>()));
      expect(st.loadFailed, isTrue);
      expect(st.savePhase, SavePhase.failed);
      expect(st.saveError, contains('禁止自动保存'));
      expect(st.saveError, contains('库挂了'));

      st.editConfig('master.assembly.target_duration_sec', 1200);
      st.setConfigJson(jsonEncode(_domains(target: 66)));
      await st.mergeConfigAndSave(_domains(target: 77));
      await _settle();
      expect(c.puts, isEmpty);
      // 版本页 _pasteCreate 靠 savePhase==failed 弹「新建失败」:
      // 禁存必须保持 failed,否则会谎报「已新建版本」。
      expect(st.savePhase, SavePhase.failed);
      expect(st.saveError, contains('禁止自动保存'));
    });

    test('init 六域缺失:抛出 + 禁存(不得用半份配置覆盖参数库)', () async {
      final c = _ConfigClient();
      c.disk.remove('spec');
      final st = _state(c);
      await expectLater(st.init(), throwsA(isA<FormatException>()));
      expect(st.loadFailed, isTrue);
      expect(st.saveError, contains('配置缺少六域'));
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.puts, isEmpty);
    });

    test('init 版本基线读取失败:抛出 + 禁存,不退回无锁保存', () async {
      final c = _ConfigClient()..histError = StateError('history down');
      final st = _state(c);
      await expectLater(st.init(), throwsA(isA<StateError>()));
      expect(st.loadFailed, isTrue);
      expect(st.configBaseVersion, isNull);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.puts, isEmpty);
    });

    test('reloadConfig 成功后解除禁存并重建基线', () async {
      final c = _ConfigClient()..loadError = const ApiException(500, '库挂了');
      final st = _state(c);
      await expectLater(st.init(), throwsA(isA<ApiException>()));
      expect(st.loadFailed, isTrue);

      c.loadError = null;
      c.version = 4;
      await st.reloadConfig();
      expect(st.loadFailed, isFalse);
      expect(st.configBaseVersion, 4);
      expect(st.savePhase, SavePhase.idle);
      expect(st.saveError, isEmpty);

      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.bases, [4]);
    });
  });

  group('冲突接管', () {
    test('409 带配置与版本:整体接管远端态,提示可核对,不追加保存', () async {
      final c = _ConfigClient()
        ..conflictVersion = 5
        ..conflictConfig = _domains(target: 4242);
      final st = _loaded(c);

      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.puts.length, 1);
      expect(getPath(st.config, 'master.assembly.target_duration_sec'), 4242,
          reason: '本地编辑必须被远端已落盘态整体接管');
      expect(st.configBaseVersion, 5);
      expect(st.lastOrigin, EditOrigin.remote);
      expect(st.loadFailed, isFalse);
      expect(st.savePhase, SavePhase.failed);
      expect(st.saveError, '配置已被其他窗口修改，已加载最新版本，请核对后重新编辑');
      expect(st.jsonError, isEmpty);

      await _settle();
      expect(c.puts.length, 1, reason: '接管后不得自动重放被丢弃的编辑');
    });

    test('接管后继续编辑用新基线保存成功', () async {
      final c = _ConfigClient()
        ..conflictVersion = 5
        ..conflictConfig = _domains(target: 4242);
      final st = _loaded(c);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(st.configBaseVersion, 5);

      c.conflictVersion = null;
      c.conflictConfig = null;
      c.version = 5;
      st.editConfig('master.assembly.target_duration_sec', 1500);
      await _settle();
      expect(c.bases, [0, 5]);
      expect(st.configBaseVersion, 6);
      expect(st.savePhase, SavePhase.saved);
    });

    test('409 缺配置:回读兜底接管并重建基线', () async {
      final c = _ConfigClient()
        ..conflictVersion = 9
        ..conflictConfig = null
        ..disk = _domains(target: 777)
        ..version = 9;
      final st = _loaded(c);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(getPath(st.config, 'master.assembly.target_duration_sec'), 777);
      expect(st.configBaseVersion, 9);
      expect(st.loadFailed, isFalse);
      expect(st.saveError, contains('已加载最新版本'));
    });

    test('409 缺版本:即便带配置也回读,不用未知基线接管', () async {
      final c = _ConfigClient()
        ..conflictOmitsVersion = true
        ..conflictConfig = _domains(target: 4242)
        ..disk = _domains(target: 888)
        ..version = 4;
      final st = _loaded(c);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(getPath(st.config, 'master.assembly.target_duration_sec'), 888,
          reason: '版本未知时不得信任冲突体里的配置,须回读');
      expect(st.configBaseVersion, 4);
    });

    test('409 缺配置且回读失败:保持禁存,绝不推进基线', () async {
      final c = _ConfigClient()
        ..conflictVersion = 9
        ..conflictConfig = null;
      final st = _loaded(c, base: 2);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      // 冲突回读时引擎已不可达
      c.loadError = const ApiException(503, '引擎失联');
      await _settle();
      expect(st.loadFailed, isTrue);
      expect(st.configBaseVersion, 2, reason: '基线不可信时不得盲目推进');
      expect(st.savePhase, SavePhase.failed);
      expect(c.puts.length, 1);

      st.editConfig('master.assembly.target_duration_sec', 1500);
      await _settle();
      expect(c.puts.length, 1, reason: '禁存期间不得再写');
    });

    test('接管取消在途 pending:被丢弃的编辑不会在冲突后补发', () async {
      final c = _ConfigClient()
        ..putDelay = const Duration(milliseconds: 1200)
        ..conflictVersion = 5
        ..conflictConfig = _domains(target: 4242);
      final st = _loaded(c);

      st.editConfig('master.assembly.target_duration_sec', 1200);
      await Future<void>.delayed(const Duration(milliseconds: 1100));
      expect(c.puts.length, 1, reason: '首次 PUT 应已在途');
      // 在途期间再编辑 → 防抖到点时记一笔 pending
      st.editConfig('master.assembly.target_duration_sec', 1500);
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      expect(st.configBaseVersion, 5, reason: '冲突应已接管');
      await Future<void>.delayed(const Duration(milliseconds: 1500));
      expect(c.puts.length, 1, reason: 'pending 必须被接管取消,不得补发');
      expect(getPath(st.config, 'master.assembly.target_duration_sec'), 4242);
    });
  });

  group('整包保存语义', () {
    test('表单编辑整包 PUT:七域全在,无增量 diff', () async {
      final c = _ConfigClient();
      final st = _loaded(c);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await _settle();
      expect(c.puts.length, 1);
      for (final domain in configSchemaDomains) {
        expect(c.puts.single.containsKey(domain), isTrue,
            reason: '整包保存必须带上 $domain,与管理版 editFromForm 一致');
      }
      expect(getPath(c.puts.single, 'master.assembly.target_duration_sec'), 1200);
      expect(c.puts.single['subtitle'], subtitleDefaults);
      expect(c.puts.single.containsKey('clip'), isFalse);
    });

    test('防抖 1s 合并多次编辑为一次 PUT', () async {
      final c = _ConfigClient();
      final st = _loaded(c);
      st.editConfig('master.assembly.target_duration_sec', 1200);
      await Future<void>.delayed(const Duration(milliseconds: 400));
      st.editConfig('master.assembly.minimum_overlap_sec', 3);
      await Future<void>.delayed(const Duration(milliseconds: 400));
      st.editConfig('master.cropping.mode', 'window');
      expect(c.puts, isEmpty, reason: '防抖未到点不得发');
      await _settle();
      expect(c.puts.length, 1);
      expect(getPath(c.puts.single, 'master.assembly.target_duration_sec'), 1200);
      expect(getPath(c.puts.single, 'master.assembly.minimum_overlap_sec'), 3);
      expect(getPath(c.puts.single, 'master.cropping.mode'), 'window');
    });

    test('setConfigJson 配置域整包替换:未提交子键被清空而非深合并', () async {
      final c = _ConfigClient();
      final st = _loaded(c);
      expect(getPath(st.config, 'master.assembly.target_duration_sec'), 900);

      final next = _domains();
      next['master'] = <String, dynamic>{};
      st.setConfigJson(jsonEncode(next));
      expect(st.config['master'], isEmpty,
          reason: '与管理版 editFromJsonText 等价:合法 object 整体替换 data');
      expect(st.lastOrigin, EditOrigin.json);
      expect(st.jsonError, isEmpty);
      await _settle();
      expect(c.puts.single['master'], isEmpty);
    });

    test('setConfigJson 非法/缺域:只置 jsonError,不写回不保存', () async {
      final c = _ConfigClient();
      final st = _loaded(c);
      final before = jsonEncode(st.config);

      st.setConfigJson('{坏 JSON');
      expect(st.jsonError, 'JSON 语法错误,未写回');
      st.setConfigJson('[]');
      expect(st.jsonError, 'JSON 顶层不是 object,未写回');
      st.setConfigJson('{"master":{}}');
      expect(st.jsonError, contains('配置缺少六域'));
      expect(jsonEncode(st.config), before);
      await _settle();
      expect(c.puts, isEmpty);
    });

    test('mergeConfigAndSave 配置域整包替换 + 非配置顶层键保留', () async {
      final c = _ConfigClient();
      final st = _loaded(c);
      st.config['project'] = '峰神';
      st.config['versions_per_process'] = 30;
      expect(configTopKeys.contains('project'), isFalse);
      expect(configTopKeys.contains('versions_per_process'), isTrue);

      await st.mergeConfigAndSave(_domains(target: 66));
      expect(st.config['project'], '峰神', reason: '任务/引擎键不得被粘贴抹掉');
      expect(st.config.containsKey('versions_per_process'), isFalse,
          reason: '配置白名单键以粘贴值整包为准');
      expect(getPath(st.config, 'master.assembly.target_duration_sec'), 66);
      expect(c.puts.length, 1, reason: '粘贴立即落盘,不等防抖');
      expect(c.puts.single['project'], '峰神');
    });

    test('mergeConfigAndSave 缺域:置错误且不落盘', () async {
      final c = _ConfigClient();
      final st = _loaded(c);
      await st.mergeConfigAndSave(<String, dynamic>{'master': <String, dynamic>{}});
      expect(st.savePhase, SavePhase.failed);
      expect(st.jsonError, contains('配置缺少六域'));
      expect(c.puts, isEmpty);
    });
  });

  // 真 HTTP 层:乐观锁只走 query,请求体仍是裸配置对象(不得改成管理版信封)。
  group('putConfig wire 契约', () {
    EngineClient wire(MockClient handler) =>
        EngineClient(httpClient: handler)
          ..attach('http://127.0.0.1:18100', 'local-token');

    test('带基线:URL 追加 base_version,body 仍是裸配置对象', () async {
      final cfg = _domains(target: 1200);
      late http.BaseRequest seen;
      final client = wire(MockClient((request) async {
        seen = request;
        return _json(<String, dynamic>{'status': 'saved', 'version': 4});
      }));
      addTearDown(client.dispose);
      expect(await client.putConfig(cfg, baseVersion: 3), 4);
      expect(seen.method, 'PUT');
      expect(seen.url.toString(), 'http://127.0.0.1:18100/api/config?base_version=3');
      expect(seen.headers['X-Fengshen-Token'], 'local-token');
      expect((seen as http.Request).body, jsonEncode(cfg));
    });

    test('不带基线:URL 无 query,旧路径逐字不变', () async {
      late http.BaseRequest seen;
      final client = wire(MockClient((request) async {
        seen = request;
        return _json(<String, dynamic>{'status': 'saved'});
      }));
      addTearDown(client.dispose);
      expect(await client.putConfig(_domains()), isNull,
          reason: '旧引擎不回传 version 时不得臆造');
      expect(seen.url.toString(), 'http://127.0.0.1:18100/api/config');
      expect(seen.url.query, isEmpty);
    });

    test('409 冲突:解出错误码/当前版本/合成配置', () async {
      final remote = _domains(target: 4242);
      final client = wire(MockClient((request) async => _json(<String, dynamic>{
            'error': <String, dynamic>{
              'code': 'config_version_conflict',
              'message': '配置已被其他窗口修改，已加载最新版本',
            },
            'current_version': 9,
            'config': remote,
          }, 409)));
      addTearDown(client.dispose);
      await expectLater(
        client.putConfig(_domains(), baseVersion: 3),
        throwsA(isA<ConfigVersionConflictException>()
            .having((e) => e.status, 'status', 409)
            .having((e) => e.code, 'code', 'config_version_conflict')
            .having((e) => e.currentVersion, 'currentVersion', 9)
            .having((e) => e.config, 'config', remote)),
      );
    });

    test('409 缺 config/current_version:解出 null 交由回读兜底', () async {
      final client = wire(MockClient((request) async => _json(<String, dynamic>{
            'error': <String, dynamic>{
              'code': 'config_version_conflict',
              'message': '冲突',
            },
          }, 409)));
      addTearDown(client.dispose);
      await expectLater(
        client.putConfig(_domains(), baseVersion: 3),
        throwsA(isA<ConfigVersionConflictException>()
            .having((e) => e.currentVersion, 'currentVersion', isNull)
            .having((e) => e.config, 'config', isNull)),
      );
    });

    test('422 校验失败:字段错误列表与既有语义不变', () async {
      final client = wire(MockClient((request) async => _json(<String, dynamic>{
            'errors': [
              <String, dynamic>{
                'field': 'concurrency.task_scheduling.worker_count',
                'msg': '超出范围',
              },
            ],
          }, 422)));
      addTearDown(client.dispose);
      await expectLater(
        client.putConfig(_domains(), baseVersion: 3),
        throwsA(isA<ConfigValidationException>().having(
            (e) => e.issues.single.field,
            'field',
            'concurrency.task_scheduling.worker_count')),
      );
    });
  });
}

http.Response _json(Object value, [int status = 200]) => http.Response(
    jsonEncode(value), status,
    headers: <String, String>{'content-type': 'application/json; charset=utf-8'});
