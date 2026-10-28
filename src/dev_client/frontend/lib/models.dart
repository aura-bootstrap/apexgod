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
  final int pendingPolls;
  final String imageError;
  final String refineError;
  final String submitError;
  final String statusError;
  final String finalError;
  final String cancelMode;

  const FakePolicy({
    required this.submitMode,
    required this.pendingPolls,
    required this.imageError,
    required this.refineError,
    required this.submitError,
    required this.statusError,
    required this.finalError,
    required this.cancelMode,
  });

  factory FakePolicy.fromJson(Map<String, dynamic> json) {
    const keys = {
      'submit_mode', 'pending_polls', 'image_error', 'refine_error',
      'submit_error', 'status_error', 'final_error', 'cancel_mode',
    };
    _keys(json, keys, 'fake');
    return FakePolicy(
      submitMode: _string(json, 'submit_mode'),
      pendingPolls: _int(json, 'pending_polls'),
      imageError: _string(json, 'image_error'),
      refineError: _string(json, 'refine_error'),
      submitError: _string(json, 'submit_error'),
      statusError: _string(json, 'status_error'),
      finalError: _string(json, 'final_error'),
      cancelMode: _string(json, 'cancel_mode'),
    );
  }

  Map<String, dynamic> toJson() => {
    'submit_mode': submitMode,
    'pending_polls': pendingPolls,
    'image_error': imageError,
    'refine_error': refineError,
    'submit_error': submitError,
    'status_error': statusError,
    'final_error': finalError,
    'cancel_mode': cancelMode,
  };

  FakePolicy copyWith({
    String? submitMode,
    int? pendingPolls,
    String? imageError,
    String? refineError,
    String? submitError,
    String? statusError,
    String? finalError,
    String? cancelMode,
  }) => FakePolicy(
    submitMode: submitMode ?? this.submitMode,
    pendingPolls: pendingPolls ?? this.pendingPolls,
    imageError: imageError ?? this.imageError,
    refineError: refineError ?? this.refineError,
    submitError: submitError ?? this.submitError,
    statusError: statusError ?? this.statusError,
    finalError: finalError ?? this.finalError,
    cancelMode: cancelMode ?? this.cancelMode,
  );
}

class TextTemplate {
  final String id;
  final int version;
  final String name;
  final String visualRequirement;
  final String cameraRequirement;
  final String dialogueText;

  const TextTemplate({
    required this.id,
    required this.version,
    required this.name,
    required this.visualRequirement,
    required this.cameraRequirement,
    required this.dialogueText,
  });

  factory TextTemplate.fromJson(Map<String, dynamic> json) {
    const keys = {
      'id', 'version', 'name', 'visual_requirement',
      'camera_requirement', 'dialogue_text',
    };
    _keys(json, keys, 'template');
    return TextTemplate(
      id: _string(json, 'id'),
      version: _int(json, 'version'),
      name: _string(json, 'name'),
      visualRequirement: _string(json, 'visual_requirement'),
      cameraRequirement: _string(json, 'camera_requirement'),
      dialogueText: _string(json, 'dialogue_text'),
    );
  }

  Map<String, dynamic> toJson() => {
    'id': id,
    'version': version,
    'name': name,
    'visual_requirement': visualRequirement,
    'camera_requirement': cameraRequirement,
    'dialogue_text': dialogueText,
  };
}

class GenerationConfig {
  final String resolution;
  final int durationSeconds;
  final String ratio;

  const GenerationConfig({
    required this.resolution,
    required this.durationSeconds,
    required this.ratio,
  });

  factory GenerationConfig.fromJson(Map<String, dynamic> json) {
    _keys(json, {'resolution', 'duration_seconds', 'ratio'}, 'generation');
    return GenerationConfig(
      resolution: _string(json, 'resolution'),
      durationSeconds: _int(json, 'duration_seconds'),
      ratio: _string(json, 'ratio'),
    );
  }

  Map<String, dynamic> toJson() => {
    'resolution': resolution,
    'duration_seconds': durationSeconds,
    'ratio': ratio,
  };
}

class RenderConfig {
  final int pollIntervalMS;
  final int maxPolls;
  final int maxImageBytes;
  final int maxArtifactBytes;

  const RenderConfig({
    required this.pollIntervalMS,
    required this.maxPolls,
    required this.maxImageBytes,
    required this.maxArtifactBytes,
  });

