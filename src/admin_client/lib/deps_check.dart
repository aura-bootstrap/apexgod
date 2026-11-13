import 'dart:async';
import 'dart:convert';

import 'work_mode.dart';

enum DepsStatus { checking, pass, degraded, fail }

DepsStatus depsStatusFromWire(String? value) => switch (value) {
      'pass' => DepsStatus.pass,
      'degraded' => DepsStatus.degraded,
      'fail' => DepsStatus.fail,
      _ => DepsStatus.fail,
    };

enum DepsFrameKind { result, done, engineDown, error }

class DepsFrame {
  final DepsFrameKind kind;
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

  bool get isDone => kind == DepsFrameKind.done;
}

class SseEvent {
  final String event;
  final String data;
  const SseEvent(this.event, this.data);
}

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
      return const DepsFrame.done();
    default:
      return null;
  }
}

const Map<String, String> kDepsLabels = {
  'engine': '引擎连接与本地控制服务',
  'modelcenter': '模型管理中心',
  'modelcomponents': '模型交付组件',
  'modelweights': '模型权重与组成',
  'session': '管理会话',
};

String depsLabel(String id) => kDepsLabels[id] ?? id;

const Map<String, String> kDepsDescriptions = {
  'engine': '管理端与本地引擎的控制通道',
  'modelcenter': '只读检查管理工具身份、健康与界面，不自动启动',
  'modelcomponents': '只读组件交付证据，无本地推理必需项',
  'modelweights': '上次盘点的文件组成，不保证兼容、可信或推理可用',
  'session': '登录态与记住令牌有效性',
};

String depsDescription(String id) => kDepsDescriptions[id] ?? '依赖运行环境检查';

/// 三中心分组(方案 B):资源中心 → 模型中心 → 授权中心。
enum DepsCenter { resource, model, license }

const Map<DepsCenter, String> kDepsCenterLabels = {
  DepsCenter.resource: '资源中心',
  DepsCenter.model: '模型中心',
  DepsCenter.license: '授权中心',
};

/// 管理版三中心分组,与引擎 adminapp 清单序一致(引擎 → 模型三 → 会话)。
Map<DepsCenter, List<String>> depsGroupsFor(WorkMode _) => {
      DepsCenter.resource: ['engine'],
      DepsCenter.model: ['modelcenter', 'modelcomponents', 'modelweights'],
      DepsCenter.license: ['session'],
    };

List<String> depsIdsFor(WorkMode mode) => [
      for (final ids in depsGroupsFor(mode).values) ...ids,
    ];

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
}

List<DepsRow> initialDepsRows(WorkMode mode) =>
    depsIdsFor(mode).map(DepsRow.new).toList();

typedef DepsCheckHandler = Stream<DepsFrame> Function(WorkMode target);
