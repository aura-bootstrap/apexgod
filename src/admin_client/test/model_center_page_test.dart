import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/model_center_store.dart';
import 'package:fengshen_admin_client/pages/model_center_page.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/model_center_display.dart';

const _current = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
const _previous = 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';

Map<String, dynamic> _inventory(String id) => {
  'id': id, 'complete': true, 'registry_revision': 2, 'rules_version': 'test/v1',
  'weight_size': {'bytes': '1073741824', 'complete': true},
  'asset_size': {'bytes': '2147483648', 'complete': true},
  'runtime_size': {'bytes': null, 'complete': false},
  'seed_suite_size': {'bytes': '1048576', 'complete': false},
  'models': [
    {'id': 'whisper-asr', 'discovery_status': 'found', 'file_count': 201,
      'size': {'bytes': '1073741824', 'complete': true}, 'inference': 'not_tested'},
  ],
  'scopes': [{'id': 'scope1', 'path': 'W:/assets', 'status': 'found'}],
  'runtime_environments': [{'kind': 'development_venv', 'interpreter_path': 'W:/venv/python.exe'}],
  'diagnostics': [{'code': 'test_diagnostic', 'message': '运行环境未交付'}],
};

Map<String, dynamic> _dashboard({bool scanned = true}) => {
  'schema': 1, 'instance_id': 'local-instance', 'build': 'test-build',
  'summary': {'total': 2, 'present': scanned ? 1 : 0, 'missing': 0, 'unknown': scanned ? 1 : 2},
  'models': [
    {'id': 'whisper-asr', 'name': 'Whisper 语音识别', 'category': '语音', 'purpose': '转写音频', 'runtime': 'native',
      if (scanned) ...{'discovery_status': 'found', 'file_count': 201, 'exists': true,
        'size': {'bytes': '1073741824', 'complete': true}, 'inference': 'not_tested'}},
    {'id': 'local-text', 'name': '本地文本模型', 'category': '文本', 'purpose': '高光评分', 'runtime': 'Go', 'exists': null},
  ],
  'state': {
    'project_root': 'W:/project',
    'registry': {'revision': 2, 'registrations': {
      'whisper-asr': {'input_path': 'W:/assets/whisper', 'resolved_path': 'W:/assets/whisper', 'kind': 'directory'},
    }},
    'catalog': [
      {'id': 'whisper-asr', 'name': 'Whisper 语音识别', 'category': '语音', 'purpose': '转写音频', 'runtime': 'native'},
      {'id': 'local-text', 'name': '本地文本模型', 'category': '文本', 'purpose': '高光评分', 'runtime': 'Go'},
    ],
    'active_operation': null, 'last_attempt': {'kind': 'scan', 'status': 'completed', 'checked_entries': 201},
    'capabilities': {'center_inference_available': false},
  },
  'inventory': scanned ? _inventory(_current) : null,
  'last_complete_inventory': scanned ? _inventory(_previous) : null,
  'components': [
    {'component_id': 'whisper-batch', 'version': 'v1', 'packaging': 'native',
      'manifest': {'entry': 'runner.exe', 'files': [{'path': 'runner.exe', 'sha256': 'a' * 64}],
        'build_inputs': [{'name': 'whisper.cpp', 'version': 'v1', 'license': 'MIT'}]}},
  ],
};

class _CenterApi extends AdminApi {
  _CenterApi() : super('http://127.0.0.1:9999', '');
  int opens = 0, reads = 0;
  final fileCalls = <(String, String, String)>[];
  Future<Map<String, dynamic>> Function()? open;
  Future<Map<String, dynamic>> Function()? read;
  Future<Map<String, dynamic>> Function(String, String, String)? files;

  @override
  Future<Map<String, dynamic>> openModelCenter() async {
    opens++;
    return open == null ? {'url': 'not-a-browser-target'} : await open!();
  }
  @override
  Future<Map<String, dynamic>> modelCenterReport() async {
    reads++;
    return read == null ? _dashboard() : await read!();
  }
  @override
  Future<Map<String, dynamic>> modelCenterFiles(String inventoryId, String modelId, {String cursor = ''}) async {
    fileCalls.add((inventoryId, modelId, cursor));
    if (files != null) return files!(inventoryId, modelId, cursor);
    return {'files': [
      {'id': cursor.isEmpty ? 'file1' : 'file2', 'path': 'W:/assets/$modelId/${cursor.isEmpty ? 'first' : 'second'}.bin',
        'bytes': '1048576', 'hash': {'status': 'fingerprint_computed', 'sha256': 'a' * 64}},
    ], 'next_cursor': cursor.isEmpty ? 'next_200' : ''};
  }
}

Widget _app(_CenterApi api) => MaterialApp(theme: buildAppTheme(), home: Scaffold(body: ModelCenterPage(api: api)));