  factory RenderConfig.fromJson(Map<String, dynamic> json) {
    _keys(json, const {
      'poll_interval_ms', 'max_polls', 'max_image_bytes', 'max_artifact_bytes',
    }, 'render');
    return RenderConfig(
      pollIntervalMS: _int(json, 'poll_interval_ms'),
      maxPolls: _int(json, 'max_polls'),
      maxImageBytes: _int(json, 'max_image_bytes'),
      maxArtifactBytes: _int(json, 'max_artifact_bytes'),
    );
  }

  Map<String, dynamic> toJson() => {
    'poll_interval_ms': pollIntervalMS,
    'max_polls': maxPolls,
    'max_image_bytes': maxImageBytes,
    'max_artifact_bytes': maxArtifactBytes,
  };
}

class V3Config {
  final int contractVersion;
  final FakePolicy fake;
  final List<TextTemplate> templates;
  final GenerationConfig generation;
  final RenderConfig render;

  const V3Config({
    required this.contractVersion,
    required this.fake,
    required this.templates,
    required this.generation,
    required this.render,
  });

  factory V3Config.initial() => const V3Config(
    contractVersion: 2,
    fake: FakePolicy(
      submitMode: 'immediate',
      pendingPolls: 2,
      imageError: 'none',
      refineError: 'none',
      submitError: 'none',
      statusError: 'none',
      finalError: 'none',
      cancelMode: 'supported',
    ),
    templates: [
      TextTemplate(
        id: 'portrait-default',
        version: 1,
        name: '正脸口播模板',
        visualRequirement: '人物处于明亮室内，保持正脸和自然表情。',
        cameraRequirement: '固定机位，中近景，镜头不移动。',
        dialogueText: '你好，这是一段离线 fake 文本微调演示。',
      ),
    ],
    generation: GenerationConfig(
      resolution: '768P', durationSeconds: 4, ratio: '9:16',
    ),
    render: RenderConfig(
      pollIntervalMS: 10,
      maxPolls: 20,
      maxImageBytes: 15728640,
      maxArtifactBytes: 67108864,
    ),
  );

  factory V3Config.fromJson(Map<String, dynamic> json) {
    _keys(json, {'contract_version', 'fake', 'templates', 'generation', 'render'}, 'config');
    final version = _int(json, 'contract_version');
    if (version != 2) throw FormatException('unsupported contract_version $version');
    return V3Config(
      contractVersion: version,
      fake: FakePolicy.fromJson(_object(json['fake'], 'fake')),
      templates: (json['templates'] as List? ?? const [])
          .map((value) => TextTemplate.fromJson(_object(value, 'template'))).toList(),
      generation: GenerationConfig.fromJson(_object(json['generation'], 'generation')),
      render: RenderConfig.fromJson(_object(json['render'], 'render')),
    );
  }

  Map<String, dynamic> toJson() => {
    'contract_version': contractVersion,
    'fake': fake.toJson(),
    'templates': templates.map((value) => value.toJson()).toList(),
    'generation': generation.toJson(),
    'render': render.toJson(),
  };

  V3Config copyWith({
    FakePolicy? fake,
    List<TextTemplate>? templates,
    GenerationConfig? generation,
    RenderConfig? render,
  }) => V3Config(
    contractVersion: contractVersion,
    fake: fake ?? this.fake,
    templates: templates ?? this.templates,
    generation: generation ?? this.generation,
    render: render ?? this.render,
  );
}

class ImageRef {
  final String imageId;
  final String sha256;

  const ImageRef({required this.imageId, required this.sha256});

  factory ImageRef.fromJson(Map<String, dynamic> json) {
    _keys(json, {'image_id', 'sha256'}, 'image');
    return ImageRef(imageId: _string(json, 'image_id'), sha256: _string(json, 'sha256'));
  }

  Map<String, dynamic> toJson() => {'image_id': imageId, 'sha256': sha256};
}

class PortraitVideoInput {
  final ImageRef image;
  final String templateId;
  final int templateVersion;
  final String resolution;
  final int durationSeconds;
  final String ratio;

  const PortraitVideoInput({
    required this.image,
    required this.templateId,
    required this.templateVersion,
    required this.resolution,
    required this.durationSeconds,
    required this.ratio,
  });

  factory PortraitVideoInput.fromJson(Map<String, dynamic> json) {
    _keys(json, const {
      'image', 'template_id', 'template_version',
      'resolution', 'duration_seconds', 'ratio',
    }, 'input');
    return PortraitVideoInput(
      image: ImageRef.fromJson(_object(json['image'], 'image')),
      templateId: _string(json, 'template_id'),
      templateVersion: _int(json, 'template_version'),
      resolution: _string(json, 'resolution'),
      durationSeconds: _int(json, 'duration_seconds'),
      ratio: _string(json, 'ratio'),
    );
  }

