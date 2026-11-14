import 'dart:async';

import 'package:flutter/material.dart';

import '../../../theme.dart';
import '../../../widgets/hover_card.dart';
import '../../../widgets/model_center_action.dart';
import '../engine_client.dart';
import '../highlight_diagnostics.dart';
import '../models.dart';

/// 既有高光区域仅编辑 Whisper；历史执行路由不迁移。
class HighlightConfigCard extends StatefulWidget {
  final EngineClient client;
  const HighlightConfigCard({super.key, required this.client});

  @override
  State<HighlightConfigCard> createState() => _HighlightConfigCardState();
}

class _HighlightConfigCardState extends State<HighlightConfigCard> {
  final _cli = TextEditingController();
  final _model = TextEditingController();
  final _vad = TextEditingController();
  final _minDur = TextEditingController();
  final _maxDur = TextEditingController();
  final _minPer = TextEditingController();
  HighlightConfig _config = const HighlightConfig();
  bool _loading = true;
  bool _busy = false;
  bool _loaded = false;
  bool _durationEdited = false;
  bool _minPerEdited = false;
  bool _scoringEnabled = true;
  bool _scoringEdited = false;
  String _error = '';
  String _message = '';
  Timer? _debounce;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _debounce?.cancel();
    for (final controller in [_cli, _model, _vad, _minDur, _maxDur, _minPer]) {
      controller.dispose();
    }
    super.dispose();
  }

  void _apply(HighlightConfigResponse response) {
    _config = response.config;
    _cli.text = _config.local['whisper_cli_path'] as String? ?? '';
    _model.text = _config.local['whisper_model_path'] as String? ?? '';
    _vad.text = _config.local['vad_model_path'] as String? ?? '';
    final duration = _config.export['export_duration_seconds'];
    final d = duration is Map ? duration : const {};
    _minDur.text = ((d['min'] as num?)?.toInt() ?? 3).toString();
    _maxDur.text = ((d['max'] as num?)?.toInt() ?? 60).toString();
    _minPer.text =
        ((_config.analysis['min_highlights_per_episode'] as num?)?.toInt() ?? 1)
            .toString();
    _scoringEnabled =
        !(_config.analysis['scoring_selection_disabled'] as bool? ?? false);
    _durationEdited = false;
    _minPerEdited = false;
    _scoringEdited = false;
    _loaded = true;
  }

  Future<void> _load() async {
    _debounce?.cancel();
    setState(() { _loading = true; _error = ''; });
    try {
      final response = await widget.client.highlightConfig();
      if (!mounted) return;
      setState(() { _apply(response); _loading = false; });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = '高光配置读取失败：${highlightDiagnostic(error)}';
      });
    }
  }

  void _editPath(String _) {
    _debounce?.cancel();
    setState(() { _error = ''; _message = '配置将在停止输入 1 秒后自动保存'; });
    _debounce = Timer(const Duration(seconds: 1), () => unawaited(_save()));
  }

  void _editDuration(String value) {
    _durationEdited = true;
    _editPath(value);
  }

  void _editMinPer(String value) {
    _minPerEdited = true;
    _editPath(value);
  }

  void _editScoring(bool value) {
    setState(() { _scoringEnabled = value; _scoringEdited = true; });
    _debounce?.cancel();
    setState(() { _error = ''; _message = '配置将在停止输入 1 秒后自动保存'; });
    _debounce = Timer(const Duration(seconds: 1), () => unawaited(_save()));
  }

  Future<void> _save() async {
    if (_busy || _loading || !_loaded) return;
    final cli = _cli.text.trim();
    final model = _model.text.trim();
    final vad = _vad.text.trim();
    final minDur = int.tryParse(_minDur.text.trim());
    final maxDur = int.tryParse(_maxDur.text.trim());
    final minPer = int.tryParse(_minPer.text.trim());
    String? error;
    if (cli.isEmpty != model.isEmpty) {
      error = 'Whisper CLI 与模型路径须同时填写';
    } else if (vad.isNotEmpty && cli.isEmpty) {
      error = '配置 VAD 前须同时填写 Whisper CLI 与模型路径';
    } else if (_durationEdited &&
        (minDur == null || maxDur == null || minDur < 3 || maxDur > 60 || minDur > maxDur)) {
      error = '成片时长须为整数秒，且 3 ≤ 下限 ≤ 上限 ≤ 60';
    } else if (_minPerEdited && (minPer == null || minPer < 1)) {
      error = '每集保底数须为 ≥1 的整数';
    }
    if (error != null) {
      final reason = error;
      setState(() { _error = reason; _message = ''; });
      return;
    }
    // 现有接口接收完整投影：仅提交被编辑的分组，未触碰的分组保持字节不变。
    var submitted = _config.copyWith(local: {
      ..._config.local,
      'whisper_cli_path': cli,
      'whisper_model_path': model,
      'vad_model_path': vad,
    });
    if (_minPerEdited || _scoringEdited) {
      final analysis = Map<String, dynamic>.from(_config.analysis);
      if (_minPerEdited) {
        analysis['min_highlights_per_episode'] = minPer;
      }
      if (_scoringEdited) {
        analysis['scoring_selection_disabled'] = !_scoringEnabled;
      }
      submitted = submitted.copyWith(analysis: analysis);
    }
    // 时长覆盖仅在用户编辑过时长字段后提交，避免把服务器策略误改成本机默认值。
    if (_durationEdited) {
      submitted = submitted.copyWith(export: {
        'export_duration_seconds': {'min': minDur, 'max': maxDur, 'default': maxDur},
      });
    }
    setState(() { _busy = true; _error = ''; _message = ''; });
    try {
      final response = await widget.client.putHighlightConfig(submitted);
      if (!mounted) return;
      setState(() {
        _apply(response);
        _busy = false;
        _message = '已自动保存为 v${response.config.version}；已创建任务仍使用原配置和秘密修订。';
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = '高光配置保存失败：${highlightDiagnostic(error)}';
      });
    }
  }

  Widget _field(String key, String label, TextEditingController controller) => SizedBox(
    width: 390,
    child: TextField(
      key: Key(key), controller: controller,
      enabled: _loaded && !_busy && !_loading,
      decoration: InputDecoration(labelText: label),
      onChanged: _editPath,
    ),
  );

  Widget _numberField(String key, String label, TextEditingController controller,
          ValueChanged<String> onChanged) =>
      SizedBox(
        width: 180,
        child: TextField(
          key: Key(key), controller: controller,
          enabled: _loaded && !_busy && !_loading,
          keyboardType: TextInputType.number,
          decoration: InputDecoration(labelText: label),
          onChanged: onChanged,
        ),
      );

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return HoverCard(
      selected: false,
      child: Container(
        key: const Key('highlight-config-card'),
        padding: const EdgeInsets.fromLTRB(18, 16, 20, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('高光模型', style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
          Text('配置 v${_config.version} · ${_config.isLocal ? '历史本地配置保留' : '云端秘密仅由服务器管理'}',
            key: const Key('highlight-config-status')),
          if (_loading) const LinearProgressIndicator(minHeight: 2),
          const SizedBox(height: 14),
          ModelCenterAction(status: widget.client.modelCenterStatus, open: widget.client.openModelCenter),
          if (_config.isLocal)
            const Text('本版本暂停接入自定义本地模型；历史配置与秘密引用保留，不自动切云。模型管理中心本期仅提供盘点，尚未接通新任务推理。',
              key: Key('highlight-local-paused')),
          if (_config.localVision.enabled)
            const Text('历史独立本地视觉配置仅保留，本版本暂停新增接入；中心盘点不代表推理可用。'),
          if (_config.isLegacy)
            const Text('历史视觉配置只读保留，不自动修订或切换执行路由。', key: Key('highlight-legacy-warning')),
          const SizedBox(height: 14),
          Text('本地 Whisper 转写', style: TextStyle(fontWeight: FontWeight.w600, color: t.ink)),
          const Text('转写在本机执行；CLI 与模型同时填写或同时留空，路径不进入云端请求。'),
          const SizedBox(height: 10),
          Wrap(spacing: 14, runSpacing: 12, children: [
            _field('highlight-whisper-cli-path', 'Whisper CLI 路径', _cli),
            _field('highlight-whisper-model-path', 'Whisper 模型路径', _model),
            _field('highlight-vad-model-path', 'VAD 模型路径（可选）', _vad),
          ]),
          const SizedBox(height: 16),
          Text('高光成片（本地覆盖）', style: TextStyle(fontWeight: FontWeight.w600, color: t.ink)),
          const Text('以下三项覆盖服务器下发的对应配置，仅对新创建的高光任务生效；时长上下限单位为秒，每集保底数不得超过每集上限。'),
          const SizedBox(height: 10),
          Wrap(spacing: 14, runSpacing: 12, children: [
            _numberField('highlight-duration-min', '时长下限（秒）', _minDur, _editDuration),
            _numberField('highlight-duration-max', '时长上限（秒）', _maxDur, _editDuration),
            _numberField('highlight-min-per-episode', '每集保底数', _minPer, _editMinPer),
          ]),
          const SizedBox(height: 12),
          Row(
            crossAxisAlignment: CrossAxisAlignment.center,
            children: [
              Switch(
                key: const Key('highlight-scoring-selection'),
                value: _scoringEnabled,
                onChanged: (_loaded && !_busy && !_loading) ? _editScoring : null,
              ),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  '开启评分选择：关闭后跳过评分，所有候选窗口直接直裁出片，忽略目标数与每集上限（本机执行模式，不由服务器下发）。',
                  style: TextStyle(color: t.ink),
                ),
              ),
            ],
          ),
          if (_error.isNotEmpty)
            Text(_error, key: const Key('highlight-config-error'), style: TextStyle(color: t.danger)),
          if (_message.isNotEmpty)
            Text(_message, key: const Key('highlight-config-save-state'), style: TextStyle(color: t.success)),
          if (_error.startsWith('高光配置读取失败'))
            OutlinedButton.icon(
              key: const Key('highlight-reload'), onPressed: _loading ? null : _load,
              icon: const Icon(Icons.refresh), label: const Text('重新读取'),
            ),
        ]),
      ),
    );
  }
}
