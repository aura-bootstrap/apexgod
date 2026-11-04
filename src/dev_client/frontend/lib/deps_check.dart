import 'dart:async';
import 'dart:convert';

import 'work_mode.dart';

/// Phase 3 依赖检查(需求 3)客户端侧:类型、纯 SSE 解析、清单常量与行视图模型。
///
/// 检查在引擎侧真跑(见 backend/internal/deps),经 `POST /api/deps/check` 以 SSE
/// 单趟并发下发、逐项独立回流。本文件只负责:解析 SSE 帧、按 (mode, edition)
/// 预置详单行(使「检查中」态可先于结果展示,需求 3.9)、把状态映射到门禁语义。
///
/// 门禁判据(需求 3.10/3.12):引擎已把「必备项」与「非致命项」编码进 status ——
/// 必备项缺失回 `fail`(禁用确认),非致命项(OpenCL/本地模型/音色库)缺失回
/// `degraded`(展示「降级可用」,不禁用)。客户端因此只需「任一 fail → 禁用确认」,
/// 无需自行区分哪些 id 必备,避免与引擎判据二次分叉。

/// 单项依赖的行状态机(需求 3.9/3.10/3.12)。
enum DepsStatus {
  /// 检查进行中(尚未收到该项结果)。
  checking,

  /// 通过(真跑探针成功)——播放打勾动画落定。
  pass,

  /// 降级可用(非致命项缺失,回退语义生效)——不禁用确认。
  degraded,

  /// 缺失/失败(必备项未通过)——展示明细并禁用确认。
  fail,
}

/// 把引擎 status 线值映射为 [DepsStatus];未知值归一为 fail(与引擎 runOne 同保守取向)。
DepsStatus depsStatusFromWire(String? value) => switch (value) {
      'pass' => DepsStatus.pass,
      'degraded' => DepsStatus.degraded,
      'fail' => DepsStatus.fail,
      _ => DepsStatus.fail,
    };

/// 一帧依赖检查信号:单项结果 / 全部完成 / 引擎未连接 / 传输错误。
enum DepsFrameKind { result, done, engineDown, error }

class DepsFrame {
  final DepsFrameKind kind;

  /// result 帧的依赖 id;其余帧为空。
  final String id;
  final DepsStatus status;
  final String detail;

  const DepsFrame._(
    this.kind, {
    this.id = '',
    this.status = DepsStatus.checking,
    this.detail = '',
  });

  factory DepsFrame.result(String id, DepsStatus status, String detail) =>
      DepsFrame._(DepsFrameKind.result, id: id, status: status, detail: detail);

  const DepsFrame.done() : this._(DepsFrameKind.done);

  const DepsFrame.engineDown()
      : this._(DepsFrameKind.engineDown, detail: '引擎未连接');

  factory DepsFrame.error(String detail) =>
      DepsFrame._(DepsFrameKind.error, detail: detail);

  bool get isResult => kind == DepsFrameKind.result;
  bool get isDone => kind == DepsFrameKind.done;
  bool get isEngineDown => kind == DepsFrameKind.engineDown;
  bool get isError => kind == DepsFrameKind.error;
}

/// 一条 SSE 事件(event 字段 + 拼接后的 data)。
class SseEvent {
  final String event;
  final String data;
  const SseEvent(this.event, this.data);
}

/// 纯 SSE 解析(需求 3.8 逐帧;T3.26 可单测):把已解码文本 chunk 流按 SSE 规范
/// 切成事件流。跨 chunk 缓冲半行;空行派发累积事件;`event:`/`data:` 字段取值并
/// 去掉一个前导空格;忽略注释行(`:`)与未知字段。未遇空行收尾的尾事件按 SSE
/// 规范丢弃(引擎每个事件均以 `\n\n` 结束,截断流不应伪造 done/结果帧)。
Stream<SseEvent> parseSseChunks(Stream<String> chunks) async* {
  var buffer = '';
  String? event;
  final data = <String>[];

  await for (final chunk in chunks) {
    buffer += chunk;
    var nl = buffer.indexOf('\n');
    while (nl >= 0) {
      var line = buffer.substring(0, nl);
      buffer = buffer.substring(nl + 1);
      if (line.endsWith('\r')) line = line.substring(0, line.length - 1);
      if (line.isEmpty) {
        if (event != null || data.isNotEmpty) {
          yield SseEvent(event ?? 'message', data.join('\n'));
        }
        event = null;
        data.clear();
      } else if (!line.startsWith(':')) {
        final colon = line.indexOf(':');
        final field = colon < 0 ? line : line.substring(0, colon);
        var value = colon < 0 ? '' : line.substring(colon + 1);
        if (value.startsWith(' ')) value = value.substring(1);
        if (field == 'event') {
          event = value;
        } else if (field == 'data') {
          data.add(value);
        }
      }
      nl = buffer.indexOf('\n');
    }
  }
}

