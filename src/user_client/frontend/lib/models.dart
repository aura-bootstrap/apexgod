import 'dart:convert';

/// 与 Go 侧 config.json 完全一致的字典模型 + 声明式字段定义。
/// 不做强类型镜像,保证与 internal/config 格式零偏差(round-trip 无损)。

Object? getPath(Map<String, dynamic> cfg, String path) {
  dynamic node = cfg;
  for (final part in path.split('.')) {
    if (node is! Map<String, dynamic>) return null;
    node = node[part];
  }
  return node;
}

/// 数值解析容错:int/double/string 互通。
double? asDouble(Object? v) {
  if (v is num) return v.toDouble();
  if (v is String) return double.tryParse(v);
  return null;
}

enum FieldKind { text, integer, decimal, slider, range, chips, dropdown, multiline, colorlist, fontfile, path, videofile, bool }

class FieldDef {
  final String key; // json 路径
  final String label;
  final FieldKind kind;
  final String? hint;
  final List<String> options; // chips / dropdown
  final Map<String, String> optionLabels; // dropdown 选项显示名(空=显示原值)
  final double sliderMin, sliderMax; // slider 用
  final String? unit;
  final bool rangeInteger; // 双向滑条取整回写
  final bool expandableRange; // 上限可随输入扩展超出 sliderMax
  final double? hardMin, hardMax; // 编辑框极限保护(空=用滑杆行程)
  const FieldDef(this.key, this.label, this.kind,
      {this.hint,
      this.options = const [],
      this.optionLabels = const {},
      this.sliderMin = 0,
      this.sliderMax = 1,
      this.unit,
      this.rangeInteger = false,
      this.expandableRange = false,
      this.hardMin,
      this.hardMax});
}

/// GET /api/tasks 的一页窗口。游标使用本地 sequence，字符串 job ID 不参与分页。
class TaskWindow {
  final List<TaskInfo> tasks;
  final int total;
  final bool hasNewer, hasOlder;
  const TaskWindow(this.tasks, this.total, this.hasNewer, this.hasOlder);
}

const v3JobStatuses = <String>{
  'queued',
  'submitting',
  'running',
  'cancel_requested',
  'needs_review',
  'succeeded',
  'failed',
  'cancelled',
};

const v3ActiveJobStatuses = <String>{
  'queued',
  'submitting',
  'running',
  'cancel_requested',
};

final _rfc3339Pattern = RegExp(
    r'^\d{4}-\d{2}-\d{2}[Tt]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:[Zz]|[+-]\d{2}:\d{2})$');

DateTime _requiredRfc3339(Object? value, String field) {
  if (value is! String || !_rfc3339Pattern.hasMatch(value)) {
    throw FormatException('V3 $field 必须是 RFC3339 字符串');
  }
  final parsed = DateTime.tryParse(value);
  if (parsed == null) throw FormatException('V3 $field 不是有效时间');
  return parsed;
}

DateTime? _optionalRfc3339(Object? value, String field) {
  if (value == null || value == '') return null;
  return _requiredRfc3339(value, field);
}

String _requiredJobId(Object? value) {
  if (value is! String || value.isEmpty) {
    throw const FormatException('V3 job ID 必须是非空字符串');
  }
  return value;
}

String _jobStatus(Object? value, {bool allowEmpty = false}) {
  if (allowEmpty && (value == null || value == '')) return '';
  if (value is! String || !v3JobStatuses.contains(value)) {
    throw FormatException('未知 V3 任务状态: $value');
  }
  return value;
}

/// 文生视频的通用四字段输入。平台私有字段不会投影到通用 UI 模型。
class GenerationInput {
  final String prompt;
  final String resolution;
  final int durationSeconds;
  final String ratio;

  const GenerationInput({
    this.prompt = '',
    this.resolution = '',
    this.durationSeconds = 0,
    this.ratio = '',
  });

