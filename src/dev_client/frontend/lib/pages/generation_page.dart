import 'dart:async';

import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/styled_dropdown.dart';
import '../widgets/top_toast.dart';

class GenerationPage extends StatefulWidget {
  final AppState state;
  const GenerationPage({super.key, required this.state});

  @override
  State<GenerationPage> createState() => _GenerationPageState();
}

class _GenerationPageState extends State<GenerationPage> {
  final _formKey = GlobalKey<FormState>();
  final _credits = TextEditingController(text: '1');

  GenerationConfig _config = const GenerationConfig();
  TemplateDetail? _detail;
  String _observedSelection = '';
  String _loadError = '';
  bool _loading = false;
  bool _busy = false;
  int _loadSerial = 0;

  AppState get st => widget.state;

  @override
  void initState() {
    super.initState();
    st.addListener(_onStateChanged);
    unawaited(_loadSelection());
  }

  @override
  void dispose() {
    _loadSerial++;
    st.removeListener(_onStateChanged);
    _credits.dispose();
    super.dispose();
  }

  String get _selectionKey {
    final id = st.selectedTemplateId;
    if (id.isEmpty) return '';
    for (final item in st.templates) {
      if (item.id == id) return item.selectionKey;
    }
    return id;
  }

  void _onStateChanged() {
    final next = _selectionKey;
    if (next != _observedSelection) unawaited(_loadSelection());
  }

  void _toast(String message, {bool error = false}) {
    if (!mounted) return;
    TopToast.show(context, message, error: error);
  }

  String _errorMessage(Object error) {
    final text = error.toString().trim();
    return text.isEmpty ? '操作失败，请重试' : text;
  }

  Future<void> _loadSelection() async {
    final id = st.selectedTemplateId;
    final selection = _selectionKey;
    _observedSelection = selection;
    final serial = ++_loadSerial;
    if (id.isEmpty) {
      setState(() {
        _detail = null;
        _loadError = '';
        _loading = false;
      });
      return;
    }
    setState(() {
      _loading = true;
      _loadError = '';
    });
    try {
      final detail = await st.templateDetail(id);
      if (!mounted || serial != _loadSerial) return;
      setState(() {
        _detail = detail;
        _config = detail.generation;
        _credits.text = '${detail.generation.credits}';
        _loading = false;
      });
    } catch (error) {
      if (!mounted || serial != _loadSerial) return;
      final message = _errorMessage(error);
      setState(() {
        _detail = null;
        _loading = false;
        _loadError = message;
      });
      _toast('生成配置读取失败：$message', error: true);
    }
  }

  void _selectTemplate(String? id) {
    if (id == null || id.isEmpty || _busy) return;
    if (id == st.selectedTemplateId) {
      if (_detail?.template.id != id && !_loading) unawaited(_loadSelection());
      return;
    }
    st.selectTemplate(id);
  }

  void _changeResolution(String? resolution) {
    if (resolution == null || _busy || resolution == _config.resolution) return;
    final currentCredits = int.tryParse(_credits.text.trim());
    final previousDefault = _config.resolution == '2K' ? 2 : 1;
    final nextDefault = resolution == '2K' ? 2 : 1;
    final credits = currentCredits == previousDefault ? nextDefault : currentCredits;
    setState(() {
      _config = _config.copyWith(
        resolution: resolution,
        credits: credits == null || credits <= 0 ? nextDefault : credits,
      );
      _credits.text = '${_config.credits}';
    });
  }

