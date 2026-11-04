import 'runtime_environment.dart';

const runtimeEnvironmentVariable = 'FENGSHEN_SLICER_RUNTIME';

bool isTestRuntime([Map<String, String>? environment]) {
  final env = environment ?? runtimeEnvironment;
  return env[runtimeEnvironmentVariable]?.trim().toLowerCase() == 'test';
}