  factory GenerationInput.fromJson(Object? value) {
    if (value is! Map) return const GenerationInput();
    return GenerationInput(
      prompt: value['prompt'] is String ? value['prompt'] as String : '',
      resolution:
          value['resolution'] is String ? value['resolution'] as String : '',
      durationSeconds: value['duration_seconds'] is num
          ? (value['duration_seconds'] as num).toInt()
          : 0,
      ratio: value['ratio'] is String ? value['ratio'] as String : '',
    );
  }

  Map<String, dynamic> toJson() => {
        'prompt': prompt,
        'resolution': resolution,
        'duration_seconds': durationSeconds,
        'ratio': ratio,
      };
}

class TaskErrorInfo {
  final String code;
  final String message;
  const TaskErrorInfo({this.code = '', this.message = ''});

  factory TaskErrorInfo.fromJson(Object? value) {
    if (value is! Map) return const TaskErrorInfo();
    return TaskErrorInfo(
      code: value['code'] is String ? value['code'] as String : '',
      message: value['message'] is String ? value['message'] as String : '',
    );
  }

  String get label {
    if (message.trim().isNotEmpty) return message.trim();
    return code.trim();
  }
}

/// 规范化产物及其本地交付状态；不包含缓存 key、签名 URL 或平台原始响应。
class ArtifactInfo {
  final String id;
  final String kind;
  final int schemaVersion;
  final int size;
  final String sha256;
  final DateTime? expiresAt;
  final String state;
  final String deliveryPath;
  final int deliverySize;
  final String deliverySha256;
  final String error;

  const ArtifactInfo({
    required this.id,
    this.kind = '',
    this.schemaVersion = 0,
    this.size = 0,
    this.sha256 = '',
    this.expiresAt,
    this.state = 'pending',
    this.deliveryPath = '',
    this.deliverySize = 0,
    this.deliverySha256 = '',
    this.error = '',
  });

  factory ArtifactInfo.fromJson(Map<String, dynamic> j) => ArtifactInfo(
        id: _requiredJobId(j['id']),
        kind: j['kind'] is String ? j['kind'] as String : '',
        schemaVersion: (j['schema_version'] as num?)?.toInt() ?? 0,
        size: (j['size'] as num?)?.toInt() ?? 0,
        sha256: j['sha256'] is String ? j['sha256'] as String : '',
        expiresAt: _optionalRfc3339(j['expires_at'], 'artifact.expires_at'),
        state: j['state'] is String ? j['state'] as String : 'pending',
        deliveryPath:
            j['delivery_path'] is String ? j['delivery_path'] as String : '',
        deliverySize: (j['delivery_size'] as num?)?.toInt() ?? 0,
        deliverySha256: j['delivery_sha256'] is String
            ? j['delivery_sha256'] as String
            : '',
        error: j['error'] is String ? j['error'] as String : '',
      );

  bool get delivered => state == 'delivered';
  bool get canOpen => delivered && deliveryPath.isNotEmpty;

  String get kindLabel => switch (kind) {
        'video' => '视频',
        'slice_plan' => '切片计划',
        _ => '产物',
      };

  String get stateLabel => switch (state) {
        'pending' => '等待远端产物',
        'ready' => '待下载',
        'delivering' => '下载交付中',
        'delivered' => '已交付',
        'failed' => '交付失败',
        _ => '状态未知',
      };
}

/// V3 本地任务。status 是本地任务/交付综合状态，remoteStatus 仅描述远端生成。
class TaskInfo {
  final int sequence;
  final String id;
  final String remoteId;
  final String name;
  final String status;
  final String remoteStatus;
  final GenerationInput input;
  final String outputDir;
  final List<ArtifactInfo> artifacts;
  final bool runRequested;
  final bool autoDownload;
  final bool downloadRequested;
  final bool createUnknown;
  final TaskErrorInfo? lastError;
  final DateTime createdAt;
  final DateTime updatedAt;
  final DateTime? remoteCreatedAt;