  Future<void> _save() async {
    if (_busy) return;
    final detail = _detail;
    if (detail == null) {
      _toast('请先选择并加载一个模板', error: true);
      return;
    }
    if (!(_formKey.currentState?.validate() ?? false)) return;
    final credits = int.tryParse(_credits.text.trim());
    if (credits == null || credits <= 0) return;
    setState(() => _busy = true);
    try {
      final saved = await st.saveGeneration(
        detail.template.id,
        _config.copyWith(credits: credits),
      );
      if (!mounted) return;
      setState(() {
        _detail = saved;
        _config = saved.generation;
        _credits.text = '${saved.generation.credits}';
        _observedSelection = saved.template.selectionKey;
      });
      _toast('生成配置已保存为 v${saved.template.version}；旧任务仍使用原快照');
    } catch (error) {
      _toast('生成配置保存失败：${_errorMessage(error)}', error: true);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  String _templateLabel(String id) {
    for (final item in st.templates) {
      if (item.id == id) return '${item.name} · $id · v${item.version}';
    }
    final selected = _detail;
    if (selected != null && selected.template.id == id) {
      return '${selected.template.name} · $id · v${selected.template.version}（已选模板）';
    }
    return '$id（已选模板）';
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: st,
      builder: (context, _) {
        final options = <String>[
          if (st.selectedTemplateId.isNotEmpty &&
              !st.templates.any((item) => item.id == st.selectedTemplateId))
            st.selectedTemplateId,
          for (final item in st.templates) item.id,
        ];
        final selected = st.selectedTemplateId.isEmpty ? null : st.selectedTemplateId;
        return Form(
          key: _formKey,
          child: CenteredContent(
            child: ListView(
              padding: const EdgeInsets.fromLTRB(28, 24, 28, 28),
              children: [
                Wrap(
                  alignment: WrapAlignment.spaceBetween,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  spacing: 16,
                  runSpacing: 12,
                  children: [
                    Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          '生成配置',
                          style: TextStyle(
                            fontSize: 21,
                            fontWeight: FontWeight.w700,
                            color: t.ink,
                          ),
                        ),
                        const SizedBox(height: 4),
                        Text(
                          '配置在本地编辑和浏览，支持离线操作；保存会追加不可变版本，旧任务不变。',
                          style: TextStyle(fontSize: 12.5, color: t.dim),
                        ),
                      ],
                    ),
                    FilledButton.icon(
                      key: const Key('save-generation-button'),
                      onPressed: _busy || _detail == null || _loading ? null : _save,
                      icon: _busy
                          ? const SizedBox(
                              width: 16,
                              height: 16,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            )
                          : const Icon(Icons.save_outlined, size: 18),
                      label: Text(_busy ? '保存中…' : '保存并追加版本'),
                    ),
                  ],
                ),
                const SizedBox(height: 18),
                Card(
                  child: Padding(
                    padding: const EdgeInsets.all(20),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          '选择模板',
                          style: TextStyle(
                            fontSize: 15,
                            fontWeight: FontWeight.w700,
                            color: t.ink,
                          ),
                        ),
                        const SizedBox(height: 4),
                        Text(
                          '下拉列表显示当前分页模板；已选模板不在本页时仍会保留。每个模板独立保存生成配置。',
                          style: TextStyle(fontSize: 12, color: t.dim),
                        ),
                        const SizedBox(height: 14),
                        StyledDropdown(
                          key: const Key('generation-template-selector'),
                          value: selected,
                          options: options,
                          labelOf: _templateLabel,
                          showValue: selected != null,
                          decoration: const InputDecoration(
                            labelText: '文本模板',
                            hintText: '请先在模板管理中创建模板',
                          ),
                          onChanged: _selectTemplate,
                        ),
                        if (_loading) ...[
                          const SizedBox(height: 14),
                          const LinearProgressIndicator(minHeight: 2),
                        ],
                        if (_loadError.isNotEmpty) ...[
                          const SizedBox(height: 12),
                          Row(children: [
                            Expanded(
                              child: Text(
                                '生成配置读取失败：$_loadError',
                                style: TextStyle(fontSize: 12, color: t.danger),
                              ),
                            ),
                            TextButton(
                              onPressed: _busy ? null : _loadSelection,
                              child: const Text('重试'),
                            ),
                          ]),
                        ],
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 16),
                if (_detail != null) ...[
                  _GenerationSection(
                    title: 'AI生成分辨率（影响 credit 计费）',
                    subtitle: '默认 768P 每任务 1 credit、2K 每任务 2 credit；也可填写其他正整数作为显式值。',
                    children: [
                      StyledDropdown(
                        key: const Key('generation-resolution'),
                        value: _config.resolution,
                        options: const ['768P', '2K'],
                        decoration: const InputDecoration(labelText: 'AI 生成分辨率'),
                        onChanged: _changeResolution,
                      ),
                      TextFormField(
                        key: const Key('generation-credits'),
                        controller: _credits,
                        enabled: !_busy,
                        keyboardType: TextInputType.number,
                        decoration: const InputDecoration(
                          labelText: 'credit / 任务',
                          hintText: '正整数',
                        ),
                        validator: (value) {
                          final parsed = int.tryParse(value?.trim() ?? '');
                          if (parsed == null || parsed <= 0) return '请输入正整数';
                          return null;
                        },
                      ),
                    ],
                  ),
                  const SizedBox(height: 16),
                  const _FrameRateCard(),
                  const SizedBox(height: 16),
                  _GenerationSection(
                    title: '时长与画面比例',
                    subtitle: '生成时长限制为 4～15 秒，画面比例按模板版本保存。',
                    children: [
                      StyledDropdown(
                        key: const Key('generation-duration-seconds'),
                        value: '${_config.durationSeconds}',
                        options: [for (var value = 4; value <= 15; value++) '$value'],
                        decoration: const InputDecoration(labelText: '时长（秒）'),
                        onChanged: (value) {
                          if (value == null || _busy) return;
                          setState(() {
                            _config = _config.copyWith(durationSeconds: int.parse(value));
                          });
                        },
                      ),
                      StyledDropdown(
                        key: const Key('generation-ratio'),
                        value: _config.ratio,
                        options: const ['16:9', '9:16'],
                        decoration: const InputDecoration(labelText: '画面比例'),
                        onChanged: (value) {
                          if (value == null || _busy) return;
                          setState(() => _config = _config.copyWith(ratio: value));
                        },
                      ),
                    ],
                  ),
                  const SizedBox(height: 16),
                  _GenerationSection(
                    title: '成品分辨率只用于下载后的本地转换',
                    subtitle: '不改变 AI 生成分辨率，也不影响 credit 计费；原始模式不进行本地转换。',
                    children: [
                      StyledDropdown(
                        key: const Key('generation-output-resolution'),
                        value: _config.outputResolution,
                        options: const ['original', '720P', '1080P', '2K', '4K'],
                        labelOf: (value) => value == 'original' ? '原始（不转换）' : value,
                        decoration: const InputDecoration(labelText: '成品分辨率'),
                        onChanged: (value) {
                          if (value == null || _busy) return;
                          setState(() => _config = _config.copyWith(outputResolution: value));
                        },
                      ),
                      const SizedBox.shrink(),
                    ],
                  ),
                  const SizedBox(height: 16),
                  Card(
                    child: SwitchListTile(
                      key: const Key('generation-auto-download'),
                      value: _config.autoDownload,
                      onChanged: _busy
                          ? null
                          : (value) {
                              setState(() => _config = _config.copyWith(autoDownload: value));
                            },
                      title: const Text('自动下载'),
                      subtitle: const Text('远端生成完成后自动下载并交付到本地；关闭后可稍后手动下载。'),
                      contentPadding: const EdgeInsets.symmetric(horizontal: 20, vertical: 6),
                    ),
                  ),
                  const SizedBox(height: 12),
                  Text(
                    '当前编辑：${_detail!.template.name} · ${_detail!.template.id} · v${_detail!.template.version}。'
                    '保存后生成新版本，历史版本与已创建任务的快照均不会被覆盖。',
                    style: TextStyle(fontSize: 11.5, color: t.faint, height: 1.5),
                  ),
                ] else if (!_loading && _loadError.isEmpty)
                  Card(
                    child: Padding(
                      padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 34),
                      child: Text(
                        '选择模板后，在这里编辑该模板的生成配置',
                        textAlign: TextAlign.center,
                        style: TextStyle(fontSize: 12.5, color: t.faint),
                      ),
                    ),
                  ),
              ],
            ),
          ),
        );
      },
    );
  }
}

