import 'package:fengshen_dev_client/models.dart';

final v3Now = DateTime.utc(2026, 1, 2, 3, 4, 5);

const v3ImageRef = ImageRef(
  imageId: 'job-1-image',
  sha256: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
);

final v3Refinement = RefinementResult(
  templateHash: 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
  model: 'deepseek-v4.1-flash',
  refinedVisual: '[offline fake] 人物处于明亮室内，保持正脸和自然表情。',
  refinedDialogue: '[offline fake] 你好，这是一段离线 fake 文本微调演示。',
  finalPrompt: const FinalPrompt(
    refinedVisual: '[offline fake] 人物处于明亮室内，保持正脸和自然表情。',
    refinedDialogue: '[offline fake] 你好，这是一段离线 fake 文本微调演示。',
    cameraRequirement: '固定机位，中近景，镜头不移动。',
    text: '画面需求：\n[offline fake] 人物处于明亮室内，保持正脸和自然表情。\n\n'
        '人物台词：\n[offline fake] 你好，这是一段离线 fake 文本微调演示。\n\n'
        '运镜需求：\n固定机位，中近景，镜头不移动。',
  ),
  createdAt: v3Now,
);

const v3Artifact = ArtifactRecord(
  id: 'artifact-1',
  kind: 'video',
  schemaVersion: 1,
  size: 4,
  sha256: 'source-sha256',
  sourcePath: r'C:\v3\artifacts\job-1\source-video.mp4',
  deliveryPath: r'C:\v3\artifacts\job-1\delivery.mp4',
  deliverySize: 4,
  deliverySHA256: 'delivery-sha256',
);

V3Job v3Job({
  String id = 'job-1',
  String name = '离线 fake 任务',
  String imagePath = r'C:\v3-input\portrait.png',
  String status = 'queued',
  String? phase,
  String stage = '等待本地运行',
  V3Config? config,
  PortraitVideoInput? input,
  TextTemplate? template,
  RefinementResult? refinement,
  List<ArtifactRecord> artifacts = const [],
  bool cancelRequested = false,
  String cancelOutcome = '',
  V3Error? cancelError,
  V3Error? lastError,
  int submitAttempts = 0,
  int pollAttempts = 0,
}) {
  final effectiveConfig = config ?? V3Config.initial();
  final effectiveTemplate = template ?? effectiveConfig.templates.first;
  return V3Job(
    id: id,
    name: name,
    imagePath: imagePath,
    input: input ?? PortraitVideoInput(
      image: v3ImageRef,
      templateId: effectiveTemplate.id,
      templateVersion: effectiveTemplate.version,
      resolution: effectiveConfig.generation.resolution,
      durationSeconds: effectiveConfig.generation.durationSeconds,
      ratio: effectiveConfig.generation.ratio,
    ),
    template: effectiveTemplate,
    config: effectiveConfig,
    refinement: refinement,
    status: status,
    phase: phase ?? switch (status) {
      'queued' => 'image_upload',
      'refining' => 'text_refinement',
      'succeeded' => 'local_download',
      _ => 'video_generation',
    },
    stage: stage,
    offlineFake: true,
    submissionState: status == 'queued' || status == 'refining' ? 'none' : 'accepted',
    providerRef: status == 'queued' || status == 'refining' ? '' : 'fake-job-1',
    submitAttempts: submitAttempts,
    pollAttempts: pollAttempts,
    artifacts: artifacts,
    cancelRequested: cancelRequested,
    cancelOutcome: cancelOutcome,
    cancelError: cancelError,
    lastError: lastError,
    createdAt: v3Now,
    updatedAt: v3Now,
  );
}
