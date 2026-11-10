import 'dart:async';

import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/highlight_export_store.dart';
import 'package:fengshen_admin_client/state.dart';

class ExportTestApi extends AdminApi {
  ExportTestApi() : super('', '');
  HighlightExportPolicySnapshot? current;
  Completer<HighlightExportPolicySnapshot>? pendingLoad;
  Completer<HighlightExportPolicySnapshot>? pendingSave;
  Completer<HighlightExportPolicySnapshot>? pendingDetail;
  Object? saveError;
  int loads = 0;
  final puts = <({HighlightExportPolicy policy, int baseVersion})>[];

  @override
  Future<HighlightConfigSnapshot> highlightConfig() async => const HighlightConfigSnapshot(version: 4);
  @override
  Future<HighlightExportPolicySnapshot> highlightExportPolicy() async {
    loads++;
    if (pendingLoad != null) return pendingLoad!.future;
    if (current == null) throw const ApiException(404, 'highlight_export_policy_missing', '未创建');
    return current!;
  }
  @override
  Future<HighlightExportPolicySnapshot> putHighlightExportPolicy(HighlightExportPolicy policy, {required int baseVersion}) async {
    puts.add((policy: policy, baseVersion: baseVersion));
    if (pendingSave != null) return pendingSave!.future;
    if (saveError != null) throw saveError!;
    return current = exportSnapshot(version: baseVersion + 1, policy: policy);
  }
  @override
  Future<List<ParamHistEntry>> highlightExportPolicyHistory() async => [const ParamHistEntry(1, 1000, 'old-admin')];
  @override
  Future<HighlightExportPolicySnapshot> highlightExportPolicyHistoryDetail(int version) async =>
      pendingDetail == null ? exportSnapshot(version: version) : pendingDetail!.future;
  @override
  Future<Session> login(String user, String password) async => Session('session', user, 'admin');
  @override
  Future<void> logout({bool revoke = true}) async {}
}

HighlightExportPolicySnapshot exportSnapshot({int version = 2, HighlightExportPolicy policy = const HighlightExportPolicy(min: 20, defaultSeconds: 60, max: 120)}) =>
    HighlightExportPolicySnapshot(version: version, sha256: 'a' * 64, policy: policy, savedAt: 1000, actor: 'admin');

AdminState exportState(ExportTestApi api) => AdminState()..apiFactory = (_, _) => api;