void main() {
  test('complete dashboard, paging, selection and historical refresh retain evidence', () async {
    final api = _CenterApi();
    final store = ModelCenterStore(api);
    addTearDown(store.dispose);
    await store.load();
    expect(api.opens, 1);
    expect(store.models, hasLength(2));
    expect(store.selected['discovery_status'], 'found');
    expect(store.components.single['manifest'], isA<Map>());
    expect(store.files.single['id'], 'file1');
    await store.changePage(true);
    expect(store.pageIndex, 1);
    expect(store.files.single['id'], 'file2');
    expect(api.fileCalls.last, (_current, 'whisper-asr', 'next_200'));
    await store.changePage(false);
    expect(api.fileCalls.last.$3, '');
    store.selectModel('local-text');
    await Future<void>.delayed(Duration.zero);
    expect(store.pageIndex, 0);
    expect(api.fileCalls.last.$2, 'local-text');
    store.viewInventory(true);
    await Future<void>.delayed(Duration.zero);
    expect(store.historical, isTrue);
    expect(api.fileCalls.last.$1, _previous);
    await store.load();
    expect(store.inventory['id'], _previous);
    expect(api.opens, 1);
    store.viewInventory(false);
    await Future<void>.delayed(Duration.zero);
    expect(store.historical, isFalse);
  });

  test('server report owns catalog membership and existence without client inference', () async {
    final api = _CenterApi()..read = () async {
      final result = _dashboard();
      result['models'] = [{'id': 'local-text', 'name': '中心返回名称', 'exists': null, 'discovery_status': 'found'}];
      return result;
    };
    final store = ModelCenterStore(api);
    addTearDown(store.dispose);
    await store.load();
    expect(store.models, hasLength(1));
    expect(store.selected['name'], '中心返回名称');
    expect(store.selected['exists'], isNull);
    expect(api.reads, 1);
  });

  test('late file page cannot overwrite the newly selected model', () async {
    final api = _CenterApi();
    final store = ModelCenterStore(api);
    addTearDown(store.dispose);
    await store.load();
    final pending = Completer<Map<String, dynamic>>();
    api.files = (_, model, _) async => model == 'whisper-asr'
      ? pending.future : {'files': [{'id': 'new-model'}], 'next_cursor': ''};
    final oldPage = store.loadFiles();
    store.selectModel('local-text');
    await Future<void>.delayed(Duration.zero);
    expect(store.files.single['id'], 'new-model');
    pending.complete({'files': [{'id': 'stale'}], 'next_cursor': 'old'});
    await oldPage;
    expect(store.files.single['id'], 'new-model');
    expect(store.nextCursor, '');
  });

  test('read errors preserve previous evidence and retry confirms the center', () async {
    final api = _CenterApi();
    final store = ModelCenterStore(api);
    addTearDown(store.dispose);
    await store.load();
    api.read = () async => throw const ApiException(503, 'center_unavailable', '中心暂不可用');
    await store.load();
    expect(store.error, contains('中心暂不可用'));
    expect(store.dashboard, isNotEmpty);
    api.read = () async => _dashboard();
    api.files = (_, _, _) async => throw const ApiException(503, 'files_unavailable', '文件读取失败');
    await store.load();
    expect(api.opens, 2);
    expect(store.filesError, contains('文件读取失败'));
    api.files = (_, _, _) async => {'files': [], 'next_cursor': ''};
    await store.loadFiles();
    expect(store.filesError, isEmpty);
  });

  test('unscanned dashboard does not request files or turn unknown capacity into zero', () async {
    final api = _CenterApi()..read = () async => _dashboard(scanned: false);
    final store = ModelCenterStore(api);
    addTearDown(store.dispose);
    await store.load();
    expect(store.inventory, isEmpty);
    expect(store.models, hasLength(2));
    expect(api.fileCalls, isEmpty);
    expect(centerMetric(null), '未知 / 未测量');
    expect(centerBytes('9007199254740993'), '8388608.00 GiB');
    expect(centerMetric({'bytes': '1048576', 'complete': false}), '1.00 MiB · 部分结果');
  });

  test('concurrent load and dispose during startup ignore late responses', () async {
    final api = _CenterApi();
    final pending = Completer<Map<String, dynamic>>();
    api.open = () => pending.future;
    final store = ModelCenterStore(api);
    final first = store.load();
    await store.load();
    expect(api.opens, 1);
    store.dispose();
    pending.complete({});
    await first;
    expect(api.reads, 0);
  });

  test('invalid dashboard and invalid files are visible errors, not empty success', () async {
    final api = _CenterApi()..read = () async => {'schema': 1, 'state': {}, 'components': []};
    final store = ModelCenterStore(api);
    addTearDown(store.dispose);
    await store.load();
    expect(store.error, contains('格式无效'));
    api.read = () async => _dashboard();
    api.files = (_, _, _) async => {'files': null};
    await store.load();
    expect(store.filesError, contains('格式无效'));
  });

  test('disposing during dashboard or file reads ignores late results', () async {
    for (final fileStage in [false, true]) {
      final api = _CenterApi();
      final pending = Completer<Map<String, dynamic>>();
      if (fileStage) {
        api.files = (_, _, _) => pending.future;
      } else {
        api.read = () => pending.future;
      }
      final store = ModelCenterStore(api);
      final loading = store.load();
      await Future<void>.delayed(Duration.zero);
      store.dispose();
      pending.complete(fileStage ? {'files': [], 'next_cursor': ''} : _dashboard());
      await loading;
    }
  });

  for (final width in [420.0, 800.0, 1280.0]) {
    testWidgets('native center information and search render without a browser bridge at $width', (tester) async {
      tester.view.devicePixelRatio = 1;
      tester.view.physicalSize = Size(width, 1000);
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      final api = _CenterApi();
      await tester.pumpWidget(_app(api));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('open-model-center')), findsNothing);
      expect(find.text('1.00 GiB'), findsWidgets);
      expect(find.text('2.00 GiB'), findsOneWidget);
      expect(find.text('未知 / 未测量'), findsWidgets);
      expect(find.text('模型中心汇总报告'), findsOneWidget);
      expect(api.opens, 1);
      expect(api.reads, 1);
      final scrollable = find.byType(Scrollable).first;
      await tester.scrollUntilVisible(find.byKey(const Key('model-center-search')), 400, scrollable: scrollable);
      expect(find.textContaining('存在：是'), findsOneWidget);
      expect(find.textContaining('存在：未知'), findsOneWidget);
      await tester.enterText(find.byKey(const Key('model-center-search')), '不存在的模型');
      await tester.pumpAndSettle();
      expect(find.text('没有匹配的模型'), findsOneWidget);
      await tester.enterText(find.byKey(const Key('model-center-search')), '本地文本');
      await tester.pumpAndSettle();
      final model = find.byKey(const Key('center-model-local-text'));
      await tester.ensureVisible(model);
      await tester.tap(model);
      await tester.pumpAndSettle();
      expect(api.fileCalls.last.$2, 'local-text');
      await tester.scrollUntilVisible(find.byKey(const Key('center-files-next')), 500, scrollable: scrollable);
      await tester.tap(find.byKey(const Key('center-files-next')));
      await tester.pumpAndSettle();
      expect(api.fileCalls.last.$3, 'next_200');
      await tester.scrollUntilVisible(find.byKey(const Key('component-whisper-batch-v1')), 500, scrollable: scrollable);
      await tester.tap(find.byKey(const Key('component-whisper-batch-v1')));
      await tester.pumpAndSettle();
      expect(find.text('只读交付清单'), findsOneWidget);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox.shrink());
    });
  }

  testWidgets('active operations poll read-only information and stop after disposal', (tester) async {
    final api = _CenterApi()..read = () async {
      final result = _dashboard();
      (result['state'] as Map<String, dynamic>)['active_operation'] = {'status': 'running', 'kind': 'scan'};
      return result;
    };
    final store = ModelCenterStore(api);
    await store.load();
    expect(api.reads, 1);
    await tester.pump(const Duration(seconds: 2));
    await tester.pump();
    expect(api.reads, 2);
    expect(api.opens, 1);
    store.dispose();
    await tester.pump(const Duration(seconds: 3));
    expect(api.reads, 2);
    expect(tester.takeException(), isNull);
  });

  testWidgets('rebuilds during loading do not duplicate startup or read requests', (tester) async {
    final api = _CenterApi();
    final pending = Completer<Map<String, dynamic>>();
    api.open = () => pending.future;
    await tester.pumpWidget(_app(api));
    await tester.pumpWidget(_app(api));
    expect(api.opens, 1);
    expect(api.reads, 0);
    pending.complete({});
    await tester.pumpAndSettle();
    expect(api.reads, 1);
    await tester.pumpWidget(_app(api));
    await tester.pumpAndSettle();
    expect(api.opens, 1);
    expect(api.reads, 1);
    expect(tester.takeException(), isNull);
  });

  testWidgets('failed initial load offers refresh without an external-open button', (tester) async {
    final api = _CenterApi()..open = () async => throw const ApiException(404, 'center_request_failed', 'HTTP 404');
    await tester.pumpWidget(_app(api));
    await tester.pumpAndSettle();
    expect(find.text('模型中心暂不可用'), findsOneWidget);
    expect(find.textContaining('HTTP 404'), findsOneWidget);
    expect(find.byKey(const Key('open-model-center')), findsNothing);
    await tester.tap(find.byKey(const Key('model-center-refresh')));
    await tester.pumpAndSettle();
    expect(api.opens, 2);
    expect(api.reads, 0);
    expect(tester.takeException(), isNull);
  });
}
