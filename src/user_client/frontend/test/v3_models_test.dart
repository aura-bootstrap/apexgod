import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/modes/ai/app_shell.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';

void main() {
  test('V3 客户端配置按路径只读投影', () {
    final cfg = <String, dynamic>{
      'contract_version': 2,
      'client': {
        'ui': {'auto_download': true},
      },
    };
    expect(getPath(cfg, 'client.ui.auto_download'), true);
    expect(getPath(cfg, 'contract_version'), 2);
    expect(getPath(cfg, 'clip.cropping.mode'), isNull);
  });

  test('V3 SSE:字符串 job ID、RFC3339、规范化 input 和 Artifact', () {
    final ev = EngineEvent.fromJson({
      'type': 'v3_job',
      'job_id': 'local_job-A',
      'job': {
        'sequence': 9,
        'id': 'local_job-A',
        'job_id': 'remote-job-B',
        'name': '海边帆船',
        'status': 'running',
        'remote_status': 'succeeded',
        'run_requested': true,
        'auto_download': false,
        'download_requested': true,
        'input': {
          'image': {'image_id': 'image-A', 'sha256': 'abc123'},
          'template_id': 'portrait-ocean',
          'template_version': 3,
          'resolution': '768P',
          'duration_seconds': 8,
          'ratio': '16:9',
          'provider_ref': '不得进入通用模型',
        },
        'image_state': 'validated',
        'template_hash': 'safe-template-hash',
        'output_dir': r'W:\output',
        'output_resolution': '1080P',
        'artifacts': [
          {
            'id': 'artifact-1',
            'kind': 'video',
            'schema_version': 1,
            'size': 1200,
            'expires_at': '2026-10-01T02:03:04.123456789Z',
            'state': 'delivered',
            'delivery_path': r'W:\output\video.mp4',
            'delivery_size': 1199,
          }
        ],
        'created_at': '2026-10-01T01:02:03.123456789Z',
        'updated_at': '2026-10-01T01:02:04+08:00',
      },
    });
    expect(ev.type, 'v3_job');
    expect(ev.jobId, 'local_job-A');
    expect(ev.task!.id, 'local_job-A');
    expect(ev.task!.remoteId, 'remote-job-B');
    expect(ev.task!.createdAt.toUtc().toIso8601String(),
        '2026-10-01T01:02:03.123456Z');
    expect(ev.task!.input.durationSeconds, 8);
    expect(ev.task!.autoDownload, isFalse);
    expect(ev.task!.downloadRequested, isTrue);
    expect(ev.task!.input.toJson().keys, [
      'image',
      'template_id',
      'template_version',
      'resolution',
      'duration_seconds',
      'ratio',
    ]);
    expect(ev.task!.input.image.imageId, 'image-A');
    expect(ev.task!.input.templateId, 'portrait-ocean');
    expect(ev.task!.outputResolution, '1080P');
    expect(ev.task!.input.toJson().containsKey('provider_ref'), isFalse);
    expect(ev.task!.imageStateLabel, '正脸校验通过');
    expect(ev.task!.artifacts.single.deliveryPath, r'W:\output\video.mp4');
    expect(ev.task!.artifacts.single.delivered, isTrue);
    expect(ev.task!.remoteStatusLabel, '已完成');
    expect(ev.task!.statusLabel, '运行中');
  });

  test('CardkeyStatus 脱敏态与到期标签', () {
    const inactive = CardkeyStatus.inactive;
    expect(inactive.activated, isFalse);
    expect(inactive.expiresLabel, '');
    final ck = CardkeyStatus.fromJson({
      'activated': true,
      'card_key': 'ABCD-****-****-NPQR',
      'machine_hash': '0123-4567-89AB-CDEF',
      'expires_at': 1893456000, // 2030-01-01
      'param_version': 4,
    });
    expect(ck.activated, isTrue);
    expect(ck.cardKey, 'ABCD-****-****-NPQR');
    expect(ck.machineHash, '0123-4567-89AB-CDEF');
    expect(ck.expiresLabel, '2030-01-01');
    expect(ck.paramVersion, 4);
  });

  test('TaskInfo 只接受八种 V3 状态、字符串 ID 和 RFC3339 时间', () {
    Map<String, dynamic> job(String status) => {
          'id': 'job-string-001',
          'name': 'V3',
          'status': status,
          'input': const {
            'image': {'image_id': 'image-A', 'sha256': 'abc123'},
            'template_id': 'portrait-ocean',
            'template_version': 3,
            'resolution': '2K',
            'duration_seconds': 4,
            'ratio': '9:16',
          },
          'artifacts': const [],
          'created_at': '2026-10-01T00:00:00Z',
          'updated_at': '2026-10-01T00:00:01Z',
        };
    for (final status in v3JobStatuses) {
      expect(TaskInfo.fromJson(job(status)).status, status);
    }
    expect(TaskInfo.fromJson(job('queued')).outputResolution, 'original');
    expect(() => TaskInfo.fromJson(job('done')), throwsFormatException);
    final numericId = job('queued')..['id'] = 3;
    expect(() => TaskInfo.fromJson(numericId), throwsFormatException);
    final unixTime = job('queued')..['created_at'] = 1756700000;
    expect(() => TaskInfo.fromJson(unixTime), throwsFormatException);
  });

  test('run/state 安全保留字符串 ID，数字 task_id 不转换', () {
    final state = RunStateInfo.fromJson({
      'running': true,
      'task_id': 7,
      'active_task_ids': ['abc-123', '42', 9],
      'queued': 2,
      'stage': 'generation',
    });
    expect(state.taskId, '');
    expect(state.activeTaskIds, ['abc-123', '42']);
    expect(state.primaryTaskId, 'abc-123');
    expect(state.queued, 2);
    expect(const RunStateInfo().primaryTaskId, '');
  });

  test('V3 用户端只保留任务与运行导航', () {
    expect(navWorkspace.map((item) => item.id), ['tasks', 'run']);
    expect(navWorkspace.map((item) => item.label), ['任务', '运行']);
  });
}
