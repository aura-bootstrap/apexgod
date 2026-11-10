import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/model_center_bindings.dart';
import 'package:fengshen_admin_client/model_center_store.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/binding_section.dart';

Map<String, dynamic> report({String inventory = 'inventory_1', bool stale = false}) => {
  'schema': 1, 'stale': stale,
  'inventory': {'id': inventory, 'stale': stale, 'registry_revision': 1},
  'state': {'current_inventory': inventory, 'registry': {'revision': 1}},
  'models': [
    {'id': 'whisper-asr', 'name': 'Whisper', 'groups': {'W:/models': 'complete'}, 'inference': 'not_tested'},
  ],
  'components': [{
    'component_id': 'whisper-stream', 'version': 'delivered-v2', 'manifest_sha256': 'a' * 64,
    'files_state': 'complete', 'platform': 'matched', 'integrity': 'not_checked', 'startup_test': 'not_tested',
    'manifest': {'component_id': 'whisper-stream', 'version': 'delivered-v2', 'protocols': ['fengshen.whispercpp.stream/v1']},
  }],
};

class BindingApi extends AdminApi {
  BindingApi() : super('http://127.0.0.1:9999', '');
  int writes = 0, deletes = 0, reads = 0;
  bool conflict = false;
  BigInt revision = BigInt.zero;
  BindingSelection? sent;
  BigInt? sentRevision;
  Future<Map<String, dynamic>> Function()? readReport;
  Future<Map<String, dynamic>> Function(String)? readFiles;
  Completer<BindingSnapshot>? pendingWrite;
  @override
  Future<Map<String, dynamic>> modelCenterReport() async => readReport == null ? report() : readReport!();
  @override
  Future<BindingSnapshot> modelCenterBindings() async {
    reads++;
    return BindingSnapshot(revision: revision, bindings: const {});
  }
  @override
  Future<Map<String, dynamic>> modelCenterFiles(String inventoryId, String modelId, {String cursor = ''}) async {
    if (readFiles != null) return readFiles!(modelId);
    return {'schema': 1, 'files': modelId == 'whisper-asr' ? [{
      'id': 'file_1', 'path': 'W:/${'long-directory/' * 35}ggml-small.bin', 'group': 'W:/models',
      'bytes': '123', 'identity': 'identity', 'evidence': 'recognized_by_rule',
    }] : [], 'next_cursor': ''};
  }
  @override
  Future<BindingSnapshot> putModelCenterBinding(String scene, BindingSelection selection, {required BigInt expectedRevision}) async {
    writes++;
    sent = selection;
    sentRevision = expectedRevision;
    if (conflict) throw const ApiException(409, 'center_binding_stale', 'refresh');
    if (pendingWrite != null) return pendingWrite!.future;
    return BindingSnapshot(revision: revision + BigInt.one, bindings: const {});
  }
  @override
  Future<BindingSnapshot> deleteModelCenterBinding(String scene, {required BigInt expectedRevision}) async {
    deletes++;
    sentRevision = expectedRevision;
    if (conflict) throw const ApiException(409, 'center_binding_stale', 'refresh');
    return BindingSnapshot(revision: revision + BigInt.one, bindings: const {});
  }
}

Future<void> choose(BindingStore store) async {
  await store.load();
  store.toggleFile('whisper-asr', 'file_1', true);
  store.selectComponent(store.componentOptions.single);
  store.selectDevice('cpu');
}