  const TaskInfo({
    required this.id,
    required this.name,
    required this.status,
    required this.createdAt,
    required this.updatedAt,
    this.sequence = 0,
    this.remoteId = '',
    this.remoteStatus = '',
    this.input = const GenerationInput(),
    this.outputDir = '',
    this.artifacts = const [],
    this.runRequested = false,
    this.autoDownload = true,
    this.downloadRequested = false,
    this.createUnknown = false,
    this.lastError,
    this.remoteCreatedAt,
  });

  factory TaskInfo.fromJson(Map<String, dynamic> j) {
    final error = j['last_error'];
    return TaskInfo(
      sequence: (j['sequence'] as num?)?.toInt() ?? 0,
      id: _requiredJobId(j['id']),
      remoteId: j['job_id'] is String ? j['job_id'] as String : '',
      name: j['name'] is String ? j['name'] as String : '',
      status: _jobStatus(j['status']),
      remoteStatus: _jobStatus(j['remote_status'], allowEmpty: true),
      input: GenerationInput.fromJson(j['input']),
      outputDir:
          j['output_dir'] is String ? j['output_dir'] as String : '',
      artifacts: (j['artifacts'] as List? ?? const [])
          .whereType<Map>()
          .map((e) => ArtifactInfo.fromJson(e.cast<String, dynamic>()))
          .toList(),
      runRequested: j['run_requested'] as bool? ?? false,
      autoDownload: j['auto_download'] as bool? ?? true,
      downloadRequested: j['download_requested'] as bool? ?? false,
      createUnknown: j['create_unknown'] as bool? ?? false,
      lastError: error is Map ? TaskErrorInfo.fromJson(error) : null,
      createdAt: _requiredRfc3339(j['created_at'], 'created_at'),
      updatedAt: _requiredRfc3339(j['updated_at'], 'updated_at'),
      remoteCreatedAt:
          _optionalRfc3339(j['remote_created_at'], 'remote_created_at'),
    );
  }

  bool get active => v3ActiveJobStatuses.contains(status);
  bool get terminal =>
      status == 'succeeded' || status == 'failed' || status == 'cancelled';
  bool get needsReview => status == 'needs_review';
  bool get remoteActive => v3ActiveJobStatuses.contains(remoteStatus);
  bool get canRun => status == 'queued' && !runRequested;
  bool get canCancel => active && runRequested;
  bool get awaitingDownload =>
      status == 'running' &&
      remoteStatus == 'succeeded' &&
      !runRequested &&
      artifacts.any((a) => !a.delivered);
  bool get canDownload =>
      (remoteStatus == 'succeeded' || status == 'succeeded') &&
      artifacts.any((a) => !a.delivered);
  bool get canDelete {
    final unrequestedDraft = status == 'queued' &&
        !runRequested &&
        remoteId.isEmpty &&
        !createUnknown;
    return unrequestedDraft ||
        (!active &&
            !createUnknown &&
            !remoteActive &&
            remoteStatus != 'needs_review');
  }

  int get deliveredCount => artifacts.where((a) => a.delivered).length;
  bool get allArtifactsDelivered =>
      artifacts.isNotEmpty && deliveredCount == artifacts.length;
  double get deliveryProgress => artifacts.isEmpty
      ? (status == 'succeeded' ? 1 : 0)
      : deliveredCount / artifacts.length;

  String get statusLabel =>
      awaitingDownload ? '待下载' : jobStatusLabel(status);
  String get remoteStatusLabel =>
      remoteStatus.isEmpty ? '尚未提交' : jobStatusLabel(remoteStatus);

  String get createdLabel => formatTaskTime(createdAt);
}

String jobStatusLabel(String status) => switch (status) {
      'queued' => '排队等待',
      'submitting' => '提交中',
      'running' => '运行中',
      'cancel_requested' => '取消中',
      'needs_review' => '需要人工核查',
      'succeeded' => '已完成',
      'failed' => '失败',
      'cancelled' => '已取消',
      _ => '未知状态',
    };

