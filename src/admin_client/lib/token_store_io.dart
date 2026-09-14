// 桌面/移动:会话(session/username/role)只存内存(进程级),不落盘;不存密码。
String? _session;
String _username = '';
String _role = '';

({String session, String username, String role})? loadAuth() => _session == null
    ? null
    : (session: _session!, username: _username, role: _role);

void saveAuth(String session, String username, String role) {
  _session = session;
  _username = username;
  _role = role;
}

void clearAuth() {
  _session = null;
  _username = '';
  _role = '';
}