class _GenerationSection extends StatelessWidget {
  final String title;
  final String subtitle;
  final List<Widget> children;
  const _GenerationSection({
    required this.title,
    required this.subtitle,
    required this.children,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              title,
              style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink),
            ),
            const SizedBox(height: 4),
            Text(subtitle, style: TextStyle(fontSize: 12, color: t.dim, height: 1.45)),
            const SizedBox(height: 18),
            LayoutBuilder(
              builder: (context, constraints) {
                final columns = Responsive.fieldColumns(constraints.maxWidth);
                final width = (constraints.maxWidth - (columns - 1) * 24) / columns;
                return Wrap(
                  spacing: 24,
                  runSpacing: 16,
                  children: [
                    for (final child in children) SizedBox(width: width, child: child),
                  ],
                );
              },
            ),
          ],
        ),
      ),
    );
  }
}

class _FrameRateCard extends StatelessWidget {
  const _FrameRateCard();

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Row(children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  'AI生成帧率（固定24帧）',
                  style: TextStyle(fontSize: 15, fontWeight: FontWeight.w700, color: t.ink),
                ),
                const SizedBox(height: 4),
                Text(
                  '所有 AI 生成任务固定为 24 帧/秒，不提供修改项，也不参与 credit 计费。',
                  style: TextStyle(fontSize: 12, color: t.dim, height: 1.45),
                ),
              ],
            ),
          ),
          const SizedBox(width: 16),
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),
            decoration: BoxDecoration(
              color: t.primarySoft,
              borderRadius: BorderRadius.circular(99),
            ),
            child: Text(
              '24 帧/秒',
              style: TextStyle(fontSize: 12, fontWeight: FontWeight.w700, color: t.primaryInk),
            ),
          ),
        ]),
      ),
    );
  }
}
