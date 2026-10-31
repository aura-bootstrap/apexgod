import 'dart:convert';

import 'package:fengshen_dev_client/cardkey.dart';
import 'package:fengshen_dev_client/models.dart';
import 'package:flutter_test/flutter_test.dart';

import 'v3_fixtures.dart';

Map<String, dynamic> jsonRoundTrip(Map<String, dynamic> value) =>
    (jsonDecode(jsonEncode(value)) as Map).cast<String, dynamic>();

void main() {
  group('current development DTOs', () {
    test('TaskInfo round-trips the complete task, input and artifact contract', () {
      final wire = jsonRoundTrip(v3TaskJson(
        remoteId: 'remote-job-1',
        status: 'succeeded',
        remoteStatus: 'succeeded',
        runRequested: false,
        downloadRequested: true,
        artifacts: [v3ArtifactJson()],
        lastError: const {
          'code': 'DELIVERY_RETRY',
          'message': '上一次下载失败，已重试成功',
        },
      ));
      final task = TaskInfo.fromJson(wire);

      expect(task.id, 'task-1');
      expect(task.remoteId, 'remote-job-1');
      expect(task.status, 'succeeded');
      expect(task.remoteStatus, 'succeeded');
      expect(task.createdAt, v3Now);
      expect(task.updatedAt, v3Now);
      expect(task.remoteCreatedAt, v3Now);
      expect(task.input.image.imageId, 'task-1-image');
      expect(task.input.image.sha256, v3ImageSHA256);
      expect(task.input.templateId, 'portrait-template');
      expect(task.input.templateVersion, 2);
      expect(task.localImagePath, r'W:\input\portrait.png');
      expect(task.templateHash, v3TemplateHash);
      expect(task.outputDir, r'W:\output\task-1');
      expect(task.downloadRequested, isTrue);
      expect(task.lastError!.code, 'DELIVERY_RETRY');
      expect(task.artifacts.single.id, 'artifact-1');
      expect(task.artifacts.single.deliveryPath, r'W:\output\task-1\video.mp4');
      expect(task.artifacts.single.deliverySha256, hasLength(64));
      expect(task.artifacts.single.expiresAt, DateTime.utc(2026, 1, 3, 3, 4, 5));
      expect(task.allArtifactsDelivered, isTrue);
    });

    test('TemplateDetail and GenerationConfig preserve their editable JSON', () {
      final wire = jsonRoundTrip(v3TemplateDetailJson());
      final detail = TemplateDetail.fromJson(wire);
      final template = wire['template'] as Map<String, dynamic>;

      expect(detail.toInputJson(), {
        'id': template['id'],
        'name': template['name'],
        'visual_requirement': template['visual_requirement'],
        'camera_requirement': template['camera_requirement'],
        'dialogue_text': template['dialogue_text'],
        'generation': wire['generation'],
      });
      expect(detail.savedAt, v3Now);
      expect(
        GenerationConfig.fromJson(
          jsonRoundTrip(v3GenerationJson(
            resolution: '2K',
            credits: 8,
            durationSeconds: 12,
            ratio: '16:9',
            outputResolution: '4K',
            autoDownload: false,
          )),
        ).toJson(),
        v3GenerationJson(
          resolution: '2K',
          credits: 8,
          durationSeconds: 12,
          ratio: '16:9',
          outputResolution: '4K',
          autoDownload: false,
        ),
      );
    });

    test('required task and artifact fields reject missing or malformed DTOs', () {
      for (final field in ['id', 'status', 'created_at', 'updated_at']) {
        final wire = v3TaskJson();
        wire.remove(field);
        expect(
          () => TaskInfo.fromJson(wire),
          throwsFormatException,
          reason: 'missing $field',
        );
      }

      final emptyId = v3TaskJson()..['id'] = '';
      expect(() => TaskInfo.fromJson(emptyId), throwsFormatException);
      final unknownStatus = v3TaskJson()..['status'] = 'offline_fake';
      expect(() => TaskInfo.fromJson(unknownStatus), throwsFormatException);
      final invalidTime = v3TaskJson()..['created_at'] = 'not-a-time';
      expect(() => TaskInfo.fromJson(invalidTime), throwsFormatException);
      final missingArtifactId = v3TaskJson(
        artifacts: [v3ArtifactJson()..remove('id')],
      );
      expect(() => TaskInfo.fromJson(missingArtifactId), throwsFormatException);
    });

    test('template and diff envelopes reject missing required objects', () {
      for (final field in ['template', 'generation']) {
        final wire = v3TemplateDetailJson()..remove(field);
        expect(
          () => TemplateDetail.fromJson(wire),
          throwsFormatException,
          reason: 'missing $field',
        );
      }
      for (final field in ['from', 'to']) {
        final wire = <String, dynamic>{
          'from': v3TemplateDetailJson(version: 1),
          'to': v3TemplateDetailJson(version: 2),
        }..remove(field);
        expect(
          () => TemplateDiff.fromJson(wire),
          throwsFormatException,
          reason: 'missing $field',
        );
      }
      expect(() => decodeJsonObject('[]'), throwsFormatException);
    });

    test('draft sends local image path and SHA-256 without legacy image_path', () {
      final body = v3TaskDraft(runNow: true).toJson();

      expect(body['local_image_path'], r'W:\input\new-portrait.png');
      expect(body['image_sha256'], v3ImageSHA256);
      expect(body['template_id'], 'portrait-template');
      expect(body['template_version'], 2);
      expect(body['output_dir'], r'W:\output\new-task');
      expect(body['output_resolution'], '1080P');
      expect(body['run_now'], isTrue);
      expect(body.containsKey('image_path'), isFalse);
      expect(body.containsKey('prompt'), isFalse);
      expect(body.containsKey('materials'), isFalse);
      expect(body.containsKey('execution_snapshot'), isFalse);
    });

    test('cardkey active state requires explicit active status and activated flag', () {
      final active = CardkeyStatus.fromJson(const {
        'status': 'active',
        'activated': true,
        'card_key': '****',
        'machine_hash': 'ABCD-EF01-2345-6789',
      });
      final inconsistent = CardkeyStatus.fromJson(const {
        'status': 'error',
        'activated': true,
        'code': 'LOCAL_AUTH_ERROR',
      });

      expect(active.isActive, isTrue);
      expect(active.machineHash, 'ABCD-EF01-2345-6789');
      expect(inconsistent.isActive, isFalse);
      expect(inconsistent.isError, isTrue);
    });
  });
}
