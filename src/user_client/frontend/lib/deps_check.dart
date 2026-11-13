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
  'ffmpeg': 'ffmpeg / ffprobe',
  'opencl': 'OpenCL',
  'mask': '蒙版资源',
  'sidemodel': '音色处理环境',
  'modelcenter': '模型管理中心',
  'modelcomponents': '模型交付组件',
  'modelweights': '模型权重与组成',
  'voices': '音色库',
  'fonts': '字体资源',
  'cardkey': '授权服务',
  'generation': '生成服务',
  'facedetect': '正脸检测',
  'modelconfig': '模型配置',
  'assets': '资源清单',
  'localauth': '本地授权',
};

String depsLabel(String id) => kDepsLabels[id] ?? id;

const Map<String, String> kDepsDescriptions = {
  'ffmpeg': '视频解码、转码与媒体信息读取',
  'opencl': 'GPU 色彩转换与并行计算加速',
  'mask': '视频处理所需的 mode1 / mode2 模板',
  'sidemodel': '既有音色环境自检，缺失时回落 DSP',
  'modelcenter': '只读检查管理工具身份、健康与界面，不自动启动',
  'modelcomponents': '适用组件的交付证据，不代表推理可用',
  'modelweights': '上次盘点的非空文件组成，不保证兼容或可信',
  'voices': '配音与音频合成所需的音色资源',
  'fonts': '字幕与文字渲染所需的字体文件',
  'cardkey': '授权验证、设备绑定与额度同步',
  'generation': '视频生成任务提交与结果获取',
  'facedetect': '生成服务的正脸检测健康信号，不以本机 Haar 文件替代',
  'modelconfig': '模型提供方与调用参数配置',
  'assets': 'assets_manifest · 五类资源定位',
  'localauth': '开发版本地授权凭据与设备绑定',
};

String depsDescription(String id) => kDepsDescriptions[id] ?? '依赖运行环境检查';

/// 发行版形态:决定依赖清单(需求 3.13)。与引擎 `internal/deps.Edition` 同义。
enum DepsEdition { user, dev }

/// 本客户端的发行版形态。dev_client 副本 = [DepsEdition.dev];
/// user_client 镜像副本须把此常量改为 [DepsEdition.user](唯一差异行)。
const DepsEdition kDepsEdition = DepsEdition.user;

/// 三中心分组(方案 B):资源中心 → 模型中心 → 授权中心。
enum DepsCenter { resource, model, license }

const Map<DepsCenter, String> kDepsCenterLabels = {
  DepsCenter.resource: '资源中心',
  DepsCenter.model: '模型中心',
  DepsCenter.license: '授权中心',
};

/// (mode, [kDepsEdition]) 的三中心分组,与引擎 `internal/deps/checks.go` 严格一致:
/// 分组展平序即清单序(资源 → 模型 → 授权)。单一数据源,[depsIdsFor] 由其派生。
Map<DepsCenter, List<String>> depsGroupsFor(WorkMode mode) {
  final resource = <String>['assets', 'ffmpeg'];
  final model = <String>['modelcenter', 'modelcomponents', 'modelweights'];
  final license = <String>[
    kDepsEdition == DepsEdition.user ? 'cardkey' : 'localauth',
  ];
  switch (mode) {
    case WorkMode.traditional:
      resource.addAll(['opencl', 'mask', 'voices', 'fonts']);
      model.add('sidemodel');
    case WorkMode.ai:
      model.add('generation');
      if (kDepsEdition == DepsEdition.dev) model.add('modelconfig');
      model.add('facedetect');
  }
  return {
    DepsCenter.resource: resource,
    DepsCenter.model: model,
    DepsCenter.license: license,
  };
}

/// (mode, [kDepsEdition]) 的依赖 id 清单 = 三中心分组展平。
/// 客户端据本清单预置完整详单行(先展示「检查中」,需求 3.9);清单外结果不追加,
/// 确保检查过程中的行数、顺序与布局保持稳定。
List<String> depsIdsFor(WorkMode mode) => [
      for (final ids in depsGroupsFor(mode).values) ...ids,
    ];

/// 详单单行视图模型(可变:随 SSE 帧刷新 status/detail)。
class DepsRow {
  final String id;
  final String label;
  final String description;
  DepsStatus status;
  String detail;

  DepsRow(
    this.id, {
    String? label,
    String? description,
    this.status = DepsStatus.checking,
    this.detail = '',
  })  : label = label ?? depsLabel(id),
        description = description ?? depsDescription(id);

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
