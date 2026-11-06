import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../../theme.dart';
import '../engine_client.dart';
import '../models.dart';
import 'styled_dropdown.dart';

/// 既有生成配置页内的高光评分区。加载、保存和错误状态均独立于模板配置。
class HighlightConfigCard extends StatefulWidget {
  final EngineClient client;
  const HighlightConfigCard({super.key, required this.client});

  @override
  State<HighlightConfigCard> createState() => _HighlightConfigCardState();
}

class _HighlightConfigCardState extends State<HighlightConfigCard> {
  static const _mask = '••••••••••••';
  final _baseUrl = TextEditingController();
  final _model = TextEditingController();
  final _timeout = TextEditingController();
  final _apiKey = TextEditingController();

  HighlightConfig _config = const HighlightConfig();
  bool _apiKeySet = false;
  bool _loading = false;
  bool _busy = false;
  bool _obscureKey = true;
  bool _loaded = false;
  String _error = '';
  String _message = '';
  int _serial = 0;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _serial++;
    _baseUrl.dispose();
    _model.dispose();
    _timeout.dispose();
    _apiKey.dispose();
    super.dispose();
  }

  void _apply(HighlightConfigResponse response) {
    _config = response.config;
    _apiKeySet = response.apiKeySet;
    _baseUrl.text = _config.scoring.baseUrl;
    _model.text = _config.scoring.model;
    _timeout.text = '${_config.scoring.timeoutSec}';
    _apiKey.text = _apiKeySet ? _mask : '';
    _obscureKey = true;
    _loaded = true;
  }

  Future<void> _load() async {
    final serial = ++_serial;
    setState(() {
      _loading = true;
      _error = '';
      _message = '';
    });
    try {
      final response = await widget.client.highlightConfig();
      if (!mounted || serial != _serial) return;
      setState(() {
        _apply(response);
        _loading = false;
      });
    } catch (error) {
      if (!mounted || serial != _serial) return;
      setState(() {
        _loading = false;
        _error = '高光配置读取失败：$error';
      });
    }
  }

  void _updateScoring(HighlightScoringConfig scoring) {
    setState(() {
      _config = _config.copyWith(scoring: scoring);
      _error = '';
      _message = '';
    });
  }

  void _setProvider(String? provider) {
    if (provider == null || _busy || provider == _config.scoring.provider) {
      return;
    }
    final deepseek = provider == 'deepseek';
    final previous = _config.scoring;
    final model = deepseek
        ? (previous.model.startsWith('deepseek-')
            ? previous.model
            : 'deepseek-chat')
        : (previous.provider == 'deepseek' && previous.model == 'deepseek-chat'
            ? ''
            : previous.model);
    final baseUrl = deepseek
        ? 'https://api.deepseek.com/v1'
        : 'https://ark.cn-beijing.volces.com/api/v3';
    _baseUrl.text = baseUrl;
    _model.text = model;
    _updateScoring(previous.copyWith(
      provider: provider,
      baseUrl: baseUrl,
      model: model,
    ));
  }

  Future<void> _save() async {
    if (_busy || _loading || !_loaded) return;
    final model = _model.text.trim();
    final timeout = int.tryParse(_timeout.text.trim());
    if (model.isEmpty) {
      setState(() => _error = '模型或火山 endpoint ID 不能为空');
      return;
    }
    if (timeout == null || timeout < 1 || timeout > 600) {
      setState(() => _error = '超时须为 1..600 秒');
      return;
    }
    final scoring = _config.scoring.copyWith(
      baseUrl: _baseUrl.text.trim(),
      model: model,
      timeoutSec: timeout,
    );
    setState(() {
      _busy = true;
      _error = '';
      _message = '';
    });
    try {
      final response = await widget.client.putHighlightConfig(
        _config.copyWith(scoring: scoring),
        apiKey: _apiKey.text,
      );
      if (!mounted) return;
      setState(() {
        _apply(response);
        _busy = false;
        _message = '高光配置已保存为 v${response.config.version}；已创建任务仍使用原配置版本和密钥修订。';
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = '高光配置保存失败：$error';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final scoring = _config.scoring;
    return Card(
      key: const Key('highlight-config-card'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(18, 16, 20, 18),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            Icon(Icons.auto_awesome, size: 20, color: t.primaryInk),
            const SizedBox(width: 10),
            Expanded(
              child: Text('高光评分',
                  style: TextStyle(
                      fontSize: 15, fontWeight: FontWeight.w700, color: t.ink)),
            ),
            Text('配置 v${_config.version} · ${_apiKeySet ? '密钥已保存' : '未保存密钥'}',
                style: TextStyle(fontSize: 11.5, color: t.faint)),
          ]),
          const SizedBox(height: 6),
          Text(
            'Provider、Base URL、模型、超时和视觉开关随任务固化；API Key 仅按不可变修订经本机安全存储保存。',
            style: TextStyle(fontSize: 11.5, color: t.faint),
          ),
          if (_loading) ...[
            const SizedBox(height: 10),
            const LinearProgressIndicator(minHeight: 2),
          ],
          const SizedBox(height: 14),
          Wrap(spacing: 14, runSpacing: 12, children: [
            SizedBox(
              width: 250,
              child: StyledDropdown(
                key: const Key('highlight-provider'),
                value: scoring.provider,
                options: const ['volcano', 'deepseek'],
                labelOf: (value) =>
                    value == 'volcano' ? 'Volcano（默认）' : 'DeepSeek',
                decoration: const InputDecoration(labelText: 'Provider'),
                onChanged: _busy ? (_) {} : _setProvider,
              ),
            ),
            SizedBox(
              width: 380,
              child: TextField(
                key: const Key('highlight-base-url'),
                controller: _baseUrl,
                enabled: !_busy,
                decoration: const InputDecoration(labelText: 'Base URL'),
                onChanged: (value) =>
                    _updateScoring(scoring.copyWith(baseUrl: value.trim())),
              ),
            ),
            SizedBox(
              width: 300,
              child: TextField(
                key: const Key('highlight-model'),
                controller: _model,
                enabled: !_busy,
                decoration: const InputDecoration(
                    labelText: '模型 / 火山 endpoint ID'),
                onChanged: (value) =>
                    _updateScoring(scoring.copyWith(model: value)),
              ),
            ),
            SizedBox(
              width: 160,
              child: TextField(
                key: const Key('highlight-timeout'),
                controller: _timeout,
                enabled: !_busy,
                keyboardType: TextInputType.number,
                inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                decoration:
                    const InputDecoration(labelText: '超时（秒，1–600）'),
                onChanged: (value) => _updateScoring(scoring.copyWith(
                    timeoutSec: int.tryParse(value) ?? 0)),
              ),
            ),
          ]),
          const SizedBox(height: 4),
          SwitchListTile(
            key: const Key('highlight-vision'),
            contentPadding: EdgeInsets.zero,
            title: const Text('启用视觉输入'),
            subtitle: const Text('DeepSeek 文本模型不支持视觉输入，保存时由引擎严格校验。'),
            value: scoring.visionEnabled,
            onChanged: _busy
                ? null
                : (value) =>
                    _updateScoring(scoring.copyWith(visionEnabled: value)),
          ),
          TextField(
            key: const Key('highlight-api-key'),
            controller: _apiKey,
            enabled: !_busy,
            obscureText: _obscureKey,
            decoration: InputDecoration(
              labelText: 'API Key',
              helperText: '已保存密钥只显示纯星号；空 Key 或纯星号保存会保留旧值，重新加载不会回显明文。',
              suffixIcon: IconButton(
                key: const Key('highlight-key-visibility'),
                tooltip: _obscureKey ? '显示本机输入' : '隐藏本机输入',
                onPressed: () =>
                    setState(() => _obscureKey = !_obscureKey),
                icon: Icon(
                    _obscureKey ? Icons.visibility_outlined : Icons.visibility_off_outlined),
              ),
            ),
          ),
          if (_error.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child: Text(_error, style: TextStyle(fontSize: 12, color: t.danger)),
            ),
          if (_message.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 10),
              child:
                  Text(_message, style: TextStyle(fontSize: 12, color: t.success)),
            ),
          const SizedBox(height: 12),
          Row(children: [
            if (_error.startsWith('高光配置读取失败'))
              OutlinedButton.icon(
                key: const Key('highlight-reload'),
                onPressed: _loading ? null : _load,
                icon: const Icon(Icons.refresh, size: 16),
                label: const Text('重新读取'),
              ),
            const Spacer(),
            FilledButton.icon(
              key: const Key('save-highlight-config'),
              onPressed: _busy || _loading || !_loaded ? null : _save,
              icon: _busy
                  ? const SizedBox(
                      width: 16,
                      height: 16,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Icon(Icons.save_outlined, size: 17),
              label: Text(_busy ? '保存中…' : '保存高光配置'),
            ),
          ]),
        ]),
      ),
    );
  }
}