void main() {
  test('缺策略必须显式新建草稿，未保存不冒充已发布，独立保存反馈', () async {
    final api = ExportTestApi();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await store.load();
    expect(store.missing, isTrue);
    expect(store.draft, isEmpty);
    expect(store.current, isNull);
    expect(await store.save(), isFalse);
    expect(api.puts, isEmpty);
    store.createDraft();
    expect(store.draft, {'min': '20', 'default': '60', 'max': '120'});
    expect(store.current, isNull);
    store.edit('default', '75');
    expect(await store.save(), isTrue);
    expect(api.puts.single.baseVersion, 0);
    expect(api.puts.single.policy.defaultSeconds, 75);
    expect(store.current!.version, 1);
    expect(store.feedback, contains('已保存'));
    expect(state.highlightConfig.version, 0);
  });

  test('非法原始输入完整保留且阻止写请求，允许1/600边界', () async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await store.load();
    for (final invalid in ['', '1.5', '-1', '0', '601', 'NaN', '1e2']) {
      store.edit('default', invalid);
      expect(await store.save(), isFalse, reason: invalid);
      expect(store.draft['default'], invalid);
    }
    expect(api.puts, isEmpty);
    store.edit('min', '1'); store.edit('default', '600'); store.edit('max', '600');
    expect(await store.save(), isTrue);
  });

  test('CAS冲突不自动GET、不丢草稿，明确刷新版本后保留输入等待重试', () async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await store.load();
    store.edit('default', '77');
    api.saveError = const ApiException(409, 'CONFLICT', '冲突');
    expect(await store.save(), isFalse);
    expect(api.loads, 1);
    expect(store.draft['default'], '77');
    expect(store.conflict, isTrue);
    expect(await store.save(), isFalse);
    expect(api.puts, hasLength(1));
    api.current = exportSnapshot(version: 3);
    await store.refresh();
    expect(store.current!.version, 3);
    expect(store.draft['default'], '77');
    api.saveError = null;
    expect(await store.save(), isTrue);
    expect(api.puts.last.baseVersion, 3);
  });

  test('历史查看只读，不改变当前版本与草稿、不发PUT', () async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await store.load(); store.edit('default', '88');
    await store.loadHistory(); await store.viewHistory(1);
    expect(store.history.single.version, 1);
    expect(store.selectedHistory!.version, 1);
    expect(store.current!.version, 2);
    expect(store.draft['default'], '88');
    expect(api.puts, isEmpty);
  });

  test('会话reset立即失效未完成的读取/保存/历史响应', () async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await store.load();
    api.pendingSave = Completer(); api.pendingDetail = Completer();
    final saving = store.save(); final detail = store.viewHistory(1);
    state.highlightConfig.reset();
    api.pendingSave!.complete(exportSnapshot(version: 9));
    api.pendingDetail!.complete(exportSnapshot(version: 1));
    expect(await saving, isFalse); await detail;
    expect(store.current, isNull);
    expect(store.selectedHistory, isNull);
    expect(store.draft, isEmpty);
    api.pendingLoad = Completer();
    final loading = store.load(); store.reset();
    api.pendingLoad!.complete(exportSnapshot(version: 10)); await loading;
    expect(store.current, isNull);
  });

  test('读取失败不能新建或保存，保存网络失败保留草稿且无成功反馈', () async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    addTearDown(() { store.dispose(); state.dispose(); });
    await store.load();
    store.edit('default', '90');
    api.saveError = const ApiException(0, 'NETWORK', '网络不可用');
    expect(await store.save(), isFalse);
    expect(store.draft['default'], '90');
    expect(store.current!.version, 2);
    expect(store.feedback, isEmpty);
    expect(store.error, contains('NETWORK'));
    store.reset();
    api.pendingLoad = Completer();
    final loading = store.load();
    api.pendingLoad!.completeError(const ApiException(403, 'FORBIDDEN', '无管理权限'));
    await loading;
    store.createDraft();
    expect(store.draft, isEmpty);
    expect(await store.save(), isFalse);
    expect(api.puts, hasLength(1));
  });

  test('历史详情乱序响应不覆盖最后选择，dispose丢弃保存和历史响应', () async {
    final api = ExportTestApi()..current = exportSnapshot();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    await store.load();
    final first = Completer<HighlightExportPolicySnapshot>();
    final second = Completer<HighlightExportPolicySnapshot>();
    api.pendingDetail = first;
    final firstView = store.viewHistory(1);
    api.pendingDetail = second;
    final secondView = store.viewHistory(2);
    second.complete(exportSnapshot(version: 2)); await secondView;
    first.complete(exportSnapshot(version: 1)); await firstView;
    expect(store.selectedHistory!.version, 2);
    api.pendingSave = Completer(); api.pendingDetail = Completer();
    final saving = store.save(); final detail = store.viewHistory(1);
    store.dispose();
    api.pendingSave!.complete(exportSnapshot(version: 9));
    api.pendingDetail!.complete(exportSnapshot(version: 1));
    expect(await saving, isFalse); await detail;
    expect(store.current!.version, 2);
    expect(store.selectedHistory, isNull);
    state.dispose();
  });

  test('dispose后迟到响应不通知、不复活', () async {
    final api = ExportTestApi()..pendingLoad = Completer();
    final state = exportState(api);
    final store = HighlightExportStore(state);
    final loading = store.load(); store.dispose();
    api.pendingLoad!.complete(exportSnapshot()); await loading;
    expect(store.current, isNull);
    state.dispose();
  });
}
