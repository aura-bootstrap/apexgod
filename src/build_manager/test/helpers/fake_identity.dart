import 'package:fengshen_build_manager/app_state.dart';
import 'package:fengshen_build_manager/models.dart';
import 'package:fengshen_build_manager/operations/catalog.dart';
import 'package:fengshen_build_manager/services/process_identity.dart';

class FakeIdentity implements ProcessIdentity {
  int? portOwnerValue;
  final List<int> portQueries = [];

  @override
  Future<ProcessDescriptor?> inspect(int pid) async => ProcessDescriptor(
      pid: pid, creationTime: DateTime.now().toUtc(), executablePath: 'fake');

  @override
  Future<void> terminateOwnedTree(ProcessDescriptor expected) async {}

  @override
  Future<int?> portOwner(int port) async {
    portQueries.add(port);
    return portOwnerValue;
  }
}

class OkPreflight implements PreflightService {
  static const _ids = [
    'repoRoot', 'powershell', 'git', 'go', 'flutter', 'python',
    'aws', 'sam', 'inno', 'modelCenterSource', 'assetsSource',
    'nativeComponentsRoot', 'scripts',
  ];

  @override
  Stream<CheckResult> checkAll(AppSettings settings) => Stream.fromIterable(
      [for (final id in _ids) CheckResult(id: id, label: id, status: CheckStatus.ok)]);

  @override
  List<CheckResult> get latest =>
      [for (final id in _ids) CheckResult(id: id, label: id, status: CheckStatus.ok)];

  @override
  Future<void> requireFor(OperationSpec spec) async {}
}