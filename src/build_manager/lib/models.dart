/// 构建管理器核心数据模型。所有 JSON 往返保留未知字段;不定义任何秘密字段。
library;

enum ClientChannel { user, dev, admin }

enum OperationKind { preflight, build, run, deploy, assets, release, process }

enum RiskLevel { readonly, localBuild, localWrite, processKill, cloudWrite }

enum TaskStatus { queued, running, succeeded, failed, cancelled }

enum SessionKind { flutterDebug, releaseClient, localBilling, modelCenter }

enum SessionStatus {
  starting,
  running,
  degraded,
  stopping,
  stopped,
  failed,
  notTakenOver,
}

enum RemoteEffect { none, unchanged, changedOrUnknown }

enum CheckStatus { pending, running, ok, degraded, failed }

/// 资源分类(assets 五类),逻辑 ID 不随物理目录调整。
const List<String> kAssetCategories = [
  'voices',
  'fonts',
  'template_fusion_metadata',
  'template_fusion_assets',
  'runtime_bins',
];

/// 逻辑资源分类到 assets 根内相对路径的唯一映射。
const Map<String, String> kAssetCategoryRelativePaths = {
  'voices': 'voices',
  'fonts': 'fonts',
  'template_fusion_metadata': 'templates/template_fusion_metadata',
  'template_fusion_assets': 'templates/template_fusion_assets',
  'runtime_bins': 'runtime_bins',
};

const Set<String> kModelCenterChannels = {'user', 'dev'};

bool isHexCommit(String value) =>
    RegExp(r'^[0-9a-fA-F]{40}$').hasMatch(value);

bool isValidPort(int port) => port > 0 && port <= 65535;

/// 解析 host:port;失败返回 null。
({String host, int port})? parseAddress(String address) {
  final idx = address.lastIndexOf(':');
  if (idx <= 0 || idx == address.length - 1) return null;
  final host = address.substring(0, idx);
  final port = int.tryParse(address.substring(idx + 1));
  if (host.isEmpty || port == null || !isValidPort(port)) return null;
  return (host: host, port: port);
}

Map<String, Object?> _extras(
  Map<String, Object?> json,
  Set<String> known,
) {
  final out = <String, Object?>{};
  for (final e in json.entries) {
    if (!known.contains(e.key)) out[e.key] = e.value;
  }
  return out;
}

String _str(Map<String, Object?> j, String key, [String fallback = '']) =>
    j[key] is String ? j[key] as String : fallback;

int _int(Map<String, Object?> j, String key, [int fallback = 0]) =>
    j[key] is int ? j[key] as int : fallback;

class LocalBillingSettings {
  final String address;
  final String ddbEndpoint;
  final String ddbTable;
  final Map<String, Object?> extras;

  const LocalBillingSettings({
    this.address = '127.0.0.1:18090',
    this.ddbEndpoint = 'http://127.0.0.1:8000',
    this.ddbTable = 'fengshen-cardkey-local',
    this.extras = const {},
  });

  static const _known = {'address', 'ddbEndpoint', 'ddbTable'};

  factory LocalBillingSettings.fromJson(Map<String, Object?> j) =>
      LocalBillingSettings(
        address: _str(j, 'address', '127.0.0.1:18090'),
        ddbEndpoint: _str(j, 'ddbEndpoint', 'http://127.0.0.1:8000'),
        ddbTable: _str(j, 'ddbTable', 'fengshen-cardkey-local'),
        extras: _extras(j, _known),
      );

  Map<String, Object?> toJson() => {
        ...extras,
        'address': address,
        'ddbEndpoint': ddbEndpoint,
        'ddbTable': ddbTable,
      };

  List<String> validate() => [
        if (parseAddress(address) == null) '监听地址无效: $address',
        if (ddbEndpoint.isNotEmpty &&
            !ddbEndpoint.startsWith('http://') &&
            !ddbEndpoint.startsWith('https://'))
          'DDB 端点必须以 http(s):// 开头: $ddbEndpoint',
      ];
}

class AwsSettings {
  final String profile;
  final String region;
  final String stack;
  final String function;
  final Map<String, Object?> extras;

