import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'package:http/io_client.dart' show IOClient;

import 'models.dart';

/// 普通旧请求不发送 task_mode；只有显式高光创建才增加该字段。
Map<String, dynamic> taskCreateModeField(String taskMode) => {
      if (taskMode == 'highlight') 'task_mode': 'highlight',
    };

/// EngineClient 驱动 Go 引擎(-serve 模式)。
///
/// 合并单程序后,引擎进程由共享的 `EngineBootstrap` 拉起一次,本客户端经
/// [attach] 复用同一 loopback 连接与本地令牌(切换工作模式不重新握手)。
/// [start] 仍保留供独立/测试场景自拉起引擎。
class EngineClient {
  Process? _proc;
  late String baseUrl;
  String _token = '';
  // findProxy=null:本地 loopback 引擎不走系统代理(本机代理在 127.0.0.1:7897)。
  final http.Client _http;

  EngineClient({http.Client? httpClient})
      : _http = httpClient ?? IOClient(HttpClient()..findProxy = null);

  bool get running => _proc != null;

  /// 复用已握手的引擎连接(单一引擎、单一令牌);不拉起进程。
  void attach(String baseUrl, String token) {
    this.baseUrl = baseUrl;
    _token = token;
  }

  Map<String, String> get _headers => {
        'X-Fengshen-Token': _token,
        'Content-Type': 'application/json',
      };

  /// 启动引擎(隐藏窗口),从 stdout 读取 PORT=n 与 TOKEN=hex 完成握手;
  /// 此后全部请求(含 SSE)携带 X-Fengshen-Token 头。
  ///
  /// [appVersion] 由调用方传 kAppVersion:引擎随生成授权上报;留空则引擎不上报。
  Future<void> start(String engineExe, {String appVersion = ''}) async {
    if (_proc != null) return;
    // 引擎以 windowsgui 子系统构建(见 build.ps1),本身无控制台窗口;
    // dart:io 在 Windows 上没有 windowHidden 参数,无需也不能再传。
    final args = ['-serve', '-port', '0'];
    if (appVersion.isNotEmpty) {
      args.addAll(['-app-version', appVersion]);
    }
    _proc = await Process.start(
      engineExe,
      args,
      mode: ProcessStartMode.normal,
      workingDirectory: File(engineExe).parent.absolute.path,
    );
    final completer = Completer<void>();
    String? port;
    String? token; // 本进程的握手令牌:先收局部变量,握手完成才提交 _token——
    // 否则二次启动时 PORT= 先到,而 _token 仍是上一进程的废令牌,会提前完成握手,
    // 之后全部请求带死令牌 → 401(审计发现)。
    // 逐行扫描 PORT=/TOKEN= 前缀(引擎自检日志可能先于 PORT 输出);
    // 两者都拿到才算握手完成
    _proc!.stdout
        .transform(utf8.decoder)
        .transform(const LineSplitter())
        .listen((line) {
      if (line.startsWith('PORT=')) {
        port = line.substring(5);
      } else if (line.startsWith('TOKEN=')) {
        token = line.substring(6).trim();
      }
      if (port != null && token != null && token!.isNotEmpty && !completer.isCompleted) {
        baseUrl = 'http://127.0.0.1:$port';
        _token = token!;
        completer.complete();
      }
    });
    _proc!.stderr.drain<void>();
    unawaited(_proc!.exitCode.then((_) => _proc = null));
    // 首跑遇杀软扫描全新引擎 exe 可能耗数秒,留足余量
    await completer.future.timeout(
      const Duration(seconds: 15),
      onTimeout: () => throw StateError('引擎启动超时(15s 未输出 PORT/TOKEN)'),
    );
  }

  Future<void> dispose() async {
    _proc?.kill();
    _proc = null;
    _http.close();
  }

  Uri _u(String path) => Uri.parse('$baseUrl$path');

  Future<Map<String, dynamic>> getConfig() async =>
      decodeJsonObject(await _get('/api/config'));

  /// 保存配置;校验失败抛 ConfigValidationException(含字段错误列表)。
  /// [baseVersion] 非空时启用乐观锁,版本已被他人推进则抛 ConfigVersionConflictException。
  /// 返回落盘后的参数库版本;旧引擎不带 version 字段时为 null。
  Future<int?> putConfig(Map<String, dynamic> cfg, {int? baseVersion}) async {
    final path = baseVersion == null
        ? '/api/config'
        : '/api/config?base_version=$baseVersion';
    final resp =
        await _http.put(_u(path), headers: _headers, body: jsonEncode(cfg));
    if (resp.statusCode == 422) {
      final j = decodeJsonObject(utf8.decode(resp.bodyBytes));
      final errs = (j['errors'] as List? ?? [])
          .map((e) => FieldIssue(e['field'] as String, e['msg'] as String))
          .toList();
      throw ConfigValidationException(errs);
    }
    _throwUnlessSuccess(resp);
    final j = decodeJsonObject(utf8.decode(resp.bodyBytes));
    return (j['version'] as num?)?.toInt();
  }

