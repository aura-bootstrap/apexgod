import 'package:fengshen_dev_client/models.dart';

final v3Now = DateTime.utc(2026, 1, 2, 3, 4, 5);

const v3Material = LocalMaterial(
  id: 'source',
  name: 'source.mp4',
  path: r'C:\v3-input\source.mp4',
  size: 2048,
  durationMS: 5000,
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
  String status = 'queued',
  String stage = '等待本地提交',
  V3Config? config,
  List<LocalMaterial> materials = const [],
  List<ArtifactRecord> artifacts = const [],
  bool cancelRequested = false,
  String cancelOutcome = '',
  V3Error? cancelError,
  V3Error? lastError,
  int submitAttempts = 0,
  int pollAttempts = 0,
}) => V3Job(
  id: id,
  name: name,
  prompt: '本地 prompt',
  materials: materials,
  config: config ?? V3Config.initial(),
  status: status,
  stage: stage,
  submissionState: status == 'queued' ? 'none' : 'accepted',
  providerRef: status == 'queued' ? '' : 'fake-job-1',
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
