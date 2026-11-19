import '../models.dart';

/// 三客户端目标定义,与 installer/components/component_matrix.ps1 保持同构。
/// 契约测试会读取矩阵脚本防止漂移。
class ClientTarget {
  final ClientChannel channel;
  final String repoRoot;

  const ClientTarget(this.channel, this.repoRoot);

  String get packageRoot => '$repoRoot\\src\\${channel.name}_client';

  String get runnerExeName =>
      channel == ClientChannel.admin ? 'fengshen_card_admin' : 'fengshen_ui';

  String get deployedUiName => channel == ClientChannel.admin
      ? 'fengshen_card_admin.exe'
      : 'fengshen-slicer-ui.exe';

  String get debugDir => '$packageRoot\\build\\windows\\x64\\runner\\Debug';

  String get releaseDir => '$packageRoot\\build\\windows\\x64\\runner\\Release';

  String get debugExePath => '$debugDir\\$runnerExeName.exe';

  String get releaseExePath => '$releaseDir\\$runnerExeName.exe';

  String get makeScript => '$repoRoot\\installer\\${channel.name}_client\\make.ps1';

  String get setupIss => '$repoRoot\\installer\\${channel.name}_client\\setup.iss';

  String get buildUiScript => '$repoRoot\\installer\\components\\build_ui.ps1';

  String get buildEngineScript =>
      '$repoRoot\\installer\\components\\build_engine.ps1';

  /// 组件矩阵规定的该端组件集合。
  List<String> get components => switch (channel) {
        ClientChannel.user => const [
            'ui',
            'engine',
            'resource_center',
            'model_center',
            'model_weights',
          ],
        ClientChannel.dev => const [
            'ui',
            'engine',
            'resource_center',
            'model_center',
            'model_weights',
            'dev_server',
          ],
        ClientChannel.admin => const ['ui', 'engine'],
      };

  bool get requiresVolumes => channel != ClientChannel.admin;

  String get releaseSubdir => switch (channel) {
        ClientChannel.user => 'user_client',
        ClientChannel.dev => 'dev_client',
        ClientChannel.admin => 'admin_client/windows',
      };

  String get outputSubdir => channel.name;

  String get displayName => switch (channel) {
        ClientChannel.user => '用户版',
        ClientChannel.dev => '开发版',
        ClientChannel.admin => '管理版',
      };
}

ClientTarget clientTarget(String repoRoot, ClientChannel channel) =>
    ClientTarget(channel, repoRoot);