  Map<String, dynamic> toJson() => {
    'image': image.toJson(),
    'template_id': templateId,
    'template_version': templateVersion,
    'resolution': resolution,
    'duration_seconds': durationSeconds,
    'ratio': ratio,
  };
}

class FinalPrompt {
  final String refinedVisual;
  final String refinedDialogue;
  final String cameraRequirement;
  final String text;

  const FinalPrompt({
    required this.refinedVisual,
    required this.refinedDialogue,
    required this.cameraRequirement,
    required this.text,
  });

  factory FinalPrompt.fromJson(Map<String, dynamic> json) {
    _keys(json, const {
      'refined_visual', 'refined_dialogue', 'camera_requirement', 'text',
    }, 'final_prompt');
    return FinalPrompt(
      refinedVisual: _string(json, 'refined_visual'),
      refinedDialogue: _string(json, 'refined_dialogue'),
      cameraRequirement: _string(json, 'camera_requirement'),
      text: _string(json, 'text'),
    );
  }

  Map<String, dynamic> toJson() => {
    'refined_visual': refinedVisual,
    'refined_dialogue': refinedDialogue,
    'camera_requirement': cameraRequirement,
    'text': text,
  };
}

class RefinementResult {
  final String templateHash;
  final String model;
  final String refinedVisual;
  final String refinedDialogue;
  final FinalPrompt finalPrompt;
  final String upstreamRequestId;
  final DateTime createdAt;

  const RefinementResult({
    required this.templateHash,
    required this.model,
    required this.refinedVisual,
    required this.refinedDialogue,
    required this.finalPrompt,
    this.upstreamRequestId = '',
    required this.createdAt,
  });

  factory RefinementResult.fromJson(Map<String, dynamic> json) => RefinementResult(
    templateHash: _string(json, 'template_hash'),
    model: _string(json, 'model'),
    refinedVisual: _string(json, 'refined_visual'),
    refinedDialogue: _string(json, 'refined_dialogue'),
    finalPrompt: FinalPrompt.fromJson(_object(json['final_prompt'], 'final_prompt')),
    upstreamRequestId: json['upstream_request_id'] as String? ?? '',
    createdAt: _date(json, 'created_at'),
  );

  Map<String, dynamic> toJson() => {
    'template_hash': templateHash,
    'model': model,
    'refined_visual': refinedVisual,
    'refined_dialogue': refinedDialogue,
    'final_prompt': finalPrompt.toJson(),
    if (upstreamRequestId.isNotEmpty) 'upstream_request_id': upstreamRequestId,
    'created_at': createdAt.toUtc().toIso8601String(),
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
  final String imagePath;
  final PortraitVideoInput input;
  final TextTemplate template;
  final V3Config config;
  final RefinementResult? refinement;
  final String status;
  final String phase;
  final String stage;
  final bool offlineFake;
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
    required this.imagePath,
    required this.input,
    required this.template,
    required this.config,
    this.refinement,
    required this.status,
    required this.phase,
    required this.stage,
    required this.offlineFake,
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

  bool get isActive => const {
    'queued', 'refining', 'submitting', 'running', 'cancel_requested',
  }.contains(status);
  bool get isTerminal => const {'succeeded', 'failed', 'cancelled'}.contains(status);

  factory V3Job.fromJson(Map<String, dynamic> json) => V3Job(
    id: _string(json, 'id'),
    name: _string(json, 'name'),
    imagePath: _string(json, 'image_path'),
    input: PortraitVideoInput.fromJson(_object(json['input'], 'input')),
    template: TextTemplate.fromJson(_object(json['template'], 'template')),
    config: V3Config.fromJson(_object(json['config'], 'config')),
    refinement: json['refinement'] == null
        ? null : RefinementResult.fromJson(_object(json['refinement'], 'refinement')),
    status: _string(json, 'status'),
    phase: _string(json, 'phase'),
    stage: _string(json, 'stage'),
    offlineFake: _bool(json, 'offline_fake'),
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
    'image_path': imagePath,
    'input': input.toJson(),
    'template': template.toJson(),
    'config': config.toJson(),
    if (refinement != null) 'refinement': refinement!.toJson(),
    'status': status,
    'phase': phase,
    'stage': stage,
    'offline_fake': offlineFake,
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
    RefinementResult? refinement,
    String? status,
    String? phase,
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
    imagePath: imagePath,
    input: input,
    template: template,
    config: config,
    refinement: refinement ?? this.refinement,
    status: status ?? this.status,
    phase: phase ?? this.phase,
    stage: stage ?? this.stage,
    offlineFake: offlineFake,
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
