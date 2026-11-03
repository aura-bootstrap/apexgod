import 'package:fengshen_admin_client/runtime_config.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  const online = 'https://online.example';

  test('prod 或空值始终使用线上地址', () {
    for (final runtime in ['', 'prod', 'PROD']) {
      final env = <String, String>{
        runtimeEnvironmentVariable: runtime,
        cardkeyURLEnvironmentVariable: 'http://127.0.0.1:19999',
      };
      expect(isTestRuntime(env), isFalse);
      expect(resolveAdminBaseUrl(onlineBaseUrl: online, environment: env), online);
    }
  });

  test('test 使用本地默认地址或显式本地覆盖', () {
    const defaultEnv = <String, String>{runtimeEnvironmentVariable: 'test'};
    expect(isTestRuntime(defaultEnv), isTrue);
    expect(
      resolveAdminBaseUrl(onlineBaseUrl: online, environment: defaultEnv),
      defaultLocalCardkeyURL,
    );
    const overrideEnv = <String, String>{
      runtimeEnvironmentVariable: 'TEST',
      cardkeyURLEnvironmentVariable: 'http://127.0.0.1:57607',
    };
    expect(isTestRuntime(overrideEnv), isTrue);
    expect(
      resolveAdminBaseUrl(onlineBaseUrl: online, environment: overrideEnv),
      'http://127.0.0.1:57607',
    );
  });
}
