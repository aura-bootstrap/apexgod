import 'runtime_environment.dart';

const runtimeEnvironmentVariable = 'APEXGOD_RUNTIME';

bool isTestRuntime([Map<String, String>? environment]) {
  final env = environment ?? runtimeEnvironment;
  return env[runtimeEnvironmentVariable]?.trim().toLowerCase() == 'test';
}
