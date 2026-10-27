Map<String, dynamic> _object(dynamic value, String path) {
  if (value is! Map) throw FormatException('$path must be an object');
  return Map<String, dynamic>.from(value);
}

void _keys(Map<String, dynamic> value, Set<String> keys, String path) {
  final missing = keys.difference(value.keys.toSet());
  final unknown = value.keys.toSet().difference(keys);
  if (missing.isNotEmpty) {
    throw FormatException('$path missing ${missing.join(',')}');
  }
  if (unknown.isNotEmpty) {
    throw FormatException('$path contains unsupported ${unknown.join(',')}');
  }
}

String _string(Map<String, dynamic> value, String key) {
  final result = value[key];
  if (result is! String) throw FormatException('$key must be a string');
  return result;
}

int _int(Map<String, dynamic> value, String key) {
  final result = value[key];
  if (result is! num || result % 1 != 0) {
    throw FormatException('$key must be an integer');
  }
  return result.toInt();
}

bool _bool(Map<String, dynamic> value, String key) {
  final result = value[key];
  if (result is! bool) throw FormatException('$key must be a boolean');
  return result;
}

DateTime _date(Map<String, dynamic> value, String key) {
  final parsed = DateTime.tryParse(_string(value, key));
  if (parsed == null) throw FormatException('$key must be an RFC3339 time');
  return parsed;
}

class FakePolicy {
  final String submitMode;
  final String artifactKind;
  final int pendingPolls;
  final String submitError;
  final String statusError;
  final String finalError;
  final String cancelMode;

  const FakePolicy({
    required this.submitMode,
    required this.artifactKind,
    required this.pendingPolls,
    required this.submitError,
    required this.statusError,
    required this.finalError,
    required this.cancelMode,
  });

  factory FakePolicy.fromJson(Map<String, dynamic> json) {
    const keys = {
      'submit_mode', 'artifact_kind', 'pending_polls', 'submit_error',
      'status_error', 'final_error', 'cancel_mode',
    };
    _keys(json, keys, 'fake');
    return FakePolicy(
      submitMode: _string(json, 'submit_mode'),
      artifactKind: _string(json, 'artifact_kind'),
      pendingPolls: _int(json, 'pending_polls'),
      submitError: _string(json, 'submit_error'),
      statusError: _string(json, 'status_error'),
      finalError: _string(json, 'final_error'),
      cancelMode: _string(json, 'cancel_mode'),
    );
  }

  Map<String, dynamic> toJson() => {
    'submit_mode': submitMode,
    'artifact_kind': artifactKind,
    'pending_polls': pendingPolls,
    'submit_error': submitError,
    'status_error': statusError,
    'final_error': finalError,
    'cancel_mode': cancelMode,
  };

  FakePolicy copyWith({
    String? submitMode,
    String? artifactKind,
    int? pendingPolls,
    String? submitError,
    String? statusError,
    String? finalError,
    String? cancelMode,
  }) => FakePolicy(
    submitMode: submitMode ?? this.submitMode,
    artifactKind: artifactKind ?? this.artifactKind,
    pendingPolls: pendingPolls ?? this.pendingPolls,
    submitError: submitError ?? this.submitError,
    statusError: statusError ?? this.statusError,
    finalError: finalError ?? this.finalError,
    cancelMode: cancelMode ?? this.cancelMode,
  );
}

class GenerationConfig {
  final String defaultPrompt;
  final int width;
  final int height;
  final int fps;

  const GenerationConfig({
    required this.defaultPrompt,
    required this.width,
    required this.height,
    required this.fps,
  });

  factory GenerationConfig.fromJson(Map<String, dynamic> json) {
    _keys(json, {'default_prompt', 'width', 'height', 'fps'}, 'generation');
    return GenerationConfig(
      defaultPrompt: _string(json, 'default_prompt'),
      width: _int(json, 'width'),
      height: _int(json, 'height'),
      fps: _int(json, 'fps'),
    );
  }

  Map<String, dynamic> toJson() => {
    'default_prompt': defaultPrompt,
    'width': width,
    'height': height,
    'fps': fps,
  };
}