  const AwsSettings({
    this.profile = 'default',
    this.region = 'ap-east-1',
    this.stack = 'fengshen-cardkey',
    this.function = 'fengshen-cardkey',
    this.extras = const {},
  });

  static const _known = {'profile', 'region', 'stack', 'function'};

  factory AwsSettings.fromJson(Map<String, Object?> j) => AwsSettings(
        profile: _str(j, 'profile', 'default'),
        region: _str(j, 'region', 'ap-east-1'),
        stack: _str(j, 'stack', 'fengshen-cardkey'),
        function: _str(j, 'function', 'fengshen-cardkey'),
        extras: _extras(j, _known),
      );

  Map<String, Object?> toJson() => {
        ...extras,
        'profile': profile,
        'region': region,
        'stack': stack,
        'function': function,
      };

  List<String> validate() => [
        if (region.isEmpty) 'AWS Region 不能为空',
        if (function.isEmpty) 'Lambda Function 名不能为空',
      ];
}

class UiSettings {
  final String accent;
  final Map<String, Object?> extras;

  const UiSettings({this.accent = 'blue', this.extras = const {}});

  static const _known = {'accent'};

  factory UiSettings.fromJson(Map<String, Object?> j) => UiSettings(
        accent: _str(j, 'accent', 'blue'),
        extras: _extras(j, _known),
      );

  Map<String, Object?> toJson() => {...extras, 'accent': accent};
}

Map<String, Object?> _currentAppSettingsExtras(
  Map<String, Object?> extras,
) =>
    {
      for (final entry in extras.entries)
        if (entry.key != 'centerRepo' && entry.key != 'centerCommit')
          entry.key: entry.value,
    };

class AppSettings {
  final int schema;
  final String repoRoot;
  final String assetsSource;
  final String assetsRoot;
  final String nativeComponentsRoot;
  final LocalBillingSettings localBilling;
  final AwsSettings aws;
  final UiSettings ui;
  final Map<String, Object?> extras;

  const AppSettings({
    this.schema = 1,
    this.repoRoot = '',
    this.assetsSource = '',
    this.assetsRoot = '',
    this.nativeComponentsRoot = '',
    this.localBilling = const LocalBillingSettings(),
    this.aws = const AwsSettings(),
    this.ui = const UiSettings(),
    this.extras = const {},
  });

  static const _known = {
    'schema',
    'repoRoot',
    // 已废弃的独立中心仓库设置只读取后丢弃,不得进入 extras 回写。
    'centerRepo',
    'centerCommit',
    'assetsSource',
    'assetsRoot',
    'nativeComponentsRoot',
    'localBilling',
    'aws',
    'ui',
  };

  factory AppSettings.fromJson(Map<String, Object?> j) => AppSettings(
        schema: _int(j, 'schema', 1),
        repoRoot: _str(j, 'repoRoot'),
        assetsSource: _str(j, 'assetsSource'),
        assetsRoot: _str(j, 'assetsRoot'),
        nativeComponentsRoot: _str(j, 'nativeComponentsRoot'),
        localBilling: j['localBilling'] is Map<String, Object?>
            ? LocalBillingSettings.fromJson(
                j['localBilling'] as Map<String, Object?>)
            : const LocalBillingSettings(),
        aws: j['aws'] is Map<String, Object?>
            ? AwsSettings.fromJson(j['aws'] as Map<String, Object?>)
            : const AwsSettings(),
        ui: j['ui'] is Map<String, Object?>
            ? UiSettings.fromJson(j['ui'] as Map<String, Object?>)
            : const UiSettings(),
        extras: _extras(j, _known),
      );

  Map<String, Object?> toJson() => {
        ..._currentAppSettingsExtras(extras),
        'schema': schema,
        'repoRoot': repoRoot,
        'assetsSource': assetsSource,
        'assetsRoot': assetsRoot,
        'nativeComponentsRoot': nativeComponentsRoot,
        'localBilling': localBilling.toJson(),
        'aws': aws.toJson(),
        'ui': ui.toJson(),
      };

