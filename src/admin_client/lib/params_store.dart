import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';

import 'api.dart';
import 'config_def.dart';
import 'config_def_v3.dart';
import 'state.dart';

/// data 最近一次变更来源:决定 JSON 编辑器是否允许重写控制器文本(防光标跳,design §2)。
enum EditOrigin { form, json, remote }

/// 自动保存相位:页面据此显示「自动保存…/已自动保存/保存失败」。
enum SavePhase { idle, saving, saved, failed }

/// 参数存储状态机(config-zone-dual-view T2,design §2 admin 实现):
/// 表单页与 JSON 页的唯一数据源,两页只是它的投影。
/// 编辑(表单/JSON)→ data 变更 → 防抖 1s → putParams(乐观锁 base=version)自动落盘;
/// CONFLICT → 自动接管:重载最新版本 + applyRemote + Toast(FR-5,本地未保存编辑丢弃);
/// 加载失败(非 NO_PARAMS)→ loadFailed 禁存保护(防覆盖线上版本,继承原 params_page 语义)。
class ConfigStore extends ChangeNotifier {
  ConfigStore(this._st, {required this.track, this.system = false});

  final AdminState _st;
  final ConfigTrack track;
  final bool system;
  int _epoch = 0;
  bool _disposed = false;

  bool _isCurrent(int epoch) => !_disposed && epoch == _epoch;

  /// 唯一数据源(params payload 全量配置)。
  Map<String, dynamic> data = <String, dynamic>{};

  ProviderSecretStatuses providerSecrets = const ProviderSecretStatuses();
  int secretResetRevision = 0;
  final Set<Provider> _secretInFlight = <Provider>{};
  final Map<Provider, String> _secretErrors = <Provider, String>{};

  ProviderSecretStatus providerSecretStatus(Provider provider) =>
      provider == Provider.deepseek
          ? providerSecrets.deepseek
          : providerSecrets.minimax;

  bool providerSecretSaving(Provider provider) =>
      _secretInFlight.contains(provider);

  String providerSecretError(Provider provider) =>
      _secretErrors[provider] ?? '';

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

  Timer? _debounce;
  bool _inFlight = false;
  bool _pending = false;
  bool _loadStarted = false;

  String get prettyJson =>
      const JsonEncoder.withIndent('    ').convert(data);