class RenderConfig {
  final int pollIntervalMS;
  final int maxPolls;
  final int maxArtifactBytes;
  final int maxMaterials;
  final int maxSourceDurationMS;
  final int maxPlanSegments;
  final int maxOutputDurationMS;
  final int maxWidth;
  final int maxHeight;
  final int maxFPS;

  const RenderConfig({
    required this.pollIntervalMS,
    required this.maxPolls,
    required this.maxArtifactBytes,
    required this.maxMaterials,
    required this.maxSourceDurationMS,
    required this.maxPlanSegments,
    required this.maxOutputDurationMS,
    required this.maxWidth,
    required this.maxHeight,
    required this.maxFPS,
  });

  factory RenderConfig.fromJson(Map<String, dynamic> json) {
    _keys(json, const {
      'poll_interval_ms', 'max_polls', 'max_artifact_bytes', 'max_materials',
      'max_source_duration_ms', 'max_plan_segments', 'max_output_duration_ms',
      'max_width', 'max_height', 'max_fps',
    }, 'render');
    return RenderConfig(
      pollIntervalMS: _int(json, 'poll_interval_ms'),
      maxPolls: _int(json, 'max_polls'),
      maxArtifactBytes: _int(json, 'max_artifact_bytes'),
      maxMaterials: _int(json, 'max_materials'),
      maxSourceDurationMS: _int(json, 'max_source_duration_ms'),
      maxPlanSegments: _int(json, 'max_plan_segments'),
      maxOutputDurationMS: _int(json, 'max_output_duration_ms'),
      maxWidth: _int(json, 'max_width'),
      maxHeight: _int(json, 'max_height'),
      maxFPS: _int(json, 'max_fps'),
    );
  }

  Map<String, dynamic> toJson() => {
    'poll_interval_ms': pollIntervalMS,
    'max_polls': maxPolls,
    'max_artifact_bytes': maxArtifactBytes,
    'max_materials': maxMaterials,
    'max_source_duration_ms': maxSourceDurationMS,
    'max_plan_segments': maxPlanSegments,
    'max_output_duration_ms': maxOutputDurationMS,
    'max_width': maxWidth,
    'max_height': maxHeight,
    'max_fps': maxFPS,
  };
}

class V3Config {
  final int contractVersion;
  final FakePolicy fake;
  final GenerationConfig generation;
  final RenderConfig render;

  const V3Config({
    required this.contractVersion,
    required this.fake,
    required this.generation,
    required this.render,
  });

  factory V3Config.initial() => const V3Config(
    contractVersion: 1,
    fake: FakePolicy(
      submitMode: 'immediate',
      artifactKind: 'video',
      pendingPolls: 2,
      submitError: 'none',
      statusError: 'none',
      finalError: 'none',
      cancelMode: 'supported',
    ),
    generation: GenerationConfig(
      defaultPrompt: '离线 V3 视频实验', width: 640, height: 360, fps: 30,
    ),
    render: RenderConfig(
      pollIntervalMS: 10,
      maxPolls: 20,
      maxArtifactBytes: 67108864,
      maxMaterials: 8,
      maxSourceDurationMS: 600000,
      maxPlanSegments: 16,
      maxOutputDurationMS: 600000,
      maxWidth: 1920,
      maxHeight: 1080,
      maxFPS: 60,
    ),
  );

  factory V3Config.fromJson(Map<String, dynamic> json) {
    _keys(json, {'contract_version', 'fake', 'generation', 'render'}, 'config');
    final version = _int(json, 'contract_version');
    if (version != 1) throw FormatException('unsupported contract_version $version');
    return V3Config(
      contractVersion: version,
      fake: FakePolicy.fromJson(_object(json['fake'], 'fake')),
      generation: GenerationConfig.fromJson(_object(json['generation'], 'generation')),
      render: RenderConfig.fromJson(_object(json['render'], 'render')),
    );
  }

  Map<String, dynamic> toJson() => {
    'contract_version': contractVersion,
    'fake': fake.toJson(),
    'generation': generation.toJson(),
    'render': render.toJson(),
  };