  /// 仅读取公开高光配置，不依赖 AI 工作区客户端或请求秘密。
  Future<Map<String, dynamic>> highlightPublicConfig() async {
    final response = decodeJsonObject(await _get('/api/highlight-config'));
    final config = response['config'];
    if (config is! Map<String, dynamic>) {
      throw const ApiException(502, '高光配置响应缺少 config');
    }
    return config;
  }

  /// 高光导出策略(本机引擎自服务,零远端);摘要与引用由引擎锁定。
  Future<HighlightExportPolicyResponse> highlightExportPolicy() async =>
      HighlightExportPolicyResponse.fromJson(
          decodeJsonObject(await _get('/api/highlight-export-policy')));

  Future<Map<String, dynamic>> openModelCenter() =>
      _postJson('/api/model-center/open', const {});

  Future<Map<String, dynamic>> modelCenterStatus() async =>
      decodeJsonObject(await _get('/api/model-center/status'));

  Future<HighlightConfigResponse> highlightConfig() async =>
      HighlightConfigResponse.fromJson(
          decodeJsonObject(await _get('/api/highlight-config')));

  Future<HighlightConfigResponse> putHighlightConfig(
    HighlightConfig config, {
    String apiKey = '',
  }) async {
    String submittedSecret(String value) =>
        value.isEmpty || RegExp(r'^\*+$').hasMatch(value) ? '' : value;
    final resp = await _http.put(_u('/api/highlight-config'),
        headers: _headers,
        body: jsonEncode({
          'config': config.toJson(),
          // 空字符串或纯星号都表示保留旧密钥，响应模型不接收任何 Key 字段。
          'api_key': submittedSecret(apiKey),
        }));
    _throwUnlessSuccess(resp);
    return HighlightConfigResponse.fromJson(
        decodeJsonObject(utf8.decode(resp.bodyBytes)));
  }