  Future<ParamsSnapshot> _params(AdminApi api) =>
      system ? api.systemParams() : api.params(track: track);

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
      providerSecrets = snapshot.providerSecrets;
      applyRemote(decoded, version: snapshot.version);
    } on ApiException catch (e) {
      if (!_isCurrent(epoch)) return;
      if (e.code == 'NO_PARAMS') {
        providerSecrets = const ProviderSecretStatuses();
        applyRemote(
          system
              ? defaultV3SystemConfig()
              : track == ConfigTrack.v3
              ? defaultV3Config()
              : <String, dynamic>{},
          version: 0,
        );
      } else if (_st.handleUnauthorized(e)) {
        // 401 自愈中:保持现状,恢复后页面重建可重试
      } else {
        loadFailed = true;
        savePhase = SavePhase.failed;
        saveError = e.message;
        _loadStarted = false; // 加载失败允许重进页面重试(重新加载按钮已移除,FR-6)
      }
    } catch (e) {
      if (!_isCurrent(epoch)) return;
      loadFailed = true;
      savePhase = SavePhase.failed;
      saveError = e.toString();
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
        notifyListeners();
        return;
      }
      final next = v.cast<String, dynamic>();
      data = next;
      lastOrigin = EditOrigin.json;
      jsonError = '';
      _touch();
    } catch (_) {
      lastOrigin = EditOrigin.json;
      jsonError = 'JSON 语法错误,未写回';
      notifyListeners();
    }
  }

  /// 粘贴新建版本:完整替换动态配置对象并立即落盘。
  Future<void> mergeConfigAndSave(Map<String, dynamic> m) async {
    data = Map<String, dynamic>.from(m);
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
    data = Map<String, dynamic>.from(m);
    if (version != null) this.version = version;
    lastOrigin = EditOrigin.remote;
    jsonError = '';
    savePhase = SavePhase.idle;
    saveError = '';
    loadFailed = false;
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

  Future<bool> saveProviderKey(Provider provider, String key) async {
    final epoch = _epoch;
    if (!_isCurrent(epoch) || track != ConfigTrack.v3) return false;
    if (key.isEmpty) {
      _secretErrors[provider] = '请输入新 Key';
      notifyListeners();
      return false;
    }
    if (_secretInFlight.contains(provider)) return false;
    final api = _st.api;
    _secretInFlight.add(provider);
    _secretErrors.remove(provider);
    notifyListeners();
    try {
      final status = await api.putProviderKey(provider, key);
      if (!_isCurrent(epoch)) return false;
      _applyProviderSecret(provider, status);
      notifyListeners();
      await _refreshProviderSecrets(epoch: epoch, api: api);
      return _isCurrent(epoch);
    } on ApiException catch (e) {
      if (!_isCurrent(epoch)) return false;
      if (_st.handleUnauthorized(e)) {
        if (!_isCurrent(epoch)) return false;
        _secretErrors[provider] = '会话失效';
      } else {
        _secretErrors[provider] =
            '${e.code.isEmpty ? '' : '[${e.code}] '}${e.message}';
      }
      return false;
    } catch (e) {
      if (!_isCurrent(epoch)) return false;
      _secretErrors[provider] = e.toString();
      return false;
    } finally {
      if (_isCurrent(epoch)) {
        _secretInFlight.remove(provider);
        notifyListeners();
      }
    }
  }

  void _applyProviderSecret(Provider provider, ProviderSecretStatus status) {
    providerSecrets = provider == Provider.deepseek
        ? ProviderSecretStatuses(
            deepseek: status,
            minimax: providerSecrets.minimax,
          )
        : ProviderSecretStatuses(
            deepseek: providerSecrets.deepseek,
            minimax: status,
          );
  }

  Future<void> _refreshProviderSecrets({
    required int epoch,
    required AdminApi api,
  }) async {
    try {
      final snapshot = await _params(api);
      if (!_isCurrent(epoch)) return;
      providerSecrets = snapshot.providerSecrets;
    } catch (_) {
      // 写入已返回最新掩码；刷新失败时保留该状态，下次加载再核对。
    }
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
    final api = _st.api;
    _inFlight = true;
    savePhase = SavePhase.saving;
    saveError = '';
    notifyListeners();
    try {
      // 发送前快照:回读结果仅在期间无新编辑(仍等于快照)时应用,防覆盖在途编辑
      final sent = jsonEncode(data);
      if (system) {
        await api.putSystemParams(data);
      } else {
        version = await api.putParams(
          data,
          track: track,
          baseVersion: version,
        );
      }
      if (!_isCurrent(epoch)) return;
      savePhase = SavePhase.saved;
      await _refreshAfterSave(sent, epoch: epoch, api: api);
      if (!_isCurrent(epoch)) return;
    } on ApiException catch (e) {
      if (!_isCurrent(epoch)) return;
      if (e.conflict && !system) {
        final latest = e.conflictSnapshot;
        if (latest != null) {
          providerSecrets = latest.providerSecrets;
          applyRemote(_decodeObject(latest.payload), version: latest.version);
          onToast?.call('参数已被他人修改,已加载最新版本');
        } else {
          savePhase = SavePhase.failed;
          saveError = e.message;
        }
      } else if (_st.handleUnauthorized(e)) {
        if (!_isCurrent(epoch)) return;
        savePhase = SavePhase.failed;
        saveError = '会话失效';
      } else {
        savePhase = SavePhase.failed;
        saveError =
            '${e.code.isEmpty ? '' : '[${e.code}] '}${e.message}';
      }
    } catch (e) {
      if (!_isCurrent(epoch)) return;
      savePhase = SavePhase.failed;
      saveError = e.toString();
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
      providerSecrets = snapshot.providerSecrets;
      if (snapshot.version != version) return; // 已被他人改写:交给后续冲突接管,不在此覆盖
      if (jsonEncode(data) != sent) return; // 期间有新编辑:不覆盖,交由后续保存推送
      data = _decodeObject(snapshot.payload);
      lastOrigin = EditOrigin.remote;
      jsonError = '';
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
    providerSecrets = const ProviderSecretStatuses();
    _secretInFlight.clear();
    _secretErrors.clear();
    secretResetRevision++;
    version = 0;
    lastOrigin = EditOrigin.remote;
    jsonError = '';
    savePhase = SavePhase.idle;
    saveError = '';
    loadFailed = false;
    loading = false;
    notifyListeners();
  }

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
    _secretInFlight.clear();
    _secretErrors.clear();
    onToast = null;
    super.dispose();
  }
}