/// 把一条 SSE 事件映射为 [DepsFrame];未知事件返回 null(忽略)。
/// `dep-result` 的 data 为 {id,status,detail} JSON;解析失败归一为 error 帧。
DepsFrame? depsFrameFromSse(SseEvent event) {
  switch (event.event) {
    case 'dep-result':
      try {
        final decoded = jsonDecode(event.data);
        if (decoded is Map) {
          return DepsFrame.result(
            (decoded['id'] as String?) ?? '',
            depsStatusFromWire(decoded['status'] as String?),
            (decoded['detail'] as String?) ?? '',
          );
        }
      } catch (_) {
        return DepsFrame.error('依赖结果帧解析失败');
      }
      return DepsFrame.error('依赖结果帧格式非法');
    case 'done':
      return DepsFrame.done();
    default:
      return null;
  }
}

/// 依赖 id → 用户可见中文标签(详单行用)。未知 id 回落为 id 本身。
const Map<String, String> kDepsLabels = {
  'ffmpeg': 'ffmpeg / ffprobe 大版本 8 成对自检',
  'opencl': 'OpenCL 能力探测(GPU 色彩流水线)',
  'mask': '蒙版资源 mode1 / mode2 模板集',
  'sidemodel': '本地模型 sidecar(venv + 脚本 + checkpoints)',
  'voices': '音色库 voices 抽样解码',
  'fonts': '字体目录最小文字渲染',
  'cardkey': '卡密服务真实往返',
  'localauth': '本地授权就绪',
  'generation': '生成服务连通',
  'facedetect': 'OpenCV 正脸检测(opencv_haar)',
  'modelconfig': '模型 / Provider 配置就绪',
};

String depsLabel(String id) => kDepsLabels[id] ?? id;

/// 发行版形态:决定依赖清单(需求 3.13)。与引擎 `internal/deps.Edition` 同义。
enum DepsEdition { user, dev }

/// 本客户端的发行版形态。dev_client 副本 = [DepsEdition.dev];
/// user_client 镜像副本须把此常量改为 [DepsEdition.user](唯一差异行)。
const DepsEdition kDepsEdition = DepsEdition.dev;

/// (mode, [kDepsEdition]) 的依赖 id 清单,与引擎 `internal/deps/checks.go` 严格一致:
///
///   traditional(dev)  = ffmpeg opencl mask sidemodel voices fonts localauth
///   traditional(user) = ffmpeg opencl mask sidemodel voices fonts cardkey
///   ai(dev)           = ffmpeg generation modelconfig facedetect
///   ai(user)          = cardkey generation facedetect ffmpeg
///
/// 客户端据本清单预置详单行(先展示「检查中」,需求 3.9);引擎实际回流若含清单外
/// id(edition 判定差异),对话框按到达追加行,不丢弃。
List<String> depsIdsFor(WorkMode mode) {
  switch (mode) {
    case WorkMode.traditional:
      final ids = <String>['ffmpeg', 'opencl', 'mask', 'sidemodel', 'voices', 'fonts'];
      ids.add(kDepsEdition == DepsEdition.user ? 'cardkey' : 'localauth');
      return ids;
    case WorkMode.ai:
      if (kDepsEdition == DepsEdition.dev) {
        return const <String>['ffmpeg', 'generation', 'modelconfig', 'facedetect'];
      }
      return const <String>['cardkey', 'generation', 'facedetect', 'ffmpeg'];
  }
}

/// 详单单行视图模型(可变:随 SSE 帧刷新 status/detail)。
class DepsRow {
  final String id;
  final String label;
  DepsStatus status;
  String detail;

  DepsRow(
    this.id, {
    String? label,
    this.status = DepsStatus.checking,
    this.detail = '',
  }) : label = label ?? depsLabel(id);

  /// 必备项失败(门禁项,需求 3.10)。degraded 非致命不计入(需求 3.12)。
  bool get isFatal => status == DepsStatus.fail;
}

/// 预置某模式的详单行(全部 [DepsStatus.checking])。
List<DepsRow> initialDepsRows(WorkMode mode) =>
    depsIdsFor(mode).map(DepsRow.new).toList();

/// 门禁:任一行 fail 即阻塞确认(需求 3.10);degraded/checking 不阻塞。
bool depsRowsBlock(List<DepsRow> rows) => rows.any((row) => row.isFatal);

/// 选定模式后触发一次依赖检查的回调(引擎侧 SSE 流)。
typedef DepsCheckHandler = Stream<DepsFrame> Function(WorkMode target);
