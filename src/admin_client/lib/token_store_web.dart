// Web:会话(session/username/role)与服务地址存 sessionStorage(关标签页即清,不写 localStorage);不存密码。
import 'package:web/web.dart' as web;

const _kSession = 'card_admin_session';
const _kUser = 'card_admin_username';
const _kRole = 'card_admin_role';
const _kUrl = 'card_admin_base_url';

({String session, String username, String role})? loadAuth() {
  final s = web.window.sessionStorage.getItem(_kSession);
  if (s == null) return null;
  return (
    session: s,
    username: web.window.sessionStorage.getItem(_kUser) ?? '',
    role: web.window.sessionStorage.getItem(_kRole) ?? '',
  );
}

void saveAuth(String session, String username, String role) {
  web.window.sessionStorage.setItem(_kSession, session);
  web.window.sessionStorage.setItem(_kUser, username);
  web.window.sessionStorage.setItem(_kRole, role);
}

void clearAuth() {
  web.window.sessionStorage.removeItem(_kSession);
  web.window.sessionStorage.removeItem(_kUser);
  web.window.sessionStorage.removeItem(_kRole);
}

String? loadBaseUrl() => web.window.sessionStorage.getItem(_kUrl);
void saveBaseUrl(String u) => web.window.sessionStorage.setItem(_kUrl, u);
void clearBaseUrl() => web.window.sessionStorage.removeItem(_kUrl);