  V3Config copyWith({FakePolicy? fake, GenerationConfig? generation, RenderConfig? render}) =>
      V3Config(
        contractVersion: contractVersion,
        fake: fake ?? this.fake,
        generation: generation ?? this.generation,
        render: render ?? this.render,
      );
}

class LocalMaterial {
  final String id;
  final String name;
  final String path;
  final int size;
  final int durationMS;

  const LocalMaterial({
    required this.id,
    required this.name,
    required this.path,
    this.size = 0,
    this.durationMS = 0,
  });

  factory LocalMaterial.fromJson(Map<String, dynamic> json) => LocalMaterial(
    id: _string(json, 'id'),
    name: _string(json, 'name'),
    path: _string(json, 'path'),
    size: _int(json, 'size'),
    durationMS: _int(json, 'duration_ms'),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'path': path,
    'size': size,
    'duration_ms': durationMS,
  };
}

class ArtifactRecord {
  final String id;
  final String kind;
  final int schemaVersion;
  final int size;
  final String sha256;
  final String sourcePath;
  final String deliveryPath;
  final int deliverySize;
  final String deliverySHA256;

  const ArtifactRecord({
    required this.id,
    required this.kind,
    required this.schemaVersion,
    required this.size,
    required this.sha256,
    required this.sourcePath,
    required this.deliveryPath,
    required this.deliverySize,
    required this.deliverySHA256,
  });

  factory ArtifactRecord.fromJson(Map<String, dynamic> json) => ArtifactRecord(
    id: _string(json, 'id'),
    kind: _string(json, 'kind'),
    schemaVersion: _int(json, 'schema_version'),
    size: _int(json, 'size'),
    sha256: _string(json, 'sha256'),
    sourcePath: _string(json, 'source_path'),
    deliveryPath: _string(json, 'delivery_path'),
    deliverySize: _int(json, 'delivery_size'),
    deliverySHA256: _string(json, 'delivery_sha256'),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'kind': kind,
    'schema_version': schemaVersion,
    'size': size,
    'sha256': sha256,
    'source_path': sourcePath,
    'delivery_path': deliveryPath,
    'delivery_size': deliverySize,
    'delivery_sha256': deliverySHA256,
  };
}

class V3Error {
  final String code;
  final String message;
  const V3Error(this.code, this.message);

  factory V3Error.fromJson(Map<String, dynamic> json) =>
      V3Error(_string(json, 'code'), _string(json, 'message'));
  Map<String, dynamic> toJson() => {'code': code, 'message': message};
}

class V3Job {
  final String id;
  final String name;
  final String prompt;
  final List<LocalMaterial> materials;
  final V3Config config;
  final String status;
  final String stage;
  final String submissionState;
  final String providerRef;
  final int submitAttempts;
  final int pollAttempts;
  final List<ArtifactRecord> artifacts;
  final bool cancelRequested;
  final String cancelOutcome;
  final V3Error? cancelError;
  final V3Error? lastError;
  final DateTime createdAt;
  final DateTime updatedAt;

  const V3Job({
    required this.id,
    required this.name,
    required this.prompt,
    required this.materials,
    required this.config,
    required this.status,
    required this.stage,
    required this.submissionState,
    this.providerRef = '',
    this.submitAttempts = 0,
    this.pollAttempts = 0,
    this.artifacts = const [],
    this.cancelRequested = false,
    this.cancelOutcome = '',
    this.cancelError,
    this.lastError,
    required this.createdAt,
    required this.updatedAt,
  });

  bool get isActive => const {'queued', 'submitting', 'running', 'cancel_requested'}.contains(status);
  bool get isTerminal => const {'succeeded', 'failed', 'cancelled'}.contains(status);