void main() {
  test('no guessed defaults; save uses selected opaque references and delivery', () async {
    final api = BindingApi();
    final store = BindingStore(api);
    addTearDown(store.dispose);
    await store.load();
    expect(store.draft.files, isEmpty);
    expect(store.draft.component, isNull);
    expect(store.canSave, isFalse);
    store.toggleFile('whisper-asr', 'file_1', true);
    store.selectComponent(store.componentOptions.single);
    store.selectDevice('cpu');
    expect(store.canSave, isTrue);
    await store.save();
    expect(api.writes, 1);
    expect(api.sent!.toJson().toString(), isNot(contains('W:/')));
    expect(api.sent!.component!.version, 'delivered-v2');
    expect(api.sent!.files.single.fileId, 'file_1');
    expect(store.message, contains('不代表推理通过'));
  });

  test('409 preserves draft, blocks writes until explicit refresh, never resubmits', () async {
    final api = BindingApi()..conflict = true;
    final store = BindingStore(api);
    addTearDown(store.dispose);
    await choose(store);
    await store.save();
    expect(store.needsRefresh, isTrue);
    expect(store.draft.files.single.fileId, 'file_1');
    await store.save();
    expect(api.writes, 1);
    api..conflict = false..revision = BigInt.from(9);
    await store.load();
    expect(api.writes, 1);
    expect(store.draft.files.single.fileId, 'file_1');
    expect(store.canSave, isTrue);
    await store.save();
    expect(api.sentRevision, BigInt.from(9));
  });

  test('changed inventory retains invalid draft rather than silently rebinding', () async {
    final api = BindingApi();
    final store = BindingStore(api);
    addTearDown(store.dispose);
    await choose(store);
    api.readReport = () async => report(inventory: 'inventory_2');
    await store.load();
    expect(store.draft.inventoryId, 'inventory_1');
    expect(store.canSave, isFalse);
    expect(store.draft.files.single.fileId, 'file_1');
  });

  test('late scene file response cannot overwrite current scene; dispose is safe', () async {
    final api = BindingApi();
    final pending = Completer<Map<String, dynamic>>();
    api.readFiles = (id) => id == 'whisper-asr' ? pending.future : Future.value({'schema': 1, 'files': [], 'next_cursor': ''});
    final store = BindingStore(api);
    final load = store.load();
    await Future<void>.delayed(Duration.zero);
    await store.selectScene('highlight.score');
    pending.complete({'schema': 1, 'files': [], 'next_cursor': ''});
    await load;
    expect(store.scene, 'highlight.score');
    expect(store.files, isEmpty);
    store.dispose();
    await store.load();
  });

  test('cancelled read cannot overwrite a later explicit refresh', () async {
    final api = BindingApi();
    final pending = Completer<Map<String, dynamic>>();
    api.readReport = () => pending.future;
    final store = BindingStore(api);
    addTearDown(store.dispose);
    final first = store.load();
    await Future<void>.delayed(Duration.zero);
    store.cancelRead();
    expect(store.needsRefresh, isTrue);
    api.readReport = () async => report(inventory: 'inventory_new');
    await store.load();
    pending.complete(report(inventory: 'inventory_old'));
    await first;
    expect(store.inventoryId, 'inventory_new');
    expect(store.loading, isFalse);
  });

  test('stale and missing component evidence never become ready or writable', () async {
    final api = BindingApi()..readReport = (() async => report(stale: true));
    final store = BindingStore(api);
    addTearDown(store.dispose);
    await store.load();
    expect(store.canSave, isFalse);
    api.readReport = () async => {...report(), 'components': []};
    await store.load();
    expect(store.componentOptions, isEmpty);
  });

  test('all file pages are read, duplicate cursor fails closed and draft remains', () async {
    final api = BindingApi();
    final store = BindingStore(api);
    addTearDown(store.dispose);
    await choose(store);
    api.readFiles = (_) async => {'schema': 1, 'files': [], 'next_cursor': 'repeated'};
    await store.load();
    expect(store.filesError, contains('游标'));
    expect(store.canSave, isFalse);
    expect(store.draft.files.single.fileId, 'file_1');
  });

  test('delete conflict retains selected draft and dispose ignores pending write', () async {
    final api = BindingApi();
    final store = BindingStore(api);
    await choose(store);
    final selection = store.draft;
    store.snapshot = BindingSnapshot(revision: BigInt.from(3), bindings: {
      store.scene: BindingView(selection: selection, scene: store.scene, sha256: 'a' * 64, revision: BigInt.from(3)),
    });
    api.conflict = true;
    await store.remove();
    expect(api.deletes, 1);
    expect(store.needsRefresh, isTrue);
    expect(store.draft.files.single.fileId, 'file_1');
    api.conflict = false;
    await store.load();
    api.pendingWrite = Completer<BindingSnapshot>();
    final save = store.save();
    expect(store.saving, isTrue);
    var notifications = 0;
    store.addListener(() => notifications++);
    store.dispose();
    api.pendingWrite!.complete(BindingSnapshot(revision: BigInt.from(4), bindings: const {}));
    await save;
    expect(notifications, 0);
  });

  testWidgets('selectors are keyboard reachable and pointer menus fit narrow screen', (tester) async {
    tester.view.physicalSize = const Size(360, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    final store = BindingStore(BindingApi());
    await store.load();
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body:
      SingleChildScrollView(child: BindingSection(store: store)))));
    final dropdown = find.byKey(const ValueKey('binding-本机场景-enabled'));
    Focus.of(tester.element(dropdown)).requestFocus();
    await tester.pump();
    await tester.sendKeyEvent(LogicalKeyboardKey.arrowDown);
    await tester.pumpAndSettle();
    expect(store.scene, 'highlight.score');
    await tester.tap(dropdown);
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    await tester.tap(find.textContaining('本机人脸预检').last);
    await tester.pumpAndSettle();
    expect(store.scene, 'image.face');
    await tester.pumpWidget(const SizedBox());
    store.dispose();
  });

  testWidgets('read error and empty delivery show actionable non-ready states', (tester) async {
    final api = BindingApi()..readReport = (() async => throw const ApiException(503, 'center_missing', '未交付'));
    final store = BindingStore(api);
    await store.load();
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body:
      SingleChildScrollView(child: BindingSection(store: store)))));
    expect(find.textContaining('center_missing'), findsOneWidget);
    expect(find.textContaining('缺少适用于当前场景'), findsOneWidget);
    expect(find.textContaining('当前盘点无可选文件'), findsWidgets);
    expect(find.text('刷新本机证据'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    store.dispose();
  });

  testWidgets('narrow UI explicit selectors, keyboard save handler and no path input', (tester) async {
    tester.view.physicalSize = const Size(360, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    final api = BindingApi();
    final store = BindingStore(api);
    await choose(store);
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body:
      SingleChildScrollView(child: BindingSection(store: store)))));
    await tester.pumpAndSettle();
    expect(find.textContaining('仅作用于当前机器'), findsOneWidget);
    expect(find.byType(TextField), findsNothing);
    final button = find.widgetWithText(FilledButton, '保存本机绑定');
    await tester.ensureVisible(button);
    Focus.of(tester.element(find.text('保存本机绑定'))).requestFocus();
    await tester.pump();
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.pumpAndSettle();
    expect(api.writes, 1);
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
    store.dispose();
  });

  testWidgets('loading, empty, error and destroyed pending response', (tester) async {
    final pending = Completer<Map<String, dynamic>>();
    final api = BindingApi()..readReport = (() => pending.future);
    final store = BindingStore(api);
    final load = store.load();
    await tester.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(body: SingleChildScrollView(child: BindingSection(store: store)))));
    expect(find.byType(LinearProgressIndicator), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    store.dispose();
    pending.completeError(const ApiException(503, 'center_missing', '未交付'));
    await load;
    expect(tester.takeException(), isNull);
  });
}
