import 'package:flutter/material.dart';

import '../api.dart';
import '../state.dart';
import '../theme.dart';

/// 登录页:服务地址 + 管理口令(Bearer)。口令只对服务端发送一次验证,
/// 之后存内存(Web=sessionStorage),不落盘。
class LoginPage extends StatefulWidget {
  final AdminState state;
  const LoginPage({super.key, required this.state});

  @override
  State<LoginPage> createState() => _LoginPageState();
}

class _LoginPageState extends State<LoginPage> {
  late final TextEditingController _url;
  final _token = TextEditingController();
  bool _busy = false;
  String _error = '';
  bool _obscure = true;

  @override
  void initState() {
    super.initState();
    _url = TextEditingController(text: widget.state.baseUrl);
  }

  @override
  void dispose() {
    _url.dispose();
    _token.dispose();
    super.dispose();
  }

  bool get _canSubmit =>
      _url.text.trim().isNotEmpty && _token.text.trim().isNotEmpty && !_busy;

  Future<void> _login() async {
    if (!_canSubmit) return;
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      await widget.state.login(_url.text, _token.text);
    } on ApiException catch (e) {
      setState(() => _error = e.unauthorized ? '管理口令错误' : e.message);
    } catch (e) {
      setState(() => _error = '$e');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Scaffold(
      body: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 400),
          child: Card(
            child: Padding(
              padding: const EdgeInsets.all(28),
              child: Column(mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.start, children: [
                Row(children: [
                  Icon(Icons.admin_panel_settings, size: 24, color: t.primary),
                  const SizedBox(width: 10),
                  Text('峰神卡密管理',
                      style: TextStyle(
                          fontSize: 17, fontWeight: FontWeight.w700, color: t.ink)),
                ]),
                const SizedBox(height: 6),
                Text('输入服务地址与管理口令后进入',
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
                const SizedBox(height: 20),
                TextField(
                  controller: _url,
                  style: TextStyle(fontSize: 13, color: t.ink),
                  decoration: const InputDecoration(
                    labelText: '服务地址',
                    hintText: 'https://xxx.lambda-url.us-west-1.on.aws',
                  ),
                  onChanged: (_) => setState(() {}),
                ),
                const SizedBox(height: 14),
                TextField(
                  controller: _token,
                  obscureText: _obscure,
                  style: TextStyle(fontSize: 13, color: t.ink),
                  decoration: InputDecoration(
                    labelText: '管理口令',
                    suffixIcon: IconButton(
                      icon: Icon(
                          _obscure ? Icons.visibility_off : Icons.visibility,
                          size: 17),
                      onPressed: () => setState(() => _obscure = !_obscure),
                    ),
                  ),
                  onChanged: (_) => setState(() {}),
                  onSubmitted: (_) => _login(),
                ),
                if (_error.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  Container(
                    width: double.infinity,
                    padding:
                        const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
                    decoration: BoxDecoration(
                      color: t.dangerSoft,
                      borderRadius: BorderRadius.circular(8),
                    ),
                    child: Text(_error,
                        style: TextStyle(fontSize: 12.5, color: t.danger)),
                  ),
                ],
                const SizedBox(height: 18),
                SizedBox(
                  width: double.infinity,
                  child: FilledButton(
                    onPressed: _canSubmit ? _login : null,
                    child: _busy
                        ? const SizedBox(
                            width: 16,
                            height: 16,
                            child: CircularProgressIndicator(strokeWidth: 2))
                        : const Text('登 录'),
                  ),
                ),
              ]),
            ),
          ),
        ),
      ),
    );
  }
}
