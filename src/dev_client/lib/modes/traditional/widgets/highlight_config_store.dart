import 'dart:async';

import 'package:flutter/foundation.dart';

import '../../../highlight_diagnostics.dart';
import '../../../widgets/save_state_text.dart';
import '../engine_client.dart';
import '../models.dart';

/// 高光配置自动保存状态机(语义对齐管理版 ConfigStore;本机引擎无乐观锁,
/// 故无冲突接管):表单编辑 → 防抖 1s → PUT → 回读响应接管;
/// 加载失败禁存保护,防止用不可信基线覆盖本机版本。
class HighlightConfigStore extends ChangeNotifier {
  HighlightConfigStore(this.client);

  final EngineClient client;

  HighlightConfig config = const HighlightConfig();
  bool loaded = false;
  bool loading = false;
  bool loadFailed = false;
  SavePhase savePhase = SavePhase.idle;
  String saveError = '';

  void Function(String msg)? onErrorToast;

  int get version => config.version;

  String get bannerError => loadFailed
      ? '高光配置加载失败,禁止自动保存(防止覆盖本机版本):$saveError'
      : savePhase == SavePhase.failed
          ? saveError
          : '';

  Timer? _debounce;
  bool _inFlight = false;
  bool _pending = false;
  bool _loadStarted = false;
  bool _disposed = false;
  // 连续相同保存失败只推一次 TopToast,防防抖重试期间重复弹窗;保存成功即复位。
  String _lastSaveToast = '';

  /// 首次进入高光配置页时拉取本机配置(仅一次;失败后重进页面可重试)。
  Future<void> ensureLoaded() async {
    if (_disposed || _loadStarted) return;
    _loadStarted = true;
    await load();
  }

  Future<void> load() async {
    if (_disposed) return;
    loading = true;
    loadFailed = false;
    saveError = '';
    notifyListeners();
    try {
      final response = await client.highlightConfig();
      if (_disposed) return;
      _apply(response);
    } catch (error) {
      if (_disposed) return;
      loadFailed = true;
      savePhase = SavePhase.failed;
      saveError = '高光配置读取失败：${highlightDiagnostic(error)}';
      onErrorToast?.call(bannerError);
      // 不重置 _loadStarted:区块 initState 的 ensureLoaded 不得在构建中途重试;
      // 页面自持存储,重进页面即新建存储重试。
    } finally {
      if (!_disposed) {
        loading = false;
        notifyListeners();
      }
    }
  }

  /// 表单控件改动:整包写回 + 防抖保存。
  void update(HighlightConfig next) {
    config = next;
    _touch();
  }

  /// legacy/批处理档只读,迁移＝显式翻链标识并补齐流式指标
  /// (本机 PUT 的流式校验要求指标齐全,缺项会被拒)。
  void reviseLegacy() {
    if (!config.needsRevision) return;
    update(config.copyWith(
      analysisChain: highlightAudioTextStreamChain,
      audioFeatureSchema: highlightAudioFeatureSchema,
      promptVersion: highlightAudioTextPrompt,
      quality: {...highlightQualityDefaults, ...config.quality},
      window: {...highlightWindowDefaults, ...config.window},
      stream: {...highlightStreamDefaults, ...config.stream},
      localAudio: {...highlightLocalAudioDefaults, ...config.localAudio},
      media: {...highlightMediaDefaults, ...config.media},
    ));
  }

  /// 响应整体接管(首载/保存回读):取消防抖与 pending——响应态即已落盘态。
  void _apply(HighlightConfigResponse response) {
    _debounce?.cancel();
    _pending = false;
    config = response.config;
    loaded = true;
    savePhase = SavePhase.idle;
    saveError = '';
    loadFailed = false;
    notifyListeners();
  }

  void _touch() {
    notifyListeners();
    _debounce?.cancel();
    _debounce = Timer(const Duration(seconds: 1), () {
      if (_disposed) return;
      unawaited(_save());
    });
  }

  Future<void> _save() async {
    if (_disposed || loadFailed || !loaded) return; // 禁存保护
    if (_inFlight) {
      _pending = true; // 不叠发:在途时只记一笔,结束后补一发
      return;
    }
    _inFlight = true;
    savePhase = SavePhase.saving;
    saveError = '';
    notifyListeners();
    final sent = config;
    try {
      final response = await client.putHighlightConfig(sent);
      if (_disposed) return;
      savePhase = SavePhase.saved;
      _lastSaveToast = '';
      // 回读接管:仅在期间无新编辑(仍等于发送快照)时应用,防覆盖在途编辑。
      if (identical(config, sent)) {
        _apply(response);
      }
    } catch (error) {
      if (_disposed) return;
      _failSave('高光配置保存失败：${highlightDiagnostic(error)}');
    } finally {
      if (!_disposed) {
        _inFlight = false;
        if (_pending) {
          _pending = false;
          _debounce?.cancel();
          _debounce = Timer(const Duration(seconds: 1), () {
            if (_disposed) return;
            unawaited(_save());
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

  @override
  void dispose() {
    _disposed = true;
    _debounce?.cancel();
    _debounce = null;
    _pending = false;
    _inFlight = false;
    onErrorToast = null;
    super.dispose();
  }
}