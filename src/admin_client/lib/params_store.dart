import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';

import 'api.dart';
import 'config_def.dart';
import 'highlight_params.dart';
import 'state.dart';

/// data 最近一次变更来源:决定 JSON 编辑器是否允许重写控制器文本(防光标跳,design §2)。
enum EditOrigin { form, json, remote }

/// 自动保存相位:页面显示「自动保存…/保存失败」,saved 不播报;版本页据 saved 跳变刷新历史。
enum SavePhase { idle, saving, saved, failed }

/// 参数存储状态机(config-zone-dual-view T2,design §2 admin 实现):
/// 表单页与 JSON 页的唯一数据源,两页只是它的投影。
/// 编辑(表单/JSON)→ data 变更 → 防抖 1s → putParams(乐观锁 base=version)自动落盘;
/// CONFLICT → 自动接管:重载最新版本 + applyRemote + Toast(FR-5,本地未保存编辑丢弃);
/// 加载失败(非 NO_PARAMS)→ loadFailed 禁存保护(防覆盖线上版本,继承原 params_page 语义)。
class ConfigStore extends ChangeNotifier {
  ConfigStore(this._st);

  final AdminState _st;

  AdminState get state => _st;
  int _epoch = 0;
  bool _disposed = false;

  bool _isCurrent(int epoch) => !_disposed && epoch == _epoch;

  /// 唯一数据源(params payload 全量配置)。
  Map<String, dynamic> data = <String, dynamic>{};

  /// 乐观锁版本:0 = 尚无参数(合法首配态,NO_PARAMS)。
  int version = 0;

  EditOrigin lastOrigin = EditOrigin.remote;

  /// JSON 解析失败提示(仅 json 来源产生;非空时不写回 data、不触发保存)。
  String jsonError = '';

  SavePhase savePhase = SavePhase.idle;
  String saveError = '';

  /// 首次加载失败(非 NO_PARAMS):禁存保护开。
  bool loadFailed = false;

  /// 加载进行中(首次进入配置区页面显示 spinner)。
  bool loading = false;

  /// 冲突接管等需要弹 Toast 时经此回调(AdminShell.initState 注册,design §4)。
  void Function(String msg)? onToast;

  /// 错误统一经顶部错误推送框完整展示(AdminShell.initState 注册)。
  void Function(String msg)? onErrorToast;

  // 连续相同保存失败只推一次 TopToast,防防抖重试期间重复弹窗;保存成功即复位。
  String _lastSaveToast = '';

  Timer? _debounce;
  bool _inFlight = false;
  bool _pending = false;
  bool _loadStarted = false;

  String get prettyJson =>
      const JsonEncoder.withIndent('    ').convert(data);

  /// 页头横幅错误:JSON 非法 > 加载失败禁存 > 保存失败。
  String get bannerError => jsonError.isNotEmpty
      ? jsonError
      : loadFailed
          ? '参数加载失败,禁止自动保存(防止覆盖线上版本):$saveError'
          : savePhase == SavePhase.failed
              ? saveError
              : '';

  Future<ParamsSnapshot> _params(AdminApi api) => api.params();

  /// 首次进入任一配置页时拉取远端参数(仅一次;失败后手动重试走 [load])。
  Future<void> ensureLoaded() async {
    if (_disposed || _loadStarted) return;
    _loadStarted = true;
    await load();
  }

  /// 拉取远端参数并整体接管本地态(首载与冲突接管共用)。
  Future<void> load() async {
    final epoch = _epoch;
    if (!_isCurrent(epoch)) return;
    final api = _st.api;
    loading = true;
    loadFailed = false;
    jsonError = '';
    saveError = '';
    notifyListeners();
    try {
      final snapshot = await _params(api);
      if (!_isCurrent(epoch)) return;
      final decoded = _decodeObject(snapshot.payload);
      applyRemote(decoded, version: snapshot.version);
    } on ApiException catch (e) {
      if (!_isCurrent(epoch)) return;
      if (e.code == 'NO_PARAMS') {
        applyRemote(<String, dynamic>{}, version: 0);
      } else if (_st.handleUnauthorized(e)) {
        // 401 自愈中:保持现状,恢复后页面重建可重试
      } else {
        loadFailed = true;
        savePhase = SavePhase.failed;
        saveError = e.message;
        onErrorToast?.call(bannerError);
        _loadStarted = false; // 加载失败允许重进页面重试(重新加载按钮已移除,FR-6)
      }
    } catch (e) {
      if (!_isCurrent(epoch)) return;
      loadFailed = true;
      savePhase = SavePhase.failed;
      saveError = e.toString();
      onErrorToast?.call(bannerError);
      _loadStarted = false;
    } finally {
      if (_isCurrent(epoch)) {
        loading = false;
        notifyListeners();
      }
    }
  }

