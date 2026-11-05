import 'package:flutter/material.dart';

import '../api.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/themed_logo.dart';
import '../widgets/top_toast.dart';

/// 登录页:用户名 + 密码。服务地址固定为线上服务,不允许运行时改写。
/// 密码只对服务端发送一次换取会话令牌,之后存内存(Web=sessionStorage),不落盘。
class LoginPage extends StatefulWidget {
  final AdminState state;
  const LoginPage({super.key, required this.state});

  @override
  State<LoginPage> createState() => _LoginPageState();
}

class _LoginPageState extends State<LoginPage> {
  final _user = TextEditingController();
  final _pass = TextEditingController();
  bool _busy = false;
  bool _obscure = true;

  @override
  void dispose() {
    _user.dispose();
    _pass.dispose();
    super.dispose();
  }

  bool get _canSubmit =>
      _user.text.trim().isNotEmpty && _pass.text.isNotEmpty && !_busy;

  Future<void> _login() async {
    if (!_canSubmit) return;
    setState(() => _busy = true);
    try {
      await widget.state.login(_user.text, _pass.text);
    } on ApiException catch (e) {
      if (mounted) {
        TopToast.show(
          context,
          e.unauthorized ? '用户名或密码错误' : e.message,
          error: true,
        );
      }
    } catch (e) {
      if (mounted) TopToast.show(context, '$e', error: true);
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
                  ClipRRect(
                    borderRadius: BorderRadius.circular(6),
                    child: ThemedLogo(size: 24,
                        errorBuilder: (context, error, stackTrace) => Icon(
                            Icons.admin_panel_settings, size: 24, color: t.primary)),
                  ),
                  const SizedBox(width: 10),
                  Text('挂载生成器(管理版)',
                      style: TextStyle(
                          fontSize: 17, fontWeight: FontWeight.w700, color: t.ink)),
                ]),
                const SizedBox(height: 6),
                Text('输入用户名与密码后进入',
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
                const SizedBox(height: 20),
                TextField(
                  controller: _user,
                  autofocus: true,
                  style: TextStyle(fontSize: 13, color: t.ink),
                  decoration: const InputDecoration(
                    labelText: '用户名',
                    hintText: 'root 或管理员账号',
                  ),
                  onChanged: (_) => setState(() {}),
                  onSubmitted: (_) => _login(),
                ),
                const SizedBox(height: 14),
                TextField(
                  controller: _pass,
                  obscureText: _obscure,
                  style: TextStyle(fontSize: 13, color: t.ink),
                  decoration: InputDecoration(
                    labelText: '密码',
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
