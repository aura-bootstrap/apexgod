import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../app_state.dart';
import '../engine_client.dart';
import '../theme.dart';

/// 授权码输入格式化:大写 + 每 4 位加横(XXXX-XXXX-XXXX-XXXX),只允许字母数字。
class CardKeyFormatter extends TextInputFormatter {
  @override
  TextEditingValue formatEditUpdate(
      TextEditingValue oldValue, TextEditingValue newValue) {
    final raw =
        newValue.text.toUpperCase().replaceAll(RegExp(r'[^A-Z0-9]'), '');
    final buf = StringBuffer();
    for (var i = 0; i < raw.length; i++) {
      if (i > 0 && i % 4 == 0) buf.write('-');
      buf.write(raw[i]);
    }
    final text = buf.toString();
    return TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: text.length),
    );
  }
}

/// 激活对话框(需求 12.1):授权码输入自动分组、激活中 spinner、失败原因+下一步指引。
/// 激活成功 pop(true);取消/失败 pop(null 或 false)。
Future<bool?> showActivateDialog(BuildContext context, AppState state) {
  return showDialog<bool>(
    context: context,
    barrierDismissible: false,
    builder: (_) => _ActivateDialog(state: state),
  );
}

class _ActivateDialog extends StatefulWidget {
  final AppState state;
  const _ActivateDialog({required this.state});

  @override
  State<_ActivateDialog> createState() => _ActivateDialogState();
}

class _ActivateDialogState extends State<_ActivateDialog> {
  final _key = TextEditingController();
  bool _busy = false;
  bool _obscureKey = true;
  String _error = '';

  static const _keyPattern = r'^[A-Z0-9]{4}-[A-Z0-9]{4}-[A-Z0-9]{4}-[A-Z0-9]{4}$';

  bool get _keyOk => RegExp(_keyPattern).hasMatch(_key.text.trim());

  @override
  void dispose() {
    _key.dispose();
    super.dispose();
  }

  Future<void> _activate() async {
    if (!_keyOk || _busy) return;
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      await widget.state.activateCard(_key.text.trim());
      if (!mounted) return;
      if (widget.state.cardkey.isActive) {
        Navigator.of(context).pop(true);
      } else {
        setState(() {
          _busy = false;
          _error = '激活未完成,请重试';
        });
      }
    } on ApiException catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = e.message;
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = '网络连接失败,请检查网络或代理后重试';
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return AlertDialog(
      backgroundColor: t.surface,
      title: Text('激活授权码',
          style: TextStyle(
              fontSize: 16, fontWeight: FontWeight.w700, color: t.ink)),
      content: SizedBox(
        width: 420,
        child: Column(mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('输入发行方提供的专用开发授权码（形如 XXXX-XXXX-XXXX-XXXX）。'
              '本地模板编辑与草稿创建无需联网；授权仅用于真实生成，运行时只提交所选任务的不可变快照。',
              style: TextStyle(fontSize: 12.5, color: t.dim)),
          const SizedBox(height: 16),
          TextField(
            key: const Key('card-key-field'),
            controller: _key,
            autofocus: true,
            enabled: !_busy,
            obscureText: _obscureKey,
            obscuringCharacter: '*',
            inputFormatters: [CardKeyFormatter()],
            style: TextStyle(
                fontSize: 15,
                letterSpacing: 1.5,
                fontFamily: 'monospace',
                color: t.ink),
            decoration: InputDecoration(
              labelText: '授权码',
              hintText: 'XXXX-XXXX-XXXX-XXXX',
              errorText: _key.text.isEmpty || _keyOk ? null : '授权码格式不完整',
              suffixIcon: IconButton(
                key: const Key('toggle-card-key-visibility'),
                tooltip: _obscureKey ? '显示授权码' : '隐藏授权码',
                icon: Icon(
                    _obscureKey ? Icons.visibility_off : Icons.visibility),
                onPressed: () =>
                    setState(() => _obscureKey = !_obscureKey),
              ),
            ),
            onChanged: (_) => setState(() {}),
            onSubmitted: (_) => _activate(),
          ),
          if (_error.isNotEmpty) ...[
            const SizedBox(height: 14),
            Container(
              width: double.infinity,
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
              decoration: BoxDecoration(
                color: t.dangerSoft,
                borderRadius: BorderRadius.circular(8),
              ),
              child: Row(crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(Icons.error_outline, size: 15, color: t.danger),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(_error,
                          style: TextStyle(fontSize: 12.5, color: t.danger)),
                    ),
                  ]),
            ),
          ],
        ]),
      ),
      actions: [
        TextButton(
          onPressed: _busy ? null : () => Navigator.of(context).pop(false),
          child: const Text('取消'),
        ),
        FilledButton.icon(
          onPressed: _keyOk && !_busy ? _activate : null,
          icon: _busy
              ? const SizedBox(
                  width: 14,
                  height: 14,
                  child: CircularProgressIndicator(strokeWidth: 2))
              : const Icon(Icons.key, size: 16),
          label: Text(_busy ? '激活中…' : '激活'),
        ),
      ],
    );
  }
}