  /// 表单控件改动:setPath 单键写回 + 防抖保存。
  void editFromForm(String key, Object? value) {
    editManyFromForm({key: value});
  }

  void editManyFromForm(Map<String, Object?> values) {
    for (final entry in values.entries) {
      setPath(data, entry.key, entry.value);
    }
    lastOrigin = EditOrigin.form;
    jsonError = '';
    _touch();
  }

  /// JSON 编辑器改动:合法 object 才整体替换 data;非法仅置 jsonError(不写回、不保存,FR-4)。
  void editFromJsonText(String text) {
    try {
      final v = jsonDecode(text);
      if (v is! Map) {
        lastOrigin = EditOrigin.json;
        jsonError = 'JSON 顶层不是 object,未写回';
        onErrorToast?.call(jsonError);
        notifyListeners();
        return;
      }
      final next = v.cast<String, dynamic>();
      final normalizationError = normalizeCurrentSubtitleMode(next);
      if (normalizationError != null) {
        lastOrigin = EditOrigin.json;
        jsonError = '$normalizationError，未写回';
        onErrorToast?.call(jsonError);
        notifyListeners();
        return;
      }
      final combinationError = validateSubtitleOutputCombination(next);
      if (combinationError != null) {
        lastOrigin = EditOrigin.json;
        jsonError = '$combinationError，未写回';
        onErrorToast?.call(jsonError);
        notifyListeners();
        return;
      }
      data = next;
      lastOrigin = EditOrigin.json;
      jsonError = '';
      _touch();
    } catch (_) {
      lastOrigin = EditOrigin.json;
      jsonError = 'JSON 语法错误,未写回';
      onErrorToast?.call(jsonError);
      notifyListeners();
    }
  }

  /// 粘贴新建版本:完整替换动态配置对象并立即落盘。
  Future<void> mergeConfigAndSave(Map<String, dynamic> m) async {
    final next = _currentCopy(m);
    final normalizationError = normalizeCurrentSubtitleMode(next);
    if (normalizationError != null) {
      lastOrigin = EditOrigin.json;
      jsonError = '$normalizationError，未保存';
      savePhase = SavePhase.failed;
      saveError = jsonError;
      onErrorToast?.call(jsonError);
      notifyListeners();
      return;
    }
    final combinationError = validateSubtitleOutputCombination(next);
    if (combinationError != null) {
      lastOrigin = EditOrigin.json;
      jsonError = '$combinationError，未保存';
      savePhase = SavePhase.failed;
      saveError = jsonError;
      onErrorToast?.call(jsonError);
      notifyListeners();
      return;
    }
    data = next;
    lastOrigin = EditOrigin.json;
    jsonError = '';
    _debounce?.cancel();
    _pending = false;
    await _save();
  }

  /// 远端态整体接管(首载/冲突接管):取消防抖与 pending——远端态即已落盘态。
  void applyRemote(Map<String, dynamic> m, {int? version}) {
    _debounce?.cancel();
    _pending = false;
    data = _currentCopy(m);
    final normalizationError = normalizeCurrentSubtitleMode(data);
    pruneRetiredModelFields(data);
    if (version != null) this.version = version;
    lastOrigin = EditOrigin.remote;
    jsonError = normalizationError ?? '';
    loadFailed = normalizationError != null;
    if (loadFailed) {
      savePhase = SavePhase.failed;
      saveError = '$normalizationError，禁止自动保存';
      onErrorToast?.call(saveError);
    } else {
      savePhase = SavePhase.idle;
      saveError = '';
    }
    notifyListeners();
  }

  void _touch() {
    notifyListeners();
    _debounce?.cancel();
    final epoch = _epoch;
    _debounce = Timer(const Duration(seconds: 1), () {
      if (!_isCurrent(epoch)) return;
      // ignore: discarded_futures
      _save();
    });
  }