  factory V3Job.fromJson(Map<String, dynamic> json) => V3Job(
    id: _string(json, 'id'),
    name: _string(json, 'name'),
    prompt: _string(json, 'prompt'),
    materials: (json['materials'] as List? ?? const [])
        .map((value) => LocalMaterial.fromJson(_object(value, 'material'))).toList(),
    config: V3Config.fromJson(_object(json['config'], 'config')),
    status: _string(json, 'status'),
    stage: _string(json, 'stage'),
    submissionState: _string(json, 'submission_state'),
    providerRef: json['provider_ref'] as String? ?? '',
    submitAttempts: _int(json, 'submit_attempts'),
    pollAttempts: _int(json, 'poll_attempts'),
    artifacts: (json['artifacts'] as List? ?? const [])
        .map((value) => ArtifactRecord.fromJson(_object(value, 'artifact'))).toList(),
    cancelRequested: _bool(json, 'cancel_requested'),
    cancelOutcome: json['cancel_outcome'] as String? ?? '',
    cancelError: json['cancel_error'] == null
        ? null : V3Error.fromJson(_object(json['cancel_error'], 'cancel_error')),
    lastError: json['last_error'] == null
        ? null : V3Error.fromJson(_object(json['last_error'], 'last_error')),
    createdAt: _date(json, 'created_at'),
    updatedAt: _date(json, 'updated_at'),
  );

  Map<String, dynamic> toJson() => {
    'id': id,
    'name': name,
    'prompt': prompt,
    'materials': materials.map((value) => value.toJson()).toList(),
    'config': config.toJson(),
    'status': status,
    'stage': stage,
    'submission_state': submissionState,
    if (providerRef.isNotEmpty) 'provider_ref': providerRef,
    'submit_attempts': submitAttempts,
    'poll_attempts': pollAttempts,
    'artifacts': artifacts.map((value) => value.toJson()).toList(),
    'cancel_requested': cancelRequested,
    if (cancelOutcome.isNotEmpty) 'cancel_outcome': cancelOutcome,
    if (cancelError != null) 'cancel_error': cancelError!.toJson(),
    if (lastError != null) 'last_error': lastError!.toJson(),
    'created_at': createdAt.toUtc().toIso8601String(),
    'updated_at': updatedAt.toUtc().toIso8601String(),
  };

  V3Job copyWith({
    String? status,
    String? stage,
    String? submissionState,
    String? providerRef,
    int? submitAttempts,
    int? pollAttempts,
    List<ArtifactRecord>? artifacts,
    bool? cancelRequested,
    String? cancelOutcome,
    V3Error? cancelError,
    V3Error? lastError,
  }) => V3Job(
    id: id,
    name: name,
    prompt: prompt,
    materials: materials,
    config: config,
    status: status ?? this.status,
    stage: stage ?? this.stage,
    submissionState: submissionState ?? this.submissionState,
    providerRef: providerRef ?? this.providerRef,
    submitAttempts: submitAttempts ?? this.submitAttempts,
    pollAttempts: pollAttempts ?? this.pollAttempts,
    artifacts: artifacts ?? this.artifacts,
    cancelRequested: cancelRequested ?? this.cancelRequested,
    cancelOutcome: cancelOutcome ?? this.cancelOutcome,
    cancelError: cancelError ?? this.cancelError,
    lastError: lastError ?? this.lastError,
    createdAt: createdAt,
    updatedAt: updatedAt,
  );
}

class ToolStatus {
  final bool ready;
  final String ffmpegPath;
  final String ffprobePath;
  final String message;
  const ToolStatus({
    required this.ready,
    this.ffmpegPath = '',
    this.ffprobePath = '',
    required this.message,
  });

  factory ToolStatus.fromJson(Map<String, dynamic> json) => ToolStatus(
    ready: _bool(json, 'ready'),
    ffmpegPath: json['ffmpeg_path'] as String? ?? '',
    ffprobePath: json['ffprobe_path'] as String? ?? '',
    message: _string(json, 'message'),
  );
}

class EngineEvent {
  final String type;
  final String jobId;
  final String level;
  final String message;
  final DateTime time;
  const EngineEvent({
    required this.type,
    this.jobId = '',
    this.level = '',
    this.message = '',
    required this.time,
  });

  factory EngineEvent.fromJson(Map<String, dynamic> json) => EngineEvent(
    type: _string(json, 'type'),
    jobId: json['job_id'] as String? ?? '',
    level: json['level'] as String? ?? '',
    message: json['message'] as String? ?? '',
    time: json['time'] == null
        ? DateTime.now() : DateTime.parse(json['time'] as String),
  );
}