  /// 配置历史列表(新→旧;侧边栏「版本管理」)。
  Future<List<ConfigHistEntry>> configHistory() async {
    final list = jsonDecode(await _get('/api/config/history')) as List;
    return list
        .map((e) => ConfigHistEntry.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// 取单条配置历史 payload(回滚时回填编辑器,走正常自动保存落盘)。
  Future<Map<String, dynamic>> configHistoryPayload(int version) async =>
      decodeJsonObject(await _get('/api/config/history/$version'));

  /// 锁定线列表(按客户端版本阈值升序;落点在本机参数库,零远端)。
  Future<List<ParamLockEntry>> configLocks() async {
    final list = jsonDecode(await _get('/api/config/locks')) as List;
    return list
        .map((e) => ParamLockEntry.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// 锁定指定参数版本:阈值由引擎规范化并做规则检查(版本须递增、阈值不得重复)。
  Future<ParamLockEntry> createConfigLock(int version, String maxClientVersion) async =>
      ParamLockEntry.fromJson(await _postJson('/api/config/locks', {
        'version': version,
        'max_client_version': maxClientVersion,
      }));

  /// 取单条锁定线详情(含只读 payload 快照)。
  Future<ParamLockDetail> configLockDetail(int id) async =>
      ParamLockDetail.fromJson(
          decodeJsonObject(await _get('/api/config/locks/$id')));

  /// 解锁(删除锁定线);快照本身是不可变历史,删线不影响 config_history。
  Future<void> deleteConfigLock(int id) async =>
      _postJson('/api/config/locks/$id/delete');

  Future<Map<String, dynamic>> scan() async => _postJson('/api/scan');

  /// 智能扫描:识别目录下所有视频的自增命名分组。
  Future<Map<String, dynamic>> smartScan(String dir) async =>
      _postJson('/api/scan/smart', {'dir': dir});

  /// 按传入 dir+regex 预览匹配数(即时反馈用,不依赖已保存配置)。
  Future<Map<String, dynamic>> previewScan(String dir, String regex) async =>
      _postJson('/api/scan/preview', {'dir': dir, 'regex': regex});

  /// 列出目录下全部视频文件(手动指定模式的文件选择器用)。
  Future<List<Map<String, dynamic>>> scanFiles(String dir) async {
    final j = await _postJson('/api/scan/files', {'dir': dir});
    return (j['files'] as List? ?? []).cast<Map<String, dynamic>>();
  }

  // ---- 任务 ----

  /// 任务列表窗口页(滚动加载:默认取最新 100 条;
  /// beforeId=往下翻更旧(取 id 小于 beforeId 的),afterId=往上翻更新(取 id 大于 afterId 的))。
  Future<TaskWindow> tasks({int beforeId = 0, int afterId = 0, int limit = 100}) async {
    final params = <String, String>{'limit': '$limit'};
    if (beforeId > 0) params['before_id'] = '$beforeId';
    if (afterId > 0) params['after_id'] = '$afterId';
    final j = decodeJsonObject(
        await _get(Uri(path: '/api/tasks', queryParameters: params).toString()));
    return TaskWindow(
      (j['tasks'] as List? ?? [])
          .map((e) => TaskInfo.fromJson(e as Map<String, dynamic>))
          .toList(),
      (j['total'] as num?)?.toInt() ?? 0,
      j['has_newer'] as bool? ?? false,
      j['has_older'] as bool? ?? false,
    );
  }

  /// 最近运行过的任务(无则 null)。
  Future<TaskInfo?> latestTask() async {
    final j = decodeJsonObject(await _get('/api/tasks/latest'));
    final b = j['task'];
    if (b == null) return null;
    return TaskInfo.fromJson(b as Map<String, dynamic>);
  }

  /// 任务详情。
  Future<TaskInfo> taskDetail(int id) async =>
      TaskInfo.fromJson(decodeJsonObject(await _get('/api/tasks/$id')));

  /// 创建任务(参数快照在引擎侧取全局配置);run_now=true 时创建即运行。
  /// 切片命名由引擎从项目名派生(项目名-{task}-{seq:03d}.mp4,{task}=批次号=任务 ID),前端不传模板。
  /// 返回创建出的任务。
  Future<TaskInfo> createTask({
    String taskMode = 'standard',
    String name = '',
    required String srcDir,
    String episodeRegex = '',
    List<String> episodeFiles = const [],
    String masterFile = '', // 自定义母版;非空则引擎跳过拼接与重叠检测
    String outDir = '',
    int target = 0,
    bool runNow = false,
    String modelExecution = '',
    int? exportDurationSec,
    HighlightExportPolicyRef? exportPolicyRef,
    SubtitleTaskSnapshot subtitle = const SubtitleTaskSnapshot(),
  }) async {
    validateHighlightCreateRoute(
        taskMode, modelExecution, exportDurationSec, exportPolicyRef);
    final body = <String, dynamic>{
      if (modelExecution == 'center') 'model_execution': 'center',
      if (taskMode == 'highlight' && modelExecution == 'center') ...{
        if (exportDurationSec != null) 'export_duration_sec': exportDurationSec,
        'export_policy_ref': exportPolicyRef!.toJson(),
      },
      'name': name,
      'src_dir': srcDir,
      'episode_regex': episodeRegex,
      'episode_files': episodeFiles,
      'master_file': masterFile,
      'out_dir': outDir,
      'target': target,
      'run_now': runNow,
      'subtitle': subtitleCreateOverlay(
        mode: subtitle.mode,
        conversion: subtitle.conversion,
        rewrite: subtitle.rewrite,
        overrideFont: subtitle.overrideFont,
        fontFile: subtitle.fontFile,
      ),
      ...taskCreateModeField(taskMode),
    };
    final j = await _postJson('/api/tasks', body);
    return TaskInfo.fromJson(j['task'] as Map<String, dynamic>);
  }

  /// 运行任务(断点续跑;已完成版本不重做)。
  /// 引擎空闲→'started';忙→入队 'queued'(一轮结束自动调度)。
  Future<String> runTask(int id) async {
    final j = await _postJson('/api/tasks/$id/run');
    return j['status'] as String? ?? 'started';
  }

  /// 手动暂停:运行中→停止(队列继续);排队中→移出队列。
  Future<void> stopTask(int id) async => _postJson('/api/tasks/$id/stop');

  Future<void> deleteTask(int id) async {
    final resp = await _http.delete(_u('/api/tasks/$id'), headers: _headers);
    _throwUnlessSuccess(resp);
  }

  Future<void> stop() async => _postJson('/api/stop');

  Future<Map<String, dynamic>> runState() async =>
      decodeJsonObject(await _get('/api/run/state'));

  Future<Map<String, dynamic>> ffmpegStatus() async =>
      decodeJsonObject(await _get('/api/ffmpeg/status'));

  /// 引擎 fonts/ 目录的字体文件名列表(色带文字字体下拉用;无目录返回空)。
  Future<List<String>> fonts() async {
    final j = decodeJsonObject(await _get('/api/fonts'));
    return (j['fonts'] as List? ?? []).map((e) => e.toString()).toList();
  }

  /// 手动重试 ffmpeg 就绪流水线(检查/安装进行中时引擎回 409)。
  Future<void> ffmpegRecheck() async => _postJson('/api/ffmpeg/recheck');

  Future<String> _get(String path) async {
    final resp = await _http.get(_u(path), headers: _headers);
    _throwUnlessSuccess(resp);
    return utf8.decode(resp.bodyBytes);
  }

  Future<Map<String, dynamic>> _postJson(String path,
      [Map<String, dynamic>? body]) async {
    final resp = await _http.post(_u(path),
        headers: _headers,
        body: body == null ? '{}' : jsonEncode(body));
    _throwUnlessSuccess(resp);
    return decodeJsonObject(utf8.decode(resp.bodyBytes));
  }

  void _throwUnlessSuccess(http.Response resp) {
    if (resp.statusCode < 200 || resp.statusCode >= 300) {
      throw _responseError(resp);
    }
  }

  ApiException _responseError(http.Response resp) {
    final text = utf8.decode(resp.bodyBytes).trim();
    String message = text;
    String code = '';
    try {
      final j = decodeJsonObject(text);
      final rawError = j['error'];
      final error = rawError is String ? rawError : '';
      final detail = rawError is Map
          ? rawError['message'] as String? ?? ''
          : j['message'] as String? ?? '';
      code = rawError is Map
          ? rawError['code'] as String? ?? ''
          : j['code'] as String? ?? '';
      if (resp.statusCode == 409 && code == 'config_version_conflict') {
        final cfg = j['config'];
        return ConfigVersionConflictException(
            detail.isEmpty ? '配置已被其他窗口修改，已加载最新版本' : detail,
            (j['current_version'] as num?)?.toInt(),
            cfg is Map<String, dynamic> ? cfg : null);
      }
      if (resp.statusCode == 409 && code == 'highlight_export_policy_changed') {
        HighlightExportPolicyResponse? current;
        try {
          current = HighlightExportPolicyResponse.fromJson(j);
        } on FormatException {
          // 策略缺失或非法时保持不可用,由向导提供重试。
        }
        return HighlightExportPolicyChangedException(
            detail.isEmpty ? '高光导出策略已更新，请确认后重试' : detail, current);
      }
      message = error.trim().isNotEmpty
          ? error.trim()
          : detail.trim().isNotEmpty
              ? detail.trim()
              : code.trim().isNotEmpty
                  ? code.trim()
                  : text;
    } catch (_) {}
    if (message.isEmpty) message = '请求失败';
    return ApiException(resp.statusCode, message, code);
  }

  /// 订阅 SSE 事件流;断线由调用方决定重连。
  Stream<EngineEvent> events() async* {
    final req = http.Request('GET', _u('/events'));
    req.headers['X-Fengshen-Token'] = _token;
    final resp = await _http.send(req);
    if (resp.statusCode != 200) {
      throw ApiException(resp.statusCode, 'SSE 连接失败');
    }
    final buf = StringBuffer();
    await for (final chunk in resp.stream.transform(utf8.decoder)) {
      buf.write(chunk);
      var text = buf.toString();
      int idx;
      while ((idx = text.indexOf('\n\n')) >= 0) {
        final frame = text.substring(0, idx);
        text = text.substring(idx + 2);
        for (final line in frame.split('\n')) {
          if (line.startsWith('data: ')) {
            try {
              yield EngineEvent.fromJson(
                  jsonDecode(line.substring(6)) as Map<String, dynamic>);
            } catch (_) {/* 跳过坏帧 */}
          }
        }
      }
      buf
        ..clear()
        ..write(text);
    }
  }
}

class FieldIssue {
  final String field, msg;
  const FieldIssue(this.field, this.msg);
}

class ConfigValidationException implements Exception {
  final List<FieldIssue> issues;
  const ConfigValidationException(this.issues);
  @override
  String toString() => issues.map((e) => '${e.field}: ${e.msg}').join('\n');
}

class ApiException implements Exception {
  final int status;
  final String message;
  final String code;
  const ApiException(this.status, this.message, [this.code = '']);
  @override
  String toString() => 'HTTP $status: $message';
}

class HighlightExportPolicyChangedException extends ApiException {
  final HighlightExportPolicyResponse? currentPolicy;
  const HighlightExportPolicyChangedException(String message, this.currentPolicy)
      : super(409, message, 'highlight_export_policy_changed');
}

/// 乐观锁冲突:携带参数库当前版本与合成配置,供前端整体接管(镜像管理版 CONFLICT)。
class ConfigVersionConflictException extends ApiException {
  final int? currentVersion;
  final Map<String, dynamic>? config;
  const ConfigVersionConflictException(
      String message, this.currentVersion, this.config)
      : super(409, message, 'config_version_conflict');
}