  AppSettings copyWith({
    String? repoRoot,
    String? assetsSource,
    String? assetsRoot,
    String? nativeComponentsRoot,
    LocalBillingSettings? localBilling,
    AwsSettings? aws,
    UiSettings? ui,
  }) =>
      AppSettings(
        schema: schema,
        repoRoot: repoRoot ?? this.repoRoot,
        assetsSource: assetsSource ?? this.assetsSource,
        assetsRoot: assetsRoot ?? this.assetsRoot,
        nativeComponentsRoot: nativeComponentsRoot ?? this.nativeComponentsRoot,
        localBilling: localBilling ?? this.localBilling,
        aws: aws ?? this.aws,
        ui: ui ?? this.ui,
        extras: extras,
      );

  /// 字段级校验;不抛异常,逐项返回问题。
  List<String> validate() => [
        if (repoRoot.isEmpty) '仓库根目录未设置',
        ...localBilling.validate(),
        ...aws.validate(),
      ];
}

class ArtifactRef {
  final String kind;
  final String path;
  final int bytes;
  final String sha256;
  final String manifestPath;
  final bool hashVerified;
  final Map<String, Object?> extras;

  const ArtifactRef({
    required this.kind,
    required this.path,
    this.bytes = 0,
    this.sha256 = '',
    this.manifestPath = '',
    this.hashVerified = false,
    this.extras = const {},
  });

  static const _known = {
    'kind',
    'path',
    'bytes',
    'sha256',
    'manifestPath',
    'hashVerified',
  };

  factory ArtifactRef.fromJson(Map<String, Object?> j) => ArtifactRef(
        kind: _str(j, 'kind'),
        path: _str(j, 'path'),
        bytes: _int(j, 'bytes'),
        sha256: _str(j, 'sha256'),
        manifestPath: _str(j, 'manifestPath'),
        hashVerified: j['hashVerified'] == true,
        extras: _extras(j, _known),
      );

  Map<String, Object?> toJson() => {
        ...extras,
        'kind': kind,
        'path': path,
        'bytes': bytes,
        'sha256': sha256,
        'manifestPath': manifestPath,
        'hashVerified': hashVerified,
      };
}

class TaskRecord {
  final String id;
  final String operationId;
  final String target;
  final TaskStatus status;
  final RiskLevel risk;
  final String repoRoot;
  final String head;
  final String workingDirectory;
  final List<String> arguments;
  final String environmentName;
  final DateTime createdAt;
  final DateTime? startedAt;
  final DateTime? finishedAt;
  final int? pid;
  final int? exitCode;
  final String error;
  final String logPath;
  final List<ArtifactRef> artifacts;
  final RemoteEffect remoteEffect;
  final Map<String, Object?> extras;

  const TaskRecord({
    required this.id,
    required this.operationId,
    required this.target,
    this.status = TaskStatus.queued,
    this.risk = RiskLevel.readonly,
    this.repoRoot = '',
    this.head = '',
    this.workingDirectory = '',
    this.arguments = const [],
    this.environmentName = '',
    required this.createdAt,
    this.startedAt,
    this.finishedAt,
    this.pid,
    this.exitCode,
    this.error = '',
    this.logPath = '',
    this.artifacts = const [],
    this.remoteEffect = RemoteEffect.none,
    this.extras = const {},
  });

  static const _known = {
    'id',
    'operationId',
    'target',
    'status',
    'risk',
    'repoRoot',
    'head',
    'workingDirectory',
    'arguments',
    'environmentName',
    'createdAt',
    'startedAt',
    'finishedAt',
    'pid',
    'exitCode',
    'error',
    'logPath',
    'artifacts',
    'remoteEffect',
  };

