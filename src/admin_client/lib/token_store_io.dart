// 桌面/移动:Bearer 口令与服务地址只存内存(进程级),不落盘。
String? _token;
String? _baseUrl;

String? loadToken() => _token;
void saveToken(String t) => _token = t;
void clearToken() => _token = null;

String? loadBaseUrl() => _baseUrl;
void saveBaseUrl(String u) => _baseUrl = u;
void clearBaseUrl() => _baseUrl = null;
