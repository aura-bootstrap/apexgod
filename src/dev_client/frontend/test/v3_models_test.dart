import 'dart:convert';

import 'package:fengshen_dev_client/models.dart';
import 'package:flutter_test/flutter_test.dart';

import 'v3_fixtures.dart';

void main() {
  group('V3Config', () {
    test('defaults match the portrait fake chain and contain no upstream settings', () {
      final config = V3Config.initial();
      expect(config.contractVersion, 2);
      expect(config.fake.submitMode, 'immediate');
      expect(config.fake.imageError, 'none');
      expect(config.fake.refineError, 'none');
      expect(config.fake.pendingPolls, 2);
      expect(config.fake.cancelMode, 'supported');
      expect(config.templates.single.id, 'portrait-default');
      expect(config.templates.single.cameraRequirement, isNotEmpty);
      expect(config.generation.resolution, '768P');
      expect(config.generation.durationSeconds, 4);
      expect(config.generation.ratio, '9:16');
      expect(config.render.pollIntervalMS, 10);
      expect(config.render.maxPolls, 20);
      expect(config.render.maxImageBytes, 15 * 1024 * 1024);
      expect(config.render.maxArtifactBytes, 64 * 1024 * 1024);
      final encoded = jsonEncode(config.toJson());
      for (final forbidden in [
        'endpoint', 'base_url', 'token', 'api_key', 'secret_arn',
        'proxy', 'target', 'workspace', 'default_prompt', 'artifact_kind', 'materials',
      ]) {
        expect(encoded, isNot(contains('"$forbidden"')));
      }
    });

    test('strictly round-trips the complete configuration and templates', () {
      final original = V3Config.initial().copyWith(
        fake: V3Config.initial().fake.copyWith(
          submitMode: 'pending',
          pendingPolls: 4,
          imageError: 'failure',
          refineError: 'failure',
          submitError: 'unknown',
          statusError: 'temporary',
          finalError: 'failure',
          cancelMode: 'error',
        ),
      );
      final decoded = V3Config.fromJson(
        Map<String, dynamic>.from(jsonDecode(jsonEncode(original.toJson())) as Map),
      );
      expect(decoded.toJson(), original.toJson());
    });

    test('rejects unknown, missing, null, legacy and secret fields', () {
      final base = V3Config.initial().toJson();
      for (final key in ['endpoint', 'token', 'access_key', 'target', 'output_dir']) {
        final json = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
        json[key] = 'forbidden';
        expect(() => V3Config.fromJson(json), throwsFormatException, reason: key);
      }
      final nested = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      (nested['fake'] as Map<String, dynamic>)['upstream_token'] = 'forbidden';
      expect(() => V3Config.fromJson(nested), throwsFormatException);

      final templateSecret = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      ((templateSecret['templates'] as List).first as Map<String, dynamic>)['secret_arn'] = 'forbidden';
      expect(() => V3Config.fromJson(templateSecret), throwsFormatException);

      final legacy = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      (legacy['fake'] as Map<String, dynamic>)['artifact_kind'] = 'slice_plan';
      expect(() => V3Config.fromJson(legacy), throwsFormatException);

      final missing = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      (missing['render'] as Map<String, dynamic>).remove('max_polls');
      expect(() => V3Config.fromJson(missing), throwsFormatException);

      final nullValue = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      (nullValue['generation'] as Map<String, dynamic>)['resolution'] = null;
      expect(() => V3Config.fromJson(nullValue), throwsFormatException);

      final version = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      version['contract_version'] = 1;
      expect(() => V3Config.fromJson(version), throwsFormatException);
    });
  });

  test('V3Job preserves image, refinement, immutable config, cancellation and delivery', () {
    final original = v3Job(
      status: 'succeeded',
      stage: '离线 fake 本地交付完成；不计真实链验收',
      config: V3Config.initial().copyWith(
        fake: V3Config.initial().fake.copyWith(submitMode: 'pending'),
      ),
      refinement: v3Refinement,
      artifacts: const [v3Artifact],
      submitAttempts: 1,
      pollAttempts: 3,
      cancelRequested: true,
      cancelOutcome: 'error',
      cancelError: const V3Error('provider_failure', 'cancel failed; polling continues'),
    );
    final decoded = V3Job.fromJson(
      Map<String, dynamic>.from(jsonDecode(jsonEncode(original.toJson())) as Map),
    );
    expect(decoded.toJson(), original.toJson());
    expect(decoded.config.fake.submitMode, 'pending');
    expect(decoded.input.image.sha256, v3ImageRef.sha256);
    expect(decoded.template.cameraRequirement, original.template.cameraRequirement);
    expect(decoded.refinement!.finalPrompt.text, v3Refinement.finalPrompt.text);
    expect(decoded.offlineFake, isTrue);
    expect(decoded.artifacts.single.deliveryPath, v3Artifact.deliveryPath);
    expect(decoded.cancelError!.code, 'provider_failure');
    expect(decoded.isTerminal, isTrue);
    expect(decoded.isActive, isFalse);
    expect(v3Job(status: 'refining').isActive, isTrue);
  });
}
