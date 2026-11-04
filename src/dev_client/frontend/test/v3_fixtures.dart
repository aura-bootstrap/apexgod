import 'package:fengshen_dev_client/modes/ai/models.dart';

const v3NowText = '2026-01-02T03:04:05Z';
final v3Now = DateTime.parse(v3NowText);
const v3ImageSHA256 =
    'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
const v3TemplateHash =
    'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';

Map<String, dynamic> v3GenerationJson({
  String resolution = '768P',
  int credits = 1,
  int durationSeconds = 4,
  String ratio = '9:16',
  String outputResolution = 'original',
  bool autoDownload = true,
}) =>
    {
      'resolution': resolution,
      'credits': credits,
      'duration_seconds': durationSeconds,
      'ratio': ratio,
      'output_resolution': outputResolution,
      'auto_download': autoDownload,
    };

Map<String, dynamic> v3TemplateSummaryJson({
  String id = 'portrait-template',
  int version = 2,
  String name = '正脸口播模板',
  String savedAt = v3NowText,
}) =>
    {
      'id': id,
      'version': version,
      'name': name,
      'saved_at': savedAt,
    };

Map<String, dynamic> v3TemplateDetailJson({
  String id = 'portrait-template',
  int version = 2,
  String name = '正脸口播模板',
  String savedAt = v3NowText,
}) =>
    {
      'template': {
        ...v3TemplateSummaryJson(
          id: id,
          version: version,
          name: name,
          savedAt: savedAt,
        ),
        'visual_requirement': '明亮室内，人物正脸看向镜头，表情自然。',
        'camera_requirement': '固定机位，中近景，镜头不移动。',
        'dialogue_text': '你好，这是一段真实开发版合同测试台词。',
      },
      'generation': v3GenerationJson(),
      'saved_at': savedAt,
    };

Map<String, dynamic> v3ArtifactJson({
  String id = 'artifact-1',
  String state = 'delivered',
  String deliveryPath = r'W:\output\task-1\video.mp4',
}) =>
    {
      'id': id,
      'kind': 'video',
      'schema_version': 1,
      'size': 4096,
      'sha256':
          'cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc',
      'expires_at': '2026-01-03T03:04:05Z',
      'state': state,
      'delivery_path': deliveryPath,
      'delivery_size': 4096,
      'delivery_sha256':
          'dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd',
      'error': '',
    };

Map<String, dynamic> v3TaskJson({
  int sequence = 7,
  String id = 'task-1',
  String remoteId = '',
  String name = '正脸口播开发任务',
  String status = 'queued',
  String remoteStatus = '',
  List<Map<String, dynamic>> artifacts = const [],
  bool runRequested = false,
  bool autoDownload = true,
  bool downloadRequested = false,
  bool createUnknown = false,
  Map<String, dynamic>? lastError,
  String updatedAt = v3NowText,
}) =>
    {
      'sequence': sequence,
      'id': id,
      'job_id': remoteId,
      'name': name,
      'status': status,
      'remote_status': remoteStatus,
      'config_ref': {
        'track': 'development',
        'param_version': 3,
        'contract_version': 1,
      },
      'input': {
        'image': {'image_id': '$id-image', 'sha256': v3ImageSHA256},
        'template_id': 'portrait-template',
        'template_version': 2,
        'resolution': '768P',
        'duration_seconds': 4,
        'ratio': '9:16',
      },
      'local_image_path': r'W:\input\portrait.png',
      'image_size': 1024,
      'image_state': runRequested ? 'validated' : '',
      'template_hash': v3TemplateHash,
      'output_dir': r'W:\output\task-1',
      'output_resolution': 'original',
      'artifacts': artifacts,
      'run_requested': runRequested,
      'auto_download': autoDownload,
      'download_requested': downloadRequested,
      'create_unknown': createUnknown,
      if (lastError != null) 'last_error': lastError,
      'created_at': v3NowText,
      'updated_at': updatedAt,
      'remote_created_at': remoteId.isEmpty ? '' : v3NowText,
    };

TaskInfo v3Task({
  String id = 'task-1',
  String remoteId = '',
  String status = 'queued',
  String remoteStatus = '',
  List<Map<String, dynamic>> artifacts = const [],
  bool runRequested = false,
  bool downloadRequested = false,
}) =>
    TaskInfo.fromJson(v3TaskJson(
      id: id,
      remoteId: remoteId,
      status: status,
      remoteStatus: remoteStatus,
      artifacts: artifacts,
      runRequested: runRequested,
      downloadRequested: downloadRequested,
    ));

PortraitVideoDraft v3TaskDraft({bool runNow = false}) => PortraitVideoDraft(
      name: '新正脸口播任务',
      localImagePath: r'W:\input\new-portrait.png',
      imageSHA256: v3ImageSHA256,
      templateId: 'portrait-template',
      templateVersion: 2,
      resolution: '768P',
      durationSeconds: 4,
      ratio: '9:16',
      outputDir: r'W:\output\new-task',
      outputResolution: '1080P',
      runNow: runNow,
    );
