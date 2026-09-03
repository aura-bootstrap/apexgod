// Web:Bearer 口令与服务地址存 sessionStorage(关标签页即清,不写 localStorage)。
import 'package:web/web.dart' as web;

const _kTok = 'card_admin_token';
const _kUrl = 'card_admin_base_url';

String? loadToken() => web.window.sessionStorage.getItem(_kTok);
void saveToken(String t) => web.window.sessionStorage.setItem(_kTok, t);
void clearToken() => web.window.sessionStorage.removeItem(_kTok);

String? loadBaseUrl() => web.window.sessionStorage.getItem(_kUrl);
void saveBaseUrl(String u) => web.window.sessionStorage.setItem(_kUrl, u);
void clearBaseUrl() => web.window.sessionStorage.removeItem(_kUrl);