  factory TaskRecord.fromJson(Map<String, Object?> j) => TaskRecord(
        id: _str(j, 'id'),
        operationId: _str(j, 'operationId'),
        target: _str(j, 'target'),
        status: TaskStatus.values.firstWhere(
          (e) => e.name == j['status'],
          orElse: () => TaskStatus.failed,
        ),
        risk: RiskLevel.values.firstWhere(
          (e) => e.name == j['risk'],
          orElse: () => RiskLevel.readonly,
        ),
        repoRoot: _str(j, 'repoRoot'),
        head: _str(j, 'head'),
        workingDirectory: _str(j, 'workingDirectory'),
        arguments: (j['arguments'] as List?)
                ?.map((e) => e.toString())
                .toList() ??
            const [],
        environmentName: _str(j, 'environmentName'),
        createdAt: DateTime.tryParse(_str(j, 'createdAt')) ??
            DateTime.fromMillisecondsSinceEpoch(0, isUtc: true),
        startedAt: DateTime.tryParse(_str(j, 'startedAt')),
        finishedAt: DateTime.tryParse(_str(j, 'finishedAt')),
        pid: j['pid'] is int ? j['pid'] as int : null,
        exitCode: j['exitCode'] is int ? j['exitCode'] as int : null,
        error: _str(j, 'error'),
        logPath: _str(j, 'logPath'),
        artifacts: (j['artifacts'] as List?)
                ?.whereType<Map<String, Object?>>()
                .map(ArtifactRef.fromJson)
                .toList() ??
            const [],
        remoteEffect: RemoteEffect.values.firstWhere(
          (e) => e.name == j['remoteEffect'],
          orElse: () => RemoteEffect.none,
        ),
        extras: _extras(j, _known),
      );

  Map<String, Object?> toJson() => {
        ...extras,
        'id': id,
        'operationId': operationId,
        'target': target,
        'status': status.name,
        'risk': risk.name,
        'repoRoot': repoRoot,
        'head': head,
        'workingDirectory': workingDirectory,
        'arguments': arguments,
        'environmentName': environmentName,
        'createdAt': createdAt.toUtc().toIso8601String(),
        'startedAt': startedAt?.toUtc().toIso8601String(),
        'finishedAt': finishedAt?.toUtc().toIso8601String(),
        'pid': pid,
        'exitCode': exitCode,
        'error': error,
        'logPath': logPath,
        'artifacts': artifacts.map((a) => a.toJson()).toList(),
        'remoteEffect': remoteEffect.name,
      };

  TaskRecord copyWith({
    TaskStatus? status,
    DateTime? startedAt,
    DateTime? finishedAt,
    int? pid,
    int? exitCode,
    String? error,
    String? logPath,
    List<ArtifactRef>? artifacts,
    RemoteEffect? remoteEffect,
    String? workingDirectory,
    List<String>? arguments,
    String? head,
  }) =>
      TaskRecord(
        id: id,
        operationId: operationId,
        target: target,
        status: status ?? this.status,
        risk: risk,
        repoRoot: repoRoot,
        head: head ?? this.head,
        workingDirectory: workingDirectory ?? this.workingDirectory,
        arguments: arguments ?? this.arguments,
        environmentName: environmentName,
        createdAt: createdAt,
        startedAt: startedAt ?? this.startedAt,
        finishedAt: finishedAt ?? this.finishedAt,
        pid: pid ?? this.pid,
        exitCode: exitCode ?? this.exitCode,
        error: error ?? this.error,
        logPath: logPath ?? this.logPath,
        artifacts: artifacts ?? this.artifacts,
        remoteEffect: remoteEffect ?? this.remoteEffect,
        extras: extras,
      );

  bool get isActive =>
      status == TaskStatus.queued || status == TaskStatus.running;
}

class SessionRecord {
  final String id;
  final SessionKind kind;
  final String target;
  final int? rootPid;
  final DateTime? processStartedAt;
  final String executablePath;
  final SessionStatus status;
  final String logPath;
  final DateTime startedAt;
  final DateTime? stoppedAt;
  final String appId;
  final String pidFile;
  final String baseUrl;
  final String stateDir;
  final String workingDirectory;
  final String error;
  final Map<String, Object?> extras;

  const SessionRecord({
    required this.id,
    required this.kind,
    required this.target,
    this.rootPid,
    this.processStartedAt,
    this.executablePath = '',
    this.status = SessionStatus.starting,
    this.logPath = '',
    required this.startedAt,
    this.stoppedAt,
    this.appId = '',
    this.pidFile = '',
    this.baseUrl = '',
    this.stateDir = '',
    this.workingDirectory = '',
    this.error = '',
    this.extras = const {},
  });

