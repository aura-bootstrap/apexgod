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
    'allowed_resolutions': <String>['480p', '768P', '1080p', '2K'],
    'resolution_credits': <String, int>{'480p': 1, '768P': 1, '1080p': 2, '2K': 2},
    'duration_seconds': <String, int>{'min': 4, 'max': 30, 'default': 8},
    'allowed_ratios': <String>['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'],
    'allowed_output_resolutions': <String>[
      'original',
      '720P',
      '1080P',
      '2K',
      '4K',
    ],
    'default_output_resolution': 'original',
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
  ConfigPage('v3:models', '模型配置', '文本与视频生成模型接入参数;Key 走独立秘密通道,保存随配置版本生效', [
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
];