  Future<void> _save() async {
    final epoch = _epoch;
    if (!_isCurrent(epoch) || loadFailed) {
      return; // 禁存保护:version 不可信,防止覆盖线上版本
    }
    if (_inFlight) {
      _pending = true; // C-2 不叠发:在途时只记一笔,结束后补一发
      return;
    }
    final normalizationError = normalizeCurrentSubtitleMode(data);
    if (normalizationError != null) {
      _failSave(normalizationError);
      notifyListeners();
      return;
    }
    final combinationError = validateSubtitleOutputCombination(data);
    if (combinationError != null) {
      _failSave(combinationError);
      notifyListeners();
      return;
    }
    final api = _st.api;
    _inFlight = true;
    savePhase = SavePhase.saving;
    saveError = '';
    notifyListeners();
    try {
      // 发送前快照:回读结果仅在期间无新编辑(仍等于快照)时应用,防覆盖在途编辑
      final sent = jsonEncode(data);
      version = await api.putParams(
        data,
        baseVersion: version,
      );
      if (!_isCurrent(epoch)) return;
      savePhase = SavePhase.saved;
      _lastSaveToast = '';
      await _refreshAfterSave(sent, epoch: epoch, api: api);
      if (!_isCurrent(epoch)) return;
    } on ApiException catch (e) {
      if (!_isCurrent(epoch)) return;
      if (e.conflict) {
        final latest = e.conflictSnapshot;
        if (latest != null) {
          applyRemote(_decodeObject(latest.payload), version: latest.version);
          onToast?.call('参数已被他人修改,已加载最新版本');
        } else {
          _failSave(e.message);
        }
      } else if (_st.handleUnauthorized(e)) {
        if (!_isCurrent(epoch)) return;
        _failSave('会话失效');
      } else {
        _failSave('${e.code.isEmpty ? '' : '[${e.code}] '}${e.message}');
      }
    } catch (e) {
      if (!_isCurrent(epoch)) return;
      _failSave(e.toString());
    } finally {
      if (_isCurrent(epoch)) {
        _inFlight = false;
        if (_pending) {
          _pending = false;
          _debounce?.cancel();
          final pendingEpoch = _epoch;
          _debounce = Timer(const Duration(seconds: 1), () {
            if (!_isCurrent(pendingEpoch)) return;
            // ignore: discarded_futures
            _save();
          });
        }
        notifyListeners();
      }
    }
  }

  void _failSave(String msg) {
    savePhase = SavePhase.failed;
    saveError = msg;
    if (msg != _lastSaveToast) {
      _lastSaveToast = msg;
      onErrorToast?.call(msg);
    }
  }

  /// 保存成功后回读服务端返回的完整 payload(保存时缺项已自动补全),
  /// 让表单/JSON 投影立即呈现完整配置;回读失败静默(下次加载可见)。
  Future<void> _refreshAfterSave(
    String sent, {
    required int epoch,
    required AdminApi api,
  }) async {
    try {
      final snapshot = await _params(api);
      if (!_isCurrent(epoch)) return;
      if (snapshot.version != version) return; // 已被他人改写:交给后续冲突接管,不在此覆盖
      if (jsonEncode(data) != sent) return; // 期间有新编辑:不覆盖,交由后续保存推送
      final fresh = _decodeObject(snapshot.payload);
      final normalizationError = normalizeCurrentSubtitleMode(fresh);
      data = fresh;
      if (normalizationError != null) {
        loadFailed = true;
        _failSave('$normalizationError，禁止自动保存');
      }
      lastOrigin = EditOrigin.remote;
      jsonError = normalizationError ?? '';
    } catch (_) {
      // 静默:保存已成功,补全值下次加载/编辑时体现
    }
  }

  /// 登出/换账号时清空本地态(AdminState.logout 调用):防旧账号参数残留与自动保存继续。
  void reset() {
    if (_disposed) return;
    _epoch++;
    _debounce?.cancel();
    _debounce = null;
    _pending = false;
    _inFlight = false;
    _loadStarted = false;
    data = <String, dynamic>{};
    version = 0;
    lastOrigin = EditOrigin.remote;
    jsonError = '';
    savePhase = SavePhase.idle;
    saveError = '';
    _lastSaveToast = '';
    loadFailed = false;
    loading = false;
    notifyListeners();
  }

  static Map<String, dynamic> _currentCopy(Map<String, dynamic> source) =>
      (jsonDecode(jsonEncode(source)) as Map).cast<String, dynamic>();

  static Map<String, dynamic> _decodeObject(String raw) {
    dynamic value;
    try {
      value = jsonDecode(raw);
    } catch (_) {
      throw const FormatException('参数 payload 不是合法 JSON');
    }
    if (value is! Map) {
      throw const FormatException('参数 payload 顶层不是 object');
    }
    return value.cast<String, dynamic>();
  }

  @override
  void dispose() {
    _disposed = true;
    _epoch++;
    _debounce?.cancel();
    _debounce = null;
    _pending = false;
    _inFlight = false;
    onToast = null;
    onErrorToast = null;
    super.dispose();
  }
}