  static const _known = {
    'id',
    'kind',
    'target',
    'rootPid',
    'processStartedAt',
    'executablePath',
    'status',
    'logPath',
    'startedAt',
    'stoppedAt',
    'appId',
    'pidFile',
    'baseUrl',
    'stateDir',
    'workingDirectory',
    'error',
  };

  factory SessionRecord.fromJson(Map<String, Object?> j) => SessionRecord(
        id: _str(j, 'id'),
        kind: SessionKind.values.firstWhere(
          (e) => e.name == j['kind'],
          orElse: () => SessionKind.localBilling,
        ),
        target: _str(j, 'target'),
        rootPid: j['rootPid'] is int ? j['rootPid'] as int : null,
        processStartedAt: DateTime.tryParse(_str(j, 'processStartedAt')),
        executablePath: _str(j, 'executablePath'),
        status: SessionStatus.values.firstWhere(
          (e) => e.name == j['status'],
          orElse: () => SessionStatus.stopped,
        ),
        logPath: _str(j, 'logPath'),
        startedAt: DateTime.tryParse(_str(j, 'startedAt')) ??
            DateTime.fromMillisecondsSinceEpoch(0, isUtc: true),
        stoppedAt: DateTime.tryParse(_str(j, 'stoppedAt')),
        appId: _str(j, 'appId'),
        pidFile: _str(j, 'pidFile'),
        baseUrl: _str(j, 'baseUrl'),
        stateDir: _str(j, 'stateDir'),
        workingDirectory: _str(j, 'workingDirectory'),
        error: _str(j, 'error'),
        extras: _extras(j, _known),
      );

  Map<String, Object?> toJson() => {
        ...extras,
        'id': id,
        'kind': kind.name,
        'target': target,
        'rootPid': rootPid,
        'processStartedAt': processStartedAt?.toUtc().toIso8601String(),
        'executablePath': executablePath,
        'status': status.name,
        'logPath': logPath,
        'startedAt': startedAt.toUtc().toIso8601String(),
        'stoppedAt': stoppedAt?.toUtc().toIso8601String(),
        'appId': appId,
        'pidFile': pidFile,
        'baseUrl': baseUrl,
        'stateDir': stateDir,
        'workingDirectory': workingDirectory,
        'error': error,
      };

  SessionRecord copyWith({
    SessionStatus? status,
    int? rootPid,
    DateTime? processStartedAt,
    String? executablePath,
    String? logPath,
    DateTime? stoppedAt,
    String? appId,
    String? pidFile,
    String? baseUrl,
    String? stateDir,
    String? error,
  }) =>
      SessionRecord(
        id: id,
        kind: kind,
        target: target,
        rootPid: rootPid ?? this.rootPid,
        processStartedAt: processStartedAt ?? this.processStartedAt,
        executablePath: executablePath ?? this.executablePath,
        status: status ?? this.status,
        logPath: logPath ?? this.logPath,
        startedAt: startedAt,
        stoppedAt: stoppedAt ?? this.stoppedAt,
        appId: appId ?? this.appId,
        pidFile: pidFile ?? this.pidFile,
        baseUrl: baseUrl ?? this.baseUrl,
        stateDir: stateDir ?? this.stateDir,
        workingDirectory: workingDirectory,
        error: error ?? this.error,
        extras: extras,
      );

  bool get isActive =>
      status == SessionStatus.starting ||
      status == SessionStatus.running ||
      status == SessionStatus.degraded ||
      status == SessionStatus.stopping;
}

class CheckResult {
  final String id;
  final String label;
  final CheckStatus status;
  final String detail;
  final String location;

  /// 该检查支撑的能力(操作 ID 前缀或能力键);缺失时仅降级这些能力。
  final List<String> requiredFor;
  final bool optional;

  const CheckResult({
    required this.id,
    required this.label,
    this.status = CheckStatus.pending,
    this.detail = '',
    this.location = '',
    this.requiredFor = const [],
    this.optional = false,
  });

  CheckResult copyWith({
    CheckStatus? status,
    String? detail,
    String? location,
  }) =>
      CheckResult(
        id: id,
        label: label,
        status: status ?? this.status,
        detail: detail ?? this.detail,
        location: location ?? this.location,
        requiredFor: requiredFor,
        optional: optional,
      );
}