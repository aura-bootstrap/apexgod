import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';

import 'api.dart';
import 'config_def.dart';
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
  ConfigStore(this._st);

  final AdminState _st;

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

  Timer? _debounce;
  bool _inFlight = false;
  bool _pending = false;
  bool _loadStarted = false;

  String get prettyJson =>
      const JsonEncoder.withIndent('    ').convert(data);

  /// 首次进入任一配置页时拉取远端参数(仅一次;失败后手动重试走 [load])。
  Future<void> ensureLoaded() async {
    if (_loadStarted) return;
    _loadStarted = true;
    await load();
  }

  /// 拉取远端参数并整体接管本地态(首载与冲突接管共用)。
  Future<void> load() async {
    loading = true;
    loadFailed = false;
    jsonError = '';
    saveError = '';
    notifyListeners();
    try {
      final (v, payload) = await _st.api.params();
      final decoded = _decodeObject(payload);
      final schemaError = decoded.isEmpty ? null : validateSevenDomainConfig(decoded);
      if (schemaError != null) throw FormatException(schemaError);
      applyRemote(decoded, version: v);
    } on ApiException catch (e) {
      if (_st.handleUnauthorized(e)) {
        // 401 自愈中:保持现状,恢复后页面重建可重试
      } else if (e.code == 'NO_PARAMS') {
        // 合法首配态:版本 0 + 空配置,允许保存建立第一版(C-6)
        applyRemote(<String, dynamic>{}, version: 0);
      } else {
        loadFailed = true;
        savePhase = SavePhase.failed;
        saveError = e.message;
        _loadStarted = false; // 加载失败允许重进页面重试(重新加载按钮已移除,FR-6)
      }
    } catch (e) {
      loadFailed = true;
      savePhase = SavePhase.failed;
      saveError = e.toString();
      _loadStarted = false;
    } finally {
      loading = false;
      notifyListeners();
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
        jsonError = 'JSON 顶层不是 object,未写回';
        notifyListeners();
        return;
      }
      final next = v.cast<String, dynamic>();
      final schemaError = validateSevenDomainConfig(next);
      if (schemaError != null) {
        jsonError = '$schemaError,未写回';
        notifyListeners();
        return;
      }
      data = next;
      lastOrigin = EditOrigin.json;
      jsonError = '';
      _touch();
    } catch (_) {
      jsonError = 'JSON 语法错误,未写回';
      notifyListeners();
    }
  }

  /// 粘贴新建版本:顶层合并(先移除配置顶层键再覆盖 m),任务/引擎顶层键保留;写回后立即落盘。
  Future<void> mergeConfigAndSave(Map<String, dynamic> m) async {
    final schemaError = validateSevenDomainConfig(m);
    if (schemaError != null) {
      jsonError = schemaError;
      savePhase = SavePhase.failed;
      saveError = schemaError;
      notifyListeners();
      return;
    }
    data = {
      for (final e in data.entries)
        if (!configTopKeys.contains(e.key)) e.key: e.value,
    }..addAll(m);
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
    data = _withConcurrencyDefaults(m);
    if (version != null) this.version = version;
    lastOrigin = EditOrigin.remote;
    jsonError = '';
    savePhase = SavePhase.idle;
    saveError = '';
    loadFailed = false;
    notifyListeners();
  }

  static Map<String, dynamic> _withConcurrencyDefaults(
    Map<String, dynamic> source,
  ) {
    final data = Map<String, dynamic>.from(source);
    final raw = data['concurrency'];
    final concurrency = raw is Map
        ? Map<String, dynamic>.from(raw.cast<String, dynamic>())
        : <String, dynamic>{};
    final rawScheduling = concurrency['task_scheduling'];
    final scheduling = rawScheduling is Map
        ? Map<String, dynamic>.from(rawScheduling.cast<String, dynamic>())
        : <String, dynamic>{};
    final rawFfmpeg = concurrency['ffmpeg_threads'];
    final ffmpeg = rawFfmpeg is Map
        ? Map<String, dynamic>.from(rawFfmpeg.cast<String, dynamic>())
        : <String, dynamic>{};
    for (final key in const ['worker_count', 'versions_per_task']) {
      final value = scheduling[key];
      if (value is! int || value < 1 || value > 64) scheduling[key] = 1;
    }
    for (final key in const [
      'decoder_threads',
      'filter_threads',
      'complex_filter_threads',
      'encoder_threads',
    ]) {
      final value = ffmpeg[key];
      if (value is! int || value < 1 || value > 64) ffmpeg[key] = 1;
    }
    concurrency['task_scheduling'] = scheduling;
    concurrency['ffmpeg_threads'] = ffmpeg;
    data['concurrency'] = concurrency;
    return data;
  }

  void _touch() {
    notifyListeners();
    _debounce?.cancel();
    _debounce = Timer(const Duration(seconds: 1), () {
      // ignore: discarded_futures
      _save();
    });
  }

  Future<void> _save() async {
    if (loadFailed) return; // 禁存保护:version 不可信,防止覆盖线上版本
    if (_inFlight) {
      _pending = true; // C-2 不叠发:在途时只记一笔,结束后补一发
      return;
    }
    _inFlight = true;
    savePhase = SavePhase.saving;
    saveError = '';
    notifyListeners();
    try {
      final v = await _st.api.putParams(data, baseVersion: version);
      version = v;
      savePhase = SavePhase.saved;
    } on ApiException catch (e) {
      if (_st.handleUnauthorized(e)) {
        savePhase = SavePhase.failed;
        saveError = '会话失效';
      } else if (e.conflict) {
        // 冲突接管(FR-5):重载最新版本,丢弃本地未保存编辑,Toast 明示
        await load();
        onToast?.call('参数已被他人修改,已加载最新版本');
      } else {
        savePhase = SavePhase.failed;
        saveError =
            '${e.code.isEmpty ? '' : '[${e.code}] '}${e.message}';
      }
    } catch (e) {
      savePhase = SavePhase.failed;
      saveError = e.toString();
    } finally {
      _inFlight = false;
      if (_pending) {
        _pending = false;
        _debounce?.cancel();
        _debounce = Timer(const Duration(seconds: 1), () {
          // ignore: discarded_futures
          _save();
        });
      }
      notifyListeners();
    }
  }

  /// 登出/换账号时清空本地态(AdminState.logout 调用):防旧账号参数残留与自动保存继续。
  void reset() {
    _debounce?.cancel();
    _pending = false;
    _loadStarted = false;
    data = <String, dynamic>{};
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
    try {
      final v = jsonDecode(raw);
      if (v is Map) return v.cast<String, dynamic>();
    } catch (_) {/* 落空回空 object */}
    return <String, dynamic>{};
  }

  @override
  void dispose() {
    _debounce?.cancel();
    super.dispose();
  }
}
