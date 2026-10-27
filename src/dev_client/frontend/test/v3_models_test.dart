import 'dart:convert';

import 'package:fengshen_dev_client/models.dart';
import 'package:flutter_test/flutter_test.dart';

import 'v3_fixtures.dart';

void main() {
  group('V3Config', () {
    test('defaults match the local fake policy and contain no upstream settings', () {
      final config = V3Config.initial();
      expect(config.contractVersion, 1);
      expect(config.fake.submitMode, 'immediate');
      expect(config.fake.artifactKind, 'video');
      expect(config.fake.pendingPolls, 2);
      expect(config.fake.cancelMode, 'supported');
      expect(config.generation.width, 640);
      expect(config.generation.height, 360);
      expect(config.generation.fps, 30);
      expect(config.render.pollIntervalMS, 10);
      expect(config.render.maxPolls, 20);
      expect(config.render.maxArtifactBytes, 64 * 1024 * 1024);
      expect(config.render.maxMaterials, 8);
      final encoded = jsonEncode(config.toJson());
      for (final forbidden in ['endpoint', 'base_url', 'token', 'api_key', 'proxy', 'target', 'workspace']) {
        expect(encoded, isNot(contains('"$forbidden"')));
      }
    });

    test('strictly round-trips the complete configuration', () {
      final original = V3Config.initial().copyWith(
        fake: V3Config.initial().fake.copyWith(
          submitMode: 'pending',
          artifactKind: 'slice_plan',
          pendingPolls: 4,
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

    test('rejects unknown, missing, null and unsupported fields', () {
      final base = V3Config.initial().toJson();
      for (final key in ['endpoint', 'token', 'access_key', 'target', 'output_dir']) {
        final json = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
        json[key] = 'forbidden';
        expect(() => V3Config.fromJson(json), throwsFormatException, reason: key);
      }
      final nested = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      (nested['fake'] as Map<String, dynamic>)['upstream_token'] = 'forbidden';
      expect(() => V3Config.fromJson(nested), throwsFormatException);

      final missing = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      (missing['render'] as Map<String, dynamic>).remove('max_polls');
      expect(() => V3Config.fromJson(missing), throwsFormatException);

      final nullValue = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      (nullValue['generation'] as Map<String, dynamic>)['width'] = null;
      expect(() => V3Config.fromJson(nullValue), throwsFormatException);

      final version = jsonDecode(jsonEncode(base)) as Map<String, dynamic>;
      version['contract_version'] = 2;
      expect(() => V3Config.fromJson(version), throwsFormatException);
    });
  });

  test('V3Job preserves immutable config, cancellation errors and local delivery', () {
    final original = v3Job(
      status: 'succeeded',
      stage: '本地交付完成',
      config: V3Config.initial().copyWith(
        fake: V3Config.initial().fake.copyWith(submitMode: 'pending'),
      ),
      materials: const [v3Material],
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
    expect(decoded.materials.single.path, v3Material.path);
    expect(decoded.artifacts.single.deliveryPath, v3Artifact.deliveryPath);
    expect(decoded.cancelError!.code, 'provider_failure');
    expect(decoded.isTerminal, isTrue);
    expect(decoded.isActive, isFalse);
  });
}
