import 'config_def.dart';

Map<String, dynamic> defaultV3SystemConfig() => <String, dynamic>{
  'contract_version': 2,
  'server': <String, dynamic>{
    'provider': 'minimax-h3',
    'deepseek': <String, dynamic>{
      'url': '',
      'model': 'deepseek-v4.1-flash',
    },
    'minimax': <String, dynamic>{'url': '', 'model': 'MiniMax-H3'},
  },
};

Map<String, dynamic> defaultV3Config() => <String, dynamic>{
  'contract_version': 2,
  'client': <String, dynamic>{
    'ui': <String, dynamic>{
      'prompt_placeholder': '选择正脸截图与文本模板',
      'auto_download': true,
    },
  },
  'server': <String, dynamic>{
    'templates': <Map<String, dynamic>>[],
    'allowed_artifact_kinds': <String>['video'],
    'max_jobs_per_principal': 2,
    'max_artifacts': 4,
    'max_artifact_bytes': 1073741824,
    'artifact_retention_days': 7,
    'poll_interval_seconds': 5,
    'poll_timeout_seconds': 3600,
  },
};

bool v3FieldDisabled(Map<String, dynamic> _, String _) => false;

final configPagesV3 = <ConfigPage>[
  ConfigPage('v3:ui', '任务界面', 'V3 生成任务的界面文案与下载行为', [
    FieldGroup('任务界面', '仅影响 V3 客户端展示与本地交互', [
      FieldDef('client.ui.prompt_placeholder', '提示词占位文案', FieldKind.text),
      FieldDef('client.ui.auto_download', '自动下载产物', FieldKind.bool),
    ]),
  ]),
  ConfigPage('v3:models', '模型配置', 'V3 文本与视频模型的接入配置', [
    FieldGroup('文本模型', 'DeepSeek 文本生成模型；Key 使用独立秘密通道', [
      FieldDef('server.deepseek.url', 'DeepSeek URL', FieldKind.text),
      FieldDef(
        'server.deepseek.model',
        'DeepSeek 固定模型',
        FieldKind.dropdown,
        options: ['deepseek-v4.1-flash'],
      ),
    ]),
    FieldGroup('视频模型', 'MiniMax H3 视频生成模型；Key 使用独立秘密通道', [
      FieldDef('server.minimax.url', 'MiniMax H3 URL', FieldKind.text),
      FieldDef(
        'server.minimax.model',
        'MiniMax 固定模型',
        FieldKind.dropdown,
        options: ['MiniMax-H3'],
      ),
    ]),
  ]),
  ConfigPage('v3:policy', '运行策略', 'V3 模型任务的服务端资源与产物策略', [
    FieldGroup('任务与产物', '任务数量与产物类型及大小限制', [
      FieldDef(
        'server.allowed_artifact_kinds',
        '允许产物类型',
        FieldKind.chips,
        options: ['video'],
        optionLabels: {'video': '视频'},
      ),
      FieldDef('server.max_jobs_per_principal', '每主体最大任务数', FieldKind.integer),
      FieldDef('server.max_artifacts', '每任务最大产物数', FieldKind.integer),
      FieldDef(
        'server.max_artifact_bytes',
        '单产物最大字节数',
        FieldKind.integer,
        unit: '字节',
      ),
    ]),
    FieldGroup('轮询与保留', '任务轮询和产物生命周期策略', [
      FieldDef(
        'server.artifact_retention_days',
        '产物保留天数',
        FieldKind.integer,
        unit: '天',
      ),
      FieldDef(
        'server.poll_interval_seconds',
        '轮询间隔',
        FieldKind.integer,
        unit: '秒',
      ),
      FieldDef(
        'server.poll_timeout_seconds',
        '轮询超时',
        FieldKind.integer,
        unit: '秒',
      ),
    ]),
  ]),
];
