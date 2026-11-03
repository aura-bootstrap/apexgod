import 'runtime_environment.dart';

const runtimeEnvironmentVariable = 'FENGSHEN_SLICER_RUNTIME';
const cardkeyURLEnvironmentVariable = 'FENGSHEN_CARDKEY_URL';
const defaultLocalCardkeyURL = 'http://127.0.0.1:18090';
const _sandboxCardkeyURL = String.fromEnvironment('SANDBOX_CARDKEY_URL');

bool isTestRuntime([Map<String, String>? environment]) {
  final env = environment ?? runtimeEnvironment;
  return env[runtimeEnvironmentVariable]?.trim().toLowerCase() == 'test';
}

String resolveAdminBaseUrl({
  required String onlineBaseUrl,
  Map<String, String>? environment,
}) {
  final env = environment ?? runtimeEnvironment;
  if (!isTestRuntime(env)) return onlineBaseUrl;
  final override = env[cardkeyURLEnvironmentVariable]?.trim() ?? '';
  if (override.isNotEmpty) return override;
  if (_sandboxCardkeyURL.isNotEmpty) return _sandboxCardkeyURL;
  return defaultLocalCardkeyURL;
}