String formatTaskTime(DateTime value, {bool seconds = false}) {
  final d = value.toLocal();
  String two(int v) => v.toString().padLeft(2, '0');
  final date = '${d.year}-${two(d.month)}-${two(d.day)}';
  final time = '${two(d.hour)}:${two(d.minute)}';
  return seconds ? '$date $time:${two(d.second)}' : '$date $time';
}

/// /api/run/state 的安全投影。V3 task_id/active_task_ids 都是字符串，绝不做数值转换。
class RunStateInfo {
  final bool running;
  final List<String> activeTaskIds;
  final int queued;
  final String stage;
  final String taskId;

  const RunStateInfo({
    this.running = false,
    this.activeTaskIds = const [],
    this.queued = 0,
    this.stage = '',
    this.taskId = '',
  });

  factory RunStateInfo.fromJson(Map<String, dynamic> j) => RunStateInfo(
        running: j['running'] as bool? ?? false,
        activeTaskIds: (j['active_task_ids'] as List? ?? const [])
            .whereType<String>()
            .where((id) => id.isNotEmpty)
            .toList(),
        queued: (j['queued'] as num?)?.toInt() ?? 0,
        stage: j['stage'] is String ? j['stage'] as String : '',
        taskId: j['task_id'] is String ? j['task_id'] as String : '',
      );

  String get primaryTaskId =>
      taskId.isNotEmpty ? taskId : (activeTaskIds.isEmpty ? '' : activeTaskIds.first);
}

/// 智能扫描识别出的一部连续剧候选。
class ScanCandidate {
  final String name;
  final String regex;
  final int count;
  final int first;
  final int last;
  final int sizeBytes;
  final List<String> samples;
  const ScanCandidate(this.name, this.regex, this.count, this.first, this.last,
      this.sizeBytes, this.samples);

  factory ScanCandidate.fromJson(Map<String, dynamic> j) => ScanCandidate(
        j['name'] as String? ?? '未命名剧集',
        j['regex'] as String? ?? '',
        (j['count'] as num?)?.toInt() ?? 0,
        (j['first'] as num?)?.toInt() ?? 0,
        (j['last'] as num?)?.toInt() ?? 0,
        (j['size_bytes'] as num?)?.toInt() ?? 0,
        (j['samples'] as List?)?.map((e) => e.toString()).toList() ?? const [],
      );

  String get sizeLabel {
    final gb = sizeBytes / 1024 / 1024 / 1024;
    return gb >= 1 ? '${gb.toStringAsFixed(1)} GB' : '${(sizeBytes / 1024 / 1024).round()} MB';
  }
}

/// 引擎 SSE。V3 任务事件为 v3_job，携带完整规范化 Job 和字符串 job_id。
class EngineEvent {
  final String type;
  final String level;
  final String jobId;
  final TaskInfo? task;
  final TaskErrorInfo? error;
  final String msg;
  final String ts;

  const EngineEvent({
    required this.type,
    this.level = '',
    this.jobId = '',
    this.task,
    this.error,
    this.msg = '',
    this.ts = '',
  });

  factory EngineEvent.fromJson(Map<String, dynamic> j) {
    final rawTask = j['job'];
    final rawError = j['error'];
    return EngineEvent(
      type: j['type'] is String ? j['type'] as String : 'log',
      level: j['level'] is String ? j['level'] as String : '',
      jobId: j['job_id'] is String ? j['job_id'] as String : '',
      task: rawTask is Map
          ? TaskInfo.fromJson(rawTask.cast<String, dynamic>())
          : null,
      error: rawError is Map ? TaskErrorInfo.fromJson(rawError) : null,
      msg: j['msg'] is String ? j['msg'] as String : '',
      ts: j['ts'] is String ? j['ts'] as String : '',
    );
  }
}

Map<String, dynamic> decodeJsonObject(String body) =>
    jsonDecode(body) as Map<String, dynamic>;
